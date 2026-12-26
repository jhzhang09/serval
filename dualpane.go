package main

import (
	"cmp"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"serval/core/hosts"
	"serval/core/sshconn"
	"serval/design"
	"serval/locales"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/plugins/loading"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	fileSortName = iota
	fileSortSize
	fileSortTime
)

var (
	accentSoftAttr    = style.Background(style.Palette.Accent.Alpha(0.14))
	paneDropHighlight = style.Background(style.Palette.Accent.Alpha(0.08))
)

// localEntry 是本机目录里的一项。路径是绝对路径，只在主线程读写。
type localEntry struct {
	Name    string
	Path    string
	IsDir   bool
	Size    int64
	Mode    fs.FileMode
	ModTime time.Time
}

// paneDrag 是从文件抽屉某一栏拖出来的一项。local 为真表示来自本机栏；否则 srcTab 指向来源远程标签。
type paneDrag struct {
	local  bool
	srcTab *tab
	path   string
	name   string
	dir    bool
}

// ensureLocalList 在抽屉第一次打开时列出本机目录。测试会事先放好 localDir，避免去读用户的主目录。
func (a *app) ensureLocalList() {
	if a.localGen > 0 {
		return
	}
	dir := a.localDir
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			a.localErr = locales.DualHomeUnreadable()
			a.localGen = 1
			a.emitLocalFiles()
			return
		}
		dir = home
	}
	a.openLocal(dir)
}

// openLocal 在后台读取本机目录，主线程只应用最后一次请求的结果。
func (a *app) openLocal(dir string) {
	if dir == "" {
		return
	}
	a.localGen++
	gen := a.localGen
	a.localLoadingDir = dir
	prevDir := a.localDir
	if prevDir == "" {
		a.localDir = dir
		a.emitLocalFiles()
	}
	vctx := a.vaultContext()
	go func() {
		entries, err := listLocal(dir)
		a.post(func() {
			if gen != a.localGen || !a.vaultOpen() || vctx.Err() != nil {
				return
			}
			a.localLoadingDir = ""
			if err != nil {
				a.localFailedDir = dir
				if prevDir == "" {
					a.localEntries = nil
				}
				a.localErr = locales.DualLocalDirUnreadable(filepath.Base(dir))
				a.emitLocalFiles()
				return
			}
			a.localDir = dir
			a.localFailedDir = ""
			if prevDir != "" && dir != prevDir {
				a.localFilter.Set("")
				a.localSelected.Clear()
				a.localAnchor = ""
			} else {
				pruneLocalSelection(a.localSelected, entries, &a.localAnchor)
			}
			a.localEntries = entries
			a.localErr = ""
			a.emitLocalFiles()
		})
	}()
}

// refreshLocalDir 在本地文件变更完成后刷新当前目标目录：
// 若此时已有切换到另一目录的请求在途（localLoadingDir），改刷新 localLoadingDir 而非旧的 localDir。
func (a *app) refreshLocalDir() {
	target := a.localLoadingDir
	if target == "" {
		target = a.localDir
	}
	if target == "" {
		return
	}
	a.openLocal(target)
}

func listLocal(dir string) ([]localEntry, error) {
	dents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	entries := make([]localEntry, 0, len(dents))
	for _, d := range dents {
		info, err := d.Info()
		if err != nil {
			continue
		}
		// 不跟随符号链接，避免点进去绕回上级目录。
		entries = append(entries, localEntry{
			Name:    d.Name(),
			Path:    filepath.Join(dir, d.Name()),
			IsDir:   d.IsDir(),
			Size:    info.Size(),
			Mode:    info.Mode(),
			ModTime: info.ModTime(),
		})
	}
	slices.SortFunc(entries, func(a, b localEntry) int {
		if a.IsDir != b.IsDir {
			if a.IsDir {
				return -1
			}
			return 1
		}
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return entries, nil
}

func compareFileMeta(aDir, bDir bool, aName, bName string, aSize, bSize int64, aMod, bMod time.Time, sortBy int, desc bool) int {
	if aDir != bDir {
		if aDir {
			return -1
		}
		return 1
	}
	var c int
	switch sortBy {
	case fileSortSize:
		c = cmp.Compare(aSize, bSize)
	case fileSortTime:
		c = aMod.Compare(bMod)
	}
	if c == 0 {
		c = cmp.Compare(strings.ToLower(aName), strings.ToLower(bName))
	}
	if desc {
		return -c
	}
	return c
}

func filterLocalEntries(entries []localEntry, query string, sortBy int, desc, hideHidden bool) []localEntry {
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]localEntry, 0, len(entries))
	for _, e := range entries {
		if hideHidden && strings.HasPrefix(e.Name, ".") {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(e.Name), q) {
			continue
		}
		out = append(out, e)
	}
	if sortBy != fileSortName || desc {
		slices.SortFunc(out, func(a, b localEntry) int {
			return compareFileMeta(a.IsDir, b.IsDir, a.Name, b.Name, a.Size, b.Size, a.ModTime, b.ModTime, sortBy, desc)
		})
	}
	return out
}

func filterRemoteEntries(entries []sshconn.Entry, query string, sortBy int, desc, hideHidden bool) []sshconn.Entry {
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]sshconn.Entry, 0, len(entries))
	for _, e := range entries {
		if hideHidden && strings.HasPrefix(e.Name, ".") {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(e.Name), q) {
			continue
		}
		out = append(out, e)
	}
	if sortBy != fileSortName || desc {
		slices.SortFunc(out, func(a, b sshconn.Entry) int {
			return compareFileMeta(a.IsDir, b.IsDir, a.Name, b.Name, a.Size, b.Size, a.ModTime, b.ModTime, sortBy, desc)
		})
	}
	return out
}

func formatShortTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	if t.Year() == time.Now().Year() {
		return t.Format("01-02 15:04")
	}
	return t.Format("2006-01-02")
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func (a *app) cdTerminalToRemoteDir(t *tab) {
	if t == nil || t.local || t.dir == "" {
		return
	}
	if t.focus == nil || t.focus.term == nil || t.focus.ended {
		a.toast(ui.Toast{Title: locales.RemoteCdDisconnected(), Type: "error"})
		return
	}
	if a.isPaneReadOnly(t.focus) {
		a.notifyReadOnlyBlocked(t.focus)
		return
	}
	t.followed = t.dir
	t.focus.term.Send([]byte("cd " + shellSingleQuote(t.dir) + "\n"))
	t.focus.termEl.Focus()
	a.toast(ui.Toast{Title: locales.RemoteCdDone(path.Base(t.dir))})
}

type localQuickDir struct {
	label string
	path  string
}

var cachedUserHome = sync.OnceValues(os.UserHomeDir)

func (a *app) localQuickDirs(t *tab) []localQuickDir {
	home, homeErr := cachedUserHome()
	var cwd string
	if t != nil && t.local && t.focus != nil && t.focus.term != nil {
		cwd = t.focus.term.Dir()
	}
	cacheKey := home + "\x00" + cwd
	if a.localQuickCacheKey == cacheKey && a.localQuickCached != nil {
		return a.localQuickCached
	}
	out := make([]localQuickDir, 0, 5)
	seen := map[string]bool{}
	add := func(label, p string) {
		if p == "" {
			return
		}
		cleaned := filepath.Clean(p)
		if seen[cleaned] {
			return
		}
		info, err := os.Stat(cleaned)
		if err != nil || !info.IsDir() {
			return
		}
		seen[cleaned] = true
		out = append(out, localQuickDir{label: label, path: cleaned})
	}
	if homeErr == nil {
		add(locales.LocalQuickHome(), home)
		add(locales.LocalQuickDownloads(), filepath.Join(home, "Downloads"))
		add(locales.LocalQuickDesktop(), filepath.Join(home, "Desktop"))
		add(locales.LocalQuickDocuments(), filepath.Join(home, "Documents"))
	}
	if cwd != "" {
		add(locales.LocalQuickTermDir(), cwd)
	}
	a.localQuickCacheKey = cacheKey
	a.localQuickCached = out
	return out
}

// acceptPaneDrop 把拖到另一栏的文件传过去。同一栏里松开什么都不做。
// 拖动已选中多项里的任意一项时，会按当前实时选区批量传输。
// 传到远端时沿用上传替换确认；下到本机时若同名普通文件已存在则询问替换，目录冲突拒绝；远程到远程走流式直传。
func (a *app) acceptPaneDrop(queueTab, destTab *tab, destLocal bool, destDir string, item paneDrag) {
	if queueTab == nil || destDir == "" || item.name == "" || item.path == "" {
		return
	}
	if item.local {
		if destLocal || destTab == nil || destTab.local || destTab.files == nil {
			return
		}
		if a.isTabReadOnly(destTab) {
			a.notifyReadOnlyBlocked(readOnlyPaneInTab(destTab))
			return
		}
		if a.localSelected.PeekHas(item.path) && a.localSelected.PeekLen() > 1 {
			for _, e := range a.selectedLocalEntries() {
				if e.IsDir {
					a.planFolderUpload(destTab, e.Path, destDir)
				} else {
					a.uploadTo(destTab, e.Path, path.Join(destDir, e.Name))
				}
			}
			return
		}
		if item.dir {
			a.planFolderUpload(destTab, item.path, destDir)
			return
		}
		a.uploadTo(destTab, item.path, path.Join(destDir, item.name))
		return
	}
	srcTab := item.srcTab
	if srcTab == nil {
		srcTab = queueTab
	}
	if srcTab == nil || srcTab.local || srcTab.files == nil {
		return
	}
	if !destLocal {
		if destTab == nil || destTab.local || destTab.files == nil || srcTab == destTab {
			return
		}
		if a.isTabReadOnly(destTab) {
			a.notifyReadOnlyBlocked(readOnlyPaneInTab(destTab))
			return
		}
		if srcTab.remoteSelected.PeekHas(item.path) && srcTab.remoteSelected.PeekLen() > 1 {
			for _, e := range selectedRemoteEntries(srcTab) {
				a.startRemoteToRemote(queueTab, srcTab, destTab, e.Path, destDir, e.Name, e.IsDir)
			}
			return
		}
		a.startRemoteToRemote(queueTab, srcTab, destTab, item.path, destDir, item.name, item.dir)
		return
	}
	if srcTab.remoteSelected.PeekHas(item.path) && srcTab.remoteSelected.PeekLen() > 1 {
		for _, e := range selectedRemoteEntries(srcTab) {
			a.downloadToLocal(srcTab, destDir, e.Path, e.Name, e.IsDir)
		}
		return
	}
	a.downloadToLocal(srcTab, destDir, item.path, item.name, item.dir)
}

// drawerPath 返回文件抽屉标题栏显示的路径；路径过长时保留末尾层级，避免右端截断遮住当前目录名。
func drawerPath(p string) string {
	if len(p) <= 38 {
		return p
	}
	return shortPath(p)
}

// toggleRemoteBookmark 收藏或取消收藏当前远程目录到主机记录。
func (a *app) toggleRemoteBookmark(t *tab) {
	if t == nil || t.local || t.dir == "" {
		return
	}
	h, ok := a.hostByID(t.host.ID)
	if !ok {
		return
	}
	dir := path.Clean(t.dir)
	next := slices.Clone(h.Bookmarks)
	if idx := slices.Index(next, dir); idx >= 0 {
		next = slices.Delete(next, idx, idx+1)
	} else {
		next = append(next, dir)
	}
	h.Bookmarks = next
	if err := a.apply(hostChange(h)); err != nil {
		a.toast(ui.Toast{Title: locales.DualSaveBookmarkFailed(), Description: err.Error(), Type: "error"})
		return
	}
	updated := t.host
	updated.Bookmarks = slices.Clone(next)
	t.setHost(updated)
}

func (a *app) removeRemoteBookmark(t *tab, dir string) {
	if t == nil {
		return
	}
	h, ok := a.hostByID(t.host.ID)
	if !ok {
		return
	}
	next := slices.DeleteFunc(slices.Clone(h.Bookmarks), func(b string) bool { return b == dir })
	h.Bookmarks = next
	if err := a.apply(hostChange(h)); err != nil {
		a.toast(ui.Toast{Title: locales.DualDeleteBookmarkFailed(), Description: err.Error(), Type: "error"})
		return
	}
	updated := t.host
	updated.Bookmarks = slices.Clone(next)
	t.setHost(updated)
}

func fileToolIconButton[L ui.StringValue](icon string, label L, fn func()) ui.Element {
	return ui.ButtonBase().
		Style(style.Width(24), style.Height(24), style.Align(style.Center), style.Justify(style.Center), style.Radius(design.RadiusRow-2), style.NoShrink(true), design.Hover, hoverBgAttr).
		Label(label).Tooltip(label).
		Children(func() {
			ui.Icon(design.Icon(icon)).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted))
		}).
		OnClick(fn)
}

func fileFilterSubbar(keyPrefix string, filter *ui.Signal[string], filterLabel, clearLabel, hiddenLabel, sortLabel, selectAllLabel string, sortBy *ui.Signal[int], sortDesc, hideHidden *ui.Signal[bool], allSelected, disabled func() bool, onSelectAll func()) {
	ui.Row().Key(keyPrefix+"Subbar").Style(style.Height(28), style.NoShrink(true), style.Padding(0, 10, 4, 10), style.Gap(4), style.Align(style.Center), style.BorderColor(design.ColorHairline), style.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Row().Style(style.Height(22), style.Grow(1), style.MinWidth(0), style.Padding(0, 4, 0, 6), style.Gap(4), style.Align(style.Center), style.Radius(4), style.Background(design.ColorChip)).Children(func() {
			ui.Icon(design.Icon("search")).Style(style.FontSize(12), style.TextColor(design.ColorTextFaint), style.NoShrink(true))
			input := filterInput(filter).Placeholder(locales.FileFilterPlaceholder())
			input.
				Key(keyPrefix+"FilterInput").Label(filterLabel).Disabled(disabled).
				Style(style.Grow(1), style.MinWidth(0), style.FontSize(design.TextSmall-1), style.BorderWidth(0), style.BorderColor(style.Transparent), style.Background(style.Transparent))
			ui.Show(func() bool { return filter.Get() != "" }, func() {
				ui.ButtonBase().Key(keyPrefix+"FilterClear").Label(clearLabel).Tooltip(clearLabel).
					Style(style.Width(18), style.Height(18), style.Align(style.Center), style.Justify(style.Center), style.Radius(4), style.NoShrink(true), design.Hover, hoverBgAttr).
					Children(func() {
						ui.Icon(design.Icon("x")).Style(style.FontSize(11), style.TextColor(design.ColorTextFaint))
					}).
					KeepFocus().OnClick(func() { filter.Set(""); input.Focus() })
			})
		})
		ui.ButtonBase().Key(keyPrefix+"SelectAll").
			Style(
				style.Width(22), style.Height(22),
				style.Align(style.Center), style.Justify(style.Center), style.Radius(4), style.NoShrink(true),
				design.Hover, hoverBgAttr,
				style.When(allSelected, accentSoftAttr),
			).
			Label(selectAllLabel).Tooltip(selectAllLabel).Disabled(disabled).
			Children(func() {
				ui.Icon(design.Icon("check")).Style(style.FontSize(12), style.TextColor(func() style.Color {
					if allSelected() {
						return style.Palette.Accent
					}
					return style.Palette.TextMuted
				}))
			}).
			OnClick(onSelectAll)
		hiddenTip := func() string {
			if hideHidden.Get() {
				return locales.FileShowDotfiles()
			}
			return locales.FileHideDotfiles()
		}
		ui.ButtonBase().Key(keyPrefix+"ToggleHidden").
			Style(
				style.Width(22), style.Height(22),
				style.Align(style.Center), style.Justify(style.Center), style.Radius(4), style.NoShrink(true),
				design.Hover, hoverBgAttr,
				style.When(hideHidden, accentSoftAttr),
			).
			Label(hiddenLabel).Tooltip(hiddenTip).Disabled(disabled).
			Children(func() {
				ui.Show(hideHidden, func() {
					ui.Icon(design.Icon("eye-off")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
				}, func() {
					ui.Icon(design.Icon("eye")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
				})
			}).
			OnClick(func() { hideHidden.Set(!hideHidden.Peek()) })

		sortActive := func() bool { return sortBy.Get() != fileSortName || sortDesc.Get() }
		ui.ButtonBase().Key(keyPrefix+"SortBtn").
			Style(
				style.Width(22), style.Height(22),
				style.Align(style.Center), style.Justify(style.Center), style.Radius(4), style.NoShrink(true),
				design.Hover, hoverBgAttr,
				style.When(sortActive, accentSoftAttr),
			).
			Label(sortLabel).Tooltip(sortLabel).Disabled(disabled).
			Children(func() {
				ui.Icon(design.Icon("arrow-up-down")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
			}).
			PopoverMenuButton(func(m *ui.Menu) {
				styleGlassMenu(m)
				curBy := sortBy.Peek()
				curDesc := sortDesc.Peek()
				nameLabel := locales.FileSortName()
				sizeLabel := locales.FileSortSize()
				timeLabel := locales.FileSortTime()
				if curBy == fileSortName {
					nameLabel = "✓ " + nameLabel
				}
				if curBy == fileSortSize {
					sizeLabel = "✓ " + sizeLabel
				}
				if curBy == fileSortTime {
					timeLabel = "✓ " + timeLabel
				}
				m.Item(nameLabel).OnClick(func() { sortBy.Set(fileSortName) })
				m.Item(sizeLabel).OnClick(func() { sortBy.Set(fileSortSize) })
				m.Item(timeLabel).OnClick(func() { sortBy.Set(fileSortTime) })
				m.Separator()
				descLabel := locales.FileSortDescending()
				if curDesc {
					descLabel = "✓ " + descLabel
				}
				m.Item(descLabel).OnClick(func() { sortDesc.Set(!curDesc) })
			}, menuButtonOptions())
	})
}

func batchActionButton(key, icon, label string, danger bool, disabled func() bool, fn func()) ui.Element {
	color := style.Palette.Accent
	if danger {
		color = design.ColorDanger
	}
	btn := ui.ButtonBase().Key(key).Label(label).Tooltip(label).
		Style(
			style.Width(22), style.Height(22), style.Radius(4),
			style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center),
			design.Hover, hoverBgAttr,
		).
		OnClick(fn).
		Children(func() {
			ui.Icon(design.Icon(icon)).Style(style.FontSize(13), style.TextColor(color))
		})
	if disabled != nil {
		btn.Disabled(disabled)
	}
	return btn
}

func batchActionBar(keyPrefix string, selected *ui.Set[string], clearLabel string, clearFn func(), actions func()) {
	ui.Show(func() bool { return selected.Len() > 0 }, func() {
		ui.Row().Key(keyPrefix+"BatchBar").
			Style(
				style.Height(28), style.NoShrink(true),
				style.Padding(0, 8, 0, 10), style.Gap(4),
				style.Align(style.Center),
				style.Background(style.Palette.Accent.Alpha(0.08)),
				style.BorderColor(design.ColorHairline), style.BorderWidth(1, 0, 0, 0),
			).
			Children(func() {
				ui.Text(func() string { return locales.DualSelectedCount(selected.Len()) }).
					Style(style.FontSize(design.TextSmall-1), style.FontWeight(500), style.TextColor(style.Palette.Accent), style.FontFeatures("tnum"), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0))
				ui.Spacer()
				actions()
				ui.ButtonBase().Key(keyPrefix+"ClearSel").Label(clearLabel).Tooltip(clearLabel).
					Style(style.Width(22), style.Height(22), style.Align(style.Center), style.Justify(style.Center), style.Radius(4), style.NoShrink(true), design.Hover, hoverBgAttr).
					OnClick(clearFn).
					Children(func() {
						ui.Icon(design.Icon("x")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
					})
			})
	})
}

func (a *app) leftPaneSourceButton(t *tab) {
	ui.ButtonBase().Key("leftPaneSource").
		Style(
			style.Width(22), style.Height(22),
			style.Align(style.Center), style.Justify(style.Center), style.Radius(4), style.NoShrink(true),
			design.Hover, hoverBgAttr,
		).
		Label(locales.DualSwitchSource()).Tooltip(locales.DualSwitchSource()).
		Children(func() {
			ui.Icon(design.Icon("chevron-down")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
		}).
		PopoverMenuButton(func(m *ui.Menu) {
			styleGlassMenu(m)
			curPeerID := 0
			if t != nil && t.leftPeerTabID != nil {
				curPeerID = t.leftPeerTabID.Peek()
			}
			localLabel := locales.ViewLocal()
			if curPeerID == 0 {
				localLabel = "✓ " + localLabel
			}
			m.Item(localLabel).OnClick(func() { a.setLeftPanePeer(t, 0) })
			m.Separator()
			var peers []*tab
			counts := make(map[string]int)
			for _, other := range a.tabs {
				if t != nil && other.id == t.id {
					continue
				}
				if other.local || other.client == nil {
					continue
				}
				peers = append(peers, other)
				counts[tabHostLabel(other)]++
			}
			if len(peers) == 0 {
				m.Item(locales.DualNoOtherHosts()).Disabled(true)
				return
			}
			seen := make(map[string]int, len(counts))
			for _, other := range peers {
				peerID := other.id
				base := tabHostLabel(other)
				label := base
				if counts[base] > 1 {
					seen[base]++
					label = fmt.Sprintf("%s (#%d)", base, seen[base])
				}
				if curPeerID == peerID {
					label = "✓ " + label
				}
				m.Item(label).OnClick(func() { a.setLeftPanePeer(t, peerID) })
			}
		}, menuButtonOptions())
}

func (a *app) localColumn(t *tab) {
	dragOver := ui.NewSignal(false)
	col := ui.Column().Key("localPane").
		Style(
			style.Grow(1), style.MinWidth(0), style.MinHeight(0),
			style.When(dragOver, paneDropHighlight),
		).
		OnDrop(func(item paneDrag, _ ui.Point) {
			dragOver.Set(false)
			a.acceptPaneDrop(t, t, true, a.localDir, item)
		}).
		OnDragOver(func(over paneDrag, inside bool) {
			a.notePaneDragTarget(over, inside)
			dragOver.Set(inside && !over.local)
		})

	noDir := func() bool { return a.localDirSig.Get() == "" }
	noParent := func() bool {
		dir := a.localDirSig.Get()
		return dir == "" || filepath.Dir(dir) == dir
	}
	diffMemo := a.newDirDiffMemo(t)
	entriesMemo := ui.NewMemoFunc(func() []localEntry {
		base := filterLocalEntries(a.localEntriesSig.Get(), a.localFilter.Get(), a.localSortBy.Get(), a.localSortDesc.Get(), a.localHideHidden.Get())
		if t == nil || t.local || t.compareMode == nil || !t.compareMode.Get() || !t.compareOnlyDiff.Get() {
			return base
		}
		return filterLocalByDiff(base, diffMemo.Get())
	}, nil)
	allLocalSelected := ui.NewMemo(func() bool {
		return isAllLocalSelected(entriesMemo.Get(), a.localSelected)
	})

	col.Children(func() {
		ui.Row().Style(style.Height(32), style.NoShrink(true), style.Padding(4, 6, 0, 14), style.Gap(2), style.Align(style.Center)).Children(func() {
			ui.Text(locales.ViewLocal()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.MinWidth(0), style.SingleLine(true))
			a.leftPaneSourceButton(t)
			ui.Spacer()
			fileToolIconButton("file-plus", locales.LocalNewFile(), a.openLocalNewFile).
				Disabled(noDir)
			fileToolIconButton("folder-plus", locales.LocalNewFolder(), a.openLocalNewFolder).
				Disabled(noDir)
			fileToolIconButton("arrow-up", locales.LocalParentDirectory(), func() {
				if p := filepath.Dir(a.localDir); p != "" && p != a.localDir {
					a.openLocal(p)
				}
			}).Disabled(noParent)
			fileToolIconButton("refresh-cw", locales.LocalRefresh(), func() { a.refreshLocalDir() }).
				Disabled(noDir)
		})
		ui.Row().Style(style.Height(26), style.NoShrink(true), style.Padding(0, 6, 2, 14), style.Gap(2), style.Align(style.Center)).Children(func() {
			ui.Show(a.editingLocalPath, func() {
				in := ui.TextInput(a.localPathDraft).
					OnSubmit(func() {
						target := strings.TrimSpace(a.localPathDraft.Peek())
						a.editingLocalPath.Set(false)
						if target != "" {
							a.openLocal(target)
						}
					}).
					Key("localPathInput").
					Style(style.Height(22), style.Grow(1), style.MinWidth(0), style.FontSize(design.TextSmall)).
					AutoFocus()
				in.OnFocus(func(focused bool) {
					if !focused {
						a.editingLocalPath.Set(false)
					}
				})
				in.OnShortcut(0, ui.KeyEscape, func() {
					a.editingLocalPath.Set(false)
				})
			}, func() {
				titleFn := func() string {
					dir := a.localDirSig.Get()
					if dir == "" || dir == "." {
						return locales.ThisMachine()
					}
					return drawerPath(filepath.ToSlash(dir))
				}
				ui.ButtonBase().Key("editLocalPath").Label(locales.LocalEditPath()).Tooltip(a.localDirSig).
					Style(style.Height(22), style.Grow(1), style.MinWidth(0), style.Justify(style.Start), style.Align(style.Center), style.Radius(4), design.Hover, hoverBgAttr).
					Disabled(noDir).
					Children(func() {
						ui.Text(titleFn).Key("localTitle").Style(style.FontSize(design.TextSmall), style.FontWeight(600), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).TruncateStart()
					}).
					OnClick(func() {
						a.editingLocalPath.Set(true)
						a.localPathDraft.Set(a.localDir)
					})
				hasQuickDirs := func() bool {
					_ = a.localQuickRev.Get()
					if t != nil {
						_ = t.focusSig.Get()
					}
					return len(a.localQuickDirs(t)) > 0
				}
				ui.ButtonBase().Key("localBookmarks").
					Style(style.Width(22), style.Height(22), style.Align(style.Center), style.Justify(style.Center), style.Radius(4), style.NoShrink(true), design.Hover, hoverBgAttr).
					Label(locales.LocalQuickDirs()).Tooltip(locales.LocalQuickDirsTooltip()).
					Disabled(func() bool { return !hasQuickDirs() }).
					Children(func() {
						ui.Icon(design.Icon("bookmark")).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted))
					}).
					PopoverMenuButton(func(m *ui.Menu) {
						styleGlassMenu(m)
						for _, q := range a.localQuickDirs(t) {
							dir := q.path
							m.Item(q.label + "  " + drawerPath(filepath.ToSlash(dir))).OnClick(func() {
								a.openLocal(dir)
							})
						}
					}, menuButtonOptions())
			})
		})
		fileFilterSubbar("local", a.localFilter, locales.DualFilterLocal(), locales.DualClearLocalFilter(), locales.DualLocalHiddenFiles(), locales.DualLocalSort(), locales.DualSelectAllLocal(),
			a.localSortBy, a.localSortDesc, a.localHideHidden, allLocalSelected.Get, noDir, func() {
				toggleSelectAll(a.orderedLocalPaths(), a.localSelected, &a.localAnchor)
			})
		ui.Show(func() bool { return a.localErrSig.Get() != "" }, func() {
			ui.Row().Style(style.Padding(8, 14), style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Text(a.localErrSig).Style(style.TextColor(design.ColorDanger), style.FontSize(design.TextSmall), style.Grow(1), style.MinWidth(0)).Selectable()
				design.Button(locales.DualRetry()).Key("localRetry").Style(style.Height(22), style.Padding(0, 8), style.NoShrink(true)).OnClick(func() {
					a.localErr = ""
					target := a.localFailedDir
					if target == "" {
						target = a.localDir
					}
					a.localFailedDir = ""
					a.emitLocalFiles()
					if target != "" {
						a.openLocal(target)
					} else {
						a.localGen = 0
						a.localLoadingDir = ""
						a.ensureLocalList()
					}
				})
			})
		})
		ui.Show(func() bool { return len(entriesMemo.Get()) > 0 }, func() {
			ui.List(entriesMemo, func(e localEntry) string { return e.Path }, func(entry localEntry, _ ui.ListRow) {
				a.localFileRow(t, entry, diffMemo)
			}).RowHeight(28).Style(style.Grow(1), style.MinHeight(0), style.Padding(6, design.ScrollGutter, 8, 6))
		}, func() {
			ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Padding(6, 6, 8, 6)).Children(func() {
				ui.Show(func() bool {
					_ = a.localEntriesSig.Get()
					return a.localErrSig.Get() == "" && a.localGen > 0
				}, func() {
					ui.DynamicOn(func() int {
						raw := a.localEntriesSig.Get()
						if len(raw) == 0 {
							return 0
						}
						if a.localFilter.Get() == "" && a.localHideHidden.Get() {
							return 1
						}
						return 2
					}, func(kind int) {
						switch kind {
						case 0:
							ui.Text(locales.LocalEmptyDirectory()).Style(style.TextColor(style.Palette.TextMuted), style.Padding(8, 8))
						case 1:
							ui.Column().Style(style.Padding(8, 8), style.Gap(6), style.Align(style.Start)).Children(func() {
								ui.Text(func() string {
									return locales.DualHiddenDotfiles(len(a.localEntriesSig.Get()))
								}).Style(style.TextColor(style.Palette.TextMuted), style.FontSize(design.TextSmall))
								design.Button(locales.DualShowHidden()).Key("localShowHidden").Style(style.Height(24), style.Padding(0, 10)).OnClick(func() {
									a.localHideHidden.Set(false)
								})
							})
						default:
							ui.Column().Style(style.Padding(8, 8), style.Gap(6), style.Align(style.Start)).Children(func() {
								ui.Text(locales.FileNoMatches()).Style(style.TextColor(style.Palette.TextMuted))
								design.Button(locales.DualClearFilter()).Key("localResetFilter").Style(style.Height(24), style.Padding(0, 10)).OnClick(func() {
									a.localFilter.Set("")
									a.localHideHidden.Set(false)
								})
							})
						}
					})
				})
			})
		})
		batchActionBar("local", a.localSelected, locales.DualClearSelectionLocal(), func() {
			a.localSelected.Clear()
			a.localAnchor = ""
		}, func() {
			canUpload := func() bool {
				return t == nil || t.local || t.dirSig.Get() == ""
			}
			batchActionButton("localBatchUpload", "arrow-up", locales.DualBatchUpload(), false, canUpload, func() {
				a.batchUploadLocal(t)
			})
			batchActionButton("localBatchDelete", "trash-2", locales.DualBatchDeleteLocal(), true, nil, func() {
				a.askBatchDeleteLocal()
			})
		})
	})
}

func (a *app) localFileRow(t *tab, entry localEntry, diffMemo *ui.Memo[dirDiffSummary]) {
	c := ui.Current()
	menu := func(m *ui.Menu) {
		styleGlassMenu(m)
		canUpload := t != nil && !t.local && t.files != nil && t.dir != ""
		if a.localSelected.PeekHas(entry.Path) && a.localSelected.PeekLen() > 1 {
			n := a.localSelected.PeekLen()
			m.Item(locales.DualBatchUploadCount(n)).Disabled(!canUpload).OnClick(func() {
				a.batchUploadLocal(t)
			})
			m.Separator()
			m.Item(locales.DualBatchDeleteCount(n)).Danger().OnClick(func() { a.askBatchDeleteLocal() })
			return
		}
		if entry.IsDir {
			m.Item(locales.ViewOpen()).OnClick(func() { a.openLocal(entry.Path) })
			m.Item(locales.ViewUploadFolder()).Disabled(!canUpload).OnClick(func() {
				a.planFolderUpload(t, entry.Path, t.dir)
			})
		} else {
			m.Item(locales.Edit()).OnClick(func() { a.openLocalEditor(entry.Path, entry.Name) })
			if re, ok := a.hasMatchingRemoteFile(t, entry.Name); ok {
				m.Item(locales.DiffCompareSameName()).OnClick(func() {
					a.openFileDiffLocalVsRemote(t, entry.Path, re.Path, entry.Name)
				})
			}
			m.Item(locales.ViewUploadFile()).Disabled(!canUpload).OnClick(func() {
				a.uploadTo(t, entry.Path, path.Join(t.dir, entry.Name))
			})
		}
		m.Separator()
		m.Item(locales.Rename()).OnClick(func() { a.openLocalRenameFile(entry.Path, entry.Name) })
		m.Item(locales.PropsMenuItem()).OnClick(func() { a.openLocalProps(entry.Path, entry.Name) })
		m.Item(locales.ViewCopyPath()).OnClick(func() {
			c.WriteClipboard(entry.Path)
			a.toast(ui.Toast{Title: locales.ViewPathCopied()})
		})
		m.Item(locales.Delete()).Danger().OnClick(func() { a.askDeleteLocalFile(entry.Path, entry.Name, entry.IsDir) })
	}

	ui.Row().Key("localLine:"+entry.Path).
		Group().
		Style(
			style.Align(style.Center),
			style.Radius(design.RadiusRow-2),
			style.Padding(0, 2, 0, 0),
			design.Hover, hoverBgAttr,
		).
		Children(func() {
			dropOver := ui.NewSignal(false)
			suppressNextClick := false
			// 标签带上“本地”，和远端同名文件同时出现时，点击和读屏不会撞在一起。
			row := ui.ButtonBase().Key("local:"+entry.Path).Label(locales.DualLocalItemLabel(entry.Name)).Tooltip(entry.Name).
				Style(
					style.Height(28), style.Grow(1), style.MinWidth(0),
					style.Padding(0, 6, 0, 8), style.Gap(6),
					style.Justify(style.Start), style.Align(style.Center),
					style.Radius(design.RadiusRow-2),
					style.Background(func() style.Color {
						if dropOver.Get() || a.localSelected.Has(entry.Path) {
							return style.Palette.Accent.Alpha(0.14)
						}
						return style.Transparent
					}),
				).
				PopoverMenu(menu)
			row.Drag(paneDrag{local: true, path: entry.Path, name: entry.Name, dir: entry.IsDir})
			if entry.IsDir {
				row.OnDrop(func(item paneDrag, _ ui.Point) {
					dropOver.Set(false)
					a.acceptPaneDrop(t, t, true, entry.Path, item)
				})
				row.OnDragOver(func(over paneDrag, inside bool) {
					a.notePaneDragTarget(over, inside)
					dropOver.Set(inside && over.path != entry.Path)
				})
			}
			row.OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind != ui.PointerPress || ev.Button != 0 {
					return
				}
				if ev.Mods&(ui.Cmd|ui.Ctrl|ui.Shift) != 0 {
					applyPaneSelection(a.orderedLocalPaths(), entry.Path, ev.Mods, a.localSelected, &a.localAnchor)
					suppressNextClick = true
					return
				}
				if ev.Clicks >= 2 && !entry.IsDir {
					a.openLocalEditor(entry.Path, entry.Name)
					return
				}
				if !a.localSelected.PeekHas(entry.Path) {
					applyPaneSelection(a.orderedLocalPaths(), entry.Path, 0, a.localSelected, &a.localAnchor)
				}
			})
			row.OnClick(func() {
				if suppressNextClick {
					suppressNextClick = false
					return
				}
				applyPaneSelection(a.orderedLocalPaths(), entry.Path, 0, a.localSelected, &a.localAnchor)
				if entry.IsDir {
					a.openLocal(entry.Path)
				}
			})
			row.Children(func() {
				icon := "file"
				color := design.ColorTextFaint
				if entry.IsDir {
					icon, color = "folder", style.Palette.Accent
				}
				ui.Icon(design.Icon(icon)).Style(style.FontSize(14), style.TextColor(color), style.NoShrink(true))
				ui.Text(entry.Name).Style(style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
				renderDiffBadge(diffMemo, entry.Name, true)
				if !entry.IsDir {
					ui.Text(formatSize(entry.Size)).Style(style.FontSize(design.TextSmall-1), style.TextColor(design.ColorTextFaint), style.FontFeatures("tnum"), style.NoShrink(true))
				}
				if !entry.ModTime.IsZero() {
					ui.Show(func() bool { return a.paneWidth(true) >= 240 }, func() {
						ui.Text(formatShortTime(entry.ModTime)).Style(style.FontSize(design.TextSmall-1), style.TextColor(design.ColorTextFaint), style.FontFeatures("tnum"), style.NoShrink(true))
					})
				}
			})
			ui.ButtonBase().Key("localFileMore:"+entry.Path).Label(locales.DualMoreLocalActions(entry.Name)).Tooltip(locales.MoreActions()).
				Style(
					style.Width(22), style.Height(22),
					style.Align(style.Center), style.Justify(style.Center),
					style.Radius(4), style.NoShrink(true),
					style.Opacity(0),
					style.GroupHover(style.Opacity(1)),
					design.Hover, hoverBgAttr,
					style.FocusVisible(style.Opacity(1)),
				).
				PopoverMenuButton(menu, menuButtonOptions()).
				Children(func() {
					ui.Icon(design.Icon("ellipsis")).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted))
				})
		})
}

func (a *app) effectiveFilesWidth() float32 {
	w := a.filesWidth.Get()
	if w <= 0 {
		return 560
	}
	return w
}

func (a *app) paneWidth(isLocal bool) float32 {
	total := a.effectiveFilesWidth()
	pct := a.filesSplit.Get()
	if pct <= 0 {
		pct = 50
	}
	pct = min(max(pct, 20), 80)
	if isLocal {
		return total * pct / 100
	}
	return total * (100 - pct) / 100
}

func findHostInSlice(hostList []hosts.Host, id string) (hosts.Host, bool) {
	if id == "" {
		return hosts.Host{}, false
	}
	idx := slices.IndexFunc(hostList, func(h hosts.Host) bool { return h.ID == id })
	if idx < 0 {
		return hosts.Host{}, false
	}
	return hostList[idx], true
}

func (a *app) remoteColumn(t *tab) {
	dragOver := ui.NewSignal(false)
	fileDragOver := ui.NewSignal(false)

	bookmarksFor := func(track bool) ([]string, bool) {
		var h hosts.Host
		var hostList []hosts.Host
		if track {
			h = t.hostSig.Get()
			hostList = a.hostsSig.Get()
		} else {
			h = t.host
			hostList = a.hosts
		}
		if savedHost, ok := findHostInSlice(hostList, h.ID); ok {
			return savedHost.Bookmarks, true
		}
		return h.Bookmarks, false
	}

	col := ui.Column().Key("remotePane").
		Style(
			style.Grow(1), style.MinWidth(0), style.MinHeight(0),
			style.When(dragOver, paneDropHighlight),
		).
		OnDrop(func(item paneDrag, _ ui.Point) {
			dragOver.Set(false)
			a.acceptPaneDrop(t, t, false, t.dir, item)
		}).
		OnDragOver(func(over paneDrag, inside bool) {
			a.notePaneDragTarget(over, inside)
			dragOver.Set(inside && (over.local || (over.srcTab != nil && over.srcTab != t)))
		}).
		OnFileDrop(func(files []string) {
			fileDragOver.Set(false)
			if !t.local && t.dir != "" && len(files) > 0 {
				a.uploadInto(t, t.dir, files)
			}
		}).
		OnFileDragOver(func(over bool) {
			fileDragOver.Set(over && !t.local && t.dir != "" && !a.isTabReadOnly(t))
		})

	noRemoteDir := func() bool { return t.dirSig.Get() == "" || t.local }
	noRemoteParent := func() bool {
		d := t.dirSig.Get()
		return d == "" || d == "/"
	}
	diffMemo := a.newDirDiffMemo(t)
	entriesMemo := ui.NewMemoFunc(func() []sshconn.Entry {
		base := filterRemoteEntries(t.entriesSig.Get(), t.filesFilter.Get(), t.filesSortBy.Get(), t.filesSortDesc.Get(), t.filesHideHidden.Get())
		if t == nil || t.local || t.compareMode == nil || !t.compareMode.Get() || !t.compareOnlyDiff.Get() {
			return base
		}
		return filterRemoteByDiff(base, diffMemo.Get())
	}, nil)
	allRemoteSelected := ui.NewMemo(func() bool {
		return isAllRemoteSelected(entriesMemo.Get(), t.remoteSelected)
	})

	col.Children(func() {
		ui.Row().Style(style.Height(32), style.NoShrink(true), style.Padding(4, 6, 0, 14), style.Gap(2), style.Align(style.Center)).Children(func() {
			ui.Text(locales.ViewRemote()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.Grow(1), style.MinWidth(0), style.SingleLine(true))
			fileToolIconButton("plus", locales.ViewUploadFile(), func() { a.startUpload(t) }).Disabled(noRemoteDir)
			fileToolIconButton("folder-up", locales.ViewUploadFolder(), func() { a.startUploadFolder(t) }).Disabled(noRemoteDir)
			fileToolIconButton("file-plus", locales.NewFile(), func() { a.openNewFile(t) }).Disabled(noRemoteDir)
			fileToolIconButton("folder-plus", locales.NewFolder(), func() { a.openNewFolder(t) }).Disabled(noRemoteDir)
			fileToolIconButton("arrow-up", locales.ViewParentDirectory(), func() { a.openDir(t, path.Dir(t.dir)) }).Disabled(noRemoteParent)
			fileToolIconButton("refresh-cw", locales.ViewRefresh(), func() { a.refreshRemoteDir(t) }).Disabled(func() bool { return t.dirSig.Get() == "" })
		})
		ui.Row().Style(style.Height(26), style.NoShrink(true), style.Padding(0, 6, 2, 14), style.Gap(2), style.Align(style.Center)).Children(func() {
			ui.Show(func() bool {
				_ = t.dirSig.Get()
				return a.editingRemotePath.Get() && !t.local && t.files != nil
			}, func() {
				in := ui.TextInput(a.remotePathDraft).
					OnSubmit(func() {
						target := strings.TrimSpace(a.remotePathDraft.Peek())
						a.editingRemotePath.Set(false)
						if target != "" {
							a.openDir(t, target)
						}
					}).
					Key("remotePathInput").
					Style(style.Height(22), style.Grow(1), style.MinWidth(0), style.FontSize(design.TextSmall)).
					AutoFocus()
				in.OnFocus(func(focused bool) {
					if !focused {
						a.editingRemotePath.Set(false)
					}
				})
				in.OnShortcut(0, ui.KeyEscape, func() {
					a.editingRemotePath.Set(false)
				})
			}, func() {
				titleFn := func() string {
					d := t.dirSig.Get()
					if d == "" {
						return locales.ViewFiles()
					}
					return drawerPath(d)
				}
				ui.ButtonBase().Key("editRemotePath").Label(locales.RemoteEditPath()).Tooltip(t.dirSig).
					Style(style.Height(22), style.Grow(1), style.MinWidth(0), style.Justify(style.Start), style.Align(style.Center), style.Radius(4), design.Hover, hoverBgAttr).
					Disabled(func() bool { return t.dirSig.Get() == "" || t.local || t.files == nil }).
					Children(func() {
						ui.Text(titleFn).Key("filesTitle").Style(style.FontSize(design.TextSmall), style.FontWeight(600), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).TruncateStart()
					}).
					OnClick(func() {
						a.editingRemotePath.Set(true)
						a.remotePathDraft.Set(t.dir)
					})
				bmActive := func() bool {
					bookmarks, saved := bookmarksFor(true)
					d := t.dirSig.Get()
					return saved && d != "" && slices.Contains(bookmarks, path.Clean(d))
				}
				bmDisabled := func() bool {
					_, saved := bookmarksFor(true)
					return t.dirSig.Get() == "" || t.local || !saved
				}
				ui.ButtonBase().Key("remoteBookmarks").
					Style(
						style.Width(22), style.Height(22),
						style.Align(style.Center), style.Justify(style.Center), style.Radius(4), style.NoShrink(true),
						design.Hover, hoverBgAttr,
						style.When(bmActive, accentSoftAttr),
					).
					Label(locales.DualRemoteBookmarks()).Tooltip(locales.DualRemoteBookmarks()).Disabled(bmDisabled).
					Children(func() {
						ui.Icon(design.Icon("bookmark")).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted))
					}).
					PopoverMenuButton(func(m *ui.Menu) {
						styleGlassMenu(m)
						bookmarks, _ := bookmarksFor(false)
						curDir := path.Clean(t.dir)
						toggleLabel := locales.DualBookmarkDir()
						if slices.Contains(bookmarks, curDir) {
							toggleLabel = locales.DualUnbookmarkDir()
						}
						m.Item(toggleLabel).Disabled(t.dir == "").OnClick(func() {
							a.toggleRemoteBookmark(t)
						})
						if len(bookmarks) > 0 {
							m.Separator()
							for _, bm := range bookmarks {
								dir := bm
								m.Item(dir).OnClick(func() {
									a.openDir(t, dir)
								})
							}
							m.Separator()
							m.Submenu(locales.DualDeleteBookmark(), func(sub *ui.Menu) {
								for _, bm := range bookmarks {
									dir := bm
									sub.Item(dir).OnClick(func() {
										a.removeRemoteBookmark(t, dir)
									})
								}
							})
						}
					}, menuButtonOptions())

				pinTip := func() string {
					if t.filesPinned.Get() {
						return locales.RemoteUnpinDir()
					}
					return locales.RemotePinDir()
				}
				ui.ButtonBase().Key("remotePin").
					Style(
						style.Width(22), style.Height(22),
						style.Align(style.Center), style.Justify(style.Center), style.Radius(4), style.NoShrink(true),
						design.Hover, hoverBgAttr,
						style.When(t.filesPinned, accentSoftAttr),
					).
					Label(pinTip).Tooltip(pinTip).Disabled(func() bool {
					_ = t.dirSig.Get()
					return t.local || t.files == nil
				}).
					Children(func() {
						ui.Show(t.filesPinned, func() {
							ui.Icon(design.Icon("pin-off")).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted))
						}, func() {
							ui.Icon(design.Icon("pin")).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted))
						})
					}).
					OnClick(func() {
						pinned := !t.filesPinned.Peek()
						t.filesPinned.Set(pinned)
						if !pinned {
							a.followCwd(t)
						}
					})

				fileToolIconButton("terminal", locales.RemoteCdTerminal(), func() {
					a.cdTerminalToRemoteDir(t)
				}).Style(style.Width(22), style.Height(22)).Disabled(func() bool {
					f := t.focusSig.Get()
					return t.local || t.dirSig.Get() == "" || f == nil || f.ended
				})
			})
		})
		fileFilterSubbar("remote", t.filesFilter, locales.DualFilterRemote(), locales.DualClearRemoteFilter(), locales.DualRemoteHiddenFiles(), locales.DualRemoteSort(), locales.DualSelectAllRemote(),
			t.filesSortBy, t.filesSortDesc, t.filesHideHidden, allRemoteSelected.Get, noRemoteDir, func() {
				toggleSelectAll(orderedRemotePaths(t), t.remoteSelected, &t.remoteAnchor)
			})
		ui.Show(func() bool { return t.scanningFoldersSig.Get() > 0 }, func() {
			ui.Row().Key("scanningFoldersHint").Style(style.Padding(4, 14), style.Gap(6), style.Align(style.Center)).Children(func() {
				loading.Arc(loading.Options{Size: 12, Color: style.Palette.Accent}).Label(locales.DualScanningFolder()).Style(style.NoShrink(true))
				ui.Text(locales.DualScanningFolderEllipsis()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
			})
		})
		ui.Show(func() bool { return t.filesErrorSig.Get() != "" }, func() {
			ui.Row().Style(style.Padding(8, 14), style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Text(t.filesErrorSig).Style(style.TextColor(design.ColorDanger), style.FontSize(design.TextSmall), style.Grow(1), style.MinWidth(0)).Selectable()
				design.Button(locales.DualRetry()).Key("remoteRetry").Style(style.Height(22), style.Padding(0, 8), style.NoShrink(true)).OnClick(func() {
					t.filesError = ""
					t.emitFilesState()
					if t.files == nil {
						a.ensureFiles(t)
						return
					}
					target := t.filesFailedDir
					if target == "" {
						target = t.dir
					}
					if target == "" {
						target = "."
					}
					t.filesFailedDir = ""
					a.openDir(t, target)
				})
			})
		})
		ui.Show(t.filesBusySig, func() {
			ui.Row().Style(style.Padding(10, 14), style.Gap(6), style.Align(style.Center)).Children(func() {
				loading.Arc(loading.Options{Size: 13, Color: style.Palette.Accent}).Label(locales.ViewOpeningFiles()).Style(style.NoShrink(true))
				ui.Text(locales.ViewOpeningFiles()).Style(style.TextColor(style.Palette.TextMuted))
			})
		})
		if t.local {
			ui.Text(locales.ViewLocalFilesHint()).
				Style(style.TextColor(style.Palette.TextMuted), style.FontSize(design.TextSmall), style.Padding(10, 14))
		}
		ui.Show(func() bool { return len(entriesMemo.Get()) > 0 }, func() {
			ui.List(entriesMemo, func(e sshconn.Entry) string { return e.Path }, func(entry sshconn.Entry, _ ui.ListRow) {
				a.fileRow(t, entry, diffMemo)
			}).RowHeight(28).Style(style.Grow(1), style.MinHeight(0), style.Padding(6, design.ScrollGutter, 8, 6))
		}, func() {
			ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Padding(6, 6, 8, 6)).Children(func() {
				ui.Show(func() bool {
					_ = t.dirSig.Get()
					_ = t.filesBusySig.Get()
					return t.files != nil && t.filesErrorSig.Get() == "" && !t.local
				}, func() {
					ui.DynamicOn(func() int {
						raw := t.entriesSig.Get()
						if len(raw) == 0 {
							return 0
						}
						if t.filesFilter.Get() == "" && t.filesHideHidden.Get() {
							return 1
						}
						return 2
					}, func(kind int) {
						switch kind {
						case 0:
							ui.Text(locales.ViewEmptyDirectory()).Style(style.TextColor(style.Palette.TextMuted), style.Padding(8, 8))
						case 1:
							ui.Column().Style(style.Padding(8, 8), style.Gap(6), style.Align(style.Start)).Children(func() {
								ui.Text(func() string {
									return locales.DualHiddenDotfiles(len(t.entriesSig.Get()))
								}).Style(style.TextColor(style.Palette.TextMuted), style.FontSize(design.TextSmall))
								design.Button(locales.DualShowHidden()).Key("remoteShowHidden").Style(style.Height(24), style.Padding(0, 10)).OnClick(func() {
									t.filesHideHidden.Set(false)
								})
							})
						default:
							ui.Column().Style(style.Padding(8, 8), style.Gap(6), style.Align(style.Start)).Children(func() {
								ui.Text(locales.FileNoMatches()).Style(style.TextColor(style.Palette.TextMuted))
								design.Button(locales.DualClearFilter()).Key("remoteResetFilter").Style(style.Height(24), style.Padding(0, 10)).OnClick(func() {
									t.filesFilter.Set("")
									t.filesHideHidden.Set(false)
								})
							})
						}
					})
				})
			})
		})
		batchActionBar("remote", t.remoteSelected, locales.DualClearSelectionRemote(), func() {
			t.remoteSelected.Clear()
			t.remoteAnchor = ""
		}, func() {
			ui.DynamicOn(func() *tab { return a.sftpPeerTabTracked(t) }, func(peer *tab) {
				if peer != nil {
					canCopy := func() bool {
						return peer.dirSig.Get() == "" || peer.files == nil
					}
					batchActionButton("remoteBatchCopyLeft", "arrow-left-right", locales.DualBatchCopyToLeft(), false, canCopy, func() {
						a.batchRemoteToRemote(t, t, peer)
					})
					return
				}
				noLocal := func() bool { return a.localDirSig.Get() == "" }
				batchActionButton("remoteBatchDownload", "arrow-down", locales.DualBatchDownload(), false, noLocal, func() {
					a.batchDownloadRemote(t)
				})
			})
			batchActionButton("remoteBatchChmod", "shield-check", locales.DualBatchChmod(), false, nil, func() {
				a.openBatchPermissions(t)
			})
			batchActionButton("remoteBatchDelete", "trash-2", locales.DualBatchDeleteRemote(), true, nil, func() {
				a.askBatchDeleteRemote(t)
			})
		})
		ui.Show(func() bool { return !t.local && t.dirSig.Get() != "" && fileDragOver.Get() }, func() {
			ui.Box().Key("remoteDropOverlay").Style(
				style.Position(style.Absolute), style.Insets(0),
				style.Background(style.Palette.Accent.Alpha(0.08)),
				style.BorderWidth(1.5),
				style.BorderColor(style.Palette.Accent.Alpha(0.6)),
				style.Justify(style.Center), style.Align(style.Center),
			).Children(func() {
				ui.Column().Style(
					style.Padding(10, 14), style.Gap(3), style.Align(style.Center),
					style.Radius(design.RadiusRow), style.BorderWidth(1),
					style.BorderColor(design.ColorCardBorder),
					style.Shadow(style.BoxShadow{X: 0, Y: 8, Blur: 24, Spread: -8, Color: design.ColorCardShadow}),
				).Material(glass.Glass{}).Children(func() {
					ui.Text(locales.ViewReleaseToUpload()).Style(style.FontWeight(600), style.FontSize(design.TextSmall))
					ui.Text(func() string { return locales.ViewUploadTo(shortPath(t.dirSig.Get())) }).
						Style(style.FontSize(design.TextSmall-1), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"), style.MaxWidth(280)).
						TruncateStart()
				})
			})
		})
	})
}

// peerRemoteColumn 在文件抽屉左侧挂载另一台已连接主机的远程目录，支持双远程间直接流式传输。
func (a *app) peerRemoteColumn(t, peer *tab) {
	dragOver := ui.NewSignal(false)
	editingPath := ui.NewSignal(false)
	pathDraft := ui.NewSignal("")

	col := ui.Column().Key("peerPane").
		Style(
			style.Grow(1), style.MinWidth(0), style.MinHeight(0),
			style.When(dragOver, paneDropHighlight),
		).
		OnDrop(func(item paneDrag, _ ui.Point) {
			dragOver.Set(false)
			a.acceptPaneDrop(t, peer, false, peer.dir, item)
		}).
		OnDragOver(func(over paneDrag, inside bool) {
			a.notePaneDragTarget(over, inside)
			dragOver.Set(inside && !over.local && over.srcTab != nil && over.srcTab != peer)
		})

	noPeerDir := func() bool { return peer.dirSig.Get() == "" || peer.local }
	noPeerParent := func() bool {
		d := peer.dirSig.Get()
		return d == "" || d == "/"
	}
	diffMemo := a.newDirDiffMemo(t)
	entriesMemo := ui.NewMemoFunc(func() []sshconn.Entry {
		base := filterRemoteEntries(peer.entriesSig.Get(), peer.filesFilter.Get(), peer.filesSortBy.Get(), peer.filesSortDesc.Get(), peer.filesHideHidden.Get())
		if t == nil || t.local || t.compareMode == nil || !t.compareMode.Get() || !t.compareOnlyDiff.Get() {
			return base
		}
		return filterRemoteByDiff(base, diffMemo.Get())
	}, nil)
	allPeerSelected := ui.NewMemo(func() bool {
		return isAllRemoteSelected(entriesMemo.Get(), peer.remoteSelected)
	})

	col.Children(func() {
		ui.Row().Style(style.Height(32), style.NoShrink(true), style.Padding(4, 6, 0, 14), style.Gap(2), style.Align(style.Center)).Children(func() {
			ui.Text(func() string {
				_ = peer.hostSig.Get()
				return tabHostLabel(peer)
			}).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
			a.leftPaneSourceButton(t)
			ui.Spacer()
			fileToolIconButton("file-plus", locales.DualPeerNewFile(), func() { a.openNewFile(peer) }).Disabled(noPeerDir)
			fileToolIconButton("folder-plus", locales.DualPeerNewFolder(), func() { a.openNewFolder(peer) }).Disabled(noPeerDir)
			fileToolIconButton("arrow-up", locales.DualPeerParentDir(), func() { a.openDir(peer, path.Dir(peer.dir)) }).Disabled(noPeerParent)
			fileToolIconButton("refresh-cw", locales.DualPeerRefresh(), func() { a.refreshRemoteDir(peer) }).Disabled(noPeerDir)
		})
		ui.Row().Style(style.Height(26), style.NoShrink(true), style.Padding(0, 6, 2, 14), style.Gap(2), style.Align(style.Center)).Children(func() {
			ui.Show(func() bool {
				_ = peer.dirSig.Get()
				return editingPath.Get() && !peer.local && peer.files != nil
			}, func() {
				in := ui.TextInput(pathDraft).
					OnSubmit(func() {
						target := strings.TrimSpace(pathDraft.Peek())
						editingPath.Set(false)
						if target != "" {
							a.openDir(peer, target)
						}
					}).
					Key("peerPathInput").
					Style(style.Height(22), style.Grow(1), style.MinWidth(0), style.FontSize(design.TextSmall)).
					AutoFocus()
				in.OnFocus(func(focused bool) {
					if !focused {
						editingPath.Set(false)
					}
				})
				in.OnShortcut(0, ui.KeyEscape, func() {
					editingPath.Set(false)
				})
			}, func() {
				titleFn := func() string {
					d := peer.dirSig.Get()
					if d == "" {
						return locales.ViewFiles()
					}
					return drawerPath(d)
				}
				ui.ButtonBase().Key("editPeerPath").Label(locales.DualPeerEditPath()).Tooltip(peer.dirSig).
					Style(style.Height(22), style.Grow(1), style.MinWidth(0), style.Justify(style.Start), style.Align(style.Center), style.Radius(4), design.Hover, hoverBgAttr).
					Disabled(func() bool { return peer.dirSig.Get() == "" || peer.local || peer.files == nil }).
					Children(func() {
						ui.Text(titleFn).Key("peerTitle").Style(style.FontSize(design.TextSmall), style.FontWeight(600), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).TruncateStart()
					}).
					OnClick(func() {
						editingPath.Set(true)
						pathDraft.Set(peer.dir)
					})
			})
		})
		fileFilterSubbar("peer", peer.filesFilter, locales.DualFilterPeer(), locales.DualClearPeerFilter(), locales.DualPeerHiddenFiles(), locales.DualPeerSort(), locales.DualSelectAllPeer(),
			peer.filesSortBy, peer.filesSortDesc, peer.filesHideHidden, allPeerSelected.Get, noPeerDir, func() {
				toggleSelectAll(orderedRemotePaths(peer), peer.remoteSelected, &peer.remoteAnchor)
			})
		ui.Show(func() bool { return peer.filesErrorSig.Get() != "" }, func() {
			ui.Row().Style(style.Padding(8, 14), style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Text(peer.filesErrorSig).Style(style.TextColor(design.ColorDanger), style.FontSize(design.TextSmall), style.Grow(1), style.MinWidth(0)).Selectable()
				design.Button(locales.DualRetry()).Key("peerRetry").Style(style.Height(22), style.Padding(0, 8), style.NoShrink(true)).OnClick(func() {
					peer.filesError = ""
					peer.emitFilesState()
					if peer.files == nil {
						a.ensureFiles(peer)
						return
					}
					target := peer.filesFailedDir
					if target == "" {
						target = peer.dir
					}
					if target == "" {
						target = "."
					}
					peer.filesFailedDir = ""
					a.openDir(peer, target)
				})
			})
		})
		ui.Show(peer.filesBusySig, func() {
			ui.Row().Style(style.Padding(10, 14), style.Gap(6), style.Align(style.Center)).Children(func() {
				loading.Arc(loading.Options{Size: 13, Color: style.Palette.Accent}).Label(locales.ViewOpeningFiles()).Style(style.NoShrink(true))
				ui.Text(locales.ViewOpeningFiles()).Style(style.TextColor(style.Palette.TextMuted))
			})
		})
		ui.Show(func() bool { return len(entriesMemo.Get()) > 0 }, func() {
			ui.List(entriesMemo, func(e sshconn.Entry) string { return e.Path }, func(entry sshconn.Entry, _ ui.ListRow) {
				a.peerFileRow(t, peer, entry, diffMemo)
			}).RowHeight(28).Style(style.Grow(1), style.MinHeight(0), style.Padding(6, design.ScrollGutter, 8, 6))
		}, func() {
			ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Padding(6, 6, 8, 6)).Children(func() {
				ui.Show(func() bool {
					_ = peer.dirSig.Get()
					_ = peer.filesBusySig.Get()
					return peer.files != nil && peer.filesErrorSig.Get() == ""
				}, func() {
					ui.DynamicOn(func() int {
						raw := peer.entriesSig.Get()
						if len(raw) == 0 {
							return 0
						}
						if peer.filesFilter.Get() == "" && peer.filesHideHidden.Get() {
							return 1
						}
						return 2
					}, func(kind int) {
						switch kind {
						case 0:
							ui.Text(locales.ViewEmptyDirectory()).Style(style.TextColor(style.Palette.TextMuted), style.Padding(8, 8))
						case 1:
							ui.Column().Style(style.Padding(8, 8), style.Gap(6), style.Align(style.Start)).Children(func() {
								ui.Text(func() string {
									return locales.DualHiddenDotfiles(len(peer.entriesSig.Get()))
								}).Style(style.TextColor(style.Palette.TextMuted), style.FontSize(design.TextSmall))
								design.Button(locales.DualShowHidden()).Key("peerShowHidden").Style(style.Height(24), style.Padding(0, 10)).OnClick(func() {
									peer.filesHideHidden.Set(false)
								})
							})
						default:
							ui.Column().Style(style.Padding(8, 8), style.Gap(6), style.Align(style.Start)).Children(func() {
								ui.Text(locales.FileNoMatches()).Style(style.TextColor(style.Palette.TextMuted))
								design.Button(locales.DualClearFilter()).Key("peerResetFilter").Style(style.Height(24), style.Padding(0, 10)).OnClick(func() {
									peer.filesFilter.Set("")
									peer.filesHideHidden.Set(false)
								})
							})
						}
					})
				})
			})
		})
		batchActionBar("peer", peer.remoteSelected, locales.DualClearSelectionPeer(), func() {
			peer.remoteSelected.Clear()
			peer.remoteAnchor = ""
		}, func() {
			canCopy := func() bool {
				return t == nil || t.local || t.dirSig.Get() == "" || t.files == nil
			}
			batchActionButton("peerBatchCopyRight", "arrow-left-right", locales.DualBatchCopyToRight(), false, canCopy, func() {
				a.batchRemoteToRemote(t, peer, t)
			})
			batchActionButton("peerBatchChmod", "shield-check", locales.DualBatchChmodPeer(), false, nil, func() {
				a.openBatchPermissions(peer)
			})
			batchActionButton("peerBatchDelete", "trash-2", locales.DualBatchDeletePeer(), true, nil, func() {
				a.askBatchDeleteRemote(peer)
			})
		})
	})
}

func (a *app) peerFileRow(t, peer *tab, entry sshconn.Entry, diffMemo *ui.Memo[dirDiffSummary]) {
	c := ui.Current()
	menu := func(m *ui.Menu) {
		styleGlassMenu(m)
		canCopy := t != nil && !t.local && t.files != nil && t.dir != ""
		if peer.remoteSelected.PeekHas(entry.Path) && peer.remoteSelected.PeekLen() > 1 {
			n := peer.remoteSelected.PeekLen()
			m.Item(locales.DualBatchCopyRightCount(n)).Disabled(!canCopy).OnClick(func() {
				a.batchRemoteToRemote(t, peer, t)
			})
			m.Item(locales.DualBatchChmodCount(n)).OnClick(func() { a.openBatchPermissions(peer) })
			m.Separator()
			m.Item(locales.DualBatchDeleteCount(n)).Danger().OnClick(func() { a.askBatchDeleteRemote(peer) })
			return
		}
		if entry.IsDir {
			m.Item(locales.ViewOpen()).OnClick(func() { a.openDir(peer, entry.Path) })
			m.Item(locales.DualCopyFolderToRight()).Disabled(!canCopy).OnClick(func() {
				a.startRemoteToRemote(t, peer, t, entry.Path, t.dir, entry.Name, true)
			})
		} else {
			m.Item(locales.Edit()).OnClick(func() { a.openEditor(peer, entry.Path, entry.Name) })
			m.Item(locales.DualCopyToRight()).Disabled(!canCopy).OnClick(func() {
				a.startRemoteToRemote(t, peer, t, entry.Path, t.dir, entry.Name, false)
			})
		}
		m.Separator()
		m.Item(locales.Rename()).OnClick(func() { a.openRenameFile(peer, entry.Path, entry.Name) })
		m.Item(locales.ChangeMode()).OnClick(func() { a.openPermissions(peer, entry.Path, entry.Name, entry.Mode) })
		m.Item(locales.ViewCopyPath()).OnClick(func() {
			c.WriteClipboard(entry.Path)
			a.toast(ui.Toast{Title: locales.ViewPathCopied()})
		})
		m.Separator()
		m.Item(locales.Delete()).Danger().OnClick(func() { a.askDeleteFile(peer, entry.Path, entry.Name, entry.IsDir) })
	}

	ui.Row().Key("peerLine:"+entry.Path).
		Group().
		Style(
			style.Align(style.Center),
			style.Radius(design.RadiusRow-2),
			style.Padding(0, 2, 0, 0),
			design.Hover, hoverBgAttr,
		).
		Children(func() {
			dropOver := ui.NewSignal(false)
			suppressNextClick := false
			// 标签带上“左侧”，避免与右侧远程同名文件撞在一起。
			row := ui.ButtonBase().Key("peer:"+entry.Path).Label(locales.DualPeerItemLabel(entry.Name)).Tooltip(entry.Name).
				Style(
					style.Height(28), style.Grow(1), style.MinWidth(0),
					style.Padding(0, 6, 0, 8), style.Gap(6),
					style.Justify(style.Start), style.Align(style.Center),
					style.Radius(design.RadiusRow-2),
					style.Background(func() style.Color {
						if dropOver.Get() || peer.remoteSelected.Has(entry.Path) {
							return style.Palette.Accent.Alpha(0.14)
						}
						return style.Transparent
					}),
				).
				PopoverMenu(menu)
			row.Drag(paneDrag{local: false, srcTab: peer, path: entry.Path, name: entry.Name, dir: entry.IsDir})
			if entry.IsDir {
				row.OnDrop(func(item paneDrag, _ ui.Point) {
					dropOver.Set(false)
					a.acceptPaneDrop(t, peer, false, entry.Path, item)
				})
				row.OnDragOver(func(over paneDrag, inside bool) {
					a.notePaneDragTarget(over, inside)
					dropOver.Set(inside && !over.local && over.srcTab != nil && over.srcTab != peer && over.path != entry.Path)
				})
			}
			row.OnDragMissed(func(at ui.Point) {
				a.handleRemoteDragMissed(c, peer, entry, at)
			})
			row.OnDragging(func(active bool) {
				a.setPaneDragging(c, active, paneDrag{local: false, srcTab: peer, path: entry.Path, name: entry.Name, dir: entry.IsDir})
			})
			row.OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind != ui.PointerPress || ev.Button != 0 {
					return
				}
				if ev.Mods&(ui.Cmd|ui.Ctrl|ui.Shift) != 0 {
					applyPaneSelection(orderedRemotePaths(peer), entry.Path, ev.Mods, peer.remoteSelected, &peer.remoteAnchor)
					suppressNextClick = true
					return
				}
				if ev.Clicks >= 2 && !entry.IsDir {
					a.openEditor(peer, entry.Path, entry.Name)
					return
				}
				if !peer.remoteSelected.PeekHas(entry.Path) {
					applyPaneSelection(orderedRemotePaths(peer), entry.Path, 0, peer.remoteSelected, &peer.remoteAnchor)
				}
			})
			row.OnClick(func() {
				if suppressNextClick {
					suppressNextClick = false
					return
				}
				applyPaneSelection(orderedRemotePaths(peer), entry.Path, 0, peer.remoteSelected, &peer.remoteAnchor)
				if entry.IsDir {
					a.openDir(peer, entry.Path)
				}
			})
			row.Children(func() {
				icon := "file"
				color := design.ColorTextFaint
				if entry.IsDir {
					icon, color = "folder", style.Palette.Accent
				}
				ui.Icon(design.Icon(icon)).Style(style.FontSize(14), style.TextColor(color), style.NoShrink(true))
				ui.Text(entry.Name).Style(style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
				renderDiffBadge(diffMemo, entry.Name, true)
				if !entry.IsDir {
					ui.Text(formatSize(entry.Size)).Style(style.FontSize(design.TextSmall-1), style.TextColor(design.ColorTextFaint), style.FontFeatures("tnum"), style.NoShrink(true))
				}
				if !entry.ModTime.IsZero() {
					ui.Show(func() bool { return a.paneWidth(true) >= 240 }, func() {
						ui.Text(formatShortTime(entry.ModTime)).Style(style.FontSize(design.TextSmall-1), style.TextColor(design.ColorTextFaint), style.FontFeatures("tnum"), style.NoShrink(true))
					})
				}
			})
			ui.ButtonBase().Key("peerFileMore:"+entry.Path).Label(locales.DualMorePeerActions(entry.Name)).Tooltip(locales.MoreActions()).
				Style(
					style.Width(22), style.Height(22),
					style.Align(style.Center), style.Justify(style.Center),
					style.Radius(4), style.NoShrink(true),
					style.Opacity(0),
					style.GroupHover(style.Opacity(1)),
					design.Hover, hoverBgAttr,
					style.FocusVisible(style.Opacity(1)),
				).
				PopoverMenuButton(menu, menuButtonOptions()).
				Children(func() {
					ui.Icon(design.Icon("ellipsis")).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted))
				})
		})
}
