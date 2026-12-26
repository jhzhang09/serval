package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"

	"serval/design"
	"serval/locales"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/loading"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// appVersion 是当前客户端版本号，与 mygo.json 中的 version 保持一致。
const appVersion = "0.15.0"

// defaultUpdateURL 是默认的 GitHub Releases 最新版本查询端点。
const defaultUpdateURL = "https://api.github.com/repos/jhzhang09/serval/releases/latest"

// ReleaseInfo 保存从远程 Release 获取的元数据。
type ReleaseInfo struct {
	Version     string    `json:"version"`      // 语义化版本号，如 "0.2.0"
	Title       string    `json:"title"`        // Release 标题
	Notes       string    `json:"notes"`        // 更新日志内容
	URL         string    `json:"url"`          // 网页或下载页面链接
	PublishedAt time.Time `json:"published_at"` // 发布时间
}

// githubReleaseResponse 对应 GitHub Releases latest API 的响应字段。
type githubReleaseResponse struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Body        string    `json:"body"`
	HTMLURL     string    `json:"html_url"`
	PublishedAt time.Time `json:"published_at"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
}

type updateState int

const (
	updateIdle updateState = iota
	updateChecking
	updateAvailable
	updateLatest
	updateError
)

type updateModel struct {
	state         *ui.Signal[updateState]
	checking      *ui.Signal[bool]
	latest        *ui.Signal[*ReleaseInfo]
	err           *ui.Signal[string]
	lastChecked   *ui.Signal[time.Time]
	sheetOpen     *ui.Signal[bool]
	pending       *ui.Signal[pendingAppUpdate]
	installing    *ui.Signal[bool]
	installed     *ui.Signal[bool]
	downloaded    *ui.Signal[int64]
	total         *ui.Signal[int64]
	installErr    *ui.Signal[string]
	installCancel context.CancelFunc
	installSeq    uint64
	checkGen      uint64
	mdOpts        *markdown.Options
}

func (m *updateModel) init() {
	if m.state != nil {
		return
	}
	m.state = ui.NewSignal(updateIdle)
	m.checking = ui.NewSignal(false)
	m.latest = ui.NewSignalFunc[*ReleaseInfo](nil, func(x, y *ReleaseInfo) bool { return x == y })
	m.err = ui.NewSignal("")
	m.lastChecked = ui.NewSignal(time.Time{})
	m.sheetOpen = ui.NewSignal(false)
	m.pending = ui.NewSignalFunc[pendingAppUpdate](nil, func(x, y pendingAppUpdate) bool { return x == nil && y == nil })
	m.installing = ui.NewSignal(false)
	m.installed = ui.NewSignal(false)
	m.downloaded = ui.NewSignal(int64(0))
	m.total = ui.NewSignal(int64(0))
	m.installErr = ui.NewSignal("")
}

func (m *updateModel) resetSheet() {
	m.checkGen++
	if m.checking != nil {
		m.checking.Set(false)
	}
	if m.sheetOpen != nil {
		m.sheetOpen.Set(false)
	}
}

// appUpdater 抽象应用内自更新能力，正式运行时由 mygo.Updater 实现，测试里可注入假实现。
type appUpdater interface {
	Enabled() bool
	Check(ctx context.Context) (pendingAppUpdate, error)
	Relaunch()
}

// pendingAppUpdate 表示一个可通过应用内下载、校验并替换安装的新版本。
type pendingAppUpdate interface {
	Version() string
	Notes() string
	Date() time.Time
	Install(ctx context.Context, progress func(downloaded, total int64)) error
}

type mygoAppUpdater struct{}

func (mygoAppUpdater) Enabled() bool { return mygo.Updater.Enabled() }

func (mygoAppUpdater) Check(ctx context.Context) (pendingAppUpdate, error) {
	up, err := mygo.Updater.Check(ctx)
	if err != nil || up == nil {
		return nil, err
	}
	return mygoPendingUpdate{up: up}, nil
}

func (mygoAppUpdater) Relaunch() { mygo.App.Relaunch() }

type mygoPendingUpdate struct{ up *mygo.Update }

func (p mygoPendingUpdate) Version() string { return p.up.Version }
func (p mygoPendingUpdate) Notes() string   { return p.up.Notes }
func (p mygoPendingUpdate) Date() time.Time { return p.up.Date }
func (p mygoPendingUpdate) Install(ctx context.Context, progress func(downloaded, total int64)) error {
	return p.up.Install(ctx, progress)
}

// splitVersion 将版本字符串拆分为核心版本与 pre-release 标识。
// 例如 "0.2.0-beta.1" -> ("0.2.0", "beta.1")。
func splitVersion(v string) (string, string) {
	if idx := strings.IndexByte(v, '-'); idx >= 0 {
		return v[:idx], v[idx+1:]
	}
	return v, ""
}

// compareVersion 比较两个语义化版本号 v1 与 v2。
// 若 v1 > v2 返回 1；若 v1 < v2 返回 -1；若相等返回 0。
// 自动剥离前缀 "v" 或 "V" 以及首尾空格。
func compareVersion(v1, v2 string) int {
	v1 = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(v1, "v"), "V"))
	v2 = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(v2, "v"), "V"))

	core1, pre1 := splitVersion(v1)
	core2, pre2 := splitVersion(v2)

	parts1 := strings.Split(core1, ".")
	parts2 := strings.Split(core2, ".")
	maxLen := max(len(parts1), len(parts2))

	for i := 0; i < maxLen; i++ {
		num1, num2 := 0, 0
		if i < len(parts1) && parts1[i] != "" {
			num1, _ = strconv.Atoi(parts1[i])
		}
		if i < len(parts2) && parts2[i] != "" {
			num2, _ = strconv.Atoi(parts2[i])
		}
		if num1 > num2 {
			return 1
		}
		if num1 < num2 {
			return -1
		}
	}

	// 核心版本完全相同，比较 pre-release：正式版优先级高于预发布版（如 0.2.0 > 0.2.0-beta）
	if pre1 == "" && pre2 != "" {
		return 1
	}
	if pre1 != "" && pre2 == "" {
		return -1
	}
	if pre1 != "" && pre2 != "" {
		if pre1 > pre2 {
			return 1
		}
		if pre1 < pre2 {
			return -1
		}
	}
	return 0
}

// isNewerVersion 判断 remote 是否比 local 版本更高。
func isNewerVersion(remote, local string) bool {
	return compareVersion(remote, local) > 0
}

// isSafeExternalUpdateURL 仅允许安全的 https:// 外部链接调起系统浏览器，防止未签名更新说明中的危险协议注入。
func isSafeExternalUpdateURL(raw string) bool {
	if raw == "" || strings.TrimSpace(raw) == "" {
		return false
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Scheme, "https") && u.Host != ""
}

// fetchLatestRelease 通过 HTTP 请求获取最新 Release 信息。
func fetchLatestRelease(ctx context.Context, client *http.Client, apiURL string) (*ReleaseInfo, error) {
	if apiURL == "" {
		return nil, errors.New(locales.UpdateURLNotConfigured())
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%s%w", locales.UpdateReqCreateFailed(), err)
	}
	req.Header.Set("Accept", "application/vnd.github.v3+json")
	req.Header.Set("User-Agent", "Serval-App/"+appVersion)

	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s%w", locales.UpdateNetworkFailed(), err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, errors.New(locales.UpdateNoLatestInfo())
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(locales.UpdateBadStatus(resp.StatusCode))
	}

	var ghResp githubReleaseResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&ghResp); err != nil {
		return nil, fmt.Errorf("%s%w", locales.UpdateParseFailed(), err)
	}

	rawTag := strings.TrimSpace(ghResp.TagName)
	if rawTag == "" {
		return nil, errors.New(locales.UpdateNoTag())
	}
	cleanVer := strings.TrimPrefix(strings.TrimPrefix(rawTag, "v"), "V")

	title := ghResp.Name
	if title == "" {
		title = "Serval v" + cleanVer
	}

	releaseURL := strings.TrimSpace(ghResp.HTMLURL)
	if !isSafeExternalUpdateURL(releaseURL) {
		releaseURL = "https://github.com/jhzhang09/serval/releases/tag/" + url.PathEscape(rawTag)
	}

	return &ReleaseInfo{
		Version:     cleanVer,
		Title:       title,
		Notes:       ghResp.Body,
		URL:         releaseURL,
		PublishedAt: ghResp.PublishedAt,
	}, nil
}

// checkForUpdates 发起异步检查更新。
// manual 为 true 时表示由用户主动点击，无论成功与否均弹出反馈；
// manual 为 false 时表示启动等后台静默检测，仅在发现新版本时弹出，出错或已是最新时不打扰。
func (a *app) checkForUpdates(manual bool) {
	a.update.init()
	if a.update.installing.Peek() {
		if manual {
			a.update.sheetOpen.Set(true)
		}
		return
	}
	if a.update.checking.Peek() {
		return
	}
	useNativeUpdater := a.updater != nil && a.updater.Enabled()
	if !useNativeUpdater && a.updateURL == "" {
		if manual {
			a.toast(ui.Toast{Title: locales.UpdateCheckFailedTitle(), Description: locales.UpdateCheckNoURL(), Type: "error"})
		}
		return
	}

	a.update.checking.Set(true)
	a.update.state.Set(updateChecking)
	if manual {
		a.update.err.Set("")
	}
	a.update.checkGen++
	gen := a.update.checkGen
	parentCtx := a.vaultContext()

	apiURL := a.updateURL
	updater := a.updater
	httpClient := a.httpClient
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 15*time.Second)
		defer cancel()

		var (
			info    *ReleaseInfo
			pending pendingAppUpdate
			err     error
		)
		if useNativeUpdater {
			pending, err = updater.Check(ctx)
			if err != nil && apiURL != "" && strings.Contains(err.Error(), "404") {
				// 兼容尚未附带签名清单的历史 Release，回退到 GitHub Releases API 提示更新。
				pending = nil
				info, err = fetchLatestRelease(ctx, httpClient, apiURL)
			} else if err == nil && pending != nil {
				cleanVer := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(pending.Version()), "v"), "V")
				info = &ReleaseInfo{
					Version:     cleanVer,
					Title:       "Serval v" + cleanVer,
					Notes:       pending.Notes(),
					URL:         "https://github.com/jhzhang09/serval/releases/tag/v" + cleanVer,
					PublishedAt: pending.Date(),
				}
			}
		} else {
			info, err = fetchLatestRelease(ctx, httpClient, apiURL)
		}

		a.post(func() {
			if a.update.checkGen != gen || parentCtx.Err() != nil || !a.vaultOpen() {
				return
			}
			a.update.checking.Set(false)
			a.update.lastChecked.Set(time.Now())

			if err != nil {
				a.update.state.Set(updateError)
				a.update.err.Set(err.Error())
				if manual {
					a.toast(ui.Toast{Title: locales.UpdateCheckFailedTitle(), Description: err.Error(), Type: "error"})
				}
				return
			}

			if info != nil && (pending != nil || isNewerVersion(info.Version, appVersion)) {
				cleanVer := strings.TrimPrefix(strings.TrimPrefix(info.Version, "v"), "V")
				a.update.state.Set(updateAvailable)
				a.update.latest.Set(info)
				a.update.pending.Set(pending)
				a.update.installed.Set(false)
				a.update.installErr.Set("")
				a.update.downloaded.Set(0)
				a.update.total.Set(0)
				if manual {
					// 用户主动检查时若此前跳过了同一版本，恢复提示并清除跳过标记
					if cleanVer != "" && a.local.SkippedVersion == cleanVer {
						next := a.local
						next.SkippedVersion = ""
						_ = a.saveLocal(next)
					}
					a.update.sheetOpen.Set(true)
					a.toast(ui.Toast{Title: locales.UpdateFoundToast(info.Version)})
				} else if a.vaultOpen() && (cleanVer == "" || a.local.SkippedVersion != cleanVer) {
					a.update.sheetOpen.Set(true)
				}
			} else {
				a.update.state.Set(updateLatest)
				a.update.latest.Set(info)
				a.update.pending.Set(nil)
				if manual {
					a.toast(ui.Toast{Title: locales.UpdateUpToDateToast(appVersion)})
				}
			}
		})
	}()
}

// startInstallUpdate 在后台下载签名更新包（优先增量补丁）并替换安装。
func (a *app) startInstallUpdate() {
	a.update.init()
	if a.update.installing.Peek() {
		return
	}
	up := a.update.pending.Peek()
	if up == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.update.installing.Set(true)
	a.update.installed.Set(false)
	a.update.installErr.Set("")
	a.update.downloaded.Set(0)
	a.update.total.Set(0)
	a.update.installSeq++
	seq := a.update.installSeq
	a.update.installCancel = cancel

	var lastTick time.Time
	go func() {
		defer cancel()
		err := up.Install(ctx, func(downloaded, total int64) {
			if !a.hasPost() {
				return
			}
			now := time.Now()
			if now.Sub(lastTick) < 50*time.Millisecond && (total <= 0 || downloaded < total) {
				return
			}
			lastTick = now
			a.post(func() {
				if seq != a.update.installSeq || !a.update.installing.Peek() {
					return
				}
				a.update.downloaded.Set(downloaded)
				a.update.total.Set(total)
			})
		})
		a.post(func() {
			if seq != a.update.installSeq {
				return
			}
			a.update.installing.Set(false)
			a.update.installCancel = nil
			if errors.Is(err, context.Canceled) {
				return
			}
			if err != nil {
				a.update.installErr.Set(friendlyUpdateInstallError(err))
				return
			}
			a.update.installed.Set(true)
			a.update.pending.Set(nil)
			a.update.installErr.Set("")
			a.toast(ui.Toast{Title: locales.UpdateInstalledRestart()})
		})
	}()
}

// cancelInstallUpdate 取消正在进行的更新包下载。
func (a *app) cancelInstallUpdate() {
	if a.update.installCancel != nil {
		a.update.installSeq++
		a.update.installCancel()
		a.update.installCancel = nil
	}
	if a.update.installing != nil {
		a.update.installing.Set(false)
	}
}

// relaunchForUpdate 在应用内更新安装完成后重启应用进入新版本。
func (a *app) relaunchForUpdate() {
	if a.updater != nil {
		a.updater.Relaunch()
	}
}

// friendlyUpdateInstallError 把底层更新安装错误转为面向用户的中文提示。
func friendlyUpdateInstallError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "signature"):
		return locales.UpdateSigFailed()
	case strings.Contains(msg, "cannot write next to the app"):
		return locales.UpdateNoWritePerm()
	case strings.Contains(msg, "404") || strings.Contains(msg, "Not Found"):
		return locales.UpdateAssetNotFound()
	default:
		return locales.UpdateInstallFailed()
	}
}

func (a *app) updateMarkdownOptions() *markdown.Options {
	if a.update.mdOpts == nil {
		c := ui.Current()
		a.update.mdOpts = &markdown.Options{
			Theme: &markdown.Theme{
				FontSize: design.TextSmall,
				CodeFont: design.FontTerminal,
			},
			OnLink: func(linkURL string) bool {
				if strings.HasPrefix(linkURL, "#") {
					return false
				}
				if !isSafeExternalUpdateURL(linkURL) {
					a.toast(ui.Toast{Title: locales.UpdateUnsafeExternalURL(), Type: "error"})
					return true
				}
				if a.openURL == nil || a.openURL(linkURL) != nil {
					if c != nil {
						c.WriteClipboard(linkURL)
					}
					a.toast(ui.Toast{Title: locales.UpdateOpenBrowserCopied()})
				}
				return true
			},
		}
	}
	return a.update.mdOpts
}

const (
	updateModeManual = iota
	updateModePending
	updateModeInstalling
	updateModeInstalled
)

// updateDialog 渲染发现新版本时的更新卡片浮层。
func (a *app) updateDialog() {
	a.sheet(a.update.sheetOpen, 540, 22, nil, func() {
		c := ui.Current()
		size := c.Size()
		notesMaxH := func() float32 {
			if h := size.Get().Height; h > 0 {
				return min(max(h-320, 120), 360)
			}
			return 220
		}
		modeFn := func() int {
			switch {
			case a.update.installed.Get():
				return updateModeInstalled
			case a.update.installing.Get():
				return updateModeInstalling
			case a.update.pending.Get() != nil:
				return updateModePending
			default:
				return updateModeManual
			}
		}

		ui.DynamicOn(a.update.latest.Get, func(info *ReleaseInfo) {
			if info == nil {
				return
			}
			cleanVer := strings.TrimPrefix(strings.TrimPrefix(info.Version, "v"), "V")
			downloadURL := info.URL
			if downloadURL == "" {
				downloadURL = "https://github.com/jhzhang09/serval/releases/latest"
			}

			ui.Column().Style(style.Gap(14)).Children(func() {
				ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
					ui.Icon(design.Icon("sparkles")).Style(style.FontSize(20), style.TextColor(style.Palette.Accent))
					ui.Text(locales.UpdateFoundToast(cleanVer)).Style(style.FontSize(design.TextHeading), style.FontWeight(600), style.Grow(1))
					ui.Text(locales.UpdateCurrentVer(appVersion)).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
					if !info.PublishedAt.IsZero() {
						ui.Text("· "+info.PublishedAt.Format("2006-01-02")).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
					}
				})

				if notes := extractUpdateNotes(info.Notes); notes != "" {
					ui.Column().Style(style.Padding(10), style.Radius(design.RadiusRow), style.Background(design.ColorChip), style.Gap(6)).Children(func() {
						ui.Text(locales.UpdateChangelog()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.FontWeight(600))
						ui.ScrollView().Key("updateNotesScroll").Style(style.MaxHeight(notesMaxH), style.PaddingRight(design.ScrollGutter)).Children(func() {
							markdown.View(notes, a.updateMarkdownOptions())
						})
					})
				}

				ui.DynamicOn(modeFn, func(mode int) {
					switch mode {
					case updateModeInstalled:
						ui.Column().Style(style.Padding(10), style.Radius(design.RadiusRow), style.Background(design.ColorHover), style.Gap(6)).Children(func() {
							ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
								ui.Icon(design.Icon("sparkles")).Style(style.FontSize(14), style.TextColor(design.ColorLive))
								ui.Text(locales.UpdateReadyToRestart()).Style(style.FontSize(design.TextSmall), style.FontWeight(500), style.TextColor(style.Palette.Text))
							})
						})
					case updateModeInstalling:
						ui.Column().Style(style.Padding(10), style.Radius(design.RadiusRow), style.Background(design.ColorHover), style.Gap(8)).Children(func() {
							ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
								loading.Arc(loading.Options{Size: 13, Color: style.Palette.Accent}).Style(style.NoShrink(true))
								ui.Text(locales.UpdateDownloadingVerify()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.Text), style.Grow(1))
								ui.Show(func() bool {
									return a.update.total.Get() > 0 || a.update.downloaded.Get() > 0
								}, func() {
									ui.Text(func() string {
										dl := a.update.downloaded.Get()
										tot := a.update.total.Get()
										if tot > 0 {
											pct := min(100, int(dl*100/tot))
											return fmt.Sprintf("%s / %s (%d%%)",
												formatBytes(uint64(max(0, dl))),
												formatBytes(uint64(tot)), pct)
										}
										if dl > 0 {
											return formatBytes(uint64(dl))
										}
										return ""
									}).Style(style.FontSize(design.TextSmall), style.FontFeatures("tnum"), style.TextColor(style.Palette.TextMuted))
								})
							})
							ui.Box().Style(style.Height(5), style.Radius(3), style.Background(design.ColorChip), style.Overflow(style.Clip)).Children(func() {
								ui.Box().Style(
									style.Height(style.Fill),
									style.Width(func() style.Length {
										dl := a.update.downloaded.Get()
										tot := a.update.total.Get()
										var ratio float32
										if tot > 0 {
											ratio = min(1, max(0, float32(dl)/float32(tot)))
										}
										return style.Percent(ratio * 100)
									}),
									style.Radius(3),
									style.Background(style.Palette.Accent),
								)
							})
						})
					case updateModePending:
						ui.Column().Style(style.Padding(10), style.Radius(design.RadiusRow), style.Background(design.ColorHover), style.Gap(8)).Children(func() {
							ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
								ui.Icon(design.Icon("arrow-down")).Style(style.FontSize(14), style.TextColor(style.Palette.Accent))
								ui.Text(locales.UpdateDeltaSupported()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.Text))
							})
							if runtime.GOOS == "darwin" {
								ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
									ui.Text("brew upgrade serval").Style(style.FontSize(design.TextSmall), style.Font(design.FontTerminal), style.TextColor(style.Palette.Accent), style.Grow(1), style.SingleLine(true), style.Ellipsis("…"))
									design.Button(locales.UpdateCopyBrewCmd()).Key("updateCopyBrew").Style(style.Height(26), style.Padding(0, 10)).OnClick(func() {
										c.WriteClipboard("brew upgrade serval")
										a.toast(ui.Toast{Title: locales.UpdateCopiedBrewCmd()})
									})
								})
							}
							ui.Show(func() bool { return a.update.installErr.Get() != "" }, func() {
								ui.Text(a.update.installErr).Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorDanger)).Selectable()
							})
						})
					default:
						// 不支持自更新的环境（如包管理器安装、开发构建、或旧版无签名清单 Release）：展示平台升级指引
						if runtime.GOOS == "darwin" {
							ui.Column().Style(style.Padding(10), style.Radius(design.RadiusRow), style.Background(design.ColorHover), style.Gap(8)).Children(func() {
								ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
									ui.Icon(design.Icon("terminal")).Style(style.FontSize(14), style.TextColor(style.Palette.Accent))
									ui.Text(locales.UpdateBrewHint()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.Text))
								})
								ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
									ui.Text("brew upgrade serval").Style(style.FontSize(design.TextSmall), style.Font(design.FontTerminal), style.TextColor(style.Palette.Accent), style.Grow(1), style.SingleLine(true), style.Ellipsis("…"))
									design.Button(locales.UpdateCopyBrewCmd()).Key("updateCopyBrew").Style(style.Height(26), style.Padding(0, 10)).OnClick(func() {
										c.WriteClipboard("brew upgrade serval")
										a.toast(ui.Toast{Title: locales.UpdateCopiedBrewCmd()})
									})
								})
							})
						} else {
							ui.Column().Style(style.Padding(10), style.Radius(design.RadiusRow), style.Background(design.ColorHover), style.Gap(8)).Children(func() {
								ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
									ui.Icon(design.Icon("external-link")).Style(style.FontSize(14), style.TextColor(style.Palette.Accent))
									ui.Text(locales.UpdateDownloadFromGitHub()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.Text))
								})
								ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
									ui.Text(downloadURL).Style(style.FontSize(design.TextSmall), style.Font(design.FontTerminal), style.TextColor(style.Palette.Accent), style.Grow(1), style.SingleLine(true), style.Ellipsis("…")).Tooltip(downloadURL)
									design.Button(locales.UpdateCopyDownloadURL()).Key("updateCopyURL").Style(style.Height(26), style.Padding(0, 10)).OnClick(func() {
										c.WriteClipboard(downloadURL)
										a.toast(ui.Toast{Title: locales.UpdateCopiedDownloadURL()})
									})
								})
							})
						}
					}
				})

				ui.Row().Style(style.Justify(style.End), style.Gap(8)).Children(func() {
					skipVersion := func() {
						if cleanVer != "" {
							next := a.local
							next.SkippedVersion = cleanVer
							if err := a.saveLocal(next); err != nil {
								a.toast(ui.Toast{Title: locales.UpdateSaveSettingsFailed(), Description: err.Error(), Type: "error"})
								return
							}
						}
						a.update.sheetOpen.Set(false)
					}
					openDownload := func() {
						if !isSafeExternalUpdateURL(downloadURL) {
							a.toast(ui.Toast{Title: locales.UpdateUnsafeExternalURL(), Type: "error"})
							return
						}
						if a.openURL == nil || a.openURL(downloadURL) != nil {
							c.WriteClipboard(downloadURL)
							a.toast(ui.Toast{Title: locales.UpdateOpenBrowserCopiedDL()})
						}
						a.update.sheetOpen.Set(false)
					}
					ui.DynamicOn(modeFn, func(mode int) {
						switch mode {
						case updateModeInstalled:
							design.Button(locales.UpdateRestartLater()).Key("updateRestartLater").OnClick(func() {
								a.update.sheetOpen.Set(false)
							})
							design.PrimaryButton(locales.UpdateRestartNow()).Key("updateRelaunchNow").OnClick(func() {
								a.update.sheetOpen.Set(false)
								a.relaunchForUpdate()
							})
						case updateModeInstalling:
							design.Button(locales.UpdateCancelDownload()).Key("updateCancelInstall").OnClick(func() {
								a.cancelInstallUpdate()
							})
							design.Button(locales.UpdateBackgroundDownload()).Key("updateDismiss").OnClick(func() {
								a.update.sheetOpen.Set(false)
							})
						case updateModePending:
							design.Button(locales.UpdateSkipVersion()).Key("updateSkipVersion").OnClick(skipVersion)
							design.Button(locales.UpdateRemindLater()).Key("updateDismiss").OnClick(func() {
								a.update.sheetOpen.Set(false)
							})
							design.Button(locales.UpdateVisitGitHub()).Key("updateOpenDownload").OnClick(openDownload)
							design.PrimaryButton(locales.UpdateInstallNow()).Key("updateInstallNow").OnClick(func() {
								a.startInstallUpdate()
							})
						default:
							design.Button(locales.UpdateSkipVersion()).Key("updateSkipVersion").OnClick(skipVersion)
							design.Button(locales.UpdateRemindLater()).Key("updateDismiss").OnClick(func() {
								a.update.sheetOpen.Set(false)
							})
							design.PrimaryButton(locales.UpdateGoGitHubDownload()).Key("updateOpenDownload").OnClick(openDownload)
						}
					})
				})
			})
		})
	})
}

// stripHTMLComments 移除 GitHub Release 说明中的 HTML 注释（例如自动生成标记）。
func stripHTMLComments(s string) string {
	for {
		start := strings.Index(s, "<!--")
		if start < 0 {
			break
		}
		end := strings.Index(s[start+4:], "-->")
		if end < 0 {
			s = s[:start]
			break
		}
		s = s[:start] + s[start+4+end+3:]
	}
	return strings.TrimSpace(s)
}

// isHorizontalRule 判断一行是否为独立的 Markdown 分隔线（---、***、___）。
func isHorizontalRule(line string) bool {
	trimmed := strings.TrimSpace(line)
	if len(trimmed) < 3 {
		return false
	}
	ch := trimmed[0]
	if ch != '-' && ch != '*' && ch != '_' {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] != ch && trimmed[i] != ' ' {
			return false
		}
	}
	return true
}

// isDownloadsHeading 判断二级标题是否为下载说明块（如 "## Downloads · 下载"）。
func isDownloadsHeading(line string) bool {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "##") || strings.HasPrefix(trimmed, "###") {
		return false
	}
	title := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trimmed, "##")))
	return strings.HasPrefix(title, "downloads") || strings.HasPrefix(title, "下载")
}

// extractUpdateNotes 从 GitHub Release 说明中提取真正的更新日志，
// 剔除各端安装包下载表格（## Downloads · 下载）与 HTML 注释，避免与弹窗底部的下载指引重复。
func extractUpdateNotes(raw string) string {
	cleaned := strings.ReplaceAll(stripHTMLComments(raw), "\r\n", "\n")
	if cleaned == "" {
		return ""
	}
	lines := strings.Split(cleaned, "\n")
	var kept []string
	skipDownloads := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "##") && !strings.HasPrefix(trimmed, "###") {
			if isDownloadsHeading(trimmed) {
				skipDownloads = true
				continue
			}
			skipDownloads = false
		}
		if skipDownloads {
			continue
		}
		kept = append(kept, line)
	}

	// 去掉首尾的空行与分隔线，并将连续多余空行压缩为单个空行。
	for len(kept) > 0 && (strings.TrimSpace(kept[0]) == "" || isHorizontalRule(kept[0])) {
		kept = kept[1:]
	}
	for len(kept) > 0 && (strings.TrimSpace(kept[len(kept)-1]) == "" || isHorizontalRule(kept[len(kept)-1])) {
		kept = kept[:len(kept)-1]
	}

	var out []string
	blank := false
	for _, line := range kept {
		if strings.TrimSpace(line) == "" {
			if !blank {
				out = append(out, "")
				blank = true
			}
			continue
		}
		blank = false
		out = append(out, line)
	}
	result := strings.TrimSpace(strings.Join(out, "\n"))
	if result == "" {
		return ""
	}

	// 若过滤后只剩孤立的 Full Changelog 对比链接，视为无有效更新日志，避免展示空壳区域。
	nonEmpty := 0
	onlyCompare := true
	for _, line := range out {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		nonEmpty++
		if !strings.HasPrefix(t, "**Full Changelog**:") {
			onlyCompare = false
			break
		}
	}
	if nonEmpty > 0 && onlyCompare {
		return ""
	}
	return result
}
