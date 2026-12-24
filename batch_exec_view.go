package main

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/loading"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"serval/core/hosts"
	"serval/design"
	"serval/locales"
)

func (a *app) batchExecDialog() {
	p := &a.batchExec
	size := ui.Current().Size()
	maxH := func() float32 {
		if h := size.Get().Height; h > 0 {
			return max(min(h-220, 420), 120)
		}
		return 360
	}
	a.sheet(p.open, 620, 22, a.closeBatchExec, func() {
		ui.DynamicOn(p.page.Get, func(page int) {
			if page == 1 {
				a.batchExecResultsPage(maxH)
				return
			}
			a.batchExecConfigPage(maxH)
		})
	})
	a.batchExecProdConfirmDialog()
}

func (a *app) batchExecConfigPage(maxH func() float32) {
	p := &a.batchExec
	snippetsMemo := ui.NewMemoFunc(func() []snippet {
		_ = a.snippetsSig.Get()
		return a.sortedSnippets()
	}, slices.Equal)
	allSSHMemo := ui.NewMemoFunc(func() []hosts.Host {
		var out []hosts.Host
		for _, h := range a.hostsSig.Get() {
			if h.EffectiveProtocol() == hosts.ProtocolSSH {
				out = append(out, h)
			}
		}
		return out
	}, nil)
	nonSSHCount := ui.NewMemo(func() int {
		n := 0
		for _, h := range a.hostsSig.Get() {
			if h.EffectiveProtocol() != hosts.ProtocolSSH {
				n++
			}
		}
		return n
	})
	groupList := ui.NewMemoFunc(func() []string {
		seen := map[string]bool{}
		var out []string
		for _, h := range allSSHMemo.Get() {
			g := h.Group
			if g == "" {
				g = defaultGroup
			}
			if !seen[g] {
				seen[g] = true
				out = append(out, g)
			}
		}
		slices.Sort(out)
		return out
	}, slices.Equal)
	tagList := ui.NewMemoFunc(func() []string {
		return computeAllTags(allSSHMemo.Get())
	}, slices.Equal)
	filteredHosts := ui.NewMemoFunc(func() []hosts.Host {
		grp := p.groupFilter.Get()
		tg := p.tagFilter.Get()
		q := strings.ToLower(strings.TrimSpace(p.search.Get()))
		var out []hosts.Host
		for _, h := range allSSHMemo.Get() {
			if grp != "" {
				hg := h.Group
				if hg == "" {
					hg = defaultGroup
				}
				if hg != grp {
					continue
				}
			}
			if tg != "" && !slices.Contains(h.Tags, tg) {
				continue
			}
			if q != "" {
				hay := strings.ToLower(h.Name + " " + h.User + " " + h.Address + " " + h.Group + " " + strings.Join(h.Tags, " "))
				if !strings.Contains(hay, q) {
					continue
				}
			}
			out = append(out, h)
		}
		return out
	}, nil)
	selectedCount := func() int {
		n := 0
		for _, h := range allSSHMemo.Get() {
			if p.selected.Has(h.ID) {
				n++
			}
		}
		return n
	}

	ui.Column().Style(style.Gap(12)).Children(func() {
		ui.Column().Style(style.Gap(2)).Children(func() {
			panelTitle("play", locales.BatchExecTitle)
			ui.Text(locales.BatchExecSubtitle()).Style(design.TextMutedStyle, design.TextSmallStyle)
		})

		panelScroll().Key("batchExecConfigScroll").Style(style.MaxHeight(maxH), style.MinHeight(0)).Children(func() {
			ui.Column().Style(style.Gap(12)).Children(func() {
				// 代码片段选择与模板变量
				ui.Column().Style(design.ConfigGroup, style.Gap(8)).Children(func() {
					ui.Show(func() bool { return len(snippetsMemo.Get()) == 0 }, func() {
						ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
							ui.Text(locales.BatchExecNoSnippets()).Style(design.TextMutedStyle, design.TextSmallStyle, style.Grow(1))
							design.Button(locales.BatchExecGoSnippets()).Key("batchExecGoSnippets").OnClick(func() {
								a.closeBatchExec()
								a.openSnippets()
								a.startAddSnippet()
							})
						})
					}, func() {
						snippetChoices := func(list []snippet) (ids, labels []string) {
							ids = make([]string, len(list))
							labels = make([]string, len(list))
							for i, s := range list {
								ids[i] = s.ID
								labels[i] = s.Name
							}
							return ids, labels
						}
						initIDs, initLabels := snippetChoices(a.sortedSnippets())
						selectedLabel := ui.NewSignal(initLabels[indexOr(initIDs, p.snippetID.Peek(), 0)])
						ui.Watch(func() string {
							ids, lbls := snippetChoices(snippetsMemo.Get())
							return lbls[indexOr(ids, p.snippetID.Get(), 0)]
						}, func(cur, _ string) {
							selectedLabel.Set(cur)
						})
						optionsFn := func() []string {
							_, lbls := snippetChoices(snippetsMemo.Get())
							return lbls
						}
						ui.Field(locales.BatchExecSnippetLabel(), func() {
							ui.Select(selectedLabel, optionsFn).Key("batchExecSnippetSelect").OnChange(func() {
								ids, lbls := snippetChoices(a.sortedSnippets())
								if idx := slices.Index(lbls, selectedLabel.Peek()); idx >= 0 {
									a.selectBatchExecSnippet(ids[idx])
								}
							})
						})
						ui.Text(func() string {
							id := p.snippetID.Get()
							for _, s := range snippetsMemo.Get() {
								if s.ID == id {
									return snippetPreview(s.Body, 240)
								}
							}
							return ""
						}).Style(
							style.Font(design.FontTerminal), style.FontSize(design.TextSmall-0.5),
							style.TextColor(style.Palette.TextMuted),
							style.Padding(8, 10), style.Radius(design.RadiusRow), style.Background(design.ColorRailControl),
						)
						ui.DynamicOn(p.snippetID.Get, func(string) {
							names := p.vars.Peek()
							if len(names) == 0 {
								return
							}
							ui.Column().Style(style.Gap(6)).Children(func() {
								for i, name := range names {
									if i >= len(p.varValues) {
										continue
									}
									sig := p.varValues[i]
									ui.Field(name, func() {
										ui.TextInput(sig).Key("batchExecVar:" + name)
									})
								}
							})
						})
					})
				})

				// 目标主机筛选与勾选
				ui.Column().Style(design.ConfigGroup, style.Gap(8)).Children(func() {
					ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
						ui.Text(locales.BatchExecTargetsLabel()).Style(style.FontWeight(600), style.Grow(1))
						ui.Text(func() string { return locales.BatchExecSelectedCount(selectedCount()) }).
							Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.FontFeatures("tnum"))
					})
					ui.Show(func() bool { return nonSSHCount.Get() > 0 }, func() {
						ui.Text(func() string { return locales.BatchExecNonSSHSkipped(nonSSHCount.Get()) }).
							Style(style.FontSize(design.TextSmall-0.5), style.TextColor(style.Palette.TextMuted))
					})
					ui.Show(func() bool { return len(groupList.Get()) > 0 }, func() {
						ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
							formChipButton("batchExecGroup:", locales.BatchExecAllGroups(), locales.BatchExecAllGroups(),
								func() bool { return p.groupFilter.Get() == "" },
								func() { p.groupFilter.Set("") },
							)
							ui.For(groupList, func(g string) string { return g }, func(g string) {
								grp := g
								formChipButton("batchExecGroup:"+grp, grp, grp,
									func() bool { return p.groupFilter.Get() == grp },
									func() { p.groupFilter.Set(grp) },
								)
							})
						})
					})
					ui.Show(func() bool { return len(tagList.Get()) > 0 }, func() {
						ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
							formChipButton("batchExecTag:", locales.BatchExecAllTags(), locales.BatchExecAllTags(),
								func() bool { return p.tagFilter.Get() == "" },
								func() { p.tagFilter.Set("") },
							)
							ui.For(tagList, func(tg string) string { return tg }, func(tg string) {
								tag := tg
								formChipButton("batchExecTag:"+tag, "#"+tag, "#"+tag,
									func() bool { return p.tagFilter.Get() == tag },
									func() { p.tagFilter.Set(tag) },
								)
							})
						})
					})
					ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
						filterInput(p.search).Placeholder(locales.BatchExecSearchPlaceholder()).
							Key("batchExecSearch").Label(locales.BatchExecSearchPlaceholder()).
							Style(style.Grow(1), style.MinWidth(0))
						design.Button(locales.BatchExecSelectVisible()).Key("batchExecSelectAll").
							Style(style.Height(26), style.PaddingX(8), style.FontSize(design.TextSmall-0.5)).
							OnClick(func() {
								for _, h := range ui.Untrack(filteredHosts.Get) {
									p.selected.Add(h.ID)
								}
							})
						design.Button(locales.BatchExecClearSelection()).Key("batchExecClearSel").
							Style(style.Height(26), style.PaddingX(8), style.FontSize(design.TextSmall-0.5)).
							OnClick(func() { p.selected.Clear() })
					})
					ui.Show(func() bool { return len(filteredHosts.Get()) == 0 }, func() {
						ui.Text(locales.BatchExecNoSSHHosts()).Style(design.TextMutedStyle, design.TextSmallStyle)
					}, func() {
						ui.Column().Style(style.Gap(3)).Children(func() {
							ui.For(filteredHosts, func(h hosts.Host) string { return h.ID }, func(h hosts.Host) {
								hid := h.ID
								checked := syncedSignal(func() bool { return p.selected.Has(hid) })
								ui.Row().Key("batchExecHostRow:"+hid).Style(
									style.Align(style.Center), style.Gap(8), style.Padding(5, 8),
									style.Radius(design.RadiusRow), style.Background(design.ColorRailControl),
								).Children(func() {
									ui.Checkbox(checked, h.Name).Key("batchExecHost:" + hid).OnChange(func() {
										if checked.Peek() {
											p.selected.Add(hid)
										} else {
											p.selected.Delete(hid)
										}
									})
									ui.Text(h.Target()).Style(style.FontSize(design.TextSmall-0.5), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
									if h.Production {
										chip(locales.BatchExecProdBadge(), design.ColorDanger, design.ColorDangerSoft)
									}
								})
							})
						})
					})
				})

				// 超时设置
				ui.Column().Style(design.ConfigGroup).Children(func() {
					timeoutIdx := syncedSignal(func() int {
						return indexOr(batchExecTimeouts, p.timeoutSec.Get(), 1)
					})
					ui.Field(locales.BatchExecTimeoutLabel(), func() {
						configChoice(timeoutIdx, "15s", "30s", "60s", "120s").Key("batchExecTimeout").OnChange(func() {
							idx := timeoutIdx.Peek()
							if idx >= 0 && idx < len(batchExecTimeouts) {
								p.timeoutSec.Set(batchExecTimeouts[idx])
							}
						})
					})
				})
			})
		})

		ui.Show(func() bool { return p.err.Get() != "" }, func() {
			ui.Text(p.err).Key("batchExecErr").Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.Danger))
		})
		ui.Row().Style(style.Gap(8), style.Justify(style.End)).Children(func() {
			// 注意：此处用“关闭”而非“取消”，避免生产确认 AlertDialog 弹在上方时出现同名按钮。
			design.Button(locales.EditorClose()).Key("batchExecClose").OnClick(a.closeBatchExec)
			design.PrimaryButton(locales.BatchExecRun()).Key("batchExecRun").OnClick(a.requestBatchExec)
		})
	})
}

func (a *app) batchExecResultsPage(maxH func() float32) {
	c := ui.Current()
	p := &a.batchExec
	summaryMemo := ui.NewMemo(func() [5]int {
		total, okCount, nonZero, failed, canceled := batchExecSummaryCounts(p.items.Get())
		return [5]int{total, okCount, nonZero, failed, canceled}
	})
	hasRetryable := func() bool {
		if p.running.Get() {
			return false
		}
		for _, it := range p.items.Get() {
			if it.State == batchExecFailed || it.State == batchExecNonZero || it.State == batchExecCanceled {
				return true
			}
		}
		return false
	}

	title := locales.BatchExecTitle()
	if p.lastSnippetName != "" {
		title = locales.BatchExecResultsTitleNamed(p.lastSnippetName)
	}
	ui.Column().Style(style.Gap(12)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
			panelTitle("play", title)
			ui.Spacer()
			ui.Show(p.running, func() {
				ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
					loading.Arc(loading.Options{FrameRate: 30, Size: 13, Color: style.Palette.Accent}).Label(locales.BatchExecStatusRunning())
					ui.Text(locales.BatchExecStatusRunning()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
				})
			})
		})

		ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
			chip(func() string { return locales.BatchExecCountTotal(summaryMemo.Get()[0]) }, style.Palette.Text, design.ColorChip)
			chip(func() string { return locales.BatchExecCountOK(summaryMemo.Get()[1]) }, design.ColorLive, design.ColorChip)
			ui.Show(func() bool { return summaryMemo.Get()[2] > 0 }, func() {
				chip(func() string { return locales.BatchExecCountNonZero(summaryMemo.Get()[2]) }, style.Palette.Accent, design.ColorAccentSoft)
			})
			ui.Show(func() bool { return summaryMemo.Get()[3] > 0 }, func() {
				chip(func() string { return locales.BatchExecCountFailed(summaryMemo.Get()[3]) }, design.ColorDanger, design.ColorDangerSoft)
			})
			ui.Show(func() bool { return summaryMemo.Get()[4] > 0 }, func() {
				chip(func() string { return locales.BatchExecCountCanceled(summaryMemo.Get()[4]) }, style.Palette.TextMuted, design.ColorChip)
			})
		})

		panelScroll().Key("batchExecResultsScroll").Style(style.MaxHeight(maxH), style.MinHeight(0)).Children(func() {
			ui.Column().Style(style.Gap(6)).Children(func() {
				ui.For(p.items, func(it batchExecItem) string { return it.HostID }, func(seed batchExecItem) {
					hostID := seed.HostID
					curItem := func() batchExecItem {
						for _, x := range p.items.Get() {
							if x.HostID == hostID {
								return x
							}
						}
						return seed
					}
					peekItem := func() batchExecItem {
						for _, x := range p.items.Peek() {
							if x.HostID == hostID {
								return x
							}
						}
						return seed
					}
					isOpen := func() bool { return p.expanded.Has(hostID) }

					ui.Column().Key("batchExecCardWrap:"+hostID).Style(design.ConfigGroup, style.Padding(0), style.Gap(0)).Children(func() {
						ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Padding(6, 10)).Children(func() {
							ui.ButtonBase().Key("batchExecCard:"+hostID).
								Label(func() string { return curItem().HostName }).
								Style(style.Grow(1), style.MinWidth(0), style.Gap(8), style.Align(style.Center), style.Justify(style.Start), style.Padding(2, 0)).
								OnClick(func() {
									if p.expanded.PeekHas(hostID) {
										p.expanded.Delete(hostID)
									} else {
										p.expanded.Add(hostID)
									}
								}).
								Children(func() {
									ui.Show(isOpen, func() {
										ui.Icon(design.Icon("chevron-down")).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
									}, func() {
										ui.Icon(design.Icon("chevron-right")).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
									})
									ui.Text(func() string { return curItem().HostName }).Style(style.FontWeight(600), style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0))
									ui.Show(func() bool { return curItem().Production }, func() {
										chip(locales.BatchExecProdBadge(), design.ColorDanger, design.ColorDangerSoft)
									})
									ui.Spacer()
									ui.Text(func() string {
										it := curItem()
										return batchExecStateLabel(it.State, it.ExitCode)
									}).Style(style.FontSize(design.TextSmall-0.5), style.FontWeight(500), style.TextColor(func() style.Color {
										switch curItem().State {
										case batchExecOK:
											return design.ColorLive
										case batchExecNonZero:
											return style.Palette.Accent
										case batchExecFailed:
											return design.ColorDanger
										default:
											return style.Palette.TextMuted
										}
									}), style.NoShrink(true))
									ui.Text(func() string { return formatBatchExecDuration(curItem().Duration) }).
										Style(style.FontSize(design.TextSmall-0.5), style.TextColor(design.ColorTextFaint), style.FontFeatures("tnum"), style.NoShrink(true))
								})
							design.Button(locales.BatchExecCopyOutput()).Key("batchExecCopyHost:"+hostID).
								Label(func() string { return locales.BatchExecCopyHostLabel(curItem().HostName) }).
								Style(style.Height(24), style.PaddingX(8), style.FontSize(design.TextSmall-0.5), style.NoShrink(true)).
								OnClick(func() {
									out := formatBatchExecHostOutput(peekItem())
									c.WriteClipboard(out)
									a.toast(ui.Toast{ID: "copy", Title: locales.BatchExecCopiedOutput()})
								})
						})

						ui.Show(isOpen, func() {
							ui.Column().Style(
								style.Padding(8, 10), style.Gap(6),
								style.BorderWidth(1, 0, 0, 0), style.BorderColor(design.ColorHairline),
								style.Background(design.ColorRailControl),
							).Children(func() {
								ui.Show(func() bool { return curItem().Stdout != "" }, func() {
									ui.Text(func() string { return strings.TrimRight(curItem().Stdout, "\n") }).
										Style(style.Font(design.FontTerminal), style.FontSize(design.TextSmall-0.5))
								})
								ui.Show(func() bool { return curItem().Stderr != "" }, func() {
									ui.Column().Style(style.Gap(2)).Children(func() {
										ui.Text("stderr").Style(style.FontSize(design.TextSmall-1), style.FontWeight(600), style.TextColor(design.ColorDanger))
										ui.Text(func() string { return strings.TrimRight(curItem().Stderr, "\n") }).
											Style(style.Font(design.FontTerminal), style.FontSize(design.TextSmall-0.5), style.TextColor(design.ColorDanger))
									})
								})
								ui.Show(func() bool { return curItem().Err != "" }, func() {
									ui.Text(func() string { return curItem().Err }).
										Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorDanger))
								})
								ui.Show(func() bool { return curItem().Truncated }, func() {
									ui.Text(locales.BatchExecTruncatedNote()).
										Style(style.FontSize(design.TextSmall-0.5), style.TextColor(style.Palette.TextMuted))
								})
								ui.Show(func() bool {
									it := curItem()
									return it.Stdout == "" && it.Stderr == "" && it.Err == "" && it.State != batchExecQueued && it.State != batchExecRunning
								}, func() {
									ui.Text(locales.BatchExecNoOutput()).
										Style(style.FontSize(design.TextSmall-0.5), style.TextColor(style.Palette.TextMuted))
								})
							})
						})
					})
				})
			})
		})

		ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.Show(p.running, func() {
				design.Button(locales.BatchExecStop()).Key("batchExecStop").OnClick(a.cancelBatchExec)
			}, func() {
				design.Button(locales.BatchExecBack()).Key("batchExecBack").OnClick(func() { p.page.Set(0) })
				ui.Show(hasRetryable, func() {
					design.Button(locales.BatchExecRetry()).Key("batchExecRetry").OnClick(a.retryFailedBatchExec)
				})
				design.Button(locales.BatchExecCopyReport()).Key("batchExecCopyReport").OnClick(func() {
					c.WriteClipboard(a.formatBatchExecReport())
					a.toast(ui.Toast{ID: "copy", Title: locales.BatchExecCopiedReport()})
				})
			})
			ui.Spacer()
			design.PrimaryButton(locales.Done()).Key("batchExecDone").OnClick(a.closeBatchExec)
		})
	})
}

func (a *app) batchExecProdConfirmDialog() {
	p := &a.batchExec
	ui.DynamicOn(p.confirmProd.Get, func(show bool) {
		if !show {
			return
		}
		open := ui.NewSignal(true)
		handled := false
		dismiss := func() {
			if handled {
				return
			}
			handled = true
			a.cancelBatchExecProd()
		}
		ui.Watch(open.Get, func(cur, prev bool) {
			if prev && !cur {
				dismiss()
			}
		})
		names := strings.Join(p.confirmProdHosts, ", ")
		ui.AlertDialog(open,
			locales.BatchExecProdTitle(),
			locales.BatchExecProdBody(len(p.confirmProdHosts), names),
			ui.AlertButton{
				Label:       locales.BatchExecProdConfirm(),
				Destructive: true,
				OnClick: func() {
					handled = true
					a.confirmBatchExecProd()
				},
			},
			ui.AlertButton{
				Label:   locales.Cancel(),
				OnClick: dismiss,
			},
		)
	})
}
