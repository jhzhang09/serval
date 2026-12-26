package main

import (
	"fmt"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/plugins/loading"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"runtime"
	"serval/core/hosts"
	"serval/design"
	"serval/locales"
	"slices"
	"strings"
)

// sidebarIconButton 是侧栏底部工具栏的紧凑图标按钮，带 Tooltip、Label 和可选数量角标。
func sidebarIconButton(key, icon, label string, count func() int, fn func()) ui.Element {
	btn := ui.ButtonBase().Key(key).Label(label).
		Style(style.Height(30), style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Gap(3), style.Radius(design.RadiusRow), design.Hover, style.Hover(style.Background(design.ColorHover))).
		OnClick(fn)
	if count == nil {
		return btn.Tooltip(label).Children(func() {
			ui.Icon(design.Icon(icon)).Style(style.FontSize(15), style.TextColor(style.Palette.TextMuted))
		})
	}
	return btn.Tooltip(func() string {
		if n := count(); n > 0 {
			return locales.ViewLabelWithCount(label, n)
		}
		return label
	}).Children(func() {
		ui.Icon(design.Icon(icon)).Style(style.FontSize(15), style.TextColor(style.Palette.TextMuted))
		ui.Show(func() bool { return count() > 0 }, func() {
			ui.Text(func() string { return fmt.Sprint(count()) }).Style(style.FontSize(design.TextSmall-1), style.TextColor(design.ColorTextFaint), style.FontFeatures("tnum"))
		})
	})
}

func (a *app) groupMenu(group string) func(m *ui.Menu) {
	return func(m *ui.Menu) {
		styleGlassMenu(m)
		m.Item(locales.GroupNew()).OnClick(a.openNewGroup)
		m.Item(locales.GroupRename()).OnClick(func() { a.openRenameGroup(group) })
		hasSSH := false
		for _, h := range a.allHostsInGroup(group) {
			if h.EffectiveProtocol() == hosts.ProtocolSSH {
				hasSSH = true
				break
			}
		}
		m.Separator()
		m.Item(locales.BatchExecGroupMenu()).Disabled(!hasSSH).OnClick(func() { a.openBatchExecForGroup(group) })
		m.Separator()
		empty := len(a.allHostsInGroup(group)) == 0
		m.Item(locales.GroupDeleteEmpty()).Disabled(!empty).Danger().OnClick(func() { a.deleteEmptyGroup(group) })
	}
}

func (a *app) groupDialog() {
	a.groupSheet.init()
	title := func() string {
		if a.groupSheet.rename.Get() {
			return locales.GroupRename()
		}
		return locales.GroupNew()
	}
	submit := func() string {
		if a.groupSheet.rename.Get() {
			return locales.Save()
		}
		return locales.GroupCreateTitle()
	}
	a.sheet(a.groupSheet.open, 340, 20, a.groupSheet.reset, func() {
		ui.Column().Style(style.Gap(12)).Children(func() {
			ui.Text(title).Style(style.FontSize(design.TextHeading), style.FontWeight(600))
			ui.Field(locales.GroupNameLabel(), func() {
				in := ui.TextInput(a.groupSheet.name).Placeholder(locales.GroupNamePlaceholder()).
					OnSubmit(a.submitGroupDialog)
				in.Key("groupNameInput").AutoFocus()
			})
			ui.Show(func() bool { return a.groupSheet.err.Get() != "" }, func() {
				ui.Text(a.groupSheet.err).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.Danger))
			})
			ui.Row().Style(style.Gap(8), style.Justify(style.End)).Children(func() {
				design.Button(locales.Cancel()).Key("groupCancel").OnClick(a.groupSheet.reset)
				design.PrimaryButton(submit).Key("groupSubmit").OnClick(a.submitGroupDialog)
			})
		})
	})
}

// sidebar 在筛选时临时展开分组，退出筛选后恢复用户的折叠选择。
func (a *app) sidebar() {
	c := ui.Current()
	filtering := func() bool {
		return strings.TrimSpace(a.hostFilter.Get()) != "" || a.activeTag.Get() != ""
	}
	// 键盘顺序始终使用屏幕上的分组和排序，过滤时才允许回车连接。
	var input *ui.TextInputElement
	findMore := func() {
		query := a.hostFilter.Peek()
		if tag := a.activeTag.Peek(); tag != "" {
			query = strings.TrimSpace(query + " #" + tag)
		}
		a.openPaletteWith(query, paletteAll)
	}
	position := ui.NewSignal(0)
	results := ui.NewMemoFunc(func() []string {
		if !filtering() {
			return nil
		}
		var ids []string
		rows := a.filteredHostsMemo.Get()
		for _, g := range a.groupsMemo.Get() {
			for _, h := range rows[g] {
				ids = append(ids, h.ID)
			}
		}
		return ids
	}, slices.Equal)
	highlight := func() string {
		ids := results.Get()
		if len(ids) == 0 || !input.Focused() {
			return ""
		}
		return ids[clampPaletteIndex(position.Get(), len(ids))]
	}
	move := func(delta int) {
		if n := len(results.Peek()); n > 0 {
			position.Set((clampPaletteIndex(position.Peek(), n) + delta + n) % n)
		}
	}
	clearFilters := func() {
		a.hostFilter.Set("")
		a.activeTag.Set("")
	}
	ui.Watch(func() [2]string { return [2]string{a.hostFilter.Get(), a.activeTag.Get()} }, func(_, _ [2]string) {
		position.Set(0)
		a.sidebarScroll.ScrollTo(0, 0)
	})
	ui.WatchFunc(a.allTagsMemo.Get, func(tags, _ []string) {
		if cur := a.activeTag.Peek(); cur != "" && !slices.Contains(tags, cur) {
			a.activeTag.Set("")
		}
	}, slices.Equal)

	// 侧栏的宽度一步到位（不让终端逐帧改尺寸），内容从左侧滑入、淡入。
	ui.Column().Key("sidebar").Style(style.Width(a.effectiveSidebarWidth), style.NoShrink(true), design.SlideIn(-14)).DragWindow().Children(func() {
		// 背板单独绘制，圆角与边距不改变侧栏宽度和终端列数。
		ui.Box().Style(style.Position(style.Absolute), style.Insets(6, 3, 7, 6), style.ZIndex(-1),
			style.Radius(design.RadiusCard), ui.GradientFill(design.SidebarWash),
			style.BorderWidth(1), style.BorderColor(design.ColorRailEdge),
			style.Shadow(style.BoxShadow{Y: 3, Blur: 12, Spread: -4, Color: design.ColorCardShadow}),
		).PassThrough(true).AccessHidden(true)
		ui.Box().Style(style.Height(func() float32 {
			return max(c.TitleBar().Get().Height, 12)
		}), style.NoShrink(true))

		ui.Column().Style(style.Padding(2, 12, 10, 12)).Children(func() {
			// 搜索框 + 清除按钮 + 快捷键提示 + 顶部“+”新建菜单（添加主机 / 本地终端 / 新建分组）。
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Row().Key("hostFilterRow").Style(style.Height(32), style.Grow(1), style.MinWidth(0), style.Padding(0, 4, 0, 10), style.Gap(4), style.Align(style.Center), style.Radius(design.RadiusRow), style.Background(design.ColorRailControl)).Children(func() {
					ui.Icon(design.Icon("search")).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
					input = ui.TextInput(a.hostFilter).Search().Placeholder(locales.ViewFilterHosts()).OnTextKey(func(k ui.TextKey) bool {
						if k.Mods != 0 {
							return false
						}
						switch k.Key {
						case ui.KeyDown:
							move(1)
						case ui.KeyUp:
							move(-1)
						case ui.KeyEscape:
							if k.Text() != "" || a.activeTag.Peek() != "" {
								clearFilters()
							} else {
								a.focusWorkspace()
							}
						default:
							return false
						}
						return true
					}).OnSubmit(func() {
						if h, ok := a.hostByID(ui.Untrack(highlight)); ok {
							a.open(h)
						}
					})
					input.OnShortcut(chromeShortcut(), ui.KeyK, findMore).
						Label(locales.ViewFilterHosts()).
						Key("hostFilter").
						Style(style.PaddingX(0), style.Grow(1), style.MinWidth(0), style.FontSize(design.TextSmall), style.BorderWidth(0), style.BorderColor(style.Transparent), style.Background(style.Transparent))
					ui.Show(func() bool { return a.hostFilter.Get() != "" }, func() {
						ui.ButtonBase().Key("clearHostFilterInput").Label(locales.ViewClearFilter()).Tooltip(locales.ViewClearFilterText()).
							Style(style.Width(20), style.Height(20), style.Align(style.Center), style.Justify(style.Center), style.Radius(4), style.NoShrink(true), design.Hover, style.Hover(style.Background(design.ColorHover))).
							KeepFocus().OnClick(func() { a.hostFilter.Set(""); input.Focus() }).
							Children(func() {
								ui.Icon(design.Icon("x")).Style(style.FontSize(12), style.TextColor(design.ColorTextFaint))
							})
					})
					ui.ButtonBase().Key("openPalette").Label(locales.ViewSearchHostsAndActions()).
						Style(style.Height(22), style.MinWidth(22), style.Padding(0, 5), style.Align(style.Center), style.Justify(style.Center), style.Radius(6), style.NoShrink(true), design.Hover, style.Hover(style.Background(design.ColorHover))).
						Tooltip(locales.ViewCommandPaletteTip(shortcutText("K"))).
						OnClick(findMore).
						Children(func() {
							if runtime.GOOS == "darwin" {
								ui.Text(shortcutText("K")).Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorTextFaint), style.NoWrap(true))
							} else {
								ui.Icon(design.Icon("command")).Style(style.FontSize(13), style.TextColor(design.ColorTextFaint))
							}
						})
				})
				ui.ButtonBase().Key("sidebarAddMenu").Label(locales.ViewNewMenu()).Tooltip(locales.ViewNewMenuTip()).
					Style(style.Width(30), style.Height(30), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true), design.PrimaryFace).
					PopoverMenuButton(func(m *ui.Menu) {
						styleGlassMenu(m)
						m.Item(locales.AddHost()).OnClick(a.openAdd)
						m.Item(locales.TailscaleDiscoverMenu()).OnClick(a.openTailscale)
						m.Item(locales.LocalTerminal()).OnClick(a.openLocalTerminal)
						if len(a.local.LocalProfiles) > 0 {
							m.Submenu(locales.LocalProfileSubmenu(), a.localProfileMenu)
						}
						m.Separator()
						m.Item(locales.GroupNew()).OnClick(a.openNewGroup)
						m.Item(locales.WorkspaceSaveCurrent()).Disabled(len(a.tabs) == 0).OnClick(a.openSaveCurrentWorkspace)
					}, menuButtonOptions()).
					Children(func() {
						ui.Icon(design.Icon("plus")).Style(style.FontSize(15), style.TextColor(design.ColorActionText))
					})
				ui.Show(func() bool { return len(a.hostsSig.Get()) > 0 }, func() {
					ui.ButtonBase().Key("probeHosts").Label(locales.ViewProbeHosts()).Tooltip(locales.ViewProbeHostsTip()).
						Style(style.Width(30), style.Height(30), style.Align(style.Center), style.Justify(style.Center), style.Radius(design.RadiusRow), style.NoShrink(true), design.Hover, style.Hover(style.Background(design.ColorHover))).
						OnClick(func() { a.probeAllHosts(true) }).
						Children(func() {
							ui.Show(a.isProbingHosts, func() {
								loading.Radar(loading.Options{FrameRate: 30, Size: 15, Color: style.Palette.Accent}).Label(locales.ViewProbingHosts())
							}, func() {
								ui.Icon(design.Icon("radar")).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted))
							})
						})
				})
			})
			ui.Show(func() bool { return len(a.allTagsMemo.Get()) > 0 }, func() {
				ui.ScrollView().Style(style.MaxHeight(58)).Children(func() {
					ui.Row().Key("tagFilterRow").Style(style.Padding(6, design.ScrollGutter, 0, 0), style.Gap(5), style.Wrap(true)).Children(func() {
						ui.For(a.allTagsMemo, func(tg string) string { return tg }, func(tagName string) {
							selected := func() bool { return a.activeTag.Get() == tagName }
							ui.ButtonBase().Key("tagFilter:"+tagName).Label(locales.ViewFilterTag(tagName)).AccessSelected(selected).
								Style(
									style.Height(22), style.Padding(0, 8), style.Radius(design.RadiusChip),
									style.Align(style.Center), design.Hover,
									style.Background(func() style.Color {
										if selected() {
											return style.Palette.Accent.Alpha(0.16)
										}
										return design.ColorChip
									}),
									style.Dynamic(func() style.Attr {
										if selected() {
											return noStyleAttr
										}
										return hoverBgAttr
									}),
								).
								OnClick(func() {
									if a.activeTag.Peek() == tagName {
										a.activeTag.Set("")
									} else {
										a.activeTag.Set(tagName)
									}
								}).
								PopoverMenu(func(m *ui.Menu) {
									styleGlassMenu(m)
									hasSSH := false
									for _, h := range a.hosts {
										if h.EffectiveProtocol() == hosts.ProtocolSSH && slices.Contains(h.Tags, tagName) {
											hasSSH = true
											break
										}
									}
									m.Item(locales.BatchExecTagMenu(tagName)).Disabled(!hasSSH).OnClick(func() {
										a.openBatchExecForTag(tagName)
									})
								}).
								Children(func() {
									ui.Text("#"+tagName).Style(
										style.FontSize(design.TextSmall-1),
										style.TextColor(func() style.Color {
											if selected() {
												return style.Palette.Accent
											}
											return style.Palette.TextMuted
										}),
										style.FontWeight(500), style.SingleLine(true), style.Ellipsis("…"), style.MaxWidth(120),
									)
								})
						})
					})
				})
			})
		})

		ui.Show(filtering, func() {
			ui.Row().Style(style.Margin(0, 14, 6, 14), style.Align(style.Center), style.Gap(4)).Children(func() {
				ui.Text(func() string { return locales.ViewHostCount(len(results.Get())) }).Style(design.TextSmallStyle, design.TextMutedStyle, style.Grow(1)).Tooltip(locales.HostFilterSortHint())
				ui.Show(func() bool { return input.Focused() && len(results.Get()) > 0 }, func() {
					ui.Text(locales.ViewFilterKeysHint()).Style(design.TextSmallStyle, design.TextMutedStyle, style.SingleLine(true), style.MinWidth(0), style.Ellipsis("…"))
				})
				ui.ButtonBase().Key("clearHostFilter").Label(locales.ViewClearBtn()).Tooltip(locales.ViewClearFiltersTip()).KeepFocus().
					Style(style.Height(24), style.PaddingX(4), style.Align(style.Center), style.NoShrink(true)).
					OnClick(clearFilters).Children(func() {
					ui.Text(locales.ViewClearBtn()).Style(design.TextSmallStyle, style.TextColor(style.Palette.Accent), style.FontWeight(600))
				})
			})
		})
		ui.Box().Style(style.Grow(1), style.MinHeight(0), style.Overflow(style.Clip)).Children(func() {
			ui.ScrollView().Key("sidebarHostScroll").Style(style.Width(style.Fill), style.Height(style.Fill)).TrackScroll(a.sidebarScroll).Children(func() {
				ui.Column().Style(style.Padding(0, design.ScrollGutter, 10, 10), style.Gap(12)).Children(func() {
					emptyVault := func() bool {
						return len(a.hostsSig.Get()) == 0 && len(a.customGroupsSig.Get()) == 0
					}
					visibleGroupNames := func() []string {
						isFilt := filtering()
						allGroups := a.groupsMemo.Get()
						filtered := a.filteredHostsMemo.Get()
						custom := a.customGroupsSig.Get()
						out := make([]string, 0, len(allGroups))
						for _, g := range allGroups {
							rows := filtered[g]
							if len(rows) > 0 || (!isFilt && slices.Contains(custom, g)) {
								out = append(out, g)
							}
						}
						return out
					}
					ui.Show(emptyVault, a.sidebarEmpty, func() {
						ui.Show(func() bool { return len(visibleGroupNames()) == 0 }, func() {
							ui.Column().Style(style.Gap(6), style.Padding(6), style.Align(style.Center)).Children(func() {
								ui.Text(locales.ViewNoMatchingHosts()).Style(design.TextSmallStyle, design.TextMutedStyle)
								design.Button(locales.ViewSearchInPalette()).Key("filterSearchAll").Style(style.Height(26), style.PaddingX(8)).OnClick(findMore)
							})
						}, func() {
							ui.For(visibleGroupNames, func(g string) string { return g }, func(group string) {
								rowsFn := func() []hosts.Host { return a.filteredHostsMemo.Get()[group] }
								collapsed := func() bool { return !filtering() && a.collapsedGroups.Has(group) }
								ui.Column().Key("group:" + group).Style(style.Gap(2)).Children(func() {
									groupInsert := ui.NewSignal(false)
									header := ui.ButtonBase().Key("groupToggle:"+group).
										Label(func() string {
											if collapsed() {
												return locales.ViewExpandGroup(group)
											}
											return locales.ViewCollapseGroup(group)
										}).
										Style(style.Height(24), style.Padding(0, 6), style.Gap(4), style.Justify(style.Start), style.Align(style.Center), style.Radius(design.RadiusRow), design.Hover, style.Hover(style.Background(design.ColorHover))).
										PopoverMenu(a.groupMenu(group)).
										Disabled(filtering).OnClick(func() { a.toggleGroup(group) }).
										OnDragOver(func(_ hostDrag, over bool) {
											if !over || filtering() {
												groupInsert.Set(false)
												return
											}
											groupInsert.Set(true)
										}).
										OnDrop(func(dropped hostDrag, _ ui.Point) {
											groupInsert.Set(false)
											if filtering() {
												return
											}
											if err := a.moveHostOrder(dropped.ID, "", group); err != nil {
												a.notice.Set(locales.ViewMoveGroupFailed() + err.Error())
											}
										})
									header.Children(func() {
										ui.Show(collapsed, func() {
											ui.Icon(design.Icon("chevron-right")).Style(style.FontSize(12), style.TextColor(design.ColorTextFaint), style.NoShrink(true))
										}, func() {
											ui.Icon(design.Icon("chevron-down")).Style(style.FontSize(12), style.TextColor(design.ColorTextFaint), style.NoShrink(true))
										})
										ui.Text(group).Style(style.FontSize(design.TextSmall), style.FontWeight(500), style.TextColor(design.ColorTextFaint), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).TooltipTruncated()
										ui.Show(func() bool {
											if !collapsed() {
												return false
											}
											_ = a.tabsSig.Get()
											return slices.ContainsFunc(rowsFn(), func(h hosts.Host) bool {
												return a.hasTabForHost(h.ID)
											})
										}, func() {
											ui.Box().Style(style.Width(5), style.Height(5), style.Radius(3), style.Background(design.ColorLive), style.NoShrink(true))
										})
										ui.Show(func() bool { return collapsed() && len(rowsFn()) > 0 }, func() {
											ui.Text(func() string { return fmt.Sprint(len(rowsFn())) }).Style(style.FontSize(design.TextSmall-1), style.TextColor(design.ColorTextFaint), style.FontFeatures("tnum"), style.NoShrink(true))
										})
										ui.Show(groupInsert, func() {
											ui.Box().Style(style.Position(style.Absolute), style.Bottom(0), style.Left(4), style.Right(4), style.Height(2), style.Radius(1), style.Background(style.Palette.Accent)).PassThrough(true).AccessHidden(true)
										})
									})
									ui.Show(func() bool { return !collapsed() }, func() {
										ui.For(rowsFn, func(h hosts.Host) string { return h.ID }, func(h hosts.Host) { a.hostRow(h, highlight) })
										ui.Show(func() bool { return !filtering() && len(rowsFn()) > 0 }, func() {
											endInsert := ui.NewSignal(false)
											ui.Box().Key("groupEnd:"+group).Style(style.Height(8), style.NoShrink(true)).
												OnDragOver(func(dragged hostDrag, over bool) {
													rows := rowsFn()
													if !over || filtering() || len(rows) == 0 || dragged.ID == rows[len(rows)-1].ID {
														endInsert.Set(false)
														return
													}
													endInsert.Set(true)
												}).
												OnDrop(func(dropped hostDrag, _ ui.Point) {
													endInsert.Set(false)
													rows := rowsFn()
													if filtering() || len(rows) == 0 || dropped.ID == rows[len(rows)-1].ID {
														return
													}
													if err := a.moveHostOrder(dropped.ID, "", group); err != nil {
														a.notice.Set(locales.ViewReorderHostsFailed() + err.Error())
													}
												}).
												Children(func() {
													ui.Show(endInsert, func() {
														ui.Box().Style(style.Position(style.Absolute), style.Top(2), style.Left(8), style.Right(8), style.Height(2), style.Radius(1), style.Background(style.Palette.Accent)).PassThrough(true).AccessHidden(true)
													})
												})
										})
									})
								})
							})
						})
					})
				})
			})
			ui.Show(func() bool { return a.sidebarScroll.Y() > 2 }, func() {
				ui.Box().Style(style.Position(style.Absolute), style.Top(0), style.Left(6), style.Right(3), style.Height(16)).PassThrough(true).AccessHidden(true).
					Material(glass.ScrollEdge{Background: design.SidebarWash.Stops[0].Color})
			})
			ui.Show(func() bool { return a.sidebarScroll.MaxY() > 0 && a.sidebarScroll.Y() < a.sidebarScroll.MaxY()-2 }, func() {
				ui.Box().Style(style.Position(style.Absolute), style.Bottom(0), style.Left(6), style.Right(3), style.Height(16)).PassThrough(true).AccessHidden(true).
					Material(glass.ScrollEdge{Bottom: true, Background: design.SidebarWash.Stops[2].Color})
			})
		})

		ui.Column().Style(style.Padding(6, 12, 14, 13), style.Gap(4)).Children(func() {
			noticeBanner("hostsError", "dismissHostsError", locales.ViewDismissSystemError(), a.hostsError, func() { a.hostsError.Set("") })
			noticeBanner("notice", "dismissNotice", locales.ViewDismissNotice(), a.notice, func() { a.notice.Set("") })
			a.syncStatus()
			ui.Row().Key("sidebarToolbar").Style(style.Gap(2), style.Padding(3), style.Radius(design.RadiusCard), style.Background(design.ColorRailControl), style.Align(style.Center)).Children(func() {
				sidebarIconButton("openKeys", "key-round", locales.ViewKeys(), func() int { return len(a.keysSig.Get()) }, a.openKeys)
				sidebarIconButton("openIdentities", "user-round", locales.Identity(), func() int { return len(a.identitiesSig.Get()) }, a.openIdentities)
				sidebarIconButton("openProxies", "globe", locales.Proxy(), func() int { return len(a.proxiesSig.Get()) }, a.openProxies)
				sidebarIconButton("openForwards", "arrow-left-right", locales.PortForward(), func() int { return len(a.forwardsSig.Get()) }, a.openForwards).
					Tooltip(func() string {
						_ = a.forwardRev.Get()
						if len(a.tunnels) > 0 {
							return locales.ViewForwardsRunningTooltip(locales.PortForward(), len(a.tunnels))
						}
						if n := len(a.forwardsSig.Get()); n > 0 {
							return locales.ViewLabelWithCount(locales.PortForward(), n)
						}
						return locales.PortForward()
					}).
					Children(func() {
						ui.Show(func() bool {
							_ = a.forwardRev.Get()
							return len(a.tunnels) > 0
						}, func() {
							ui.Box().Style(style.Width(5), style.Height(5), style.Radius(3), style.Background(design.ColorLive), style.NoShrink(true))
						})
					})
				sidebarIconButton("openSnippets", "code", locales.ViewSnippetsShort(), func() int { return len(a.snippetsSig.Get()) }, a.openSnippets).
					Tooltip(func() string {
						if n := len(a.snippetsSig.Get()); n > 0 {
							return locales.ViewSnippetsCount(n)
						}
						return locales.SnippetTitle()
					})
				sidebarIconButton("openWorkspaces", "columns-2", locales.WorkspaceShort(), func() int { return len(a.workspacesSig.Get()) }, a.openWorkspaces).
					Tooltip(func() string {
						if n := len(a.workspacesSig.Get()); n > 0 {
							return locales.ViewLabelWithCount(locales.WorkspaceTitle(), n)
						}
						return locales.WorkspaceTitle()
					})
				sidebarIconButton("openSettings", "settings", locales.Settings(), nil, a.openSettings).
					Tooltip(locales.UiLabelWithShortcut(locales.Settings(), shortcutText(",")))
			})
		})
	})
}

func (a *app) sidebarResizeHandle() {
	// 放在侧栏最右侧 6px 范围内，紧邻内容区左缘而不伸进内容区，避免后续列遮挡命中区域。
	verticalResizeHandle(resizeHandleConfig{
		key:          "sidebarResize",
		label:        locales.ViewResizeSidebar(),
		width:        6,
		margin:       style.Margin(0, 0, 0, -6),
		justify:      style.End,
		lineWidth:    1.5,
		lineMarginV:  12,
		defaultWidth: 240,
		minWidth:     200,
		maxWidth:     func() float32 { return 360 },
		step:         16,
		getWidth:     a.effectiveSidebarWidth,
		setWidth:     func(w float32) { a.sidebarWidth.Set(w) },
		onCommit: func() {
			if a.devicePath != "" {
				next := a.local
				next.SidebarWidth = a.sidebarWidth.Peek()
				_ = a.saveLocal(next)
			}
		},
	})
}

// syncStatus 在侧栏底部放一个不占终端宽度的状态。没开同步时不显示。
func (a *app) syncStatus() {
	show := func() bool {
		_ = a.syncRev.Get()
		return a.syncConfigured() || a.syncErr != "" || a.syncing
	}
	statusState := func() (mode int, caption, tip, icon string) {
		_ = a.syncRev.Get()
		switch {
		case a.syncing:
			return 1, locales.ViewSyncing(), locales.ViewSyncingDesc(), "refresh-cw"
		case a.syncErr != "":
			return 2, locales.ViewSyncFailed(), a.syncErr, "cloud-off"
		case !a.lastSync.IsZero():
			return 3, locales.ViewSyncOK(), locales.ViewLastSynced(formatSyncTime(a.lastSync)), "cloud"
		default:
			return 0, locales.ViewSyncPending(), locales.ViewSyncPendingDesc(), "cloud"
		}
	}
	ui.Show(show, func() {
		ui.ButtonBase().Key("syncStatus").Label(locales.ViewSyncStatus()).
			Tooltip(func() string {
				_, _, tip, _ := statusState()
				return tip
			}).
			Style(
				style.Height(28), style.Padding(0, 8), style.Gap(8),
				style.Justify(style.Start), style.Align(style.Center),
				style.Radius(design.RadiusRow), design.Hover,
				style.Hover(style.Background(design.ColorHover)),
			).
			OnClick(func() {
				if !a.settingsPanel.open.Peek() {
					a.openSettingsAt(settingsTabSync, false)
				} else {
					a.switchSettingsTab(settingsTabSync)
				}
			}).
			Children(func() {
				color := func() style.Color {
					mode, _, _, _ := statusState()
					if mode == 2 {
						return design.ColorDanger
					}
					return style.Palette.TextMuted
				}
				ui.Show(func() bool {
					mode, _, _, _ := statusState()
					return mode == 1
				}, func() {
					loading.Arc(loading.Options{FrameRate: 30, Size: 13, Color: style.Palette.Accent}).Label(locales.ViewSyncing()).Style(style.NoShrink(true))
				}, func() {
					ui.DynamicOn(func() string {
						_, _, _, ic := statusState()
						return ic
					}, func(ic string) {
						ui.Icon(design.Icon(ic)).Style(style.FontSize(13), style.TextColor(color))
					})
				})
				ui.Text(func() string {
					_, caption, _, _ := statusState()
					return caption
				}).Style(style.FontSize(design.TextSmall), style.TextColor(color), style.SingleLine(true))
			})
	})
}

func (a *app) sidebarEmpty() {
	ui.Column().Style(style.Padding(10, 10), style.Gap(6)).Children(func() {
		ui.Text(locales.ViewNoHosts()).Style(style.FontWeight(600))
		ui.Text(locales.ViewNoHostsHint()).
			Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
		ui.Show(func() bool {
			return !a.vaultLocked.Get() && a.vault != nil && a.vault.Empty()
		}, func() {
			design.Button(locales.ViewRestoreFromSync()).Key("restoreOpen").OnClick(a.openRestore)
		})
	})
}

func hostTooltip(h hosts.Host, health hostHealth) string {
	proto := "SSH"
	switch h.EffectiveProtocol() {
	case hosts.ProtocolTelnet:
		proto = "Telnet"
	case hosts.ProtocolSerial:
		proto = locales.ProtoSerial()
	}
	parts := []string{fmt.Sprintf("%s · %s", proto, h.Target())}
	if h.Distro != "" {
		parts = append(parts, locales.ViewTooltipOS(h.Distro))
	}
	if jumps := hosts.SplitJumps(h.ProxyJump); len(jumps) > 0 {
		parts = append(parts, locales.ViewTooltipJump(strings.Join(jumps, " → ")))
	}
	if len(h.Tags) > 0 {
		parts = append(parts, locales.ViewTooltipTags(strings.Join(h.Tags, ", ")))
	}
	switch health.state {
	case probeChecking:
		parts = append(parts, locales.ViewProbeChecking())
	case probeOK:
		if health.latency > 0 {
			parts = append(parts, locales.ViewProbeReachableLatency(formatLatency(health.latency)))
		} else {
			parts = append(parts, locales.ViewProbeReachable())
		}
	case probeFail:
		if health.err != "" {
			parts = append(parts, locales.ViewProbeUnreachableErr(health.err))
		} else {
			parts = append(parts, locales.ViewProbeUnreachable())
		}
	}
	if h.Production {
		parts = append(parts, locales.ViewProduction())
	}
	return strings.Join(parts, "\n")
}

func (a *app) hostRow(h hosts.Host, highlight func() string) {
	selected := func() bool {
		cur := a.activeTabMemo.Get()
		return cur != nil && cur.hostSig.Get().ID == h.ID
	}
	connected := func() bool {
		_ = a.tabsSig.Get()
		return a.hasTabForHost(h.ID)
	}
	busy := func() bool {
		_ = a.connectingKeys.Get()
		return a.isHostConnecting(h.ID)
	}
	healthSig := a.healthSig(h.ID)
	menu := a.hostMenu(h)
	filtering := func() bool {
		return strings.TrimSpace(a.hostFilter.Get()) != "" || a.activeTag.Get() != ""
	}

	insertPos := ui.NewSignal(0) // -1: 上方插入，1: 下方插入，0: 不显示
	// 外层负责背景、悬停和选中高亮，里面并排放主机按钮和“更多”按钮。
	// 两个按钮不能嵌套：嵌在按钮里的按钮，读屏软件和键盘都找不到。
	line := ui.Row().Key("line:"+h.ID).Group().
		Style(
			style.Align(style.Center), style.Padding(0, 6, 0, 0),
			style.Radius(design.RadiusRow), design.Hover,
			style.Hover(style.Background(design.ColorHover)),
		).
		OnDragOver(func(dragged hostDrag, over bool) {
			if !over || filtering() || dragged.ID == h.ID {
				insertPos.Set(0)
				return
			}
			if dHost, ok := a.hostByID(dragged.ID); ok && dHost.Group == h.Group {
				groupList := a.allHostsInGroup(h.Group)
				fromIdx := slices.IndexFunc(groupList, func(x hosts.Host) bool { return x.ID == dragged.ID })
				toIdx := slices.IndexFunc(groupList, func(x hosts.Host) bool { return x.ID == h.ID })
				if fromIdx >= 0 && toIdx >= 0 && fromIdx < toIdx {
					insertPos.Set(1)
					return
				}
			}
			insertPos.Set(-1)
		}).
		OnDrop(func(dropped hostDrag, _ ui.Point) {
			insertPos.Set(0)
			if filtering() || dropped.ID == h.ID {
				return
			}
			if err := a.moveHostOrder(dropped.ID, h.ID, h.Group); err != nil {
				a.notice.Set(locales.ViewReorderHostsFailed() + err.Error())
			}
		})

	keyboardSelected := func() bool { return highlight() == h.ID }
	line.Style(style.When(keyboardSelected, style.Background(design.ColorRailControl)))
	ui.Watch(keyboardSelected, func(on, _ bool) {
		if on {
			line.ScrollIntoView(ui.ScrollIntoViewOptions{NearestContainer: true})
		}
	})
	line.Children(func() {
		ui.Show(func() bool { return insertPos.Get() < 0 }, func() {
			ui.Box().Style(style.Position(style.Absolute), style.Top(0), style.Left(8), style.Right(8), style.Height(2), style.Radius(1), style.Background(style.Palette.Accent)).PassThrough(true).AccessHidden(true)
		})
		ui.Show(func() bool { return insertPos.Get() > 0 }, func() {
			ui.Box().Style(style.Position(style.Absolute), style.Bottom(0), style.Left(8), style.Right(8), style.Height(2), style.Radius(1), style.Background(style.Palette.Accent)).PassThrough(true).AccessHidden(true)
		})
		ui.Show(selected, func() {
			selectionPill("hosts", design.ColorSelected, true)
		})

		ui.DynamicOn(filtering, func(isFiltering bool) {
			row := ui.ButtonBase().Key("host:"+h.ID).Label(h.Name).AccessSelected(keyboardSelected).
				Tooltip(func() string {
					_ = a.identitiesSig.Get()
					return hostTooltip(a.effectiveHost(h), healthSig.Get())
				}).
				Description(func() string {
					if busy() {
						return locales.ViewConnecting()
					}
					return ""
				}).
				Style(style.Grow(1), style.MinWidth(0), style.Padding(6, 4, 6, 10), style.Gap(10), style.Justify(style.Start), style.Align(style.Center)).
				OnClick(func() { a.clickHost(h) }).
				OnPointer(func(ev ui.PointerEvent) {
					if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks >= 2 {
						a.doubleClickHost(h)
					}
				}).
				PopoverMenu(menu)
			if !isFiltering {
				row.Drag(hostDrag{ID: h.ID}).DragStartDistance(6)
			}
			row.Children(func() {
				ui.Show(busy, func() {
					// 连接中斑纹明显呼吸，代替转圈图标：状态就落在这台主机自己的标识上。
					breathe := ui.Keyframes(design.Breathe, design.BreatheOptions)
					design.DistroCoatView(h.ID, h.Distro, h.Production, 26).Style(ui.LiveOpacity(breathe))
				}, func() {
					ui.Show(func() bool {
						return !connected() && healthSig.Get().state == probeFail
					}, func() {
						// 离线斑纹本身已置灰，保持不透明，避免混入侧栏的蓝色。
						design.DistroCoatViewMuted(h.ID, h.Distro, h.Production, 26)
					}, func() {
						design.DistroCoatView(h.ID, h.Distro, h.Production, 26)
					})
				})
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
					ui.Text(h.Name).Style(style.FontWeight(500), style.SingleLine(true), style.Ellipsis("…"))
					subFn := func() string {
						_ = a.identitiesSig.Get()
						if jumps := hosts.SplitJumps(h.ProxyJump); len(jumps) > 0 {
							// 经跳板机的主机显示途经路线：连不上时，用户第一眼就知道该先查哪一台。
							return locales.ViewVia(strings.Join(jumps, " → "))
						}
						return a.effectiveHost(h).Target()
					}
					ui.Text(subFn).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"))
					if len(h.Tags) > 0 {
						ui.Row().Style(style.Gap(4), style.Padding(2, 0, 0, 0), style.Wrap(true)).Children(func() {
							shown := min(len(h.Tags), 3)
							for _, tg := range h.Tags[:shown] {
								ui.Row().Style(style.Height(16), style.Padding(0, 5), style.Radius(design.RadiusChip), style.Background(design.ColorChip), style.Align(style.Center)).Children(func() {
									ui.Text("#"+tg).Style(style.FontSize(design.TextSmall-2), style.TextColor(design.ColorTextFaint), style.SingleLine(true), style.Ellipsis("…"), style.MaxWidth(120))
								})
							}
							if len(h.Tags) > 3 {
								ui.Textf("+%d", len(h.Tags)-3).Style(style.FontSize(design.TextSmall-2), style.TextColor(design.ColorTextFaint), style.NoWrap(true))
							}
						})
					}
				})
				// 右侧绿点仅表示当前主机已打开会话，不与连通性探测结果复用，避免误判“已连接”。
				ui.Show(connected, func() {
					tip := func() string {
						_ = a.tabsSig.Get()
						res := locales.ViewConnected()
						if cur := a.activeTabMemo.Get(); cur != nil && cur.hostSig.Get().ID == h.ID {
							if lat := cur.latencySig.Get(); lat > 0 {
								return res + " · " + formatLatency(lat)
							}
						}
						for _, tb := range a.tabsSig.Get() {
							if tb.hostSig.Get().ID == h.ID {
								if lat := tb.latencySig.Get(); lat > 0 {
									return res + " · " + formatLatency(lat)
								}
							}
						}
						return res
					}
					ui.Box().Style(style.Width(7), style.Height(7), style.Radius(4), style.Background(design.ColorLive), style.NoShrink(true)).Label(locales.ViewConnected()).Tooltip(tip)
				})
			})
		})

		// “更多”按钮只在悬停、聚焦或选中时显示，打开和右键相同的菜单：
		// 不知道可以右键的人也能找到编辑和删除。键盘用户在行上按菜单键或 Shift+F10。
		ui.ButtonBase().Key("more:"+h.ID).Label(locales.MoreActions()).Tooltip(locales.MoreActions()).
			Style(
				style.Width(24), style.Height(24),
				style.Align(style.Center), style.Justify(style.Center),
				style.Radius(6), style.NoShrink(true), design.Hover,
				style.Opacity(func() float32 {
					if selected() {
						return 1
					}
					return 0
				}),
				style.GroupHover(style.Opacity(1)),
				style.FocusVisible(style.Opacity(1)),
				style.Hover(style.Background(design.ColorHover)),
			).
			PopoverMenuButton(menu, menuButtonOptions()).
			Children(func() {
				ui.Icon(design.Icon("ellipsis")).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted))
			})
	})
}
