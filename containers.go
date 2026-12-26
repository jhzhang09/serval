package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"serval/core/engine"
	"serval/core/sshconn"
	"serval/design"
	"serval/locales"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type containerPanelState struct {
	order     *ui.Signal[tableSort]
	ask       *ui.Signal[*containerAction]
	client    *sshconn.Client
	logItem   engine.ContainerInfo
	open      *ui.Signal[bool]
	loading   *ui.Signal[bool]
	err       *ui.Signal[string]
	runtime   *ui.Signal[string]
	filter    *ui.Signal[string]
	onlyRun   *ui.Signal[bool]
	items     *ui.Signal[[]engine.ContainerInfo]
	logName   *ui.Signal[string]
	logText   *ui.Signal[string]
	targetTab *tab
	gen       int
}

func (s *containerPanelState) init() {
	if s.open != nil {
		return
	}
	s.open = ui.NewSignal(false)
	s.order = ui.NewSignal(tableSort{column: -1})
	s.ask = ui.NewSignal[*containerAction](nil)
	s.loading = ui.NewSignal(false)
	s.err = ui.NewSignal("")
	s.runtime = ui.NewSignal("")
	s.filter = ui.NewSignal("")
	s.onlyRun = ui.NewSignal(false)
	s.items = ui.NewSignalFunc[[]engine.ContainerInfo](nil, nil)
	s.logName = ui.NewSignal("")
	s.logText = ui.NewSignal("")
}

func (s *containerPanelState) reset() {
	s.init()
	s.gen++
	s.open.Set(false)
	s.loading.Set(false)
	s.err.Set("")
	s.runtime.Set("")
	s.filter.Set("")
	s.items.Set(nil)
	s.logName.Set("")
	s.logText.Set("")
	s.targetTab = nil
	s.client = nil
	s.ask.Set(nil)
	s.logItem = engine.ContainerInfo{}
}

func (a *app) openContainers(t *tab) {
	if t == nil || t.local || t.client == nil {
		return
	}
	s := &a.containers
	s.reset()
	s.targetTab = t
	s.open.Set(true)
	a.refreshContainers()
}

func (a *app) refreshContainers() {
	s := &a.containers
	t := s.targetTab
	if s.loading.Peek() {
		return
	}
	if s.logName.Peek() != "" {
		a.openContainerLogs(s.logItem)
		return
	}
	if t == nil || t.local || t.client == nil || !slices.Contains(a.tabs, t) {
		return
	}
	s.gen++
	gen := s.gen
	s.loading.Set(true)
	s.err.Set("")
	client := t.client
	s.client = client
	t.containerSeq++
	t.containerNext = a.now().Add(time.Minute)
	vctx := a.vaultContext()
	go func() {
		ctx, cancel := context.WithTimeout(vctx, 10*time.Second)
		res, err := client.ExecContext(ctx, engine.ContainerProbeCommand, 128<<10)
		cancel()
		a.post(func() {
			if gen != s.gen || vctx.Err() != nil || !a.vaultOpen() || t.client != client || !s.open.Peek() || !slices.Contains(a.tabs, t) {
				return
			}
			s.loading.Set(false)
			if err != nil || res.ExitCode != 0 || res.Truncated {
				s.items.Set(nil)
				s.runtime.Set("")
				t.containerBadge.Set("")
				if res.Truncated {
					s.err.Set(locales.TableLimit())
				} else {
					s.err.Set(locales.ContainerProbeError())
				}
				return
			}
			rt, list, parseErr := engine.ParseContainerList(res.Stdout)
			if parseErr != nil {
				t.containerBadge.Set("")
				s.items.Set(nil)
				s.runtime.Set("")
				if errors.Is(parseErr, engine.ErrNoContainerRuntime) {
					s.err.Set(locales.ContainerNoRuntime())
				} else {
					s.err.Set(parseErr.Error())
				}
				return
			}
			t.containerBadge.Set(containerSummary(rt, list))
			s.runtime.Set(rt)
			s.items.Set(list)
		})
	}()
}

func (a *app) openContainerLogs(info engine.ContainerInfo) {
	s := &a.containers
	t := s.targetTab
	if t == nil || t.client == nil {
		return
	}
	cmd, err := engine.BuildContainerLogsCommand(info.Runtime, info.ID, 100)
	if err != nil {
		s.err.Set(err.Error())
		return
	}
	s.gen++
	gen := s.gen
	s.logItem = info
	s.logName.Set(info.Name)
	s.logText.Set("")
	s.loading.Set(true)
	s.err.Set("")
	client := t.client
	vctx := a.vaultContext()
	go func() {
		ctx, cancel := context.WithTimeout(vctx, 10*time.Second)
		res, err := client.ExecContext(ctx, cmd, 128<<10)
		cancel()
		a.post(func() {
			if gen != s.gen || vctx.Err() != nil || !a.vaultOpen() || t.client != client || !s.open.Peek() || !slices.Contains(a.tabs, t) {
				return
			}
			s.loading.Set(false)
			if err != nil || res.ExitCode != 0 {
				s.err.Set(locales.ContainerProbeError())
				return
			}
			text := strings.TrimSpace(res.Stdout)
			if text == "" {
				text = locales.ContainerNoLogs()
			}
			s.logText.Set(text)
		})
	}()
}

func (a *app) openContainerInTab(parent *tab, info engine.ContainerInfo) {
	if a.containers.loading.Peek() {
		return
	}
	if parent == nil || parent.local || parent.client == nil || !slices.Contains(a.tabs, parent) {
		return
	}
	cmd, err := engine.BuildContainerExecCommand(info.Runtime, info.ID)
	if err != nil {
		a.toast(ui.Toast{Title: locales.ContainerOpenFailed(), Description: err.Error(), Type: "error"})
		return
	}
	a.containers.reset()
	a.spawnContainerTab(parent, info.Name, cmd)
}

func (a *app) spawnContainerTab(parent *tab, containerName, cmd string) {
	client := parent.client
	hostCopy := parent.host
	hostPrefix := tabLabel(parent)
	if parent.containerExec != "" {
		if base, _, ok := strings.Cut(hostPrefix, " / "); ok {
			hostPrefix = base
		}
	}
	hostCopy.Name = fmt.Sprintf("%s / %s", hostPrefix, containerName)
	shellTimeout := a.shellTimeout()
	vctx := a.vaultContext()
	go func() {
		ctx, cancel := context.WithTimeout(vctx, shellTimeout)
		sh, err := client.OpenCommandContext(ctx, cmd, 80, 24)
		cancel()
		if !a.post(func() {
			if vctx.Err() != nil || !a.vaultOpen() || !slices.ContainsFunc(a.tabs, func(other *tab) bool { return other.client == client }) {
				if sh != nil {
					go sh.Close()
				}
				return
			}
			if err != nil {
				a.notice.Set(locales.ContainerOpenFailed() + "：" + friendlySSHConnectReason(err))
				return
			}
			a.nextID++
			t := &tab{
				id:            a.nextID,
				host:          hostCopy,
				client:        client,
				containerExec: cmd,
				containerName: containerName,
			}
			t.initSignals()
			leaf, err := a.newPane(t, sh)
			if err != nil {
				go sh.Close()
				a.notice.Set(locales.AppTerminalStartFailed(friendlyTerminalError(err)))
				return
			}
			t.root = leaf
			t.setFocus(leaf)
			t.emitTree()
			// 容器标签共享宿主机 SSH 连接，不重复启动 watchLatency。
			a.setTabs(append(slices.Clone(a.tabs), t), len(a.tabs))
			a.saveSessionLayout()
		}) && sh != nil {
			_ = sh.Close()
		}
	}()
}

func (a *app) openContainerInSplit(parent *tab, info engine.ContainerInfo) {
	if a.containers.loading.Peek() {
		return
	}
	if parent == nil || parent.local || parent.client == nil || parent.splitting || !slices.Contains(a.tabs, parent) {
		return
	}
	cmd, err := engine.BuildContainerExecCommand(info.Runtime, info.ID)
	if err != nil {
		a.toast(ui.Toast{Title: locales.ContainerOpenFailed(), Description: err.Error(), Type: "error"})
		return
	}
	target := parent.focus
	if target == nil {
		target = firstLeaf(parent.root)
	}
	if target == nil {
		return
	}
	a.containers.reset()
	parent.initSignals()
	client := parent.client
	shellTimeout := a.shellTimeout()
	parent.splitting = true
	parent.splittingSig.Set(true)
	vctx := a.vaultContext()
	go func() {
		ctx, cancel := context.WithTimeout(vctx, shellTimeout)
		sh, err := client.OpenCommandContext(ctx, cmd, 80, 24)
		cancel()
		if !a.post(func() {
			parent.splitting = false
			parent.splittingSig.Set(false)
			if vctx.Err() != nil || !a.vaultOpen() || !slices.Contains(a.tabs, parent) || parent.client != client || parent.reconnecting {
				if sh != nil {
					go sh.Close()
				}
				return
			}
			if err != nil {
				a.notice.Set(locales.ContainerOpenFailed() + "：" + friendlySSHConnectReason(err))
				return
			}
			dst := target
			if dst == nil || !parent.root.contains(dst) {
				dst = parent.focus
			}
			if dst == nil || !parent.root.contains(dst) {
				dst = firstLeaf(parent.root)
			}
			if dst == nil {
				go sh.Close()
				return
			}
			leaf, err := a.newPane(parent, sh)
			if err != nil {
				go sh.Close()
				a.notice.Set(locales.AppTerminalStartFailed(friendlyTerminalError(err)))
				return
			}
			// setFocus 须在 replace 前完成，避免焦点切换触发重挂问题。
			prevFocus := parent.focus
			a.nextID++
			sp := &pane{id: a.nextID, first: dst, second: leaf, vertical: true}
			sp.initSignals()
			sp.percent.Set(50)
			parent.setFocus(leaf)
			if !parent.replace(dst, sp) {
				parent.setFocus(prevFocus)
				term := leaf.term
				go term.Close()
				return
			}
			a.syncBroadcastSource()
			a.saveSessionLayout()
		}) && sh != nil {
			_ = sh.Close()
		}
	}()
}

func (a *app) containersDialog() {
	c := ui.Current()
	s := &a.containers
	s.init()
	winSize := c.Size()
	a.sheet(s.open, 860, 20, s.reset, func() {
		ui.Column().Style(style.Gap(12), style.Height(func() float32 {
			if s.logName.Get() != "" {
				return max(min(winSize.Get().Height-100, 560), 260)
			}
			return min(max(winSize.Get().Height-100, 260), float32(148+50*min(max(len(s.items.Get()), 3), 8)))
		})).Children(func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Icon(design.Icon("server")).Style(style.FontSize(16), style.TextColor(style.Palette.Accent))
				ui.Text(func() string {
					if s.targetTab != nil {
						return locales.ContainerTitleNamed(tabLabel(s.targetTab))
					}
					return locales.ContainerTitle()
				}).Style(style.FontWeight(600), style.FontSize(design.TextHeading), style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0))
				ui.Show(func() bool { return s.runtime.Get() != "" }, func() {
					chip(func() string {
						rt := s.runtime.Get()
						if rt == "podman" {
							return "Podman"
						}
						return "Docker"
					}, style.Palette.Accent, design.ColorAccentSoft)
				})
				ui.Spacer()
				iconButton("refresh-cw", locales.ViewRefresh(), a.refreshContainers).Disabled(s.loading)
				iconButton("x", locales.Done(), s.reset)
			})
			ui.Show(func() bool { return s.logName.Get() == "" }, func() {
				ui.Row().Style(style.Gap(10), style.Align(style.Center)).Children(func() {
					ui.TextInput(s.filter).Search().Placeholder(locales.ContainerFilterPlaceholder()).Key("containerFilter").Style(style.Grow(1), style.MinWidth(0))
					ui.Checkbox(s.onlyRun, locales.ContainerOnlyRunning()).Key("containerOnlyRun")
				})
			})
			ui.Show(s.loading, func() {
				ui.Text(locales.PropsLoading()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
			})
			ui.Show(func() bool { return s.err.Get() != "" }, func() {
				ui.Box().Key("containerError").Style(style.Padding(10, 12), style.Radius(design.RadiusRow), style.Background(design.ColorDangerSoft)).Children(func() {
					ui.Text(s.err).Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorDanger))
				})
			})
			ui.Show(func() bool { return s.logName.Get() != "" }, func() {
				ui.ScrollView().Key("containerScroll").Style(style.Grow(1), style.MinHeight(140)).Children(func() {
					ui.Column().Style(style.Gap(8)).Children(func() {
						ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
							design.Button(locales.Back()).Key("containerLogBack").Style(style.Height(24), style.Padding(0, 8)).OnClick(func() {
								s.gen++
								s.loading.Set(false)
								s.err.Set("")
								s.logName.Set("")
								s.logText.Set("")
							})
							ui.Text(s.logName).Style(style.FontWeight(600), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
							design.Button(locales.AiCopyShort()).Key("containerLogCopy").Style(style.Height(24), style.Padding(0, 8)).OnClick(func() {
								c.WriteClipboard(s.logText.Peek())
								a.toast(ui.Toast{Title: locales.AppCopied()})
							})
						})
						ui.Text(s.logText).Key("containerLogBody").Style(style.Font(design.FontTerminal), style.FontSize(design.TextSmall-0.5), style.Padding(10), style.Radius(design.RadiusRow), style.Background(design.ColorChip)).Selectable()
					})
				})
			}, func() {
				snapshotTable("container", s.order, []snapshotColumn[engine.ContainerInfo]{
					{locales.TableContainer(), 0, byText(func(v engine.ContainerInfo) string { return v.Name })},
					{locales.TableImage(), 0, byText(func(v engine.ContainerInfo) string { return v.Image })},
					{locales.TableStatus(), 122, byText(func(v engine.ContainerInfo) string { return v.State })},
				}, 266, 50, s.items, s.filter, func(q string, item engine.ContainerInfo) bool {
					return (!s.onlyRun.Get() || item.State == "running") && snapshotMatches(q, item.ID, item.Image, item.Name, item.Status, item.State)
				}, s.loading, s.err, func(item engine.ContainerInfo) {
					dotColor := design.ColorTextFaint
					if item.State == "running" {
						dotColor = design.ColorLive
					} else if item.State == "exited" || item.State == "dead" {
						dotColor = design.ColorDanger
					}
					ui.Row().Key("container:"+item.ID).
						Style(style.Padding(8, 8), style.Gap(8), style.Align(style.Center), style.Radius(design.RadiusRow), design.Hover, hoverBgAttr).
						Children(func() {
							ui.Column().Style(cellWidth(0), style.Gap(2)).Children(func() {
								ui.Text(item.Name).Tooltip(item.Name).Style(style.FontWeight(600), style.SingleLine(true), style.Ellipsis("…"), style.FontSize(design.TextSmall))
								ui.Text(item.ID).Tooltip(item.ID).Style(style.Font(design.FontTerminal), style.FontSize(design.TextSmall-1), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"))
							})
							ui.Text(item.Image).Tooltip(item.Image).Style(cellWidth(0), style.SingleLine(true), style.Ellipsis("…"), style.FontSize(design.TextSmall))
							ui.Row().Style(cellWidth(122), style.Gap(6), style.Align(style.Center)).Children(func() {
								ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(dotColor), style.NoShrink(true))
								ui.Text(item.Status).Tooltip(item.Status).Style(style.MinWidth(0), style.FontSize(design.TextSmall), style.MaxLines(2), style.Ellipsis("…"))
							})
							ui.Row().Style(cellWidth(266), style.Gap(5), style.Align(style.Center), style.Justify(style.End)).Children(func() {
								design.Button(locales.ContainerLogsBtn()).Key("containerLogs:"+item.ID).Style(style.Height(24), style.Padding(0, 8), style.NoShrink(true)).OnClick(func() {
									if !s.loading.Peek() {
										a.openContainerLogs(item)
									}
								})
								if item.State == "running" {
									design.Button(locales.ContainerSplitExec()).Key("containerSplit:"+item.ID).Style(style.Height(24), style.Padding(0, 8), style.NoShrink(true)).OnClick(func() {
										a.openContainerInSplit(s.targetTab, item)
									})
									design.PrimaryButton(locales.ContainerTabExec()).Key("containerTab:"+item.ID).Style(style.Height(24), style.Padding(0, 8), style.NoShrink(true)).OnClick(func() {
										a.openContainerInTab(s.targetTab, item)
									})
								}
								a.containerMenu(c, item)
							})
						})
				})
			})
		})
	})
	a.containerConfirm()
}
