package main

import (
	"fmt"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/plugins/loading"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"runtime"
	"serval/core/hosts"
	"serval/design"
	"serval/locales"
	"slices"
	"strings"
	"time"
)

// tabBar 把标签放进标题栏，省下一整行高度给终端。它和侧栏一样透明，选中的标签浮起来。
func (a *app) tabBar() {
	c := ui.Current()
	left := func() float32 {
		if a.sidebarOpen.Get() {
			return 4
		}
		return max(c.TitleBar().Get().Left, design.Gap)
	}
	right := func() float32 {
		return max(c.TitleBar().Get().Right+design.Gap, design.Gap+2)
	}
	height := func() float32 {
		return max(c.TitleBar().Get().Height, 40)
	}
	ui.Row().
		Style(
			style.Height(height), style.NoShrink(true),
			style.PaddingTop(0), style.PaddingBottom(0),
			style.PaddingLeft(left), style.PaddingRight(right),
			style.Gap(4), style.Align(style.Center),
		).
		DragWindow().
		Children(func() {
			ui.ButtonBase().Key("toggleSidebar").
				Label(func() string {
					if a.sidebarOpen.Get() {
						return locales.ViewHideSidebar()
					}
					return locales.ViewShowSidebar()
				}).
				Tooltip(func() string {
					if a.sidebarOpen.Get() {
						return locales.ViewHideSidebarShortcut(shortcutText("\\"))
					}
					return locales.ViewShowSidebarShortcut(shortcutText("\\"))
				}).
				Style(design.IconButtonStyle, design.Hover).
				OnClick(a.toggleSidebar).
				Children(func() {
					ui.Icon(design.Icon("panel-left")).Style(style.FontSize(15), style.TextColor(style.Palette.TextMuted))
				})
			hasConnectingTabs := func() bool {
				return len(a.tabsSig.Get()) > 0 && len(a.connectingKeys.Get()) > 0
			}
			hasAnyTabOrConn := func() bool {
				return len(a.tabsSig.Get()) > 0 || hasConnectingTabs()
			}
			ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(4), style.Align(style.Center)).Children(func() {
				ui.Show(hasAnyTabOrConn, func() {
					ui.ScrollView().Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX), style.Shrink(1), style.MinWidth(0), style.Height(32), style.Gap(4), style.Align(style.Center)).Key("tabScroll").
						Scrollbars(false).Children(func() {
						ui.For(a.tabsSig, func(t *tab) int { return t.id }, func(t *tab) {
							a.tabItem(t)
						})
						ui.Show(hasConnectingTabs, func() {
							ui.For(a.connectingKeys, func(hostID string) string { return hostID }, func(hostID string) {
								a.connectingTabPill(hostID)
							})
						})
					})
				})
				iconButton("plus", locales.ViewNewTab(), a.openLocalTerminal).
					Tooltip(locales.ViewNewLocalTerminalTip(shortcutText("T"))).
					PopoverMenu(a.localProfileMenu)
				ui.Show(func() bool { return len(a.localSig.Get().LocalProfiles) > 0 }, func() {
					ui.ButtonBase().Key("localProfilePicker").
						Label(locales.LocalProfilePick()).
						Tooltip(locales.LocalProfilePickTip()).
						Style(
							style.Width(22), style.Height(22),
							style.Align(style.Center), style.Justify(style.Center),
							style.Radius(6), style.NoShrink(true),
							design.Hover, style.Hover(style.Background(design.ColorHover)),
						).
						PopoverMenuButton(a.localProfileMenu, menuButtonOptions()).
						Children(func() {
							ui.Icon(design.Icon("chevron-down")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
						})
				})
				ui.Show(func() bool { return len(a.tabsSig.Get()) > 1 }, func() {
					iconButton("chevron-down", locales.ViewSwitchSession(), func() { a.openPaletteWith("", paletteSessions) }).
						Key("pickSession").Tooltip(locales.ViewSearchOpenTabs())
				})
			})
			ui.Show(func() bool { return a.activeTabMemo.Get() != nil }, func() {
				ui.Show(func() bool {
					t := a.activeTabMemo.Get()
					if t == nil || t.local {
						return false
					}
					_ = a.hostsSig.Get()
					return !a.isSavedHost(t.hostSig.Get().ID) // 本地终端不是主机，不能保存
				}, func() {
					design.Button(locales.ViewSaveAsHost()).Key("saveAsHost").
						Style(style.Height(28), style.Padding(0, 8), style.Background(design.ColorSelected), style.Radius(design.RadiusRow)).
						OnClick(func() {
							if t := a.activeTabMemo.Peek(); t != nil {
								a.openSaveHost(t.host)
							}
						})
				})
				iconButton("search", locales.ViewFindShortcut(shortcutText("F")), func() {
					if t := a.activeTabMemo.Peek(); t != nil {
						a.openSearch(t)
					}
				}).Style(style.Background(func() style.Color {
					if t := a.activeTabMemo.Get(); t != nil {
						if foc := t.focusSig.Get(); foc != nil && foc.searchOpen.Get() {
							return style.Palette.Accent.Alpha(0.14)
						}
					}
					return style.Transparent
				}))
				ui.Show(func() bool {
					t := a.activeTabMemo.Get()
					return t != nil && !t.local && t.client != nil
				}, func() {
					iconButton("folder", locales.ViewFilesShortcut(shortcutText("J")), a.toggleFiles).
						Style(style.Background(func() style.Color {
							if a.filesOpen.Get() {
								return style.Palette.Accent.Alpha(0.14)
							}
							return style.Transparent
						}))
				})
			})
			aiBtn := iconButton("sparkles", locales.UiLabelWithShortcut("AI Agent", shortcutText("I")), a.toggleAI).
				Style(style.Background(func() style.Color {
					if a.ai.open.Get() {
						return style.Palette.Accent.Alpha(0.14)
					}
					return style.Transparent
				}))
			aiBadgeMode := func() int {
				_ = a.aiActivityRev.Get()
				_, globalWaiting, _ := a.aiGlobalPendingCount()
				if globalWaiting > 0 {
					return 2
				}
				if a.hasRunningAI() {
					return 1
				}
				return 0
			}
			aiBtn.Children(func() {
				ui.Show(func() bool { return aiBadgeMode() == 2 }, func() {
					ui.Box().Style(style.Width(7), style.Height(7), style.Radius(4), style.Background(design.ColorDanger), style.Position(style.Absolute), style.Top(2), style.Right(2)).PassThrough(true).AccessHidden(true)
				}, func() {
					ui.Show(func() bool { return aiBadgeMode() == 1 }, func() {
						loading.Pulse(loading.Options{FrameRate: 30, Size: 8, Color: style.Palette.Accent}).
							Style(style.Position(style.Absolute), style.Top(2), style.Right(2)).PassThrough(true).AccessHidden(true)
					})
				})
			})
		})
}

func (a *app) connectingTabPill(hostID string) {
	h, ok := a.connectingHost[hostID]
	if !ok {
		h, ok = a.hostByID(hostID)
	}
	name := h.Name
	if !ok || name == "" {
		name = h.Address
	}
	if name == "" {
		name = hostID
	}
	cancel := a.connecting[hostID]
	phaseFn := func() string {
		_ = a.connectingPhaseRev.Get()
		if phase := a.connectingPhase[hostID]; phase != "" {
			return phase
		}
		return locales.ViewConnecting()
	}
	ui.Row().Key("connectingTab:"+hostID).
		Style(
			style.Height(28), style.MinWidth(110), style.MaxWidth(240), style.NoShrink(true),
			style.Padding(0, 8, 0, 10), style.Gap(6), style.Align(style.Center),
			style.Radius(design.RadiusRow), style.Background(design.ColorCard),
			style.BorderWidth(1), style.BorderColor(style.Palette.Accent.Alpha(0.35)),
		).
		Tooltip(phaseFn).
		Children(func() {
			design.DistroCoatView(h.ID, h.Distro, h.Production, 14)
			ui.Text(name).Style(style.TextColor(style.Palette.Text), style.FontWeight(500), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0), style.Shrink(1))
			loading.Arc(loading.Options{FrameRate: 30, Size: 11, Color: style.Palette.Accent}).Label(locales.ViewConnecting()).Style(style.NoShrink(true))
			ui.Text(phaseFn).Style(style.TextColor(style.Palette.TextMuted), style.FontSize(design.TextSmall-0.5), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0), style.Shrink(1))
			ui.ButtonBase().Key("cancelConnectTab:"+hostID).Label(locales.ViewCancelConnectNamed(name)).Tooltip(locales.ViewCancelConnect()).
				Style(style.Width(16), style.Height(16), style.Align(style.Center), style.Justify(style.Center), style.Radius(4), style.NoShrink(true), design.Hover, style.Hover(style.Background(design.ColorHover))).
				OnClick(func() {
					if cancel != nil {
						a.cancelConnect(hostID)
					}
				}).
				Children(func() {
					ui.Icon(design.Icon("x")).Style(style.FontSize(12), style.TextColor(design.ColorTextFaint))
				})
		})
}

// tabLabel 是标签和窗格标题上显示的名称。
// 本地终端不显示存进去的 host.Name：侧栏按钮是「本地终端」，标题必须仍是「本机」，
// 英文里也要和 Local terminal 区分开。
func tabLabel(t *tab) string {
	if t.local || t.host.ID == "local" {
		if t.localProfile != nil {
			if name := strings.TrimSpace(t.localProfile.Name); name != "" && name != locales.LocalTerminal() {
				return name
			}
		}
		return locales.ThisMachine()
	}
	return t.host.Name
}

// displayTabTitle 在同主机打开多个标签时自动附上序号，如 "prod (2)"。
func displayTabTitle(tabs []*tab, idx int) string {
	base := tabLabel(tabs[idx])
	ordinal := 0
	for _, tb := range tabs[:idx+1] {
		if tabLabel(tb) == base {
			ordinal++
		}
	}
	return numberedTabTitle(base, ordinal)
}

func numberedTabTitle(base string, ordinal int) string {
	if ordinal > 1 {
		return fmt.Sprintf("%s (%d)", base, ordinal)
	}
	return base
}

// tabMenu 是标签页右键菜单，提供复制标签页、移动顺序和关闭等快捷操作。
func (a *app) tabMenu(t *tab) func(m *ui.Menu) {
	return func(m *ui.Menu) {
		styleGlassMenu(m)
		m.Item(locales.ViewTabDuplicate()).OnClick(func() { a.duplicateTab(t) })
		if len(a.tabs) > 1 {
			idx := slices.Index(a.tabs, t)
			m.Item(locales.ViewMoveTabLeft()).Disabled(idx <= 0).OnClick(func() { a.moveTabItem(t, -1) })
			m.Item(locales.ViewMoveTabRight()).Disabled(idx < 0 || idx >= len(a.tabs)-1).OnClick(func() { a.moveTabItem(t, 1) })
		}
		m.Item(locales.WorkspaceSaveCurrent()).OnClick(a.openSaveCurrentWorkspace)
		if !t.local && t.client != nil {
			m.Item(locales.ContainerMenuTitle()).OnClick(func() { a.openContainers(t) })
		}
		m.Separator()
		m.Item(locales.ViewCloseTab(tabLabel(t))).OnClick(func() { a.closeTab(t) })
		if len(a.tabs) > 1 {
			m.Item(locales.ViewTabCloseOther()).OnClick(func() { a.closeOtherTabs(t) })
			idx := slices.Index(a.tabs, t)
			if idx >= 0 && idx < len(a.tabs)-1 {
				m.Item(locales.ViewTabCloseRight()).OnClick(func() { a.closeTabsToRight(t) })
			}
			m.Separator()
			m.Item(locales.ViewTabCloseAll()).Danger().OnClick(func() { a.closeAllTabs() })
		}
	}
}

func (a *app) tabItem(t *tab) {
	selected := func() bool {
		return a.activeTabMemo.Get() == t
	}
	title := func() string {
		tabs := a.tabsSig.Get()
		_ = t.hostSig.Get()
		idx := slices.Index(tabs, t)
		if idx < 0 {
			return tabLabel(t)
		}
		return displayTabTitle(tabs, idx)
	}
	insertSide := ui.NewSignal(0) // -1: 左侧插入线，1: 右侧插入线，0: 无
	hovered := ui.NewSignal(false)

	// 外层容器承担选中高亮、右键菜单和拖拽；激活与关闭两个按钮并排，避免按钮嵌套（读屏和键盘不可达）。
	line := ui.Row().Key(fmt.Sprintf("tabLine:%d", t.id)).
		Style(
			style.Height(28), style.MinWidth(88), style.MaxWidth(200),
			style.NoShrink(true), style.Align(style.Center), style.Radius(design.RadiusRow),
			design.Hover,
			style.Background(func() style.Color {
				if !selected() && hovered.Get() {
					return design.ColorHover
				}
				return style.Transparent
			}),
		).
		PopoverMenu(a.tabMenu(t)).
		Drag(tabDrag{ID: t.id}).
		DragStartDistance(6).
		OnHover(hovered.Set).
		OnDragOver(func(dragged tabDrag, over bool) {
			if !over || dragged.ID == t.id {
				insertSide.Set(0)
				return
			}
			from := slices.IndexFunc(a.tabs, func(tb *tab) bool { return tb.id == dragged.ID })
			to := slices.Index(a.tabs, t)
			if from >= 0 && to >= 0 && from < to {
				insertSide.Set(1)
				return
			}
			insertSide.Set(-1)
		}).
		OnDrop(func(dropped tabDrag, _ ui.Point) {
			insertSide.Set(0)
			if dropped.ID != t.id {
				a.moveTab(dropped.ID, t.id)
			}
		})

	ui.Watch(selected, func(isSel, _ bool) {
		if isSel {
			line.ScrollIntoView(ui.ScrollIntoViewOptions{NearestContainer: true})
		}
	})

	line.Children(func() {
		ui.Show(func() bool { return insertSide.Get() < 0 }, func() {
			ui.Box().Style(style.Position(style.Absolute), style.Left(0), style.Top(4), style.Bottom(4), style.Width(2), style.Radius(1), style.Background(style.Palette.Accent)).PassThrough(true).AccessHidden(true)
		})
		ui.Show(func() bool { return insertSide.Get() > 0 }, func() {
			ui.Box().Style(style.Position(style.Absolute), style.Right(0), style.Top(4), style.Bottom(4), style.Width(2), style.Radius(1), style.Background(style.Palette.Accent)).PassThrough(true).AccessHidden(true)
		})
		ui.Show(selected, func() {
			selectionPill("tabs", design.ColorSelected, true)
		})
		showClose := func() bool {
			return hovered.Get() || selected()
		}
		rightPad := func() float32 {
			if showClose() {
				return 4
			}
			return 10
		}
		// 只告诉辅助技术“已选中”。不用 Selected()：它会给按钮画一层强调色背景，
		// 平时被高亮盖住，高亮滑走的那一瞬间会露出一闪的靛蓝色。
		ui.ButtonBase().Key(fmt.Sprintf("tab:%d", t.id)).Label(title).Tooltip(title).AccessSelected(selected).
			Style(
				style.Height(28), style.Grow(1), style.MinWidth(0),
				style.PaddingTop(0), style.PaddingBottom(0), style.PaddingLeft(10), style.PaddingRight(rightPad),
				style.Gap(8), style.Justify(style.Start), style.Align(style.Center),
			).
			OnClick(func() {
				a.activateTab(t)
			}).
			Children(func() {
				ui.DynamicOn(func() struct {
					id, distro string
					prod       bool
				} {
					h := t.hostSig.Get()
					return struct {
						id, distro string
						prod       bool
					}{id: h.ID, distro: h.Distro, prod: h.Production}
				}, func(hd struct {
					id, distro string
					prod       bool
				}) {
					design.DistroCoatView(hd.id, hd.distro, hd.prod, 14)
				})
				ui.Text(title).Style(
					style.TextColor(func() style.Color {
						if selected() {
							return style.Palette.Text
						}
						return style.Palette.TextMuted
					}),
					style.FontWeight(500), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0), style.Shrink(1),
				)
				tabAIMode := func() int {
					_ = a.aiActivityRev.Get()
					tabRun, tabWait := a.aiTabActivity(t.id)
					if tabWait {
						return 2
					}
					if tabRun {
						return 1
					}
					return 0
				}
				tabBadgeMode := func() string {
					if t.unreadBadge == nil {
						return ""
					}
					return t.unreadBadge.Get()
				}
				ui.Show(func() bool { return tabAIMode() == 2 }, func() {
					ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(design.ColorDanger), style.NoShrink(true))
				}, func() {
					ui.Show(func() bool { return tabAIMode() == 1 }, func() {
						ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(style.Palette.Accent), style.NoShrink(true))
					}, func() {
						ui.Show(func() bool { return tabBadgeMode() == "err" }, func() {
							ui.Box().Key(fmt.Sprintf("tabBadgeErr:%d", t.id)).Label(locales.NotifyTabBadgeFailed()).
								Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(design.ColorDanger), style.NoShrink(true))
						}, func() {
							ui.Show(func() bool { return tabBadgeMode() != "" }, func() {
								ui.Box().Key(fmt.Sprintf("tabBadgeDone:%d", t.id)).Label(locales.NotifyTabBadgeDone()).
									Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(style.Palette.Accent), style.NoShrink(true))
							})
						})
					})
				})
			})
		ui.Show(showClose, func() {
			ui.ButtonBase().Key(fmt.Sprintf("tabClose:%d", t.id)).
				Label(func() string { return locales.ViewCloseTab(title()) }).
				Tooltip(func() string { return locales.ViewCloseTab(title()) }).
				Style(
					style.Width(16), style.Height(16),
					style.Margin(0, 6, 0, 0), style.Align(style.Center), style.Justify(style.Center),
					style.Radius(4), style.NoShrink(true), design.Hover,
					style.Hover(style.Background(design.ColorHover)),
				).
				OnClick(func() { a.closeTab(t) }).
				Children(func() {
					ui.Icon(design.Icon("x")).Style(style.FontSize(12), style.TextColor(design.ColorTextFaint))
				})
		})
	})
}

func (a *app) drawerSizes(windowW float32, hasFiles, hasAI bool) (filesW, filesMaxW, aiW, aiMaxW float32, conflict string) {
	desiredFilesW := a.filesWidth.Get()
	if desiredFilesW <= 0 {
		desiredFilesW = 560
	}
	desiredAIW := a.aiWidth.Get()
	if desiredAIW <= 0 {
		desiredAIW = 460
	}
	var sideW float32
	if a.sidebarOpen.Get() {
		sideW = a.effectiveSidebarWidth()
	}
	const minPaneW float32 = 260
	const gapOverhead float32 = 24
	totalBudget := max(float32(320), windowW-sideW-minPaneW-gapOverhead)

	if hasFiles && hasAI {
		const minFiles float32 = 300
		const minAI float32 = 320
		if totalBudget < minFiles+minAI {
			if a.lastDrawer.Get() == "ai" {
				conflict = "files"
				hasFiles = false
			} else {
				conflict = "ai"
				hasAI = false
			}
		} else {
			wantFiles := max(minFiles, desiredFilesW)
			wantAI := max(minAI, desiredAIW)
			if wantFiles+wantAI <= totalBudget {
				filesW, aiW = wantFiles, wantAI
			} else {
				extra := totalBudget - (minFiles + minAI)
				wantExtra := (wantFiles - minFiles) + (wantAI - minAI)
				if wantExtra <= 0 {
					filesW, aiW = minFiles+extra/2, minAI+extra/2
				} else {
					filesW = minFiles + extra*((wantFiles-minFiles)/wantExtra)
					aiW = minAI + extra*((wantAI-minAI)/wantExtra)
				}
			}
			filesMaxW = max(minFiles, totalBudget-aiW)
			aiMaxW = max(minAI, totalBudget-filesW)
			return filesW, filesMaxW, aiW, aiMaxW, conflict
		}
	}
	if hasFiles {
		filesMaxW = max(float32(320), totalBudget)
		filesW = min(max(desiredFilesW, 320), filesMaxW)
	}
	if hasAI {
		aiMaxW = max(float32(340), totalBudget)
		aiW = min(max(desiredAIW, 340), aiMaxW)
	}
	return filesW, filesMaxW, aiW, aiMaxW, conflict
}

func (a *app) effectiveSidebarWidth() float32 {
	w := a.sidebarWidth.Get()
	if w <= 0 {
		return 240
	}
	return min(max(w, 200), 360)
}

func (a *app) workspace() {
	c := ui.Current()
	hasFiles := func() bool {
		t := a.activeTabMemo.Get()
		return t != nil && a.filesOpen.Get()
	}
	hasAI := func() bool {
		return a.ai.open.Get()
	}
	budget := func() (filesW, filesMaxW, aiW, aiMaxW float32) {
		filesW, filesMaxW, aiW, aiMaxW, _ = a.drawerSizes(c.Size().Get().Width, hasFiles(), hasAI())
		return filesW, filesMaxW, aiW, aiMaxW
	}
	filesWFn := func() float32 {
		fW, _, _, _ := budget()
		return fW
	}
	filesMaxWFn := func() float32 {
		_, fMax, _, _ := budget()
		return fMax
	}
	aiWFn := func() float32 {
		_, _, aW, _ := budget()
		return aW
	}
	aiMaxWFn := func() float32 {
		_, _, _, aMax := budget()
		return aMax
	}

	// 窗口变窄到两个抽屉放不下时，收起较早打开的那个；通过 Watch 在追踪外写信号。
	ui.Watch(func() string {
		_, _, _, _, conflict := a.drawerSizes(c.Size().Get().Width, hasFiles(), hasAI())
		return conflict
	}, func(conflict, _ string) {
		switch conflict {
		case "files":
			a.setFilesOpen(a.current(), false)
		case "ai":
			a.ai.open.Set(false)
		}
	})

	bannerRow := func() {
		ui.Show(func() bool {
			return !a.sidebarOpen.Get() && (a.hostsError.Get() != "" || a.notice.Get() != "")
		}, func() {
			ui.Column().Style(style.Padding(design.Gap/2, design.Gap/2, 0, design.Gap/2)).Children(func() {
				noticeBanner("hostsError", "dismissHostsError", locales.ViewDismissSystemError(), a.hostsError, func() { a.hostsError.Set("") })
				noticeBanner("notice", "dismissNotice", locales.ViewDismissNotice(), a.notice, func() { a.notice.Set("") })
			})
		})
	}

	// 每张卡片自带一半的间距（Margin），这里再补一半，卡片之间和到窗口边缘都是一样的空隙。
	ui.Row().Style(
		style.Grow(1), style.MinHeight(0), style.Align(style.Stretch),
		style.PaddingTop(0), style.PaddingRight(design.Gap/2), style.PaddingBottom(design.Gap/2),
		style.PaddingLeft(func() float32 {
			if !a.sidebarOpen.Get() {
				return design.Gap / 2
			}
			return 0
		}),
	).Children(func() {
		activeTabID := func() int {
			t := a.activeTabMemo.Get()
			if t == nil {
				return 0
			}
			return t.id
		}
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
			bannerRow()
			ui.Show(func() bool { return a.activeTabMemo.Get() == nil }, a.emptyState)
			ui.For(a.tabsSig, func(t *tab) int { return t.id }, func(t *tab) {
				t.initSignals()
				isActive := func() bool { return a.activeTabMemo.Get() == t }
				tabCol := ui.Column().Key(t.id).
					Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).
					Hidden(func() bool { return !isActive() })
				tabCol.Children(func() {
					a.paneView(t)
				})
				ui.Watch(isActive, func(active, prev bool) {
					if active && !prev && !a.hasModalOpenPeek() && t.focus != nil {
						t.focus.termEl.Focus()
					}
				})
			})
			ui.Show(func() bool { return a.activeTabMemo.Get() != nil && a.aiInline.open.Get() }, a.aiInlineOverlay)
			ui.DynamicOn(activeTabID, func(tabID int) {
				t := a.activeTabMemo.Peek()
				if tabID == 0 || t == nil {
					return
				}
				ui.Show(func() bool {
					return !hasFiles() && t.floatingQueue.Get() && len(t.transfersSig.Get()) > 0
				}, func() {
					a.floatingTransferQueue(t, aiWFn, hasAI)
				})
			})
		})
		ui.DynamicOn(activeTabID, func(tabID int) {
			t := a.activeTabMemo.Peek()
			if tabID == 0 || t == nil {
				return
			}
			ui.Show(hasFiles, func() {
				a.filesDrawer(t, filesWFn, filesMaxWFn)
			})
		})
		ui.Show(hasAI, func() {
			a.aiDrawer(aiWFn, aiMaxWFn)
		})
	})
}

// emptyState 只随工作区可用空间布局。窗口较矮或同时连接多台主机时，允许滚动到最后一行。
func (a *app) emptyState() {
	scroll := ui.ScrollView().Key("homeScroll").Style(style.Grow(1), style.MinHeight(0),
		style.Margin(design.Gap/2), design.CardStyle, style.BorderWidth(0), ui.GradientFill(design.HomeWash))
	size := scroll.Size()
	compact := func() bool { return size.Get().Width < 320 }
	scroll.Children(func() {
		ui.Column().Style(
			// 视口不绘制内边框，内容可直接使用完整高度，短页面不产生额外滚动距离。
			style.MinHeight(func() float32 { return size.Get().Height }),
			style.Padding(16), style.Align(style.Center), style.Justify(style.Center),
		).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.MaxWidth(396), style.Gap(20)).Children(func() {
				ui.Row().Style(style.Align(style.Center), style.Gap(14)).Children(func() {
					design.BrandView(52).Hidden(compact)
					ui.Column().Style(style.Gap(4), style.MinWidth(0)).Children(func() {
						ui.Text(locales.ViewConnectHost()).Style(style.FontSize(design.TextDisplay), style.FontWeight(600), style.LetterSpacing(-0.4))
						ui.Text("SSH  ·  Telnet  ·  "+locales.ProtoSerial()).Style(design.TextMutedStyle, design.TextSmallStyle)
					})
				})
				a.homeConnecting()
				ui.Column().Style(style.Gap(6)).Children(func() {
					homeAction("addFirst", "plus", locales.AddHost(), "N", compact, a.openAdd)
					homeAction("homeTerminal", "terminal", locales.LocalTerminal(), "T", compact, a.openLocalTerminal)
					homeAction("homePalette", "search", locales.ViewSearchHostsAndActions(), "K", compact, a.openPalette)
				})
				a.homeRecents()
			})
		})
	})
}

func homeAction(key, icon, label, shortcut string, compact func() bool, run func()) {
	iconColor, shortcutColor, chipColor := style.Palette.Text, style.Palette.TextMuted, design.ColorChip
	btn := ui.ButtonBase().Key(key).Label(label).Tooltip(locales.UiLabelWithShortcut(label, shortcutText(shortcut))).
		Style(style.Height(44), style.Padding(0, 14), style.Gap(12), style.Align(style.Center), style.Radius(design.RadiusCard)).
		OnClick(run)
	if key == "addFirst" {
		btn.Style(design.PrimaryFace, style.Radius(design.RadiusCard), style.Shadow(style.BoxShadow{Y: 3, Blur: 8, Spread: -2, Color: design.ColorCardShadow}))
		iconColor, shortcutColor, chipColor = design.ColorActionText, design.ColorActionText, design.ColorActionText.Alpha(0.12)
	} else {
		btn.Style(style.Background(style.Palette.Surface), design.Hover, style.Hover(style.Background(style.Palette.SurfaceHover)), style.Pressed(style.Background(style.Palette.SurfacePressed)))
	}
	btn.Children(func() {
		ui.Icon(design.Icon(icon)).Style(style.FontSize(17), style.TextColor(iconColor), style.NoShrink(true))
		ui.Text(label).Style(style.Grow(1), style.MinWidth(0), style.FontWeight(500), style.SingleLine(true), style.Ellipsis("…"))
		chip(shortcutText(shortcut), shortcutColor, chipColor).Hidden(compact)
	})
}

func (a *app) homeConnecting() {
	ui.Show(func() bool { return len(a.connectingKeys.Get()) > 0 }, func() {
		ui.Column().Style(style.Gap(8)).Children(func() {
			ui.For(a.connectingKeys, func(hostID string) string { return hostID }, func(hostID string) {
				cancel := a.connecting[hostID]
				h, ok := a.connectingHost[hostID]
				if !ok {
					h, ok = a.hostByID(hostID)
				}
				if !ok {
					return
				}
				name := h.Name
				if name == "" {
					name = h.Address
				}
				ui.Row().Style(style.Padding(8, 12), style.Gap(10), style.Align(style.Center), style.Radius(design.RadiusRow), style.Background(design.ColorCard), style.BorderWidth(1), style.BorderColor(design.ColorCardBorder)).Children(func() {
					design.DistroCoatView(h.ID, h.Distro, h.Production, 18)
					ui.Text(name).Tooltip(name).Style(style.FontWeight(500), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
					loading.Arc(loading.Options{FrameRate: 30, Size: 12, Color: style.Palette.Accent}).Label(locales.ViewConnecting()).Style(style.NoShrink(true))
					ui.Text(func() string {
						_ = a.connectingPhaseRev.Get()
						if phase := a.connectingPhase[hostID]; phase != "" {
							return phase
						}
						return locales.ViewConnecting()
					}).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
					design.Button(locales.ViewCancelConnect()).Key("cancelConnect:"+hostID).Style(style.Height(24), style.Padding(0, 8), style.NoShrink(true)).OnClick(cancel)
				})
			})
		})
	})
}

func (a *app) homeRecents() {
	recents := func() []hosts.Host {
		_ = a.hostsSig.Get()
		local := a.localSig.Get()
		var out []hosts.Host
		for _, id := range local.RecentHosts {
			if h, ok := a.hostByID(id); ok {
				out = append(out, h)
				if len(out) >= 5 {
					break
				}
			}
		}
		return out
	}
	ui.Show(func() bool { return len(recents()) > 0 }, func() {
		ui.Column().Style(style.Gap(8)).Children(func() {
			ui.Text(locales.EmptyRecentHosts()).Style(design.TextSmallStyle, style.FontWeight(600), design.TextMutedStyle)
			ui.Column().Style(design.CardStyle, style.Padding(6)).Children(func() {
				ui.For(recents, func(h hosts.Host) string { return h.ID }, func(host hosts.Host) {
					ui.ButtonBase().Key("recent:"+host.ID).Label(locales.ViewConnectNamed(host.Name)).Tooltip(host.Name+"\n"+host.Target()).
						Style(style.Height(50), style.Padding(0, 10), style.Gap(10), style.Align(style.Center),
							style.Radius(design.RadiusRow), design.Hover, style.Hover(style.Background(design.ColorHover)),
							style.FocusVisible(style.Background(design.ColorAccentSoft))).
						OnClick(func() { a.open(host) }).Children(func() {
						design.DistroCoatView(host.ID, host.Distro, host.Production, 26)
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
							ui.Text(host.Name).Style(style.FontWeight(600), style.SingleLine(true), style.Ellipsis("…"))
							ui.Text(host.Target()).Style(design.TextSmallStyle, design.TextMutedStyle, style.SingleLine(true), style.Ellipsis("…"))
						})
						ui.Icon(design.Icon("chevron-right")).Style(style.FontSize(14), design.TextFaintStyle, style.NoShrink(true))
					})
				})
			})
		})
	})
}

type panePctRect struct {
	x, y, w, h float32
}

type splitPctRect struct {
	x, y, w, h float32
	parentSpan float32
}

func clampSplitPct(v float32) float32 {
	if v <= 0 {
		return 50
	}
	return min(max(v, 10), 90)
}

func findLeafPctRect(root *pane, id int) panePctRect {
	var walk func(n *pane, r panePctRect) (panePctRect, bool)
	walk = func(n *pane, r panePctRect) (panePctRect, bool) {
		if n == nil {
			return panePctRect{}, false
		}
		if n.term != nil {
			if n.id == id {
				return r, true
			}
			return panePctRect{}, false
		}
		pct := float32(50)
		if n.percent != nil {
			pct = clampSplitPct(n.percent.Get())
		}
		var r1, r2 panePctRect
		if n.vertical {
			h1 := r.h * pct / 100
			r1 = panePctRect{r.x, r.y, r.w, h1}
			r2 = panePctRect{r.x, r.y + h1, r.w, r.h - h1}
		} else {
			w1 := r.w * pct / 100
			r1 = panePctRect{r.x, r.y, w1, r.h}
			r2 = panePctRect{r.x + w1, r.y, r.w - w1, r.h}
		}
		if got, ok := walk(n.first, r1); ok {
			return got, true
		}
		return walk(n.second, r2)
	}
	if got, ok := walk(root, panePctRect{0, 0, 100, 100}); ok {
		return got
	}
	return panePctRect{0, 0, 100, 100}
}

func findSplitPctRect(root *pane, id int) splitPctRect {
	var walk func(n *pane, r panePctRect) (splitPctRect, bool)
	walk = func(n *pane, r panePctRect) (splitPctRect, bool) {
		if n == nil || n.term != nil {
			return splitPctRect{}, false
		}
		pct := float32(50)
		if n.percent != nil {
			pct = clampSplitPct(n.percent.Get())
		}
		if n.id == id {
			if n.vertical {
				y := r.y + r.h*pct/100
				return splitPctRect{x: r.x, y: y, w: r.w, h: 0, parentSpan: r.h}, true
			}
			x := r.x + r.w*pct/100
			return splitPctRect{x: x, y: r.y, w: 0, h: r.h, parentSpan: r.w}, true
		}
		var r1, r2 panePctRect
		if n.vertical {
			h1 := r.h * pct / 100
			r1 = panePctRect{r.x, r.y, r.w, h1}
			r2 = panePctRect{r.x, r.y + h1, r.w, r.h - h1}
		} else {
			w1 := r.w * pct / 100
			r1 = panePctRect{r.x, r.y, w1, r.h}
			r2 = panePctRect{r.x + w1, r.y, r.w - w1, r.h}
		}
		if got, ok := walk(n.first, r1); ok {
			return got, true
		}
		return walk(n.second, r2)
	}
	got, _ := walk(root, panePctRect{0, 0, 100, 100})
	return got
}

func (a *app) paneView(t *tab) {
	t.initSignals()
	paneArea := ui.Box().Key(fmt.Sprintf("paneArea:%d", t.id)).
		Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0))

	paneArea.Children(func() {
		// 扁平挂载所有叶子窗格：拆分或关闭窗格时兄弟叶子保持同一 Key 与节点不变，
		// 避免重挂 terminal.View 导致 GPU 缓存失效与后台读取竞态。
		ui.For(func() []*pane { return t.rootSig.Get().leafList() }, func(p *pane) int { return p.id }, func(p *pane) {
			p.initSignals()
			rectMemo := ui.NewMemo(func() panePctRect {
				return findLeafPctRect(t.rootSig.Get(), p.id)
			})
			// 焦点切换时，薄纱淡入淡出，而不是瞬间出现；新窗格通过 design.PaneArrival 做纯姿态弹出。
			veil := ui.AnimateTo(func() float32 {
				root := t.rootSig.Get()
				if t.focusSig.Get() != p && root.leaves() > 1 {
					return 1
				}
				return 0
			}, design.Fade)

			slot := ui.Column().Key(fmt.Sprintf("paneSlot:%d", p.id)).Style(
				style.Position(style.Absolute),
				style.Left(func() style.Length { return style.Percent(rectMemo.Get().x) }),
				style.Top(func() style.Length { return style.Percent(rectMemo.Get().y) }),
				style.Width(func() style.Length { return style.Percent(rectMemo.Get().w) }),
				style.Height(func() style.Length { return style.Percent(rectMemo.Get().h) }),
				style.Padding(design.Gap/2),
			)
			slot.Children(func() {
				// 边框宽度一步到位，不做成动画：宽度变化会让终端改一次尺寸，动画则会连发几十次。
				card := ui.Column().Key(p.id).Style(
					style.Grow(1), style.MinWidth(0), style.MinHeight(0),
					style.Overflow(style.Clip),
					design.Raised(design.RadiusCard),
					design.PaneArrival,
					style.BorderWidth(func() float32 {
						if a.broadcast.Has(p.id) {
							return 2
						}
						return 1
					}),
					style.BorderColor(func() style.Color {
						member := a.broadcast.Has(p.id)
						prod := t.hostSig.Get().Production
						switch {
						case member && prod:
							return design.ColorDanger
						case member:
							return style.Palette.Accent
						case prod:
							return design.ColorDanger.Alpha(0.45)
						default:
							return design.ColorCardBorder
						}
					}),
				)
				card.Children(func() {
					a.paneHeader(t, p, card)
					ui.Show(func() bool {
						return p.endedSig.Get() && !t.reconnectingSig.Get()
					}, func() {
						ui.Row().Key(fmt.Sprintf("endedBanner:%d", p.id)).Style(style.Height(32), style.NoShrink(true), style.Padding(0, 12), style.Gap(8), style.Align(style.Center), style.Background(design.ColorDangerSoft), style.BorderColor(design.ColorHairline), style.BorderWidth(0, 0, 1, 0)).Children(func() {
							ui.Icon(design.Icon("cloud-off")).Style(style.FontSize(14), style.TextColor(design.ColorDanger))
							ui.Text(locales.PaneDisconnected()).Style(style.FontSize(design.TextSmall), style.FontWeight(500), style.TextColor(style.Palette.Text), style.Grow(1))
							design.Button(locales.Reconnect()).Key(fmt.Sprintf("bannerReconnect:%d", p.id)).Style(style.Height(24), style.Padding(0, 8)).OnClick(func() { a.reconnect(t) })
							design.Button(func() string {
								if t.rootSig.Get().leaves() > 1 {
									return locales.ViewClosePane()
								}
								return locales.PaneCloseTab()
							}).Key(fmt.Sprintf("bannerClose:%d", p.id)).Style(style.Height(24), style.Padding(0, 8)).OnClick(func() { a.closePane(t, p) })
						})
					})
					ui.Show(p.searchOpen, func() {
						a.searchBar(t, p)
					})
					ui.Show(func() bool { return p.zmodemSeq.Get() > 0 }, func() {
						a.zmodemBar(p)
					})
					// 固定的 Key 加上 termRev：查找栏显示/拆分移动均不重建终端控件，仅断线重连更换实例时平滑切换。
					// 用整型版本号而非 *terminal.Terminal 指针作 DynamicOn 键，避免测试态 remakeLog 反射读取正在后台读写的 Terminal 字段触发数据竞态。
					ui.DynamicOn(p.termRev.Get, func(_ int) {
						term := p.term
						if term == nil {
							return
						}
						termEl := terminal.View(term).Ref(&p.termEl).
							Key(fmt.Sprintf("terminal:%d", p.id)).
							Style(style.Grow(1), style.MinHeight(0))
						if t.focusSig.Peek() == p && a.activeTabMemo.Peek() == t {
							termEl.AutoFocus()
						}
						ui.Watch(termEl.FocusWithin, func(hasFocus, _ bool) {
							if hasFocus && t.focusSig.Peek() != p {
								t.setFocus(p)
								a.syncBroadcastSource()
							}
						})
						if !t.local && t.client != nil {
							termEl.OnFileDragOver(func(over bool) {
								p.fileDrag.Set(over && !p.endedSig.Peek() && !a.isPaneReadOnly(p))
							})
						}
					})

					// 拖文件到远程终端上方时铺一层只读视觉提示，PassThrough 让松手继续落在终端上由 Options.OnDrop 上传。
					ui.Show(p.fileDrag, func() {
						ui.Box().Key(fmt.Sprintf("dropLayer:%d", p.id)).
							Style(
								style.Position(style.Absolute), style.Insets(0),
								style.Radius(design.RadiusCard),
								style.Background(style.Palette.Accent.Alpha(0.10)),
								style.BorderWidth(1.5), style.BorderColor(style.Palette.Accent.Alpha(0.6)),
								style.Justify(style.Center), style.Align(style.Center),
							).
							PassThrough(true).
							Label(locales.ViewDropUpload()).
							Children(func() {
								ui.Column().Style(
									style.Gap(4), style.Align(style.Center), style.Padding(12, 18),
									style.Radius(design.RadiusRow), style.BorderWidth(1), style.BorderColor(design.ColorCardBorder),
									style.Shadow(style.BoxShadow{X: 0, Y: 8, Blur: 24, Spread: -8, Color: design.ColorCardShadow}),
								).Material(glass.Glass{}).Children(func() {
									ui.Text(locales.ViewReleaseToUpload()).Style(style.FontWeight(600))
									ui.Text(func() string {
										user, dir := panePromptDisplay(t, p)
										if resolved := a.previewRemoteDir(t, user, dir); resolved != "" {
											return locales.ViewUploadTo(shortPath(resolved))
										}
										return locales.ViewUploadTo(locales.ViewTerminalDirectory())
									}).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"), style.MaxWidth(360)).TruncateStart()
								})
							})
					})

					// 未激活的窗格蒙一层薄纱，一眼看出键盘输入会去哪里。
					ui.Box().Style(
						style.Position(style.Absolute), style.Insets(0),
						style.Radius(design.RadiusCard),
						style.Background(design.ColorVeil),
						ui.LiveOpacity(veil),
					).PassThrough(true).AccessHidden(true)
				})
			})
		})

		// 独立挂载拆分线手柄：按名称区分于双栏文件拆分的 "Divider"，支持拖拽、双击复位与方向键微调。
		ui.For(func() []*pane { return t.rootSig.Get().splitList() }, func(s *pane) int { return s.id }, func(s *pane) {
			s.initSignals()
			sRect := ui.NewMemo(func() splitPctRect {
				return findSplitPctRect(t.rootSig.Get(), s.id)
			})
			held := ui.NewSignal(false)
			focused := ui.NewSignal(false)
			var dragStartPtr, dragStartPct float32

			gripKey := fmt.Sprintf("paneSplit:%d", s.id)
			var grip ui.Element
			if s.vertical {
				grip = ui.Column().Key(gripKey)
				grip.Style(
					style.Position(style.Absolute),
					style.Left(func() style.Length { return style.Percent(sRect.Get().x) }),
					style.Top(func() style.Length { return style.Percent(sRect.Get().y) }),
					style.Width(func() style.Length { return style.Percent(sRect.Get().w) }),
					style.Height(6),
					style.Margin(-3, 0, 0, 0),
					style.Justify(style.Center),
					style.Align(style.Stretch),
					style.Cursor(style.CursorResizeNS),
				)
			} else {
				grip = ui.Row().Key(gripKey)
				grip.Style(
					style.Position(style.Absolute),
					style.Left(func() style.Length { return style.Percent(sRect.Get().x) }),
					style.Top(func() style.Length { return style.Percent(sRect.Get().y) }),
					style.Width(6),
					style.Height(func() style.Length { return style.Percent(sRect.Get().h) }),
					style.Margin(0, 0, 0, -3),
					style.Justify(style.Center),
					style.Align(style.Stretch),
					style.Cursor(style.CursorResizeEW),
				)
			}
			grip.Group().
				Role(ui.RoleSplitter).
				Label(locales.ViewResizePane()).
				Focusable().
				OnFocus(func(in bool) { focused.Set(in) }).
				OnPointer(func(ev ui.PointerEvent) {
					switch ev.Kind {
					case ui.PointerPress:
						if ev.Button != 0 {
							return
						}
						if ev.Clicks >= 2 {
							s.percent.Set(50)
							a.saveSessionLayout()
							return
						}
						held.Set(true)
						if s.vertical {
							dragStartPtr = ev.Window.Y
						} else {
							dragStartPtr = ev.Window.X
						}
						dragStartPct = clampSplitPct(s.percent.Peek())
					case ui.PointerMove:
						if !held.Peek() {
							return
						}
						area := paneArea.LayoutBounds()
						sr := sRect.Peek()
						spanPct := sr.parentSpan
						if spanPct <= 0 {
							spanPct = 100
						}
						var totalPx, delta float32
						if s.vertical {
							totalPx = area.H * spanPct / 100
							delta = ev.Window.Y - dragStartPtr
						} else {
							totalPx = area.W * spanPct / 100
							delta = ev.Window.X - dragStartPtr
						}
						if totalPx <= 0 {
							return
						}
						s.percent.Set(clampSplitPct(dragStartPct + delta/totalPx*100))
					case ui.PointerRelease, ui.PointerCancel:
						if held.Peek() {
							held.Set(false)
							a.saveSessionLayout()
						}
					}
				})
			stepSplit := func(d float32) {
				s.percent.Set(clampSplitPct(clampSplitPct(s.percent.Peek()) + d))
				a.saveSessionLayout()
			}
			if s.vertical {
				grip.OnShortcut(0, ui.KeyUp, func() { stepSplit(-2) }).
					OnShortcut(0, ui.KeyDown, func() { stepSplit(2) })
			} else {
				grip.OnShortcut(0, ui.KeyLeft, func() { stepSplit(-2) }).
					OnShortcut(0, ui.KeyRight, func() { stepSplit(2) })
			}
			grip.OnShortcut(0, ui.KeyEnter, func() {
				s.percent.Set(50)
				a.saveSessionLayout()
			}).OnShortcut(0, ui.KeySpace, func() {
				s.percent.Set(50)
				a.saveSessionLayout()
			})
			grip.Children(func() {
				line := ui.Box().Style(
					style.Background(style.Palette.Accent),
					style.Opacity(func() float32 {
						if held.Get() || focused.Get() {
							return 1
						}
						return 0
					}),
					style.GroupHover(style.Opacity(1)),
				)
				if s.vertical {
					line.Style(style.Height(1), style.Margin(0, 8))
				} else {
					line.Style(style.Width(1), style.Margin(8, 0))
				}
			})
		})
	})
}

// paneHeader 是卡片顶部的一行：哪台主机、在哪个目录、连接是否健康。
func (a *app) paneHeader(t *tab, p *pane, card ui.Element) {
	c := ui.Current()
	cardSize := card.Size()
	compact := func() bool {
		w := cardSize.Get().Width
		return w > 0 && w < 540
	}
	tiny := func() bool {
		w := cardSize.Get().Width
		return w > 0 && w < 380
	}
	multiPane := func() bool {
		return t.rootSig.Get().leaves() > 1
	}

	showSize := ui.NewSignal(false)
	sizeText := ui.NewSignal("")
	var cancelSize func()
	ui.OnCleanup(func() {
		if cancelSize != nil {
			cancelSize()
			cancelSize = nil
		}
	})
	ui.Watch(cardSize.Get, func(sz, prev ui.Size) {
		if prev.Width <= 0 && prev.Height <= 0 {
			return
		}
		cols, rows := p.term.Size()
		if cols <= 0 || rows <= 0 {
			return
		}
		sizeText.Set(fmt.Sprintf("%d × %d", cols, rows))
		showSize.Set(true)
		if cancelSize != nil {
			cancelSize()
		}
		cancelSize = c.After(1500*time.Millisecond, func() {
			cancelSize = nil
			showSize.Set(false)
		})
	})

	ui.Row().Style(
		design.PanelHeader, style.Height(32), style.NoShrink(true), style.PaddingX(12),
		style.Gap(func() float32 {
			if compact() {
				return 6
			}
			return 8
		}),
		style.Align(style.Center), style.BorderColor(design.ColorHairline),
		style.FontSize(design.TextSmall), style.BorderWidth(0, 0, 1, 0),
	).Children(func() {
		type headerIdentity struct {
			id, distro, label string
			prod, multi       bool
		}
		ui.DynamicOn(func() headerIdentity {
			h := t.hostSig.Get()
			return headerIdentity{
				id:     h.ID,
				distro: h.Distro,
				label:  tabLabel(t),
				prod:   h.Production,
				multi:  multiPane(),
			}
		}, func(id headerIdentity) {
			design.DistroCoatView(id.id, id.distro, id.prod, 14)
			if id.multi {
				// 单窗格时主机名已在上方标签页清晰显示，此处仅展示主机专属斑纹，避免信息冗余
				ui.Text(id.label).Style(style.FontWeight(600), style.FontSize(design.TextBody), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0), style.Shrink(1))
			}
		})

		ui.Show(func() bool { return multiPane() || a.broadcastOn.Get() }, func() {
			chip(func() string {
				return fmt.Sprintf("#%d", paneOrdinal(t.rootSig.Get(), p))
			}, style.Palette.TextMuted, design.ColorChip)
		})

		type userBadge struct {
			user string
			hide bool
		}
		ui.DynamicOn(func() userBadge {
			user, _ := panePromptDisplay(t, p)
			if user == "" {
				return userBadge{}
			}
			if user != "root" && multiPane() && compact() {
				return userBadge{}
			}
			return userBadge{user: user}
		}, func(ub userBadge) {
			if ub.user == "" {
				return
			}
			if ub.user == "root" {
				ui.Row().Key(fmt.Sprintf("paneUser:%d", p.id)).Style(style.Height(20), style.Padding(0, 7), style.Gap(4), style.Radius(design.RadiusChip), style.Align(style.Center), style.NoShrink(true), style.Background(design.ColorDangerSoft)).Children(func() {
					ui.Box().Style(style.Width(5), style.Height(5), style.Radius(3), style.Background(design.ColorDanger))
					ui.Text(ub.user).Style(style.TextColor(design.ColorDanger), style.FontWeight(700), style.FontSize(design.TextSmall-0.5), style.SingleLine(true), style.Ellipsis("…"), style.MaxWidth(120))
				})
				return
			}
			chip(ub.user, style.Palette.TextMuted, design.ColorChip)
		})

		// 路径放在一个会裁剪的容器里：容器宽度只取剩余空间，文字超出时用省略号截断。
		ui.Row().Style(style.Basis(0), style.Grow(1), style.MinWidth(0), style.Overflow(style.Clip)).Children(func() {
			ui.Show(func() bool {
				_, dir := panePromptDisplay(t, p)
				return dir != ""
			}, func() {
				ui.Text(func() string {
					_, dir := panePromptDisplay(t, p)
					return shortPath(dir)
				}).Style(style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0), style.Shrink(1)).TruncateStart()
			})
		})

		type statusKey struct {
			mode    int
			attempt int
			prod    bool
			compact bool
			tiny    bool
			pqKex   string
		}
		ui.DynamicOn(func() statusKey {
			switch {
			case t.reconnectingSig.Get():
				return statusKey{mode: 1, attempt: t.reconnectAttemptSig.Get()}
			case p.endedSig.Get():
				return statusKey{mode: 2}
			case t.local:
				return statusKey{mode: 3, tiny: tiny()}
			case t.stalledSig.Get():
				return statusKey{mode: 4}
			default:
				pqKex := ""
				if t.client != nil && t.client.IsPostQuantumKEX() {
					pqKex = t.client.Algorithms().KeyExchange
				}
				return statusKey{mode: 5, prod: t.hostSig.Get().Production, compact: compact(), pqKex: pqKex}
			}
		}, func(sk statusKey) {
			switch sk.mode {
			case 1:
				chip(locales.ViewReconnecting(sk.attempt), style.Palette.Warning, style.Palette.Warning.Alpha(0.14))
				ui.ButtonBase().Key(fmt.Sprintf("cancelReconnect:%d", p.id)).Label(locales.Cancel()).Style(style.NoShrink(true)).Children(func() {
					ui.Text(locales.Cancel()).Style(style.TextColor(style.Palette.Accent), style.FontWeight(600), style.NoWrap(true))
				}).OnClick(func() { a.cancelReconnect(t) })
			case 2:
				ui.Text(locales.ViewSessionEnded()).Key(fmt.Sprintf("status:%d", p.id)).Style(style.TextColor(style.Palette.TextMuted), style.NoWrap(true), style.NoShrink(true))
				ui.ButtonBase().Key(fmt.Sprintf("reconnect:%d", p.id)).Label(locales.Reconnect()).Style(style.NoShrink(true)).Children(func() {
					ui.Text(locales.Reconnect()).Style(style.TextColor(style.Palette.Accent), style.FontWeight(600), style.NoWrap(true))
				}).OnClick(func() { a.reconnect(t) })
			case 3:
				ui.Row().Key(fmt.Sprintf("status:%d", p.id)).Style(style.Gap(6), style.Align(style.Center), style.NoShrink(true)).Label(locales.ViewLocal()).Children(func() {
					ui.Box().Style(
						style.Width(6), style.Height(6),
						style.Radius(3), style.Background(design.ColorLive),
						ui.Animate(&ui.Transition{Pose: true, Animation: design.Pop}),
						style.Enter(style.Scale(0.6)),
					)
					if !sk.tiny {
						ui.Text(locales.ViewLocal()).Style(style.TextColor(design.ColorTextFaint), style.NoWrap(true))
					}
				})
			case 4:
				chip(locales.ViewServerUnresponsive(), style.Palette.Warning, style.Palette.Warning.Alpha(0.14))
			case 5:
				if sk.prod {
					label := locales.ViewProduction()
					if sk.compact {
						label = locales.ViewProductionShort()
					}
					chip(label, design.ColorDanger, design.ColorDangerSoft)
				}
				ui.Row().Key(fmt.Sprintf("status:%d", p.id)).
					Style(style.Gap(6), style.Align(style.Center), style.NoShrink(true)).
					Label(locales.ViewConnected()).
					Tooltip(func() string {
						lat := t.latencySig.Get()
						if lat <= 0 && sk.pqKex == "" {
							return ""
						}
						parts := []string{locales.ViewConnected()}
						if lat > 0 {
							parts = append(parts, formatLatency(lat))
						}
						if sk.pqKex != "" {
							parts = append(parts, locales.ViewPQKex(sk.pqKex))
						}
						return strings.Join(parts, " · ")
					}).
					Children(func() {
						// 圆点第一次出现时（连上、或从“无响应”恢复）放大回弹一次，提示状态变好了。
						ui.Box().Style(
							style.Width(6), style.Height(6),
							style.Radius(3), style.Background(design.ColorLive),
							ui.Animate(&ui.Transition{Pose: true, Animation: design.Pop}),
							style.Enter(style.Scale(0.6)),
						)
						if !sk.compact {
							if sk.pqKex != "" {
								chip("PQ", style.Palette.Accent, design.ColorAccentSoft)
							}
							ui.Show(func() bool {
								return t.latencySig.Get() > 0
							}, func() {
								ui.Text(func() string {
									return formatLatency(t.latencySig.Get())
								}).Style(style.TextColor(design.ColorTextFaint), style.FontFeatures("tnum"), style.NoWrap(true))
							})
						}
					})
			}
		})

		ui.Show(func() bool {
			return showSize.Get() && !compact() && !p.endedSig.Get() && !t.reconnectingSig.Get()
		}, func() {
			ui.Text(sizeText).Style(style.TextColor(design.ColorTextFaint), style.FontFeatures("tnum"), style.NoWrap(true), style.NoShrink(true))
		})

		if !t.local && t.client != nil {
			tunnelLabel := func() string {
				_ = a.forwardRev.Get()
				n := a.countTunnelsForTab(t.id)
				if n <= 0 {
					return ""
				}
				return locales.ViewPaneTunnelsBadge(n)
			}
			ui.Show(func() bool {
				return !tiny() && tunnelLabel() != ""
			}, func() {
				ui.ButtonBase().Key(fmt.Sprintf("paneTunnels:%d", p.id)).
					Label(func() string {
						lbl := tunnelLabel()
						if multiPane() {
							return locales.ViewPaneTunnelsLabel(paneOrdinal(t.rootSig.Get(), p), lbl)
						}
						return lbl
					}).
					Tooltip(locales.ViewPaneTunnelsTooltip()).
					Style(
						style.Height(20), style.Padding(0, 7), style.Gap(4),
						style.Radius(design.RadiusChip), style.Align(style.Center), style.NoShrink(true),
						style.Background(design.ColorChip), design.Hover,
						style.Hover(style.Background(design.ColorHover)),
					).
					OnClick(a.openForwards).
					PopoverMenu(func(m *ui.Menu) {
						styleGlassMenu(m)
						hasURL := false
						for _, f := range a.forwards {
							live := a.tunnels[f.ID]
							if live == nil || live.tabID != t.id {
								continue
							}
							if u := localForwardBrowserURL(f, live); u != "" {
								fwd := f
								hasURL = true
								m.Item(locales.ForwardOpenBrowserURL(u)).OnClick(func() { a.openForwardInBrowser(fwd) })
							}
						}
						if hasURL {
							m.Separator()
						}
						m.Item(locales.ForwardManageAll()).OnClick(a.openForwards)
					}).
					Children(func() {
						ui.Box().Style(style.Width(5), style.Height(5), style.Radius(3), style.Background(design.ColorLive))
						ui.Text(tunnelLabel).Style(style.FontSize(design.TextSmall-0.5), style.TextColor(style.Palette.TextMuted), style.FontFeatures("tnum"), style.NoWrap(true))
					})
			})

			ui.Show(func() bool {
				return t.monitorOpen.Get() && !p.endedSig.Get() && !tiny()
			}, func() {
				a.paneMonitorMetrics(t, p)
			})

			a.containerShortcut(t, p, tiny)
			monitorLabel := func() string {
				if t.monitorOpen.Get() {
					return locales.MonitorToggleClose()
				}
				return locales.MonitorToggleOpen()
			}
			iconButton("activity", monitorLabel, func() { a.toggleMonitor(t) }).
				Key(fmt.Sprintf("paneMonitorToggle:%d", p.id)).
				Disabled(p.endedSig).
				Style(style.Background(func() style.Color {
					if t.monitorOpen.Get() {
						return style.Palette.Accent.Alpha(0.12)
					}
					return style.Transparent
				}))
		}

		ui.Show(func() bool { return a.broadcast.Has(p.id) }, func() {
			fg := func() style.Color {
				if t.hostSig.Get().Production {
					return design.ColorDanger
				}
				return style.Palette.Accent
			}
			ui.ButtonBase().Key(fmt.Sprintf("paneBroadcast:%d", p.id)).
				Label(func() string {
					return locales.ViewLeavePaneBroadcast(t.hostSig.Get().Name, paneOrdinal(t.rootSig.Get(), p))
				}).
				Tooltip(locales.ViewClickLeaveBroadcast()).
				Style(
					style.Height(20), style.Padding(0, 8), style.Gap(4),
					style.Radius(design.RadiusChip), style.Align(style.Center), style.NoShrink(true),
					style.Background(func() style.Color {
						if t.hostSig.Get().Production {
							return design.ColorDangerSoft
						}
						return style.Palette.Accent.Alpha(0.14)
					}),
					design.Hover,
					style.Dynamic(func() style.Attr {
						if t.hostSig.Get().Production {
							return prodBroadcastHover
						}
						return accentBroadcastHover
					}),
				).
				OnClick(func() { a.togglePaneBroadcast(t, p) }).
				Children(func() {
					ui.Text(locales.ViewBroadcastBadge()).Style(style.TextColor(fg), style.FontWeight(600), style.FontSize(design.TextSmall-0.5), style.NoWrap(true))
					ui.Icon(design.Icon("x")).Style(style.FontSize(11), style.TextColor(fg))
				})
		}, func() {
			ui.Show(func() bool {
				return a.broadcastOn.Get() && t.focusSig.Get() == p && !p.endedSig.Get()
			}, func() {
				chip(func() string {
					if compact() {
						return locales.ViewNotBroadcastShort()
					}
					return locales.ViewNotInBroadcast()
				}, design.ColorTextFaint, design.ColorChip).
					Tooltip(locales.ViewFocusedPaneNotBroadcast())
			})
		})

		ui.Show(func() bool { return p.recording != nil && p.recording.Get() }, func() {
			ui.ButtonBase().Key(fmt.Sprintf("paneStopRecord:%d", p.id)).
				Label(locales.CastStopMenu()).Tooltip(locales.CastStopTooltip()).
				Style(style.Height(20), style.Padding(0, 7), style.Gap(5), style.Radius(design.RadiusChip), style.Align(style.Center), style.NoShrink(true), style.Background(design.ColorDangerSoft), design.Hover).
				OnClick(func() { a.stopPaneRecording(p, true) }).
				Children(func() {
					ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(design.ColorDanger), style.NoShrink(true))
					ui.Text(locales.CastRecordingBadge()).Style(style.FontSize(design.TextSmall-0.5), style.FontWeight(600), style.TextColor(design.ColorDanger), style.NoWrap(true))
				})
		})

		roBtn := ui.ButtonBase().Key(fmt.Sprintf("paneReadOnly:%d", p.id)).
			Label(func() string {
				if p.readOnly != nil && p.readOnly.Get() {
					return locales.PaneReadOnlyUnlock()
				}
				return locales.PaneReadOnlyLock()
			}).
			Tooltip(func() string {
				if p.readOnly != nil && p.readOnly.Get() {
					return locales.PaneReadOnlyUnlockTip(shortcutText("L"))
				}
				return locales.PaneReadOnlyLockTip(shortcutText("L"))
			}).
			Style(style.NoShrink(true), design.Hover).
			OnClick(func() { a.togglePaneReadOnly(t, p) })
		roBtn.Children(func() {
			ui.Show(func() bool { return p.readOnly != nil && p.readOnly.Get() }, func() {
				fg := func() style.Color {
					if t.hostSig.Get().Production {
						return design.ColorDanger
					}
					return style.Palette.Accent
				}
				bg := func() style.Color {
					if t.hostSig.Get().Production {
						return design.ColorDangerSoft
					}
					return design.ColorAccentSoft
				}
				ui.Row().Style(style.Height(20), style.Padding(0, 7), style.Gap(4), style.Radius(design.RadiusChip), style.Align(style.Center), style.Background(bg)).Children(func() {
					ui.Icon(design.Icon("lock")).Style(style.FontSize(11), style.TextColor(fg))
					ui.Text(locales.PaneReadOnlyBadge()).Style(style.FontSize(design.TextSmall-0.5), style.FontWeight(600), style.TextColor(fg), style.NoWrap(true))
				})
			}, func() {
				ui.Box().Style(style.Width(26), style.Height(26), style.Align(style.Center), style.Justify(style.Center), style.Radius(design.RadiusRow), style.Hover(style.Background(design.ColorHover))).Children(func() {
					ui.Icon(design.Icon("lock")).Style(style.FontSize(13), style.TextColor(design.ColorTextFaint))
				})
			})
		})

		moreLabel := func() string {
			if root := t.rootSig.Get(); root.leaves() > 1 {
				return fmt.Sprintf("%s %d", locales.PaneMoreActions(), paneOrdinal(root, p))
			}
			return locales.PaneMoreActions()
		}
		ui.ButtonBase().Key(fmt.Sprintf("paneMore:%d", p.id)).Label(moreLabel).Tooltip(locales.PaneMoreActions()).
			Style(
				style.Width(26), style.Height(26),
				style.Align(style.Center), style.Justify(style.Center),
				style.Radius(design.RadiusRow), style.NoShrink(true),
				design.Hover, style.Hover(style.Background(design.ColorHover)),
			).
			PopoverMenuButton(func(m *ui.Menu) {
				styleGlassMenu(m)
				roLabel := locales.PaneReadOnlyLock()
				if a.isPaneReadOnly(p) {
					roLabel = locales.PaneReadOnlyUnlock()
				}
				m.Item(roLabel + "  " + shortcutText("L")).OnClick(func() {
					a.togglePaneReadOnly(t, p)
				})
				member := a.broadcast.PeekHas(p.id)
				broadcastLabel := broadcastButtonLabel(member, t.host.Name, paneOrdinal(t.root, p))
				m.Item(broadcastLabel).Disabled(p.endedSig.Peek() && !member).OnClick(func() {
					a.togglePaneBroadcast(t, p)
				})
				m.Separator()
				canSplit := (t.local || (t.client != nil && !t.reconnectingSig.Peek())) && !t.splittingSig.Peek()
				m.Item(locales.ViewSplitRight()).Disabled(!canSplit).OnClick(func() {
					t.setFocus(p)
					a.split(t, false)
				})
				m.Item(locales.ViewSplitDown()).Disabled(!canSplit).OnClick(func() {
					t.setFocus(p)
					a.split(t, true)
				})
				m.Separator()
				m.Item(locales.NotifyJumpPrevPrompt()).OnClick(func() {
					t.setFocus(p)
					a.jumpPrompt(t, -1)
				})
				m.Item(locales.NotifyJumpNextPrompt()).OnClick(func() {
					t.setFocus(p)
					a.jumpPrompt(t, 1)
				})
				m.Item(locales.NotifyCopyLastOutput()).Disabled(!p.hasLastCmdOutput).OnClick(func() {
					t.setFocus(p)
					a.copyLastCommandOutput(t)
				})
				m.Item(locales.CmdHistoryTitle() + "  " + shortcutText("R")).OnClick(a.openCmdHistory)
				if !t.local {
					if t.client != nil {
						m.Item(locales.MonitorDetailTitle()).OnClick(func() { a.openMonitorDetail(t) })
						m.Item(locales.ContainerMenuTitle()).OnClick(func() { a.openContainers(t) })
					}
					if p.zconn != nil {
						label := locales.CastStartMenu()
						if p.castRec.Load() != nil {
							label = locales.CastStopMenu()
						}
						m.Item(label).OnClick(func() { a.togglePaneRecording(t, p) })
					}
					m.Item(locales.CastOpenPlaybackMenu()).OnClick(a.openCastPlaybackPicker)
					m.Item(locales.ViewReconnectSession()).OnClick(func() { a.reconnect(t) })
				} else {
					m.Item(locales.CastOpenPlaybackMenu()).OnClick(a.openCastPlaybackPicker)
				}
				m.Separator()
				m.Item(locales.ViewClosePane()).Danger().OnClick(func() {
					t.setFocus(p)
					a.closeFocused(t)
				})
			}, menuButtonOptions()).
			Children(func() {
				ui.Icon(design.Icon("ellipsis")).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted))
			})
	})
}

// searchBar 是终端窗格顶部的查找工具条。
func (a *app) searchBar(t *tab, p *pane) {
	ui.Row().Role(ui.RoleToolbar).Label(locales.ViewFindField()).Style(
		style.Height(34), style.NoShrink(true), style.Padding(0, 10), style.Gap(6), style.Align(style.Center),
		style.BorderColor(design.ColorHairline), style.Background(design.ColorHover), style.BorderWidth(0, 0, 1, 0),
	).Children(func() {
		stepNext := func() {
			if p.term != nil {
				p.term.SearchNext()
			}
		}
		stepPrev := func() {
			if p.term != nil {
				p.term.SearchPrevious()
			}
		}
		nextKey, nextMods := ui.KeyF3, ui.Modifiers(0)
		if runtime.GOOS == "darwin" {
			nextKey, nextMods = ui.KeyG, ui.Cmd
		}
		ui.Shortcut(nextMods, nextKey, stepNext)
		ui.Shortcut(nextMods|ui.Shift, nextKey, stepPrev)

		ui.Icon(design.Icon("search")).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted))
		input := ui.TextInput(p.searchQuery).
			Placeholder(locales.ViewFindPlaceholder()).
			OnSubmit(stepNext)
		p.searchInput = input
		input.Label(locales.ViewFindField()).
			Style(style.Grow(1), style.FontSize(design.TextSmall), style.BorderWidth(0), style.BorderColor(style.Transparent), style.Background(style.Transparent)).
			Key(fmt.Sprintf("searchInput:%d", p.id)).
			AutoFocus().
			OnShortcut(0, ui.KeyEscape, func() { a.closeSearch(p) }).
			OnShortcut(0, ui.KeyEnter, stepNext).
			OnShortcut(ui.Shift, ui.KeyEnter, stepPrev)
		if q := p.searchQuery.Peek(); q != "" {
			input.SetTextSelection(0, len([]rune(q)))
		}

		// 查询变化时重新搜索；清空查询时结束搜索，旧的高亮随之消失。
		ui.Watch(p.searchQuery.Get, func(q, _ string) {
			if q == "" {
				if p.searchStatus.Peek().Text != "" {
					p.term.EndSearch()
					p.searchStatus.Set(terminal.SearchStatus{})
				}
				return
			}
			if p.searchStatus.Peek().Text != q {
				p.term.Search(q)
			}
		})

		ui.Show(func() bool { return p.searchQuery.Get() != "" }, func() {
			ui.Text(func() string {
				st := p.searchStatus.Get()
				if st.Searching {
					return locales.ViewSearching()
				}
				if st.Total == 0 {
					return "0/0"
				}
				return fmt.Sprintf("%d/%d", st.Selected, st.Total)
			}).Key(fmt.Sprintf("searchStatus:%d", p.id)).
				Role(ui.RoleStatus).
				Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorTextFaint), style.FontFeatures("tnum"), style.NoShrink(true))
		})

		iconButton("arrow-up", locales.ViewPrevious(), stepPrev).
			Key(fmt.Sprintf("searchPrev:%d", p.id)).
			Disabled(func() bool { return p.searchStatus.Get().Total == 0 })
		iconButton("arrow-down", locales.ViewNext(), stepNext).
			Key(fmt.Sprintf("searchNext:%d", p.id)).
			Disabled(func() bool { return p.searchStatus.Get().Total == 0 })
		iconButton("x", locales.ViewCloseFind(), func() { a.closeSearch(p) }).
			Key(fmt.Sprintf("searchClose:%d", p.id))
	})
}

// paneMonitorMetrics 在窗格顶栏显示紧凑的中文监控摘要（CPU / 内存），点击弹出完整监控浮层。
func (a *app) paneMonitorMetrics(t *tab, p *pane) {
	stats := func() ServerStats {
		return t.statsSig.Get()
	}
	metricsMode := func() int {
		s := stats()
		if s.UpdatedAt.IsZero() {
			if s.LastErr != "" {
				return 1
			}
			return 0
		}
		return 2
	}
	clampRatio := func(pct float32) float64 {
		return min(max(float64(pct)/100.0, 0), 1)
	}
	cpuPercentColor := func(s ServerStats) style.Color {
		if s.HasCPU && s.CPUPercent >= 85 {
			return design.ColorDanger
		}
		return design.ColorTextFaint
	}
	memStats := func(s ServerStats) (float32, style.Color) {
		var pct float32
		if s.MemTotalBytes > 0 {
			pct = float32(s.MemUsedBytes) * 100.0 / float32(s.MemTotalBytes)
		}
		if pct >= 85 {
			return pct, design.ColorDanger
		}
		return pct, design.ColorTextFaint
	}

	ui.DynamicOn(metricsMode, func(mode int) {
		switch mode {
		case 0:
			ui.Row().Style(style.Gap(5), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				loading.BouncingDots(loading.Options{FrameRate: 30, Size: 10, Color: design.ColorTextFaint}).Label(locales.MonitorProbing()).Style(style.NoShrink(true))
				ui.Text(locales.MonitorProbing()).Style(style.TextColor(design.ColorTextFaint), style.FontSize(design.TextSmall), style.NoWrap(true))
			})
		case 1:
			ui.ButtonBase().Key(fmt.Sprintf("monitorRetry:%d", p.id)).Label(locales.ViewMonitorRetry()).
				Tooltip(func() string { return locales.ViewMonitorRetryTip(stats().LastErr) }).
				Style(
					style.Height(22), style.Padding(0, 6), style.Gap(4), style.Radius(design.RadiusChip),
					style.Align(style.Center), style.Background(design.ColorDangerSoft), style.NoShrink(true),
					design.Hover, style.Hover(style.Background(design.ColorDanger.Alpha(0.2))),
				).
				OnClick(func() {
					a.stopTabMonitor(t)
					t.monitorOpen.Set(true)
					a.startTabMonitor(t)
				}).
				Children(func() {
					ui.Text(func() string { return stats().LastErr }).Style(style.TextColor(design.ColorDanger), style.FontSize(design.TextSmall-1), style.SingleLine(true), style.Ellipsis("…"), style.MaxWidth(220))
					ui.Icon(design.Icon("refresh-cw")).Style(style.FontSize(11), style.TextColor(design.ColorDanger))
				})
		default:
			anchor := ui.ButtonBase().Key(fmt.Sprintf("monitorBtn:%d", p.id)).Label(locales.MonitorTitle()).Tooltip(locales.MonitorTitle()).
				Style(
					style.Height(24), style.Padding(0, 6), style.Gap(8), style.Align(style.Center),
					style.Radius(design.RadiusRow), style.NoShrink(true), design.Hover,
					style.Background(func() style.Color {
						if p.monitorPopoverOpen.Get() {
							return design.ColorHover
						}
						return style.Transparent
					}),
					style.Hover(style.Background(design.ColorHover)),
				).
				OnClick(func() { p.monitorPopoverOpen.Set(!p.monitorPopoverOpen.Peek()) }).
				Children(func() {
					ui.Row().Style(style.Gap(3), style.Align(style.Center)).Children(func() {
						ui.Text(locales.MonitorCPU()).Style(style.TextColor(design.ColorTextFaint), style.FontSize(design.TextSmall-1), style.FontWeight(600))
						ui.Text(func() string {
							s := stats()
							if s.HasCPU {
								return fmt.Sprintf("%3.0f%%", s.CPUPercent)
							}
							return "—"
						}).Style(
							style.TextColor(func() style.Color { return cpuPercentColor(stats()) }),
							style.FontFeatures("tnum"),
						)
					})
					ui.Show(func() bool { return stats().MemTotalBytes > 0 }, func() {
						ui.Row().Style(style.Gap(3), style.Align(style.Center)).Children(func() {
							ui.Text(locales.MonitorMemory()).Style(style.TextColor(design.ColorTextFaint), style.FontSize(design.TextSmall-1), style.FontWeight(600))
							ui.Text(func() string {
								pct, _ := memStats(stats())
								return fmt.Sprintf("%3.0f%%", pct)
							}).Style(
								style.TextColor(func() style.Color {
									_, col := memStats(stats())
									return col
								}),
								style.FontFeatures("tnum"),
							)
						})
					})
				})

			ui.Show(func() bool {
				s := stats()
				memPct, _ := memStats(s)
				var diskPct float32
				if s.DiskTotalBytes > 0 {
					diskPct = float32(s.DiskUsedBytes) * 100.0 / float32(s.DiskTotalBytes)
				}
				return (s.HasCPU && s.CPUPercent >= 85) || memPct >= 85 || diskPct >= 90
			}, func() {
				ui.ButtonBase().Key(fmt.Sprintf("monitorAIDiag:%d", p.id)).Label(locales.ViewMonitorAIDiag()).
					Tooltip(locales.ViewMonitorAIDiagTip()).
					Style(style.Height(20), style.Padding(0, 6), style.Radius(design.RadiusChip), style.Background(design.ColorDangerSoft), style.NoShrink(true)).
					OnClick(func() {
						a.openAI()
						a.attachAIContext("monitor")
						a.attachAIContext("host")
						a.startAgentRun(locales.ViewMonitorAIDiagQueryTitle(), "当前服务器监控指标出现高负载告警，请结合监控指标与实时进程/磁盘占用排查根因并给出优化建议。", a.ai.attachedContexts, "")
						a.ai.attachedContexts = nil
					}).
					Children(func() {
						ui.Text(locales.ViewMonitorAIDiagShort()).Style(style.FontSize(design.TextSmall-1), style.FontWeight(600), style.TextColor(design.ColorDanger), style.NoWrap(true))
					})
			})

			ui.Popover(anchor, p.monitorPopoverOpen, func(panel ui.Element) {
				ui.Column().Style(style.Width(240), style.Padding(12), style.Gap(8)).Children(func() {
					ui.Text(locales.MonitorTitle()).Style(style.FontWeight(600), style.FontSize(design.TextBody))
					ui.Show(func() bool { return stats().HasCPU }, func() {
						ui.Column().Style(style.Gap(4)).Children(func() {
							monitorMetricRow(locales.MonitorCPU(), func() string {
								return fmt.Sprintf("%.1f%%", stats().CPUPercent)
							}, func() style.Color {
								return cpuPercentColor(stats())
							})
							ui.ProgressBar(func() float64 { return clampRatio(stats().CPUPercent) }).Style(style.Height(3))
						})
					}, func() {
						monitorMetricRow(locales.MonitorCPU(), "—", design.ColorTextFaint)
					})
					monitorMetricRow(locales.MonitorLoad(), func() string {
						s := stats()
						return fmt.Sprintf("%.2f / %.2f", s.Load1, s.Load5)
					}, style.Palette.Text)
					ui.Show(func() bool { return stats().MemTotalBytes > 0 }, func() {
						ui.Column().Style(style.Gap(4)).Children(func() {
							monitorMetricRow(locales.MonitorMemory(), func() string {
								s := stats()
								pct, _ := memStats(s)
								return fmt.Sprintf("%s / %s (%.0f%%)", formatBytes(s.MemUsedBytes), formatBytes(s.MemTotalBytes), pct)
							}, func() style.Color {
								_, col := memStats(stats())
								return col
							})
							ui.ProgressBar(func() float64 {
								pct, _ := memStats(stats())
								return clampRatio(pct)
							}).Style(style.Height(3))
						})
					})
					ui.Show(func() bool { return stats().DiskTotalBytes > 0 }, func() {
						ui.Column().Style(style.Gap(4)).Children(func() {
							diskPct := func() float32 {
								s := stats()
								if s.DiskTotalBytes > 0 {
									return float32(s.DiskUsedBytes) * 100.0 / float32(s.DiskTotalBytes)
								}
								return 0
							}
							monitorMetricRow(locales.MonitorDisk(), func() string {
								s := stats()
								return fmt.Sprintf("%s / %s (%.0f%%)", formatBytes(s.DiskUsedBytes), formatBytes(s.DiskTotalBytes), diskPct())
							}, func() style.Color {
								if diskPct() >= 90 {
									return design.ColorDanger
								}
								return style.Palette.Text
							})
							ui.ProgressBar(func() float64 { return clampRatio(diskPct()) }).Style(style.Height(3))
						})
					})
					monitorMetricRow(locales.MonitorNetUp(), func() string {
						s := stats()
						if s.HasNet {
							return formatRate(s.NetTxBytesPerSec)
						}
						return "—"
					}, func() style.Color {
						if stats().HasNet {
							return style.Palette.Accent
						}
						return design.ColorTextFaint
					})
					monitorMetricRow(locales.MonitorNetDown(), func() string {
						s := stats()
						if s.HasNet {
							return formatRate(s.NetRxBytesPerSec)
						}
						return "—"
					}, func() style.Color {
						if stats().HasNet {
							return style.Palette.Accent
						}
						return design.ColorTextFaint
					})
					ui.Show(func() bool { return stats().LastErr != "" }, func() {
						ui.Text(locales.ViewMonitorRetryWaiting()).Style(style.FontSize(design.TextSmall-1), style.TextColor(design.ColorDanger))
					})
					ui.Show(func() bool { return t.containerBadge.Get() != "" }, func() {
						design.Button(func() string { return locales.TableContainer() + " · " + t.containerBadge.Get() }).Key(fmt.Sprintf("monitorContainers:%d", p.id)).Style(style.Height(26), style.Width(style.Fill)).OnClick(func() {
							p.monitorPopoverOpen.Set(false)
							t.setFocus(p)
							a.openContainers(t)
						})
					})
					design.Button(locales.MonitorDetailOpenBtn()).Key(fmt.Sprintf("monitorDetailOpen:%d", p.id)).
						Style(style.Height(26), style.Width(style.Fill)).
						OnClick(func() {
							p.monitorPopoverOpen.Set(false)
							a.openMonitorDetail(t)
						})
				})
			})
		}
	})
}

func monitorMetricRow[V ui.StringValue, C style.ColorValue](label string, val V, valColor C) {
	ui.Row().Style(style.Align(style.Center)).Children(func() {
		ui.Text(label).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.Grow(1))
		ui.Text(val).Style(style.FontSize(design.TextSmall), style.TextColor(valColor), style.FontWeight(600), style.FontFeatures("tnum"))
	})
}
