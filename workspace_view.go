package main

import (
	"fmt"
	"slices"
	"strings"

	"serval/core/hosts"
	"serval/design"
	"serval/locales"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func workspacePresetLabel(kind string) string {
	switch kind {
	case hosts.PresetHSplit:
		return locales.WorkspacePresetHSplit()
	case hosts.PresetVSplit:
		return locales.WorkspacePresetVSplit()
	case hosts.PresetGrid2x2:
		return locales.WorkspacePresetGrid2x2()
	case hosts.PresetCustom:
		return locales.WorkspacePresetCustom()
	default:
		return locales.WorkspacePresetSingle()
	}
}

func workspacePresetChoices() ([]string, []string) {
	kinds := []string{hosts.PresetSingle, hosts.PresetHSplit, hosts.PresetVSplit, hosts.PresetGrid2x2}
	labels := make([]string, len(kinds))
	for i, k := range kinds {
		labels[i] = workspacePresetLabel(k)
	}
	return kinds, labels
}

// workspacesDialog 渲染工作区管理浮层、删除确认与替换当前窗口确认。
func (a *app) workspacesDialog() {
	p := &a.workspacePanel
	a.sheet(p.open, 560, 22, p.resetDialogFields, func() {
		ui.DynamicOn(p.editing.Get, func(editing bool) {
			if editing {
				a.workspaceEditPage()
				return
			}
			a.workspaceListPage()
		})
	})
	a.workspaceDeleteDialog()
	a.workspaceReplaceDialog()
}

func (a *app) workspaceSummaryText(w hosts.Workspace) string {
	names, missing := a.workspaceHostNames(w)
	base := locales.WorkspaceSummary(len(w.Tabs), w.TotalPanes())
	if len(names) > 0 {
		base += " · " + strings.Join(names, ", ")
	}
	if missing > 0 {
		base += " · " + locales.WorkspaceMissingCount(missing)
	}
	return base
}

func (a *app) workspaceListPage() {
	p := &a.workspacePanel
	filteredMemo := ui.NewMemoFunc(func() []hosts.Workspace {
		_ = a.workspacesSig.Get()
		_ = a.hostsSig.Get()
		q := strings.ToLower(strings.TrimSpace(p.filter.Get()))
		ordered := a.sortedWorkspaces()
		if q == "" {
			return ordered
		}
		var out []hosts.Workspace
		for _, w := range ordered {
			names, _ := a.workspaceHostNames(w)
			hay := strings.ToLower(w.Name + " " + w.Description + " " + strings.Join(names, " "))
			if strings.Contains(hay, q) {
				out = append(out, w)
			}
		}
		return out
	}, nil)

	listSheet(listSheetConfig{
		icon:  "columns-2",
		title: locales.WorkspaceTitle(),
		headerActions: func() {
			ui.Show(func() bool { return len(a.tabsSig.Get()) > 0 }, func() {
				design.Button(locales.WorkspaceSaveCurrent()).Key("workspaceSaveCurrent").OnClick(a.openSaveCurrentWorkspace)
			})
		},
		addKey:     "workspaceAdd",
		addLabel:   locales.WorkspaceNew(),
		onAdd:      a.startAddWorkspace,
		empty:      func() bool { return len(a.workspacesSig.Get()) == 0 },
		emptyTitle: locales.WorkspaceEmptyTitle(),
		emptyBody:  locales.WorkspaceEmptyBody(),
		topContent: func() {
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				input := filterInput(p.filter).Placeholder(locales.WorkspaceSearchPlaceholder())
				input.Key("workspaceFilter").Label(locales.WorkspaceSearchLabel()).Style(style.Grow(1))
				ui.Show(func() bool { return p.filter.Get() != "" }, func() {
					design.Button(locales.WorkspaceClearFilter()).Key("workspaceFilterClear").Style(style.Height(28)).KeepFocus().OnClick(func() {
						p.filter.Set("")
						input.Focus()
					})
				})
			})
			ui.Show(func() bool { return len(filteredMemo.Get()) == 0 }, func() {
				ui.Text(locales.WorkspaceNoMatches()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.Padding(12, 4))
			})
		},
		scrollKey: "workspacesListScroll",
		maxHCap:   340,
		renderRows: func() {
			ui.For(filteredMemo, func(w hosts.Workspace) string { return w.ID }, func(w hosts.Workspace) {
				a.workspaceRow(w)
			})
		},
		errText:    p.err,
		closeKey:   "workspaceClose",
		closeLabel: locales.Done(),
		onClose:    p.reset,
	})
}

func (a *app) workspaceRow(w hosts.Workspace) {
	menu := func(m *ui.Menu) {
		styleGlassMenu(m)
		m.Item(locales.WorkspaceOpenAppend()).OnClick(func() { a.launchWorkspace(w, false) })
		m.Item(locales.WorkspaceOpenReplace()).OnClick(func() { a.requestReplaceWorkspace(w) })
		m.Separator()
		m.Item(locales.Edit()).OnClick(func() { a.editWorkspace(w) })
		m.Item(locales.Delete()).Danger().OnClick(func() {
			cp := w.Clone()
			a.workspacePanel.deleting.Set(&cp)
		})
	}
	subFn := func() string {
		_ = a.hostsSig.Get()
		return a.workspaceSummaryText(w)
	}
	// 外层容器并排放置行主按钮与行尾操作按钮，避免按钮嵌套。
	ui.Row().Key("workspaceline:"+w.ID).Style(
		style.Align(style.Center), style.Gap(6), style.Radius(design.RadiusRow),
		design.Hover, style.Hover(style.Background(design.ColorHover)),
	).Children(func() {
		ui.ButtonBase().Key("workspace:"+w.ID).Label(w.Name).
			Style(style.Grow(1), style.MinWidth(0), style.Padding(8, 10), style.Gap(10), style.Justify(style.Start), style.Align(style.Center)).
			Children(func() {
				ui.Icon(design.Icon("columns-2")).Style(style.FontSize(16), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
					ui.Row().Style(style.Gap(6), style.Align(style.Center), style.MinWidth(0)).Children(func() {
						ui.Text(w.Name).Style(style.FontWeight(500), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0))
						if w.AutoMonitor {
							chip(locales.WorkspaceAutoMonitorBadge(), style.Palette.Accent, style.Palette.Accent.Alpha(0.12))
						}
					})
					ui.Text(subFn).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"))
					if w.Description != "" {
						ui.Text(w.Description).Style(style.FontSize(design.TextSmall-0.5), style.TextColor(design.ColorTextFaint), style.SingleLine(true), style.Ellipsis("…"))
					}
				})
			}).OnClick(func() { a.editWorkspace(w) }).PopoverMenu(menu)
		design.Button(locales.WorkspaceOpen()).Key("workspaceOpenRow:" + w.ID).Label(locales.WorkspaceOpenLabel(w.Name)).
			Tooltip(locales.WorkspaceOpenAppend()).
			OnClick(func() { a.launchWorkspace(w, false) })
		ui.ButtonBase().Key("workspaceMore:"+w.ID).Label(locales.WorkspaceMoreLabel(w.Name)).Tooltip(locales.MoreActions()).
			Style(
				style.Width(28), style.Height(28),
				style.Align(style.Center), style.Justify(style.Center),
				style.Radius(6), style.NoShrink(true),
				design.Hover, style.Hover(style.Background(design.ColorHover)),
			).
			PopoverMenuButton(menu, menuButtonOptions()).
			Children(func() {
				ui.Icon(design.Icon("ellipsis")).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted))
			})
	})
}

func (a *app) workspaceEditPage() {
	p := &a.workspacePanel
	size := ui.Current().Size()
	maxBodyH := func() float32 {
		return max(min(size.Get().Height-220, 440), 140)
	}
	title := func() string {
		if p.id.Get() != "" {
			return locales.WorkspaceEditTitle()
		}
		return locales.WorkspaceNew()
	}

	presetKinds, presetLabels := workspacePresetChoices()
	initPresetLabel := workspacePresetLabel(p.addPreset.Peek())
	if idx := slices.Index(presetKinds, p.addPreset.Peek()); idx >= 0 {
		initPresetLabel = presetLabels[idx]
	}
	presetLabelSig := ui.NewSignal(initPresetLabel)

	targetOptsFn := func(track bool) ([]string, []string) {
		var hs []hosts.Host
		if track {
			hs = a.hostsSig.Get()
		} else {
			hs = a.hostsSig.Peek()
		}
		ids := make([]string, 0, len(hs)+1)
		labels := make([]string, 0, len(hs)+1)
		for _, h := range hs {
			ids = append(ids, h.ID)
			labels = append(labels, h.Name+" ("+a.effectiveHost(h).Target()+")")
		}
		ids = append(ids, workspaceLocalTarget)
		labels = append(labels, locales.LocalTerminal())
		return ids, labels
	}
	initTargetLabel := ""
	initIDs, initLabels := targetOptsFn(false)
	if i := slices.Index(initIDs, p.addTarget.Peek()); i >= 0 {
		initTargetLabel = initLabels[i]
	} else if len(initLabels) > 0 {
		initTargetLabel = initLabels[0]
	}
	targetLabelSig := ui.NewSignal(initTargetLabel)

	ui.Column().Style(style.Gap(14)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
			panelTitle("columns-2", title)
			ui.Spacer()
			ui.Show(func() bool { return len(a.tabsSig.Get()) > 0 }, func() {
				design.Button(locales.WorkspaceRecapture()).Key("workspaceRecapture").OnClick(a.recaptureCurrentIntoForm)
			})
		})

		panelScroll().Key("workspaceEditScroll").Style(style.MaxHeight(maxBodyH)).Children(func() {
			ui.Column().Style(style.Gap(12), style.Padding(0, 0, 4, 0)).Children(func() {
				ui.Column().Style(design.ConfigGroup, style.Padding(12), style.Gap(10)).Children(func() {
					ui.Form(func() {
						ui.Field(locales.WorkspaceNameLabel(), func() {
							in := ui.TextInput(p.name).Placeholder(locales.WorkspaceNamePlaceholder()).OnSubmit(a.saveWorkspace)
							in.Key("workspaceName").AutoFocus()
						})
						ui.Field(locales.WorkspaceDescLabel(), func() {
							ui.TextInput(p.description).Placeholder(locales.WorkspaceDescPlaceholder()).Key("workspaceDesc")
						})
					}).Style(style.Gap(10))
					ui.Checkbox(p.autoMonitor, locales.WorkspaceAutoMonitorLabel()).Key("workspaceAutoMonitor")
				})

				ui.Show(func() bool { return p.skippedTemp.Get() > 0 }, func() {
					ui.Row().Style(style.Padding(8, 10), style.Gap(6), style.Align(style.Center), style.Radius(design.RadiusRow), style.Background(style.Palette.Accent.Alpha(0.10))).Children(func() {
						ui.Icon(design.Icon("info")).Style(style.FontSize(13), style.TextColor(style.Palette.Accent), style.NoShrink(true))
						ui.Text(func() string { return locales.WorkspaceSkippedTempHint(p.skippedTemp.Get()) }).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.Text), style.Grow(1), style.MinWidth(0))
					})
				})

				ui.Column().Style(design.ConfigGroup, style.Padding(12), style.Gap(8)).Children(func() {
					ui.Row().Style(style.Align(style.Center)).Children(func() {
						ui.Text(locales.WorkspaceTabsSection()).Style(style.FontWeight(600), style.FontSize(design.TextSmall))
						ui.Spacer()
						ui.Text(func() string {
							tabs := p.tabs.Get()
							panes := 0
							for _, wt := range tabs {
								panes += wt.Root.Leaves()
							}
							return locales.WorkspaceSummary(len(tabs), panes)
						}).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
					})

					ui.DynamicOn(p.tabsRev.Get, func(_ int) {
						tabs := p.tabs.Peek()
						if len(tabs) == 0 {
							ui.Text(locales.WorkspaceTabsEmptyHint()).Style(design.TextMutedStyle, design.TextSmallStyle, style.Padding(4, 0))
							return
						}
						ui.Column().Style(style.Gap(4)).Children(func() {
							for idx, wt := range tabs {
								rowIdx := idx
								rowTab := wt
								a.workspaceFormTabRow(rowIdx, len(tabs), rowTab)
							}
						})
					})

					ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Padding(4, 0, 0, 0)).Children(func() {
						targetLabelsFn := func() []string {
							_, labels := targetOptsFn(true)
							return labels
						}
						ui.Select(targetLabelSig, targetLabelsFn).Key("workspaceAddTarget").Style(style.Grow(1), style.MinWidth(0)).OnChange(func() {
							ids, labels := targetOptsFn(false)
							if i := slices.Index(labels, targetLabelSig.Peek()); i >= 0 {
								p.addTarget.Set(ids[i])
							}
						})
						ui.Select(presetLabelSig, presetLabels).Key("workspaceAddPreset").Style(style.Width(132), style.NoShrink(true)).OnChange(func() {
							if i := slices.Index(presetLabels, presetLabelSig.Peek()); i >= 0 {
								p.addPreset.Set(presetKinds[i])
							}
						})
						design.Button(locales.WorkspaceAddTab()).Key("workspaceAddTab").Style(style.NoShrink(true)).OnClick(a.addWorkspaceFormTab)
					})
				})
			})
		})

		ui.Show(func() bool { return p.err.Get() != "" }, func() {
			ui.Text(p.err).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.Danger))
		})
		ui.Row().Style(style.Gap(8), style.Justify(style.End)).Children(func() {
			design.Button(locales.Cancel()).Key("workspaceCancel").OnClick(func() {
				p.editing.Set(false)
				p.err.Set("")
			})
			design.PrimaryButton(locales.WorkspaceSave()).Key("workspaceSubmit").OnClick(a.saveWorkspace)
		})
	})
}

func (a *app) workspaceFormTabRow(idx, total int, wt hosts.WorkspaceTab) {
	label := locales.LocalTerminal()
	missing := false
	if !wt.Local {
		if h, ok := a.hostByID(wt.HostID); ok {
			label = h.Name
		} else {
			label = locales.WorkspaceHostDeletedLabel(wt.HostID)
			missing = true
		}
	}
	kind := hosts.WorkspacePanePresetKind(wt.Root)
	paneSummary := workspacePresetLabel(kind)
	if kind == hosts.PresetCustom {
		paneSummary = locales.WorkspaceCustomPaneCount(wt.Root.Leaves())
	}
	ui.Row().Key(fmt.Sprintf("workspaceTabRow:%d", idx)).Style(
		style.Align(style.Center), style.Gap(6), style.Padding(6, 8),
		style.Radius(design.RadiusRow), style.Background(design.ColorRailControl),
	).Children(func() {
		icon := "server"
		if wt.Local {
			icon = "terminal"
		}
		ui.Icon(design.Icon(icon)).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
			nameColor := style.Palette.Text
			if missing {
				nameColor = design.ColorDanger
			}
			ui.Text(label).Style(style.FontWeight(500), style.TextColor(nameColor), style.SingleLine(true), style.Ellipsis("…"))
			ui.Text(paneSummary).Style(style.FontSize(design.TextSmall-0.5), style.TextColor(style.Palette.TextMuted), style.SingleLine(true))
		})
		design.Button(locales.WorkspaceCyclePreset()).Key(fmt.Sprintf("workspaceTabPreset:%d", idx)).
			Label(locales.WorkspaceCyclePresetLabel(idx+1)).
			Tooltip(locales.WorkspaceCyclePresetTip()).
			Style(style.Height(24), style.PaddingX(8), style.FontSize(design.TextSmall-0.5)).
			OnClick(func() { a.cycleWorkspaceFormTabPreset(idx) })
		ui.ButtonBase().Key(fmt.Sprintf("workspaceTabUp:%d", idx)).Label(locales.WorkspaceMoveTabUp(idx+1)).Tooltip(locales.WorkspaceMoveTabUp(idx+1)).
			Style(style.Width(24), style.Height(24), style.Align(style.Center), style.Justify(style.Center), style.Radius(4), design.Hover, style.Hover(style.Background(design.ColorHover))).
			Disabled(idx == 0).OnClick(func() { a.moveWorkspaceFormTab(idx, -1) }).
			Children(func() {
				ui.Icon(design.Icon("arrow-up")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
			})
		ui.ButtonBase().Key(fmt.Sprintf("workspaceTabDown:%d", idx)).Label(locales.WorkspaceMoveTabDown(idx+1)).Tooltip(locales.WorkspaceMoveTabDown(idx+1)).
			Style(style.Width(24), style.Height(24), style.Align(style.Center), style.Justify(style.Center), style.Radius(4), design.Hover, style.Hover(style.Background(design.ColorHover))).
			Disabled(idx >= total-1).OnClick(func() { a.moveWorkspaceFormTab(idx, 1) }).
			Children(func() {
				ui.Icon(design.Icon("arrow-down")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
			})
		ui.ButtonBase().Key(fmt.Sprintf("workspaceTabDel:%d", idx)).Label(locales.WorkspaceRemoveTab(idx+1)).Tooltip(locales.WorkspaceRemoveTab(idx+1)).
			Style(style.Width(24), style.Height(24), style.Align(style.Center), style.Justify(style.Center), style.Radius(4), design.Hover, style.Hover(style.Background(design.ColorDangerSoft))).
			OnClick(func() { a.removeWorkspaceFormTab(idx) }).
			Children(func() {
				ui.Icon(design.Icon("x")).Style(style.FontSize(12), style.TextColor(design.ColorDanger))
			})
	})
}

func (a *app) workspaceDeleteDialog() {
	confirmDeleteDialog(
		a.workspacePanel.deleting,
		func(w hosts.Workspace) string { return locales.WorkspaceDeleteTitle(w.Name) },
		func(hosts.Workspace) string { return locales.WorkspaceDeleteBody() },
		locales.Delete(),
		locales.Cancel(),
		a.deleteWorkspace,
	)
}

func (a *app) workspaceReplaceDialog() {
	target := a.workspacePanel.replacing
	ui.DynamicOn(target.Get, func(ptr *hosts.Workspace) {
		if ptr == nil {
			return
		}
		w := *ptr
		open := ui.NewSignal(true)
		handled := false
		ui.Watch(open.Get, func(cur, prev bool) {
			if prev && !cur && !handled && target.Peek() == ptr {
				target.Set(nil)
			}
		})
		ui.AlertDialog(open,
			locales.WorkspaceReplaceTitle(w.Name),
			locales.WorkspaceReplaceBody(len(a.tabs)),
			ui.AlertButton{
				Label:       locales.WorkspaceReplaceConfirm(),
				Destructive: true,
				OnClick: func() {
					handled = true
					target.Set(nil)
					a.launchWorkspace(w, true)
				},
			},
			ui.AlertButton{
				Label: locales.Cancel(),
				OnClick: func() {
					handled = true
					target.Set(nil)
				},
			},
		)
	})
}
