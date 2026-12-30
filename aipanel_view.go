package main

import (
	"fmt"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/plugins/loading"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"serval/core/ai"
	"serval/core/hosts"
	"serval/design"
	"serval/locales"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// aiDrawer 在右侧渲染可拖拽调节宽度的 AI Agent 停靠面板。
func (a *app) aiDrawer(widthFn, maxWFn func() float32) {
	a.ai.init()
	p := &a.ai
	clampedMaxW := func() float32 {
		return max(340, maxWFn())
	}

	// 左侧拖拽手柄（不做宽度动画，避免终端连续收到 SIGWINCH）
	verticalResizeHandle(resizeHandleConfig{
		key:          "aiDrawerResize",
		label:        locales.AiResizePanel(),
		width:        8,
		margin:       style.Margin(design.Gap/2, -4),
		justify:      style.Center,
		lineWidth:    1,
		lineMarginV:  8,
		defaultWidth: 460,
		minWidth:     340,
		maxWidth:     clampedMaxW,
		step:         20,
		invertDrag:   true,
		getWidth:     widthFn,
		setWidth:     func(w float32) { a.aiWidth.Set(w) },
		onCommit: func() {
			if a.devicePath != "" {
				next := a.local
				next.AIWidth = a.aiWidth.Peek()
				_ = a.saveLocal(next)
			}
		},
	})

	drawer := raised(ui.Column().Key("aiDrawer").Style(style.Width(widthFn), style.NoShrink(true), style.Margin(design.Gap/2), style.Overflow(style.Clip), design.SlideIn(18)), design.RadiusCard)
	drawer.Children(func() {
		a.aiDrawerHeader()
		ui.Show(p.showHistory, func() {
			ui.Show(func() bool {
				_ = p.approvalRev.Get()
				return p.pendingApproval != nil
			}, func() {
				ui.DynamicOn(p.approvalRev.Get, func(_ int) {
					if p.pendingApproval != nil {
						a.aiApprovalCard(p.pendingApproval)
					}
				})
			})
			a.aiHistoryView()
		})
		ui.Show(func() bool {
			return !p.showHistory.Get()
		}, func() {
			ui.Show(func() bool {
				_ = p.planRev.Get()
				return len(p.plan) > 0
			}, func() {
				ui.DynamicOn(p.planRev.Get, func(_ int) {
					a.aiPlanBar()
				})
			})
			a.aiMessageStream()
			ui.Show(func() bool {
				_ = p.approvalRev.Get()
				return p.pendingApproval != nil
			}, func() {
				ui.DynamicOn(p.approvalRev.Get, func(_ int) {
					if p.pendingApproval != nil {
						a.aiApprovalCard(p.pendingApproval)
					}
				})
			})
			a.aiComposer()
		})
	})
}

// aiDialogs 将 AI 面板的模态确认与审阅弹窗挂载到顶层解锁视图，避免依赖抽屉开关或遗漏全局快捷键拦截。
func (a *app) aiDialogs() {
	p := &a.ai
	p.init()
	c := ui.Current()
	size := c.Size()

	// 按 Esc 关闭高危命令确认框或文件回滚确认框时同样清理暂存状态。
	ui.Watch(p.confirmDanger.Get, func(cur, prev bool) {
		if prev && !cur {
			p.pendingCmd = ""
			p.pendingCmdSig.Set("")
		}
	})
	ui.Watch(p.rollbackOpen.Get, func(cur, prev bool) {
		if prev && !cur {
			p.rollbackTool = nil
		}
	})

	// 代码块填入高危命令的弹窗二次确认（默认按钮放取消）
	ui.AlertDialog(
		p.confirmDanger,
		locales.AiDangerTitle(),
		func() string {
			return locales.AiDangerBody(p.pendingCmdSig.Get())
		},
		ui.AlertButton{Label: locales.AiDangerConfirm(), Destructive: true, OnClick: func() {
			cmd := p.pendingCmd
			p.pendingCmd = ""
			p.pendingCmdSig.Set("")
			a.insertCommandToTerminalWithConfirm(cmd, true)
		}},
		ui.AlertButton{Label: locales.Cancel(), OnClick: func() {
			p.pendingCmd = ""
			p.pendingCmdSig.Set("")
		}},
	)

	ui.AlertDialog(
		p.rollbackOpen,
		locales.AiRollbackTitle(),
		func() string {
			if !p.rollbackOpen.Get() || p.rollbackTool == nil || p.rollbackTool.Rollback == nil {
				return ""
			}
			rb := p.rollbackTool.Rollback
			if !rb.Existed {
				return locales.AiRollbackDeleteBody(rb.Path)
			}
			return locales.AiRollbackRestoreBody(rb.Path)
		},
		ui.AlertButton{Label: locales.AiRollbackConfirm(), Destructive: true, OnClick: func() {
			tl := p.rollbackTool
			p.rollbackTool = nil
			a.executeAIRollback(tl)
		}},
		ui.AlertButton{Label: locales.Cancel(), OnClick: func() {
			p.rollbackTool = nil
		}},
	)

	closeFullOut := func() {
		p.fullOutputOpen.Set(false)
		p.fullOutputTitle.Set("")
		p.fullOutputText.Set("")
	}
	a.sheet(p.fullOutputOpen, 680, 16, closeFullOut, func() {
		ui.Column().Style(style.Gap(10)).Children(func() {
			ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
				ui.Text(p.fullOutputTitle).Style(style.FontSize(design.TextHeading), style.FontWeight(600), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
				design.Button(locales.AiCopyAll()).Key("aiFullOutCopy").Style(style.Height(26), style.Padding(0, 10)).OnClick(func() {
					c.WriteClipboard(p.fullOutputText.Peek())
					a.toast(ui.Toast{Title: locales.AiFullOutCopied()})
				})
				iconButton("x", locales.AiCloseFullOut(), closeFullOut).Key("aiFullOutClose")
			})
			ui.Box().Style(style.Height(func() float32 {
				if h := size.Get().Height; h > 0 {
					return min(max(h-160, 160), 380)
				}
				return 380
			}), style.Radius(8), style.Background(design.ColorCard), style.BorderWidth(1), style.BorderColor(design.ColorCardBorder), style.Overflow(style.Clip)).Children(func() {
				ui.ScrollView().Key("aiFullOutScroll").Style(style.Width(style.Fill), style.Height(style.Fill)).TrackScroll(p.fullOutputScroll).Children(func() {
					ui.Box().Style(style.Padding(10, design.ScrollGutter, 10, 10)).Children(func() {
						ui.Text(p.fullOutputText).Style(style.FontSize(design.TextSmall), style.Font(design.FontTerminal), style.BreakAll(true)).Selectable()
					})
				})
			})
		})
	})

	closeDiffModal := func() {
		p.diffModalOpen.Set(false)
		p.diffModalTitle.Set("")
		p.diffModalText.Set("")
	}
	a.sheet(p.diffModalOpen, 740, 16, closeDiffModal, func() {
		ui.Column().Style(style.Gap(10)).Children(func() {
			ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
				ui.Text(func() string {
					return locales.AiDiffReviewPrefix(p.diffModalTitle.Get())
				}).Style(style.FontSize(design.TextHeading), style.FontWeight(600), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
				design.Button(locales.AiCopyDiff()).Key("aiDiffModalCopy").Style(style.Height(26), style.Padding(0, 10)).OnClick(func() {
					c.WriteClipboard(p.diffModalText.Peek())
					a.toast(ui.Toast{Title: locales.AiDiffCopied()})
				})
				iconButton("x", locales.AiCloseDiff(), closeDiffModal).Key("aiDiffModalClose")
			})
			ui.Box().Style(style.Height(func() float32 {
				if h := size.Get().Height; h > 0 {
					return min(max(h-160, 160), 420)
				}
				return 420
			}), style.Radius(8), style.Background(design.ColorCard), style.BorderWidth(1), style.BorderColor(design.ColorCardBorder), style.Overflow(style.Clip)).Children(func() {
				ui.ScrollView().Key("aiDiffModalScroll").Style(style.Width(style.Fill), style.Height(style.Fill)).TrackScroll(p.diffModalScroll).Children(func() {
					ui.Box().Style(style.Padding(8, design.ScrollGutter, 8, 8)).Children(func() {
						ui.DynamicOn(p.diffModalText.Get, func(txt string) {
							if txt != "" {
								renderUnifiedDiffLines(txt)
							}
						})
					})
				})
			})
		})
	})

	a.aiAuditModal()
}

func (a *app) aiPlanBar() {
	p := &a.ai
	plan := p.plan
	if len(plan) == 0 {
		return
	}

	total := len(plan)
	done, failed := 0, 0
	activeTitle := ""
	for _, st := range plan {
		switch st.Status {
		case planCompleted:
			done++
		case planFailed:
			failed++
		case planInProgress:
			if activeTitle == "" {
				activeTitle = st.Title
			}
		}
	}
	barColor := style.Palette.Accent
	if done == total {
		barColor = design.ColorLive
	} else if failed > 0 {
		barColor = design.ColorDanger
	}
	hasActive := activeTitle != ""

	ui.Column().Key("aiPlanBar").Style(style.Padding(8, 12), style.Gap(6), style.Background(design.ColorHover), style.BorderColor(design.ColorHairline), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
			toggle := ui.ButtonBase().Key("aiPlanToggle").Expanded(p.planExpanded).Label(locales.AiPlanToggle()).
				Style(style.Grow(1), style.MinWidth(0)).OnClick(func() {
				next := !p.planExpanded.Peek()
				p.planExpanded.Set(next)
				if conv := p.convByID(p.convID); conv != nil {
					conv.PlanExpanded = next
				}
			})
			toggle.Children(func() {
				ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
					ui.Icon(design.Icon("activity")).Style(style.FontSize(13), style.TextColor(barColor), style.NoShrink(true))
					ui.Text(locales.AiPlanTitle()).Style(style.FontSize(design.TextSmall), style.FontWeight(600), style.NoShrink(true))
					ui.DynamicOn(p.planExpanded.Get, func(expanded bool) {
						if !expanded && activeTitle != "" {
							ui.Text("· "+activeTitle).Style(style.FontSize(design.TextSmall-0.5), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
						} else {
							ui.Spacer()
						}
					})
					ui.Textf("%d/%d", done, total).Style(style.FontSize(design.TextSmall-0.5), style.TextColor(barColor), style.FontFeatures("tnum"), style.NoShrink(true))
					disclosureArrow(p.planExpanded, 12)
				})
			})
			iconButton("x", locales.AiPlanClear(), func() {
				p.plan = nil
				p.planExpanded.Set(false)
				p.planAwaitingReview = false
				p.planApproved = false
				if conv := p.convByID(p.convID); conv != nil {
					conv.Plan = nil
					conv.PlanExpanded = false
					conv.PlanAwaitingReview = false
					conv.PlanApproved = false
					a.persistAIConversation(a.currentAITabID(), conv)
				}
				p.touchPlan()
			}).Tooltip(locales.AiPlanClear())
		})

		// 4px 细进度条
		ui.Box().Style(style.Height(4), style.Radius(2), style.Background(design.ColorChip)).Draw(func(painter *ui.Painter, r ui.Rect) {
			if r.W <= 0 || r.H <= 0 || total <= 0 {
				return
			}
			fillW := r.W * float32(done) / float32(total)
			if done == 0 && hasActive {
				fillW = min(r.W*0.08, 24)
			}
			if fillW > 0 {
				painter.Fill(ui.Rect{X: r.X, Y: r.Y, W: min(fillW, r.W), H: r.H}, barColor, 2)
			}
		})

		ui.Show(p.planExpanded, func() {
			ui.ScrollView().Key("aiPlanScroll").Style(style.MaxHeight(160)).Children(func() {
				ui.Column().Style(style.Gap(4), style.Padding(2, design.ScrollGutter, 0, 0)).Children(func() {
					for _, st := range plan {
						step := st
						ui.Row().Style(style.Gap(7), style.Align(style.Center)).Children(func() {
							switch step.Status {
							case planCompleted:
								ui.Box().Style(style.Width(7), style.Height(7), style.Radius(4), style.Background(design.ColorLive), style.NoShrink(true))
							case planInProgress:
								loading.Arc(loading.Options{Size: 11, Color: style.Palette.Accent}).Label(locales.AiInProgress()).Style(style.NoShrink(true))
							case planFailed:
								ui.Box().Style(style.Width(7), style.Height(7), style.Radius(4), style.Background(design.ColorDanger), style.NoShrink(true))
							default:
								ui.Box().Style(style.Width(7), style.Height(7), style.Radius(4), style.BorderWidth(1), style.BorderColor(design.ColorTextFaint), style.NoShrink(true))
							}
							titleColor := style.Palette.TextMuted
							titleWeight := style.Weight(400)
							switch step.Status {
							case planInProgress:
								titleWeight = 600
								titleColor = style.Palette.Text
							case planFailed:
								titleColor = design.ColorDanger
							}
							ui.Text(step.Title).Style(style.FontSize(design.TextSmall), style.FontWeight(titleWeight), style.TextColor(titleColor), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
							if step.Note != "" {
								ui.Text(step.Note).Style(style.FontSize(design.TextSmall-1), style.TextColor(design.ColorTextFaint), style.SingleLine(true), style.Ellipsis("…"), style.MaxWidth(140), style.NoShrink(true))
							}
						})
					}
				})
			})
		})

		ui.Show(func() bool {
			_ = p.planRev.Get()
			return p.planAwaitingReview && !p.loadingSig.Get()
		}, func() {
			ui.Row().Key("aiPlanReviewBar").Style(style.Gap(6), style.Align(style.Center), style.Padding(6, 0, 0, 0)).Children(func() {
				chip(locales.AiPlanReviewLabel(), style.Palette.Accent, style.Palette.Accent.Alpha(0.14))
				ui.Spacer()
				design.Button(locales.AiPlanKeepPlanning()).Key("aiPlanKeepPlanningBtn").Style(style.Height(24), style.Padding(0, 10)).OnClick(func() {
					p.planAwaitingReview = false
					if conv := p.convByID(p.convID); conv != nil {
						conv.PlanAwaitingReview = false
					}
					p.touchPlan()
				})
				design.PrimaryButton(locales.AiPlanApproveRun()).Key("aiPlanApproveRunBtn").Style(style.Height(24), style.Padding(0, 10)).OnClick(func() {
					p.planMode.Set(false)
					p.planAwaitingReview = false
					p.planApproved = true
					p.planApprovedAt = time.Now()
					if conv := p.convByID(p.convID); conv != nil {
						conv.PlanMode = false
						conv.PlanAwaitingReview = false
						conv.PlanApproved = true
						conv.PlanApprovedAt = p.planApprovedAt
					}
					p.touchPlan()
					a.startAgentRun(locales.AiPlanApproveRun(), locales.AiPlanApprovePrompt(), nil, "")
				})
			})
		})
		ui.Show(func() bool {
			_ = p.planRev.Get()
			return !p.planAwaitingReview && p.planApproved
		}, func() {
			ui.Row().Key("aiPlanApprovedBar").Style(style.Gap(6), style.Align(style.Center), style.Padding(4, 0, 0, 0)).Children(func() {
				chip(locales.AiPlanApprovedChip(), design.ColorLive, design.ColorLive.Alpha(0.12))
				ui.Spacer()
				design.Button(locales.AiPlanRevokeBtn()).Key("aiPlanRevokeBtn").Style(style.Height(22), style.Padding(0, 8)).OnClick(func() {
					p.planApproved = false
					p.planApprovedAt = time.Time{}
					if conv := p.convByID(p.convID); conv != nil {
						conv.PlanApproved = false
						conv.PlanApprovedAt = time.Time{}
					}
					p.touchPlan()
				})
			})
		})
	})
}

func (a *app) aiDrawerHeader() {
	ui.Row().Style(design.PanelHeader, style.Padding(10, 12), style.Gap(8), style.Align(style.Center), style.BorderColor(design.ColorHairline), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Icon(design.Icon("sparkles")).Style(style.FontSize(15), style.TextColor(style.Palette.Accent))
		ui.Text("AI Agent").Style(style.FontSize(design.TextBody), style.FontWeight(600))

		type aiHeaderTargetKey struct {
			target   string
			isProd   bool
			aiPolicy string
		}
		ui.DynamicOn(func() aiHeaderTargetKey {
			_ = a.activeSig.Get()
			_ = a.tabsSig.Get()
			cur := a.current()
			k := aiHeaderTargetKey{target: locales.AiNoTerminal()}
			if cur != nil {
				h := cur.hostSig.Get()
				f := cur.focusSig.Get()
				k.target = tabLabel(cur)
				if root := cur.rootSig.Get(); root != nil && f != nil {
					if _, pIdx, pTotal := paneLeafIndexAndFind(root, f.id); pTotal > 1 && pIdx > 0 {
						k.target += locales.AiTargetPaneSuffix(pIdx)
					}
				}
				k.isProd = h.Production
				k.aiPolicy = h.AIPolicy
			}
			return k
		}, func(k aiHeaderTargetKey) {
			chipBg, chipFg := design.ColorChip, style.Palette.TextMuted
			targetText := k.target
			if k.isProd {
				chipBg, chipFg = design.ColorDangerSoft, design.ColorDanger
				targetText = locales.AiTargetProdPrefix(targetText)
			}
			ui.Box().Style(style.Padding(2, 8), style.Radius(design.RadiusChip), style.Background(chipBg), style.Shrink(1), style.MinWidth(0)).Children(func() {
				ui.Text(targetText).Style(style.FontSize(design.TextSmall), style.TextColor(chipFg), style.SingleLine(true), style.Ellipsis("…"))
			})
		})

		type aiHeaderModeKey struct {
			mode     aiPermissionMode
			isProd   bool
			aiPolicy string
		}
		ui.DynamicOn(func() aiHeaderModeKey {
			_ = a.activeSig.Get()
			_ = a.tabsSig.Get()
			isProd := false
			pol := ""
			if cur := a.current(); cur != nil {
				h := cur.hostSig.Get()
				isProd = h.Production
				pol = h.AIPolicy
			}
			return aiHeaderModeKey{mode: a.ai.mode.Get(), isProd: isProd, aiPolicy: pol}
		}, func(k aiHeaderModeKey) {
			if k.aiPolicy == hosts.AIPolicyDisabled {
				chip(locales.AiPolicyDisabledChip(), design.ColorDanger, design.ColorDangerSoft)
				return
			}
			modeShort := locales.AiModeAutoShort()
			modeBg, modeFg := design.ColorChip, style.Palette.TextMuted
			if k.aiPolicy == hosts.AIPolicyReadOnly {
				modeShort = locales.AiModeReadOnlyLockedShort()
				modeBg, modeFg = style.Palette.Accent.Alpha(0.12), style.Palette.Accent
			} else {
				switch k.mode {
				case aiModeObserver:
					modeShort = locales.AiModeObserverShort()
					modeBg, modeFg = style.Palette.Accent.Alpha(0.12), style.Palette.Accent
				case aiModeConfirm:
					modeShort = locales.AiModeConfirmShort()
				default:
					if k.isProd {
						modeBg, modeFg = design.ColorDangerSoft, design.ColorDanger
					}
				}
			}
			ui.Box().Key("aiHeaderModePill").Style(style.Padding(2, 6), style.Radius(design.RadiusChip), style.Background(modeBg), style.NoShrink(true)).Children(func() {
				ui.Text(modeShort).Style(style.FontSize(design.TextSmall-1), style.FontWeight(500), style.TextColor(modeFg), style.NoWrap(true))
			})
		})

		ui.DynamicOn(func() string {
			_ = a.activeSig.Get()
			_ = a.tabsSig.Get()
			if cur := a.current(); cur != nil {
				return cur.hostSig.Get().AIPolicy
			}
			return ""
		}, func(pol string) {
			if pol == hosts.AIPolicyLocalOnly {
				chip(locales.AiPolicyLocalChip(), style.Palette.TextMuted, design.ColorChip)
			}
		})

		ui.Show(a.ai.loadingSig, func() {
			ui.Row().Key("aiHeaderRunning").Style(style.Padding(2, 7), style.Gap(5), style.Radius(design.RadiusChip), style.Background(style.Palette.
				Accent.Alpha(0.12)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				loading.Pulse(loading.Options{Size: 10, Color: style.Palette.Accent}).Label(locales.AiRunningLabel()).Style(style.NoShrink(true))
				ui.Text(locales.AiRunningShort()).Style(style.FontSize(design.TextSmall-1), style.FontWeight(500), style.TextColor(style.Palette.Accent), style.NoWrap(true))
			})
		})

		ui.Show(func() bool {
			_ = a.ai.headerRev.Get()
			used, _, _ := a.aiContextUsageInfo()
			return used > 0
		}, func() {
			type ctxMeterKey struct {
				used, win, pct int
			}
			ui.DynamicOn(func() ctxMeterKey {
				_ = a.ai.headerRev.Get()
				u, w, pct := a.aiContextUsageInfo()
				return ctxMeterKey{u, w, pct}
			}, func(k ctxMeterKey) {
				ctxCol := style.Palette.TextMuted
				ctxBg := design.ColorChip
				if k.pct >= 75 {
					ctxCol = design.ColorDanger
					ctxBg = design.ColorDangerSoft
				}
				ctxBtn := ui.ButtonBase().Key("aiContextMeterBtn").Label(locales.AiContextMeterLabel()).
					Tooltip(locales.AiContextMeterTooltip(k.used, k.win, k.pct)).
					Style(style.Padding(2, 6), style.Radius(design.RadiusChip), style.Background(ctxBg), style.NoShrink(true)).
					OnClick(a.compactCurrentAIConversation)
				ctxBtn.Children(func() {
					ui.Textf("%d%%", k.pct).Style(style.FontSize(design.TextSmall-1), style.TextColor(ctxCol), style.FontFeatures("tnum"), style.NoWrap(true))
				})
			})
		})

		ui.Spacer()

		ui.Show(func() bool {
			_ = a.ai.streamRev.Get()
			return len(a.ai.turns) > 0 && !a.ai.showHistory.Get()
		}, func() {
			iconButton("external-link", locales.AiExportReport(), a.exportAIConversationMarkdown)
		})
		iconButton("info", locales.AiAuditLogBtn(), func() {
			a.ai.auditOpen.Set(true)
		})
		iconButton("history", locales.AiHistoryTitle(), func() {
			saveActiveConversation(&a.ai)
			a.ai.showHistory.Update(func(v bool) bool { return !v })
			a.ai.touchHistory()
		}).Style(style.Dynamic(func() style.Attr {
			if a.ai.showHistory.Get() {
				return style.Of(style.Background(design.ColorHover))
			}
			return style.Of()
		}))

		ui.Show(func() bool {
			_ = a.aiActivityRev.Get()
			_, globalWaiting, _ := a.aiGlobalPendingCount()
			return globalWaiting > 0
		}, func() {
			waitBtn := ui.ButtonBase().Key("aiWaitBadgeBtn").Label(locales.AiWaitApprovalLabel()).
				Tooltip(locales.AiWaitApprovalTip()).
				Style(style.Padding(2, 6), style.Radius(design.RadiusChip), style.Background(design.ColorDangerSoft), style.NoShrink(true)).
				OnClick(func() {
					_, _, waitTabID := a.aiGlobalPendingCount()
					if waitTabID > 0 {
						if idx := slices.IndexFunc(a.tabs, func(tb *tab) bool { return tb.id == waitTabID }); idx >= 0 {
							a.setActiveTab(idx)
							a.syncAITab()
							a.ai.open.Set(true)
						}
					}
					for _, conv := range a.ai.convs {
						if conv != nil && conv.PendingApproval != nil {
							a.selectAIConversation(conv.ID)
							break
						}
					}
				})
			waitBtn.Children(func() {
				ui.Text(func() string {
					_ = a.aiActivityRev.Get()
					_, globalWaiting, _ := a.aiGlobalPendingCount()
					return locales.AiWaitBadge(globalWaiting)
				}).Style(style.FontSize(design.TextSmall-1), style.FontWeight(600), style.TextColor(design.ColorDanger), style.NoWrap(true))
			})
		})

		ui.Show(func() bool {
			_ = a.ai.streamRev.Get()
			return len(a.ai.turns) > 0 || a.ai.showHistory.Get()
		}, func() {
			iconButton("plus", locales.AiNewChat(), a.newAIConversation)
		})
		iconButton("x", locales.AiClosePanel(), a.toggleAI)
	})
}

func (a *app) aiHistoryView() {
	p := &a.ai

	ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Padding(12), style.Gap(10)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(func() {
			ui.Text(func() string {
				_ = p.historyRev.Get()
				return locales.AiHistoryHeading(len(p.convs))
			}).Style(style.FontSize(design.TextBody), style.FontWeight(600), style.Grow(1), style.MinWidth(0))
			design.Button(locales.AiHistoryNewBtn()).Key("aiHistoryNewBtn").Style(style.Height(26), style.Padding(0, 10)).OnClick(a.newAIConversation)
			design.Button(locales.AiHistoryBackBtn()).Key("aiHistoryBackBtn").Style(style.Height(26), style.Padding(0, 10)).OnClick(func() {
				p.showHistory.Set(false)
			})
		})
		ui.Show(func() bool {
			_ = p.historyRev.Get()
			return len(p.convs) > 0
		}, func() {
			ui.SearchField(p.historySearch).
				Placeholder(locales.AiHistorySearchPH()).Key("aiHistorySearchInput").
				Style(style.NoShrink(true))
		})
		ui.ScrollView().Key("aiHistoryScroll").Style(style.Grow(1), style.MinHeight(0), style.PaddingRight(design.ScrollGutter)).Children(func() {
			ui.Show(func() bool {
				_ = p.historyRev.Get()
				return len(p.convs) == 0
			}, func() {
				ui.Box().Style(style.Padding(14), style.Radius(design.RadiusRow), style.Background(design.ColorHover)).Children(func() {
					ui.Text(locales.AiHistoryEmpty()).
						Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
				})
			})
			ui.Show(func() bool {
				_ = p.historyRev.Get()
				return len(p.convs) > 0
			}, func() {
				type aiHistoryKey struct {
					rev        int
					needle     string
					renamingID string
					curConvID  string
				}
				ui.DynamicOn(func() aiHistoryKey {
					return aiHistoryKey{
						rev:        p.historyRev.Get(),
						needle:     strings.ToLower(strings.TrimSpace(p.historySearch.Get())),
						renamingID: p.renamingConvID.Get(),
						curConvID:  p.convID,
					}
				}, func(hk aiHistoryKey) {
					ui.Column().Style(style.Gap(6)).Children(func() {
						shown := 0
						for _, conv := range p.convs {
							if conv == nil {
								continue
							}
							if hk.needle != "" && !aiConvMatchesSearch(conv, hk.needle) {
								continue
							}
							shown++
							item := conv
							isCur := item.ID == hk.curConvID
							rowBg := design.ColorHover
							rowBorder := design.ColorHairline
							if isCur {
								rowBg = style.Palette.Accent.Alpha(0.12)
								rowBorder = style.Palette.Accent.Alpha(0.35)
							}
							row := ui.Row().Style(style.Gap(6), style.Padding(8, 10), style.Radius(design.RadiusRow), style.Align(style.Center), style.Background(rowBg), style.BorderWidth(1), style.BorderColor(rowBorder))
							row.Children(func() {
								if hk.renamingID == item.ID {
									saveRename := func() {
										name := strings.TrimSpace(p.renameConvDraft.Peek())
										if name != "" {
											item.Title = name
											item.UpdatedAt = time.Now()
											if item.ID == p.convID {
												p.convTitle = name
											}
											a.persistAIConversation(a.currentAITabID(), item)
										}
										p.renamingConvID.Set("")
										p.touchHistory()
									}
									cancelRename := func() {
										p.renamingConvID.Set("")
									}
									ui.TextInput(p.renameConvDraft).
										Placeholder(locales.AiRenamePH()).
										OnSubmit(saveRename).
										Key("aiRenameConvInput").
										Style(style.Grow(1), style.MinWidth(0)).
										OnShortcut(0, ui.KeyEscape, cancelRename)
									design.Button(locales.Save()).Key("aiRenameSaveBtn:"+item.ID).Style(style.Height(24), style.Padding(0, 8)).OnClick(saveRename)
									iconButton("x", locales.AiRenameCancel(), cancelRename)
									return
								}
								openBtn := ui.ButtonBase().Key("aiConv:"+item.ID).Label(locales.AiOpenConvLabel(item.Title)).
									Style(style.Grow(1), style.MinWidth(0)).OnClick(func() {
									a.selectAIConversation(item.ID)
								})
								openBtn.Children(func() {
									ui.Column().Style(style.Gap(2)).Children(func() {
										ui.Row().Style(style.Gap(4), style.Align(style.Center)).Children(func() {
											if item.Pinned {
												ui.Icon(design.Icon("pin")).Style(style.FontSize(11), style.TextColor(style.Palette.Accent), style.NoShrink(true))
											}
											ui.Text(item.Title).Style(style.FontSize(design.TextBody), style.FontWeight(600), style.TextColor(style.Palette.
												Text), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
										})
										meta := locales.AiConvMeta(len(item.Turns), item.UpdatedAt.Format("15:04"))
										if isCur {
											meta += locales.AiConvCurrentSuffix()
										}
										if item.PendingApproval != nil {
											meta += locales.AiConvWaitingSuffix()
										} else if item.Loading {
											meta += locales.AiConvRunningSuffix()
										}
										ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
											if item.Loading {
												loading.BouncingDots(loading.Options{Size: 10, Color: style.Palette.Accent}).Label(locales.AiConvRunningLabel()).Style(style.NoShrink(true))
											}
											ui.Text(meta).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
										})
									})
								})
								pinTip := locales.AiPinConv()
								if item.Pinned {
									pinTip = locales.AiUnpinConv()
								}
								pinBtn := iconButton("pin", pinTip+" "+item.ID, func() {
									a.togglePinAIConversation(item.ID)
								}).Key("aiConvPin:" + item.ID).Tooltip(pinTip)
								if item.Pinned {
									pinBtn.Style(style.Background(style.Palette.Accent.Alpha(0.14)))
								}
								iconButton("pencil", locales.AiRenameConvLabel(item.ID), func() {
									p.renameConvDraft.Set(item.Title)
									p.renamingConvID.Set(item.ID)
								}).Key("aiConvRename:" + item.ID).Tooltip(locales.AiRenameConvTip())
								iconButton("trash-2", locales.AiDeleteConvLabel(item.ID), func() {
									a.deleteAIConversation(item.ID)
								}).Key("aiConvDel:" + item.ID).Tooltip(locales.AiDeleteConvTip())
							})
						}
						if shown == 0 && hk.needle != "" {
							ui.Text(locales.AiHistoryNoMatch()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
						}
					})
				})
			})
		})
	})
}

func aiConvMatchesSearch(conv *aiConversation, needle string) bool {
	if strings.Contains(strings.ToLower(conv.Title), needle) {
		return true
	}
	for _, tr := range conv.Turns {
		if strings.Contains(strings.ToLower(tr.query), needle) {
			return true
		}
		for _, st := range tr.steps {
			if st != nil && strings.Contains(strings.ToLower(st.Content), needle) {
				return true
			}
		}
	}
	return false
}

func (a *app) aiMessageStream() {
	p := &a.ai

	ui.Box().Style(style.Grow(1), style.MinHeight(0), style.Overflow(style.Clip)).Children(func() {
		// TrackScroll 只自动恢复非零偏移。回看首行时也要显式保存，避免重挂时 FollowEnd 跳到底部。
		ui.OnCleanup(func() {
			if p.scroll.Y() == 0 && p.scroll.MaxY() > 0 {
				p.scroll.ScrollTo(0, 0)
			}
		})
		// 让布局引擎在内容增长或视口缩小时跟随末尾，向上回看时保留阅读位置。
		ui.ScrollView().Key("aiScroll").Style(style.Size(style.Fill)).FollowEnd().TrackScroll(p.scroll).Children(func() {
			ui.Column().Style(style.Padding(12, design.ScrollGutter, 12, 12), style.Gap(14)).Children(func() {
				ui.Show(func() bool {
					_ = a.activeSig.Get()
					_ = a.tabsSig.Get()
					cur := a.current()
					if cur == nil {
						return false
					}
					h := cur.hostSig.Get()
					return h.Production && h.AIPolicy != hosts.AIPolicyDisabled
				}, func() {
					ui.Row().Key("aiProdGuardBanner").Style(style.Padding(7, 10), style.Gap(6), style.Align(style.Center), style.Radius(design.RadiusRow), style.Background(design.ColorDangerSoft), style.BorderWidth(1), style.BorderColor(design.ColorDanger.Alpha(0.32))).Children(func() {
						ui.Icon(design.Icon("shield-check")).Style(style.FontSize(13), style.TextColor(design.ColorDanger), style.NoShrink(true))
						ui.Text(locales.AiProdGuardBanner()).Style(style.FontSize(design.TextSmall-0.5), style.TextColor(design.ColorDanger), style.Grow(1), style.MinWidth(0))
					})
				})

				ui.Show(func() bool {
					_ = p.streamRev.Get()
					return len(p.turns) == 0 && p.contextError == ""
				}, a.aiWelcomeView)

				ui.Show(func() bool {
					_ = p.streamRev.Get()
					return p.contextError != "" && len(p.turns) == 0
				}, func() {
					ui.DynamicOn(p.streamRev.Get, func(_ int) {
						if p.contextError == "" || len(p.turns) > 0 {
							return
						}
						ui.Column().Style(style.Padding(10), style.Gap(6), style.Radius(design.RadiusRow), style.Background(design.ColorHover), style.BorderWidth(1), style.BorderColor(design.ColorHairline)).Children(func() {
							title := locales.AiCapturedErrTitle()
							if p.contextSource != "" {
								title += " · " + p.contextSource
							}
							ui.Text(title).Style(style.FontSize(design.TextSmall), style.FontWeight(600), style.TextColor(style.Palette.Accent))
							ui.Text(p.contextError).Style(style.FontSize(design.TextSmall), style.Font(design.FontTerminal), style.BreakAll(true), style.TextColor(style.Palette.TextMuted)).Selectable()
						})
					})
				})

				ui.Show(func() bool {
					_ = p.streamRev.Get()
					return p.prevConvSummary != "" && len(p.turns) == 0
				}, func() {
					ui.Row().Key("aiProviderSwitchBanner").Style(style.Padding(8, 10), style.Gap(8), style.Align(style.Center), style.Radius(design.RadiusRow), style.Background(style.Palette.
						Accent.Alpha(0.08)), style.BorderWidth(1), style.BorderColor(style.Palette.
						Accent.Alpha(0.24))).Children(func() {
						ui.Text(locales.AiProviderChangedBanner()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.Text), style.Grow(1), style.MinWidth(0))
						design.Button(locales.AiMigrateSummaryBtn()).Key("aiMigrateSummaryBtn").Style(style.Height(24), style.Padding(0, 8), style.NoShrink(true)).OnClick(func() {
							p.query.Set(p.prevConvSummary)
							p.prevConvSummary = ""
							p.touchStream()
						})
					})
				})

				ui.Show(p.takeover, func() {
					ui.Row().Key("aiTakeoverBanner").Style(style.Padding(8, 10), style.Gap(8), style.Align(style.Center), style.Radius(design.RadiusRow), style.Background(design.ColorDangerSoft), style.BorderWidth(1), style.BorderColor(design.ColorDanger.Alpha(0.35))).Children(func() {
						ui.Text(locales.AiTakeoverBanner()).Style(style.FontSize(design.TextSmall), style.FontWeight(500), style.TextColor(design.ColorDanger), style.Grow(1), style.MinWidth(0))
						design.Button(locales.AiResumeFromTakeoverBtn()).Key("aiResumeFromTakeoverBtn").Style(style.Height(24), style.Padding(0, 8), style.NoShrink(true)).OnClick(a.toggleAITakeover)
					})
				})

				ui.DynamicOn(p.streamRev.Get, func(_ int) {
					for i := range p.turns {
						p.turns[i].init()
						a.renderAITurn(i, &p.turns[i])
					}
				})

				ui.Show(func() bool {
					_ = p.streamRev.Get()
					return p.err != "" && (len(p.turns) == 0 || p.turns[len(p.turns)-1].err == "")
				}, func() {
					ui.DynamicOn(p.streamRev.Get, func(_ int) {
						if p.err == "" || (len(p.turns) > 0 && p.turns[len(p.turns)-1].err != "") {
							return
						}
						ui.Text(p.err).Key("aiError").Style(style.TextColor(design.ColorDanger), style.FontSize(design.TextSmall)).Selectable()
						ui.Show(func() bool {
							_ = a.settingsSig.Get()
							_ = a.localSig.Get()
							return len(a.configuredAIProfiles()) == 0
						}, func() {
							ui.Row().Style(style.Justify(style.Start)).Children(func() {
								design.Button(locales.AiGoSettings()).Key("aiGoSettingsBtn").Style(style.Height(26), style.Padding(0, 10)).OnClick(a.openAISettings)
							})
						})
					})
				})
			})
		})
		ui.Show(func() bool {
			return p.scroll.Y() > 2
		}, func() {
			ui.Box().Style(style.Position(style.Absolute), style.Top(0), style.Left(0), style.Right(0), style.Height(18)).PassThrough(true).AccessHidden(true).
				Material(glass.ScrollEdge{Background: design.ColorCard})
		})
		ui.Show(func() bool {
			my := p.scroll.MaxY()
			return my > 0 && p.scroll.Y() < my-2
		}, func() {
			ui.Box().Style(style.Position(style.Absolute), style.Bottom(0), style.Left(0), style.Right(0), style.Height(18)).PassThrough(true).AccessHidden(true).
				Material(glass.ScrollEdge{Bottom: true, Background: design.ColorCard})
		})
		ui.Show(func() bool {
			_ = p.streamRev.Get()
			my := p.scroll.MaxY()
			return p.scroll.Y() < my-0.5 && len(p.turns) > 0
		}, func() {
			btn := ui.ButtonBase().Key("aiScrollBottom").Style(style.Position(style.Absolute), style.Right(14), style.Bottom(12), style.Height(28), style.Padding(0, 12), style.Gap(5), style.Radius(14), style.Align(style.Center), style.Justify(style.Center), style.BorderWidth(1), style.BorderColor(design.ColorCardBorder), style.Shadow(style.BoxShadow{X: 0, Y: 4, Blur: 14, Spread: -4, Color: design.ColorCardShadow})).Label(locales.AiScrollToBottom()).Tooltip(locales.AiScrollToBottomTip()).
				Material(glass.Glass{Interactive: true})

			btn.Children(func() {
				ui.Icon(design.Icon("arrow-down")).Style(style.FontSize(12), style.TextColor(style.Palette.Accent))
				ui.Text(locales.AiScrollToBottom()).Style(style.FontSize(design.TextSmall), style.FontWeight(500), style.TextColor(style.Palette.Text), style.NoWrap(true))
			}).OnClick(func() {
				p.scrollToBottom()
			})
		})
	})
}

func (a *app) aiWelcomeView() {
	ui.Column().Style(style.Gap(10), style.Padding(8, 2)).Children(func() {
		ui.Row().Style(style.Gap(10), style.Align(style.Center), style.Padding(2, 0, 4, 0)).Children(func() {
			ui.Box().Style(style.Width(30), style.Height(30), style.Radius(8), style.Background(style.Palette.Accent.Alpha(0.12)), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
				ui.Icon(design.Icon("sparkles")).Style(style.FontSize(15), style.TextColor(style.Palette.Accent))
			})
			ui.Column().Style(style.Gap(2), style.Grow(1), style.MinWidth(0)).Children(func() {
				ui.Text(locales.AiWelcomeTitle()).Style(style.FontSize(design.TextBody), style.FontWeight(600))
				ui.Text(locales.AiWelcomeSubtitle()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"))
			})
		})
		ui.Show(func() bool {
			_ = a.settingsSig.Get()
			_ = a.localSig.Get()
			return len(a.configuredAIProfiles()) == 0
		}, func() {
			ui.Column().Style(style.Padding(10), style.Gap(8), style.Radius(design.RadiusRow), style.Background(design.ColorHover), style.BorderWidth(1), style.BorderColor(design.ColorHairline)).Children(func() {
				ui.Text(locales.AiOnboardHint()).
					Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
				ui.Row().Style(style.Gap(8)).Children(func() {
					design.Button(locales.AiOnboardOllamaBtn()).Key("aiOnboardOllamaBtn").Style(style.Height(26), style.Padding(0, 10)).OnClick(func() {
						a.openAISettings()
						if pr, ok := aiPresetByID("ollama"); ok {
							a.addOrEditAIProvider(pr)
						}
					})
					design.Button(locales.AiOnboardCloudBtn()).Key("aiOnboardCloudBtn").Style(style.Height(26), style.Padding(0, 10)).OnClick(a.openAISettings)
				})
			})
		})
		ui.Text(locales.AiQuickStarters()).
			Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorTextFaint))
		type aiStarterItem struct {
			key    string
			label  string
			desc   string
			prompt string
			attach []string
		}
		ui.DynamicOn(func() int {
			_ = a.activeSig.Get()
			_ = a.tabsSig.Get()
			curTab := a.current()
			if curTab == nil {
				return 0
			}
			if curTab.local {
				return 1
			}
			curHost := curTab.hostSig.Get()
			proto := (&curHost).EffectiveProtocol()
			if proto == hosts.ProtocolTelnet || proto == hosts.ProtocolSerial {
				return 2
			}
			return 3
		}, func(kind int) {
			var starters []aiStarterItem
			switch kind {
			case 0:
				starters = []aiStarterItem{
					{"starterInspect", locales.AiStarterHighLoadTitle(), locales.AiStarterHighLoadDesc(), "请给出一套通用的 Linux 服务器 CPU、内存、磁盘 I/O 高负载排查步骤与关键命令。", nil},
					{"starterDiagnose", locales.AiStarterScriptTitle(), locales.AiStarterScriptDesc(), "请帮我编写一个只读的系统健康巡检 Shell 脚本，包含磁盘、内存与服务检查。", nil},
				}
			case 1:
				starters = []aiStarterItem{
					{"starterInspect", locales.AiStarterLocalInfoTitle(), locales.AiStarterLocalInfoDesc(), "请检查本机系统版本、CPU、内存、磁盘空间以及常见开发工具状态并汇总。", []string{"host"}},
					{"starterDiagnose", locales.AiStarterAnalyzeErrTitle(), locales.AiStarterAnalyzeErrDesc(), "请读取当前终端最近的输出和报错信息，分析根因并给出排查与修复建议。", []string{"terminal", "host"}},
					{"starterPorts", locales.AiStarterLocalPortsTitle(), locales.AiStarterLocalPortsDesc(), "请检查本机当前正在监听的端口和对应进程，列出端口、协议与进程名。", []string{"host"}},
				}
			case 2:
				starters = []aiStarterItem{
					{"starterDiagnose", locales.AiStarterScreenTitle(), locales.AiStarterScreenDesc(), "请读取当前终端屏幕输出，分析设备当前状态、报错原因并给出下一步建议命令。", []string{"terminal"}},
					{"starterInspect", locales.AiStarterDeviceCmdTitle(), locales.AiStarterDeviceCmdDesc(), "请根据当前终端上下文，生成适合在当前设备上执行的只读状态检查命令并填入终端供我确认。", []string{"terminal"}},
				}
			default:
				starters = []aiStarterItem{
					{"starterInspect", locales.AiStarterServerInfoTitle(), locales.AiStarterServerInfoDesc(), "这台服务器配置和当前运行状态如何？请主动检查系统内核、CPU、内存、磁盘、网络接口、关键进程与监听端口并汇总成表格。", []string{"host"}},
					{"starterDiagnose", locales.AiStarterAnalyzeErrTitle(), locales.AiStarterAnalyzeErrDesc(), "请读取当前终端最近的输出和报错信息，分析根因并给出排查与修复建议。", []string{"terminal", "host"}},
					{"starterPorts", locales.AiStarterPortsTitle(), locales.AiStarterPortsDesc(), "请检查当前服务器正在监听的端口和主要进程占用情况，列出端口、协议与对应服务。", []string{"host"}},
					{"starterDisk", locales.AiStarterDiskTitle(), locales.AiStarterDiskDesc(), "请排查这台主机的磁盘分区使用率、大目录及内存占用最高的进程。", []string{"host"}},
				}
			}
			for _, st := range starters {
				item := st
				b := ui.ButtonBase().Key(item.key).Label(item.label).Style(
					style.Padding(8, 10),
					style.Radius(design.RadiusRow),
					style.Background(design.ColorHover),
					style.BorderWidth(1),
					style.BorderColor(design.ColorHairline),
					design.Hover,
					style.Hover(style.Background(design.ColorSelected)),
				)
				b.Children(func() {
					ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
						ui.Icon(design.Icon("sparkles")).Style(style.FontSize(13), style.TextColor(style.Palette.Accent), style.NoShrink(true))
						ui.Column().Style(style.Gap(1), style.Grow(1), style.MinWidth(0)).Children(func() {
							ui.Text(item.label).Style(style.FontSize(design.TextBody), style.FontWeight(500), style.SingleLine(true), style.Ellipsis("…"))
							ui.Text(item.desc).Style(style.FontSize(design.TextSmall-0.5), style.TextColor(design.ColorTextFaint), style.SingleLine(true), style.Ellipsis("…"))
						})
					})
				}).OnClick(func() {
					for _, att := range item.attach {
						a.attachAIContext(att)
					}
					a.startAgentRun(item.label, item.prompt, a.ai.attachedContexts, "")
					a.ai.attachedContexts = nil
					a.ai.touchComposer()
				})
			}
		})

		ui.Show(func() bool {
			_ = a.ai.historyRev.Get()
			return len(a.ai.convs) > 0
		}, func() {
			ui.DynamicOn(a.ai.historyRev.Get, func(_ int) {
				if len(a.ai.convs) == 0 {
					return
				}
				ui.Column().Style(style.Gap(6), style.Padding(6, 0, 0, 0)).Children(func() {
					ui.Row().Style(style.Align(style.Center)).Children(func() {
						ui.Text(locales.AiRecentConvs()).Style(style.FontSize(design.TextSmall), style.FontWeight(600), style.TextColor(style.Palette.TextMuted), style.Grow(1))
						if len(a.ai.convs) > 3 {
							design.Button(locales.AiViewAllHistory()).Key("aiWelcomeAllHistory").Style(style.Height(22), style.Padding(0, 8)).OnClick(func() {
								saveActiveConversation(&a.ai)
								a.ai.showHistory.Set(true)
								a.ai.touchHistory()
							})
						}
					})
					limit := min(3, len(a.ai.convs))
					for i := 0; i < limit; i++ {
						conv := a.ai.convs[i]
						if conv == nil {
							continue
						}
						item := conv
						rb := ui.ButtonBase().Key("aiRecentConv:"+item.ID).Label(locales.AiRestoreConvLabel(item.Title)).
							Style(
								style.Padding(7, 10),
								style.Radius(design.RadiusRow),
								style.Background(design.ColorHover),
								style.BorderWidth(1),
								style.BorderColor(design.ColorHairline),
								design.Hover,
								style.Hover(style.Background(design.ColorSelected)),
							)
						rb.Children(func() {
							ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
								ui.Icon(design.Icon("history")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
								ui.Text(item.Title).Style(style.FontSize(design.TextSmall), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
								ui.Text(locales.AiTurnsCount(len(item.Turns))).Style(style.FontSize(design.TextSmall-1), style.TextColor(design.ColorTextFaint), style.NoShrink(true))
							})
						}).OnClick(func() {
							a.selectAIConversation(item.ID)
						})
					}
				})
			})
		})
	})
}

func turnAnswerText(turn *aiTurn) string {
	var parts []string
	for _, s := range turn.steps {
		if txt := strings.TrimSpace(s.Content); txt != "" {
			parts = append(parts, txt)
		}
	}
	if len(parts) == 0 && strings.TrimSpace(turn.explanation) != "" {
		parts = append(parts, strings.TrimSpace(turn.explanation))
	}
	return strings.Join(parts, "\n\n")
}

func aiTurnActivityStatus(turn *aiTurn, pendingApproval *aiApproval) (phase string, kind string) {
	if pendingApproval != nil {
		return locales.AiStatusWaitingApproval(), "approval"
	}
	if turn != nil && len(turn.steps) > 0 {
		last := turn.steps[len(turn.steps)-1]
		if last != nil {
			var runningTools []*aiToolRecord
			for _, tl := range last.Tools {
				if tl != nil && tl.Status == toolRunning {
					runningTools = append(runningTools, tl)
				}
			}
			if len(runningTools) > 1 {
				return locales.AiStatusParallelTools(len(runningTools)), "tool"
			}
			if len(runningTools) == 1 {
				summary := strings.TrimSpace(runningTools[0].Summary)
				if summary == "" {
					summary = runningTools[0].Name
				}
				return locales.AiStatusRunningTool(summary), "tool"
			}
			if strings.TrimSpace(last.Content) != "" {
				return locales.AiStatusStreaming(), "stream"
			}
			if strings.TrimSpace(last.Thinking) != "" {
				return locales.AiStatusThinking(max(last.Step, 1)), "think"
			}
			if len(turn.steps) > 1 {
				return locales.AiStatusAnalyzing(max(last.Step, 1)), "think"
			}
		}
	}
	return locales.AiStatusConnecting(), "connect"
}

func (a *app) renderAITurn(turnIdx int, turn *aiTurn) {
	c := ui.Current()
	turn.init()
	ui.Column().Style(style.Gap(10)).Children(func() {
		// 用户消息气泡
		ui.Row().Style(style.Justify(style.End), style.Gap(4), style.Align(style.End)).Children(func() {
			if turn.prompt != "" {
				forkIdx := turnIdx
				editPrompt, editAtt := turn.prompt, slices.Clone(turn.attachedIDs)
				ui.Show(func() bool {
					_ = turn.statusRevSig.Get()
					return !turn.running && !a.ai.loadingSig.Get()
				}, func() {
					iconButton("columns-2", locales.AiForkChat(), func() {
						a.forkAIConversationAt(forkIdx)
					}).Key(fmt.Sprintf("aiTurnFork:%d", forkIdx)).Tooltip(locales.AiForkChat())
					iconButton("pencil", locales.AiEditResend(), func() {
						a.ai.query.Set(editPrompt)
						a.ai.attachedContexts = slices.Clone(editAtt)
						a.ai.touchComposer()
					}).Key(fmt.Sprintf("aiTurnEdit:%d", forkIdx)).Tooltip(locales.AiEditResendTip())
				})
			}
			ui.Column().Style(style.MaxWidth(340), style.Padding(8, 12), style.Gap(4), style.Radius(design.RadiusRow), style.Background(style.Palette.
				Accent.Alpha(0.13)), style.BorderWidth(1), style.BorderColor(style.Palette.
				Accent.Alpha(0.24))).Children(func() {
				if len(turn.contextTags) > 0 {
					ui.Row().Style(style.Gap(4), style.Wrap(true)).Children(func() {
						for _, tag := range turn.contextTags {
							ui.Box().Style(style.Padding(1, 6), style.Radius(4), style.Background(design.ColorCard)).Children(func() {
								ui.Text(tag).Style(style.FontSize(design.TextSmall-1), style.TextColor(style.Palette.Accent))
							})
						}
					})
				}
				ui.Text(turn.query).Style(style.FontSize(design.TextBody)).Selectable()
			})
		})

		ui.Show(func() bool {
			_ = turn.statusRevSig.Get()
			_ = turn.stepsRevSig.Get()
			return turn.running || len(turn.steps) > 0 || turn.explanation != "" || len(turn.commands) > 0 || turn.err != ""
		}, func() {
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Icon(design.Icon("sparkles")).Style(style.FontSize(13), style.TextColor(style.Palette.Accent), style.NoShrink(true))
				ui.Text("AI Agent").Style(style.FontSize(design.TextSmall), style.FontWeight(600), style.TextColor(style.Palette.Text), style.NoShrink(true))
				if turn.modelName != "" {
					ui.Text(turn.modelName).Style(style.FontSize(design.TextSmall-1), style.TextColor(design.ColorTextFaint), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0))
				}
			})
		})

		// 多轮推理与工具步骤
		ui.Show(func() bool {
			_ = turn.statusRevSig.Get()
			return turn.compactedNotice != ""
		}, func() {
			ui.Row().Style(style.Padding(4, 8), style.Radius(6), style.Background(style.Palette.Accent.Alpha(0.08)), style.BorderWidth(1), style.BorderColor(style.Palette.Accent.Alpha(0.22))).Children(func() {
				ui.Text(func() string {
					_ = turn.statusRevSig.Get()
					return turn.compactedNotice
				}).Style(style.FontSize(design.TextSmall-0.5), style.TextColor(style.Palette.Accent))
			})
		})

		type aiStepEntry struct {
			idx  int
			step *aiStepRecord
		}
		ui.For(func() []aiStepEntry {
			_ = turn.stepsRevSig.Get()
			out := make([]aiStepEntry, 0, len(turn.steps))
			for sIdx, step := range turn.steps {
				if step == nil {
					continue
				}
				step.init(!turn.running)
				out = append(out, aiStepEntry{idx: sIdx, step: step})
			}
			return out
		}, func(e aiStepEntry) *aiStepRecord { return e.step }, func(e aiStepEntry) {
			sIdx := e.idx
			step := e.step
			step.init(!turn.running)

			ui.Show(func() bool {
				_ = step.thinkRevSig.Get()
				return strings.TrimSpace(step.Thinking) != ""
			}, func() {
				ui.Column().Key(fmt.Sprintf("aiThink:%d:%d", turnIdx, sIdx)).Style(style.Padding(6, 10), style.Radius(design.RadiusRow), style.Background(design.ColorHover)).Children(func() {
					ui.DynamicOn(func() string {
						_ = step.thinkRevSig.Get()
						_ = turn.statusRevSig.Get()
						if step.ThinkingSeconds > 0 {
							return locales.AiThoughtSeconds(step.ThinkingSeconds)
						}
						if !turn.running {
							return locales.AiThoughtDone()
						}
						return locales.AiThoughtRunning()
					}, func(label string) {
						ui.Collapsible(label, step.thinkExpandedSig, func() {
							ui.Text(func() string {
								_ = step.thinkRevSig.Get()
								return step.Thinking
							}).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted)).Selectable()
						})
					})
				})
			})

			a.renderStepTools(turnIdx, sIdx, step)

			ui.Show(func() bool {
				return strings.TrimSpace(step.contentSig.Get()) != ""
			}, func() {
				markdown.Stream(step.contentSig, step.doneSig, a.aiMarkdownOptions())
			})
		})

		// 兼容旧结构直接填充 explanation / commands 的情况
		ui.Show(func() bool {
			_ = turn.statusRevSig.Get()
			_ = turn.stepsRevSig.Get()
			return len(turn.steps) == 0 && !turn.running && (turn.explanation != "" || len(turn.commands) > 0)
		}, func() {
			ui.DynamicOn(func() int {
				_ = turn.statusRevSig.Get()
				return len(turn.explanation) + len(turn.commands)*31
			}, func(_ int) {
				var md strings.Builder
				if turn.explanation != "" {
					md.WriteString(turn.explanation)
				}
				for _, cmd := range turn.commands {
					if md.Len() > 0 {
						md.WriteString("\n\n")
					}
					md.WriteString("```bash\n" + cmd + "\n```")
				}
				markdown.View(md.String(), a.aiMarkdownOptions())
			})
		})

		// 运行中始终展示明确阶段反馈与动态指示器（包括首包等待、思考停顿与工具间隙）
		ui.Show(func() bool {
			_ = turn.statusRevSig.Get()
			return turn.running
		}, func() {
			type turnStatusKey struct {
				phase string
				kind  string
			}
			ui.Row().Key(fmt.Sprintf("aiTurnStatus:%d", turnIdx)).Style(style.Padding(7, 10), style.Gap(8), style.Align(style.Center), style.Radius(design.RadiusRow), style.Background(style.Palette.
				Accent.Alpha(0.08)), style.BorderWidth(1), style.BorderColor(style.Palette.
				Accent.Alpha(0.22))).Children(func() {
				ui.DynamicOn(func() turnStatusKey {
					_ = turn.statusRevSig.Get()
					_ = a.ai.approvalRev.Get()
					var activeApproval *aiApproval
					if turnIdx == len(a.ai.turns)-1 {
						activeApproval = a.ai.pendingApproval
					}
					phase, kind := aiTurnActivityStatus(turn, activeApproval)
					if turn.retryNotice != "" && activeApproval == nil {
						phase = turn.retryNotice
					}
					return turnStatusKey{phase: phase, kind: kind}
				}, func(sk turnStatusKey) {
					switch sk.kind {
					case "think":
						loading.Orbit(loading.Options{Size: 14, Color: style.Palette.Accent}).Label(sk.phase).Style(style.NoShrink(true))
					case "tool":
						loading.Arc(loading.Options{Size: 13, Color: style.Palette.Accent}).Label(sk.phase).Style(style.NoShrink(true))
					case "approval":
						loading.Pulse(loading.Options{Size: 13, Color: style.Palette.Accent}).Label(sk.phase).Style(style.NoShrink(true))
					default:
						loading.BouncingDots(loading.Options{Size: 13, Color: style.Palette.Accent}).Label(sk.phase).Style(style.NoShrink(true))
					}
					ui.Text(sk.phase).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.Text), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
				})
				ui.Show(func() bool {
					_ = a.ai.clockTick.Get()
					return !turn.startedAt.IsZero() && int(time.Since(turn.startedAt).Seconds()) > 0
				}, func() {
					ui.Text(func() string {
						_ = a.ai.clockTick.Get()
						return fmt.Sprintf("%ds", int(time.Since(turn.startedAt).Seconds()))
					}).Style(style.FontSize(design.TextSmall-1), style.TextColor(design.ColorTextFaint), style.FontFeatures("tnum"), style.NoShrink(true))
				})
			})
		})

		ui.Show(func() bool {
			_ = turn.statusRevSig.Get()
			return turn.err != ""
		}, func() {
			ui.Column().Style(style.Gap(6)).Children(func() {
				ui.Text(func() string {
					_ = turn.statusRevSig.Get()
					return turn.err
				}).Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorDanger)).Selectable()
				ui.Show(func() bool {
					_ = turn.statusRevSig.Get()
					return !turn.running && !a.ai.loadingSig.Get()
				}, func() {
					type errActionsKey struct {
						rev        int
						noProfiles bool
						isLast     bool
						mutating   bool
						unknown    bool
						reachedMax bool
						hasPrompt  bool
					}
					ui.DynamicOn(func() errActionsKey {
						_ = a.settingsSig.Get()
						_ = a.localSig.Get()
						return errActionsKey{
							rev:        turn.statusRevSig.Get(),
							noProfiles: len(a.configuredAIProfiles()) == 0,
							isLast:     turnIdx == len(a.ai.turns)-1,
							mutating:   turn.hadMutatingTool,
							unknown:    turn.hasUnknownOutcome,
							reachedMax: turn.reachedMax,
							hasPrompt:  turn.prompt != "",
						}
					}, func(k errActionsKey) {
						ui.Row().Style(style.Gap(8)).Children(func() {
							if k.hasPrompt {
								retryPrompt, retryQuery, retryAtt, retryExtra := turn.prompt, turn.query, turn.attachedIDs, turn.extraErr
								replaceIdx := -1
								if k.isLast {
									replaceIdx = turnIdx
								}
								if k.mutating || k.unknown {
									design.Button(locales.AiRetryExplainOnly()).Key(fmt.Sprintf("aiRetryExplain:%d", turnIdx)).Style(style.Height(24), style.Padding(0, 10)).OnClick(func() {
										obs := aiModeObserver
										a.startAgentRunAtWithMode(retryQuery, retryPrompt, retryAtt, retryExtra, replaceIdx, &obs)
									})
									if k.unknown {
										design.Button(locales.AiCheckRemoteState()).Key(fmt.Sprintf("aiCheckStateBtn:%d", turnIdx)).Style(style.Height(24), style.Padding(0, 10)).OnClick(func() {
											obs := aiModeObserver
											a.startAgentRunAtWithMode(locales.AiCheckRemoteStateTitle(), "上次操作过程中连接中断导致结果未知，请仅使用只读工具检查目标文件/服务当前实际状态，不要重复执行变更。", nil, "", -1, &obs)
										})
									}
								} else {
									design.Button(locales.AiRetry()).Key(fmt.Sprintf("aiRetryTurn:%d", turnIdx)).Style(style.Height(24), style.Padding(0, 10)).OnClick(func() {
										a.startAgentRunAt(retryQuery, retryPrompt, retryAtt, retryExtra, replaceIdx)
									})
								}
							}
							if k.reachedMax && k.isLast {
								design.PrimaryButton(locales.AiContinueBtn()).Key("aiContinueBtn").Style(style.Height(24), style.Padding(0, 10)).OnClick(func() {
									a.startAgentRun(locales.AiContinueRunTitle(), "请基于上面的排查进度继续执行剩余步骤。", nil, "")
								})
							}
							if k.noProfiles {
								design.Button(locales.AiGoSettings()).Key(fmt.Sprintf("aiTurnGoSettings:%d", turnIdx)).Style(style.Height(24), style.Padding(0, 10)).OnClick(a.openAISettings)
							}
						})
					})
				})
			})
		})

		ui.Show(func() bool {
			_ = turn.statusRevSig.Get()
			return !turn.running && (turn.usage.TotalTokens > 0 || turnAnswerText(turn) != "")
		}, func() {
			type footerKey struct {
				statusRev int
				loading   bool
				isLast    bool
			}
			ui.DynamicOn(func() footerKey {
				return footerKey{
					statusRev: turn.statusRevSig.Get(),
					loading:   a.ai.loadingSig.Get(),
					isLast:    turnIdx == len(a.ai.turns)-1,
				}
			}, func(k footerKey) {
				answerText := turnAnswerText(turn)
				if turn.usage.TotalTokens == 0 && answerText == "" {
					return
				}
				ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
					if turn.usage.TotalTokens > 0 {
						u := turn.usage
						usageLine := locales.AiUsageLine(
							formatIntComma(u.TotalTokens), formatIntComma(u.PromptTokens), formatIntComma(u.CompletionTokens))
						if u.CachedTokens > 0 {
							usageLine += locales.AiUsageCached(formatIntComma(u.CachedTokens))
						}
						if u.ReasoningTokens > 0 {
							usageLine += locales.AiUsageReasoning(formatIntComma(u.ReasoningTokens))
						}
						ui.Text(usageLine).Style(style.FontSize(design.TextSmall-0.5), style.TextColor(design.ColorTextFaint), style.FontFeatures("tnum"), style.Grow(1), style.MinWidth(0))
					} else {
						ui.Box().Style(style.Grow(1))
					}
					if !k.loading && k.isLast && turn.prompt != "" {
						regenPrompt, regenQuery, regenAtt, regenExtra := turn.prompt, turn.query, turn.attachedIDs, turn.extraErr
						design.Button(locales.AiRegenerate()).Key(fmt.Sprintf("aiRegenerateTurn:%d", turnIdx)).Style(style.Height(22), style.Padding(0, 8), style.NoShrink(true)).OnClick(func() {
							a.startAgentRunAt(regenQuery, regenPrompt, regenAtt, regenExtra, turnIdx)
						})
					}
					if answerText != "" {
						design.Button(locales.AiCopyAnswer()).Key(fmt.Sprintf("aiCopyAnswer:%d", turnIdx)).Style(style.Height(22), style.Padding(0, 8), style.NoShrink(true)).OnClick(func() {
							c.WriteClipboard(answerText)
							a.toast(ui.Toast{Title: locales.AiAnswerCopied()})
						})
					}
				})
			})
		})
	})
}

func isDoneReadOnlyToolRecord(tl *aiToolRecord) bool {
	if tl == nil || tl.Status != toolDone {
		return false
	}
	switch tl.Name {
	case "host_info", "terminal_read", "sftp_list", "sftp_read", "tool_output_read":
		return true
	default:
		return false
	}
}

func (a *app) renderStepTools(turnIdx, sIdx int, step *aiStepRecord) {
	if step == nil {
		return
	}
	step.init(false)
	groupRev := ui.NewSignal(0)
	ui.DynamicOn(func() string {
		_ = step.toolsRevSig.Get()
		_ = groupRev.Get()
		var sb strings.Builder
		for i, tl := range step.Tools {
			if tl == nil {
				sb.WriteByte('?')
				continue
			}
			tl.init()
			_ = tl.revSig.Get()
			sb.WriteByte(byte('0' + tl.Status))
			groupKey := fmt.Sprintf("%d:%d:%d", turnIdx, sIdx, i)
			if a.ai.expandedToolGroups != nil && a.ai.expandedToolGroups[groupKey] {
				sb.WriteByte('+')
			}
		}
		return sb.String()
	}, func(_ string) {
		tools := step.Tools
		n := len(tools)
		i := 0
		for i < n {
			if isDoneReadOnlyToolRecord(tools[i]) {
				j := i
				for j < n && isDoneReadOnlyToolRecord(tools[j]) {
					j++
				}
				if j-i >= 3 {
					groupKey := fmt.Sprintf("%d:%d:%d", turnIdx, sIdx, i)
					expanded := a.ai.expandedToolGroups != nil && a.ai.expandedToolGroups[groupKey]
					ui.Column().Style(style.Padding(7, 10), style.Gap(6), style.Radius(design.RadiusRow), style.Background(design.ColorHover), style.BorderWidth(1), style.BorderColor(design.ColorHairline)).Children(func() {
						hdr := ui.ButtonBase().Key("aiToolGroup:" + groupKey).Expanded(expanded).OnClick(func() {
							if a.ai.expandedToolGroups == nil {
								a.ai.expandedToolGroups = map[string]bool{}
							}
							a.ai.expandedToolGroups[groupKey] = !a.ai.expandedToolGroups[groupKey]
							groupRev.Update(func(n int) int { return n + 1 })
						})
						hdr.Children(func() {
							ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
								ui.Box().Style(style.Width(7), style.Height(7), style.Radius(4), style.Background(design.ColorLive), style.NoShrink(true))
								ui.Text(locales.AiReadOnlyGroupDone(j-i)).Style(style.FontSize(design.TextSmall), style.FontWeight(500), style.Grow(1), style.MinWidth(0))
								disclosureArrow(expanded, 12)
							})
						})
						if expanded {
							for k := i; k < j; k++ {
								a.renderToolCard(turnIdx, sIdx, k, tools[k])
							}
						}
					})
					i = j
					continue
				}
			}
			a.renderToolCard(turnIdx, sIdx, i, tools[i])
			i++
		}
	})
}

func (a *app) renderToolCard(turnIdx, sIdx, tIdx int, tool *aiToolRecord) {
	if tool == nil {
		return
	}
	tool.init()
	c := ui.Current()

	ui.Column().Style(style.Padding(7, 10), style.Gap(6), style.Radius(design.RadiusRow), style.Background(design.ColorHover), style.BorderWidth(1), style.BorderColor(design.ColorHairline)).Children(func() {
		hdr := ui.ButtonBase().Key(fmt.Sprintf("aiTool:%d:%d:%d", turnIdx, sIdx, tIdx)).Expanded(tool.expandedSig).
			OnClick(func() {
				tool.Expanded = !tool.Expanded
				tool.expandedSig.Set(tool.Expanded)
			})
		hdr.Children(func() {
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.DynamicOn(func() aiToolStatus {
					_ = tool.revSig.Get()
					return tool.Status
				}, func(st aiToolStatus) {
					switch st {
					case toolRunning:
						loading.Arc(loading.Options{Size: 12, Color: style.Palette.Accent}).Label(locales.AiToolRunningLabel()).Style(style.NoShrink(true))
					case toolWaitingApproval:
						loading.Pulse(loading.Options{Size: 12, Color: style.Palette.Accent}).Label(locales.AiToolWaitingLabel()).Style(style.NoShrink(true))
					default:
						dotColor := style.Palette.Accent
						switch st {
						case toolDone:
							dotColor = design.ColorLive
						case toolSoftGuarded:
							dotColor = style.Palette.Accent
						case toolError, toolDenied, toolUnknown:
							dotColor = design.ColorDanger
						}
						ui.Box().Style(style.Width(7), style.Height(7), style.Radius(4), style.Background(dotColor), style.NoShrink(true))
					}
				})
				if tool.PaneLabel != "" {
					ui.Text(tool.PaneLabel).Style(style.FontSize(design.TextSmall-1), style.TextColor(design.ColorTextFaint), style.NoShrink(true))
				}
				ui.Text(func() string {
					_ = tool.revSig.Get()
					return tool.Summary
				}).Style(style.FontSize(design.TextSmall), style.Font(design.FontTerminal), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
				ui.DynamicOn(func() string {
					_ = tool.revSig.Get()
					return tool.DecisionTag
				}, func(tag string) {
					switch tag {
					case "readonly":
						chip(locales.AiToolTagReadOnly(), style.Palette.TextMuted, design.ColorChip)
					case "session":
						chip(locales.AiToolTagSession(), style.Palette.Accent, style.Palette.Accent.Alpha(0.12))
					case "grant":
						chip(locales.AiToolTagGrant(), style.Palette.Accent, style.Palette.Accent.Alpha(0.12))
					case "plan":
						chip(locales.AiToolTagPlan(), design.ColorLive, design.ColorLive.Alpha(0.12))
					case "user":
						chip(locales.AiToolTagUser(), design.ColorLive, design.ColorLive.Alpha(0.12))
					case "soft_guard":
						chip(locales.AiToolTagSoftGuard(), style.Palette.Accent, style.Palette.Accent.Alpha(0.12))
					case "timeout":
						chip(locales.AiToolTagTimeout(), design.ColorDanger, design.ColorDangerSoft)
					case "blocked":
						chip(locales.AiToolTagBlocked(), design.ColorDanger, design.ColorDangerSoft)
					}
				})
				ui.Text(func() string {
					_ = tool.revSig.Get()
					if tool.Status == toolRunning {
						_ = a.ai.clockTick.Get()
					}
					switch tool.Status {
					case toolWaitingApproval:
						return locales.AiToolStatusPending()
					case toolDone:
						return locales.AiToolStatusDone()
					case toolSoftGuarded:
						return locales.AiToolStatusSoftGuarded()
					case toolError:
						return locales.AiToolStatusError()
					case toolDenied:
						return locales.AiToolStatusDenied()
					case toolUnknown:
						return locales.AiToolStatusUnknown()
					default:
						if !tool.StartedAt.IsZero() {
							if sec := int(time.Since(tool.StartedAt).Seconds()); sec >= 1 {
								return locales.AiToolStatusRunningSec(sec)
							}
						}
						return locales.AiToolStatusRunning()
					}
				}).Style(style.FontSize(design.TextSmall-1), style.TextColor(design.ColorTextFaint), style.FontFeatures("tnum"), style.NoShrink(true))
				disclosureArrow(tool.expandedSig, 12)
			})
		})
		ui.Show(func() bool {
			_ = tool.revSig.Get()
			return tool.Status == toolRunning && !tool.expandedSig.Get() && captureTermTail(tool.Output, 5) != ""
		}, func() {
			ui.Box().Style(style.Padding(5, 8), style.Radius(6), style.Background(design.ColorCard), style.BorderWidth(1), style.BorderColor(design.ColorHairline)).Children(func() {
				ui.Text(func() string {
					_ = tool.revSig.Get()
					return captureTermTail(tool.Output, 5)
				}).Style(style.FontSize(design.TextSmall-0.5), style.Font(design.FontTerminal), style.BreakAll(true), style.TextColor(style.Palette.TextMuted)).Selectable()
			})
		})
		ui.Show(tool.expandedSig, func() {
			ui.DynamicOn(tool.revSig.Get, func(_ int) {
				if tool.RedactedCount > 0 {
					ui.Row().Style(style.Gap(6)).Children(func() {
						chip(locales.AiToolRedactedChip(tool.RedactedCount), style.Palette.Accent, style.Palette.Accent.Alpha(0.12))
					})
				}
				if strings.TrimSpace(tool.Args) != "" {
					ui.Text(tool.Args).Style(style.FontSize(design.TextSmall-0.5), style.Font(design.FontTerminal), style.BreakAll(true), style.TextColor(style.Palette.TextMuted)).Selectable()
				}
				if strings.TrimSpace(tool.Output) != "" {
					out := tool.Output
					truncatedPreview := false
					if len(out) > 2400 {
						truncatedPreview = true
						cut := 2400
						for cut > 0 && !utf8.RuneStart(out[cut]) {
							cut--
						}
						out = out[:cut] + locales.AiToolPreviewTruncated()
					}
					ui.Box().Style(style.Padding(6, 8), style.Radius(6), style.Background(design.ColorCard), style.BorderWidth(1), style.BorderColor(design.ColorHairline)).Children(func() {
						ui.Text(out).Style(style.FontSize(design.TextSmall-0.5), style.Font(design.FontTerminal), style.BreakAll(true), style.TextColor(style.Palette.TextMuted)).Selectable()
					})
					ui.Row().Style(style.Gap(6), style.Justify(style.End)).Children(func() {
						design.Button(locales.AiCopyOutput()).Key(fmt.Sprintf("aiToolCopyOut:%d:%d:%d", turnIdx, sIdx, tIdx)).Style(style.Height(22), style.Padding(0, 8)).OnClick(func() {
							c.WriteClipboard(tool.Output)
							a.toast(ui.Toast{Title: locales.AiToolOutputCopied()})
						})
						if truncatedPreview || len(tool.Output) > 600 {
							design.Button(locales.AiViewFullOutput()).Key(fmt.Sprintf("aiToolFullOut:%d:%d:%d", turnIdx, sIdx, tIdx)).Style(style.Height(22), style.Padding(0, 8)).OnClick(func() {
								a.ai.fullOutputTitle.Set(tool.Summary)
								a.ai.fullOutputText.Set(tool.Output)
								a.ai.fullOutputScroll.ScrollTo(0, 0)
								a.ai.fullOutputOpen.Set(true)
							})
						}
					})
				}
			})
		})
		ui.Show(func() bool {
			_ = tool.revSig.Get()
			return tool.Status == toolDone && tool.Rollback != nil
		}, func() {
			ui.DynamicOn(func() bool {
				_ = tool.revSig.Get()
				return tool.Rollback != nil && tool.Rollback.RolledBack
			}, func(rolledBack bool) {
				ui.Row().Style(style.Gap(6), style.Justify(style.End)).Children(func() {
					if rolledBack {
						ui.Text(locales.AiRolledBack()).Style(style.FontSize(design.TextSmall-0.5), style.TextColor(design.ColorTextFaint))
					} else {
						rbTool := tool
						design.Button(locales.AiRollback()).Key(fmt.Sprintf("aiToolRollback:%d:%d:%d", turnIdx, sIdx, tIdx)).Style(style.Height(22), style.Padding(0, 8)).OnClick(func() {
							a.ai.rollbackTool = rbTool
							a.ai.rollbackOpen.Set(true)
						})
					}
				})
			})
		})
	})
}

func isShellCodeLang(lang string) bool {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "", "sh", "bash", "zsh", "shell", "console", "fish", "ash", "dash":
		return true
	default:
		return false
	}
}

func (a *app) aiMarkdownOptions() *markdown.Options {
	if a.aiMdOpts == nil {
		c := ui.Current()
		a.aiMdOpts = &markdown.Options{
			Theme: &markdown.Theme{
				FontSize:            design.TextBody,
				CodeFont:            design.FontTerminal,
				CodeBlockBackground: design.ColorCard,
				CodeBlockBorder:     design.ColorCardBorder,
				CodeBlockRadius:     8,
			},
			WrapCode: true,
			Reveal:   &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1},
			OnLink: func(url string) bool {
				if strings.HasPrefix(url, "#") {
					return false
				}
				if a.openURL == nil || a.openURL(url) != nil {
					if c != nil {
						c.WriteClipboard(url)
					}
					a.toast(ui.Toast{Title: locales.AiOpenLinkFallback()})
				}
				return true
			},
			CodeBlock: func(b *markdown.CodeBlockView) {
				curCtx := ui.Current()
				if curCtx == nil {
					curCtx = c
				}
				isShell := isShellCodeLang(b.Language)
				langLabel := strings.TrimSpace(b.Language)
				if langLabel == "" {
					if isShell {
						langLabel = "shell"
					} else {
						langLabel = "code"
					}
				}
				copyLabel := locales.AiCopyCode()
				copyToast := locales.AiCodeCopied()
				if isShell {
					copyLabel = locales.AiCopyCommand()
					copyToast = locales.AiCmdCopied()
				}
				isMultiline := func() bool {
					return strings.ContainsAny(strings.TrimRight(b.Code(), "\r\n"), "\r\n")
				}
				ui.Column().Style(style.Radius(8), style.Background(design.ColorCard), style.BorderWidth(1), style.BorderColor(design.ColorCardBorder), style.Overflow(style.Clip)).Children(func() {
					ui.Row().Style(style.Padding(5, 8), style.Gap(6), style.Align(style.Center), style.Background(design.ColorHover), style.BorderColor(design.ColorHairline), style.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Text(langLabel).Style(style.FontSize(design.TextSmall-1), style.Font(design.FontTerminal), style.TextColor(design.ColorTextFaint), style.SingleLine(true), style.NoShrink(true))
						ui.Spacer()
						ui.Show(func() bool {
							return isShell && isMultiline()
						}, func() {
							ui.Text(locales.AiMultilineHint()).Style(style.FontSize(design.TextSmall-1), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"))
						})
						design.Button(copyLabel).Key(fmt.Sprintf("aiCopyBtn:%p", b)).Disabled(b.Open).Style(style.Height(22), style.Padding(0, 8), style.NoShrink(true)).OnClick(func() {
							code := strings.TrimRight(b.Code(), "\r\n")
							if curCtx != nil {
								curCtx.WriteClipboard(code)
							}
							a.toast(ui.Toast{Title: copyToast})
						})
						ui.Show(func() bool {
							return isShell && strings.TrimSpace(b.Code()) != ""
						}, func() {
							design.Button(locales.AiSaveAsSnippet()).Key(fmt.Sprintf("aiSaveSnippet:%p", b)).Disabled(b.Open).Style(style.Height(22), style.Padding(0, 8), style.NoShrink(true)).OnClick(func() {
								code := strings.TrimSpace(b.Code())
								a.openSnippets()
								a.startAddSnippet()
								a.snippetPanel.body.Set(code)
							})
						})
						ui.Show(func() bool {
							return isShell && !isMultiline() && strings.TrimSpace(b.Code()) != ""
						}, func() {
							design.PrimaryButton(locales.AiInsertTerminal()).Key(fmt.Sprintf("aiInsertBtn:%p", b)).Disabled(b.Open).Style(style.Height(22), style.Padding(0, 8), style.NoShrink(true)).OnClick(func() {
								a.insertCommandToTerminal(strings.TrimRight(b.Code(), "\r\n"))
							})
						})
					})
					b.Body()
				})
			},
		}
	}
	return a.aiMdOpts
}

// aiApprovalCmdMaxHeight 根据窗口高度计算审批卡片内命令预览区的最大高度，避免长脚本把确认按钮挤出视口。
func aiApprovalCmdMaxHeight(windowH float32) float32 {
	if windowH <= 0 {
		return 220
	}
	return max(min(min(windowH*0.32, 260), windowH-360), 72)
}

func diffAddDelCounts(diffText string) (adds, dels int) {
	for _, line := range strings.Split(diffText, "\n") {
		switch {
		case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
			adds++
		case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
			dels++
		}
	}
	return
}

func renderUnifiedDiffLines(diffText string) {
	lines := strings.Split(diffText, "\n")
	ui.Column().Style(style.Gap(1)).Children(func() {
		for idx, line := range lines {
			col := style.Palette.Text
			var rowBg style.Color
			hasBg := false
			switch {
			case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
				col = design.ColorLive
				rowBg = design.ColorLive.Alpha(0.10)
				hasBg = true
			case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
				col = design.ColorDanger
				rowBg = design.ColorDanger.Alpha(0.10)
				hasBg = true
			case strings.HasPrefix(line, "@@"):
				col = style.Palette.Accent
				rowBg = style.Palette.Accent.Alpha(0.08)
				hasBg = true
			case strings.HasPrefix(line, "---") || strings.HasPrefix(line, "+++"):
				col = style.Palette.TextMuted
			}
			rowAttrs := []style.Attr{style.Gap(6), style.Padding(1, 4), style.Radius(3)}
			if hasBg {
				rowAttrs = append(rowAttrs, style.Background(rowBg))
			}
			ui.Row().Style(rowAttrs...).Children(func() {
				ui.Textf("%3d", idx+1).Style(style.FontSize(design.TextSmall-1.5), style.Font(design.FontTerminal), style.TextColor(design.ColorTextFaint), style.FontFeatures("tnum"), style.Width(24), style.NoShrink(true))
				ui.Text(line).Style(style.FontSize(design.TextSmall-0.5), style.Font(design.FontTerminal), style.BreakAll(true), style.TextColor(col), style.Grow(1), style.MinWidth(0)).Selectable()
			})
		}
	})
}

func (a *app) aiApprovalCard(ap *aiApproval) {
	ap.init()
	c := ui.Current()
	bg := design.ColorHover
	border := style.Palette.Accent.Alpha(0.45)
	title := locales.AiApprovalExecTitle()
	approveLabel := locales.AiApproveExec()
	switch ap.kind {
	case approvalFileWrite:
		title = locales.AiApprovalWriteTitle()
		approveLabel = locales.AiApprovalWriteAllow()
	case approvalInsert:
		title = locales.AiApprovalInsertTitle()
		approveLabel = locales.AiApproveInsert()
	}
	titleColor := style.Palette.Accent
	if ap.dangerous || ap.production {
		bg = design.ColorDangerSoft
		border = design.ColorDanger.Alpha(0.55)
		titleColor = design.ColorDanger
		switch ap.kind {
		case approvalFileWrite:
			if ap.dangerous {
				title = locales.AiApprovalDangerWriteTitle()
			} else {
				title = locales.AiApprovalProdWriteTitle()
			}
		case approvalInsert:
			if ap.dangerous {
				title = locales.AiApprovalDangerInsertTitle()
			} else {
				title = locales.AiApprovalProdInsertTitle()
			}
		default:
			if ap.dangerous {
				title = locales.AiApprovalDangerExecTitle()
			} else {
				title = locales.AiApprovalProdExecTitle()
			}
		}
	}
	queueTotal := max(1, len(a.ai.pendingApprovals))
	winSize := c.Size()
	cmdMaxH := func() float32 { return aiApprovalCmdMaxHeight(winSize.Get().Height) }
	card := ui.Column().Style(style.Margin(0, 10, 6, 10), style.Padding(10), style.Gap(8), style.Radius(design.RadiusRow), style.Background(bg), style.BorderWidth(1), style.BorderColor(border), style.NoShrink(true))
	card.OnShortcut(0, ui.KeyEscape, func() {
		if ap.editingSig.Peek() || ap.showDenyInputSig.Peek() {
			return
		}
		a.resolveAgentApproval(ap, aiApprovalDecision{})
	})
	if ap.kind == approvalExec {
		card.OnShortcut(0, ui.KeyE, func() {
			if ap.editingSig.Peek() || ap.showDenyInputSig.Peek() {
				return
			}
			ap.editing = true
			ap.editingSig.Set(true)
		})
	}
	if !ap.dangerous && !ap.production {
		card.OnShortcut(chromeShortcut(), ui.KeyEnter, func() {
			if ap.editingSig.Peek() || ap.showDenyInputSig.Peek() {
				return
			}
			a.resolveAgentApproval(ap, aiApprovalDecision{
				approved:  true,
				editedCmd: ap.commandText(),
			})
		})
	}
	card.Children(func() {
		ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
			ui.Text(title).Style(style.FontSize(design.TextSmall), style.FontWeight(600), style.TextColor(titleColor), style.Grow(1), style.MinWidth(0))
			if queueTotal > 1 {
				ui.Box().Key("aiApprovalQueueBadge").Style(style.Padding(1, 6), style.Radius(design.RadiusChip), style.Background(style.Palette.Accent.Alpha(0.14)), style.NoShrink(true)).Children(func() {
					ui.Text(locales.AiApprovalQueueBadge(1, queueTotal)).Style(style.FontSize(design.TextSmall-1.5), style.FontWeight(600), style.TextColor(style.Palette.Accent), style.FontFeatures("tnum"))
				})
			}
			if ap.target != "" {
				ui.Text(ap.target).Style(style.FontSize(design.TextSmall-0.5), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"))
			}
			if ap.diff != "" {
				adds, dels := diffAddDelCounts(ap.diff)
				ui.Textf("+%d / -%d", adds, dels).Style(style.FontSize(design.TextSmall-1), style.Font(design.FontTerminal), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
				if strings.Count(ap.diff, "\n") > 12 {
					design.Button(locales.AiExpandDiff()).Key("aiApprovalExpandDiffBtn").Style(style.Height(20), style.Padding(0, 7), style.NoShrink(true)).OnClick(func() {
						a.ai.diffModalTitle.Set(ap.filePath)
						a.ai.diffModalText.Set(ap.diff)
						a.ai.diffModalScroll.ScrollTo(0, 0)
						a.ai.diffModalOpen.Set(true)
					})
				}
			}
			design.Button(locales.AiCopyShort()).Key("aiApprovalCopyBtn").Style(style.Height(20), style.Padding(0, 7), style.NoShrink(true)).OnClick(func() {
				copyContent := ap.commandText()
				if ap.diff != "" {
					copyContent = ap.diff
				}
				c.WriteClipboard(copyContent)
				a.toast(ui.Toast{Title: locales.AiCopiedGeneric()})
			})
			if ap.kind == approvalExec {
				design.Button(func() string {
					if ap.editingSig.Get() {
						return locales.AiDoneEditing()
					}
					return locales.AiEditBtn()
				}).Key("aiApprovalEditBtn").Style(style.Height(20), style.Padding(0, 7), style.NoShrink(true)).OnClick(func() {
					next := !ap.editingSig.Peek()
					ap.editing = next
					ap.editingSig.Set(next)
				})
			}
		})
		if ap.reason != "" {
			ui.Text(ap.reason).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
		}
		if ap.cwd != "" || ap.timeoutSec > 0 || ap.kind == approvalInsert || ap.dangerous || ap.production {
			ui.Row().Style(style.Gap(4), style.Wrap(true), style.Align(style.Center)).Children(func() {
				switch {
				case ap.dangerous:
					chip(locales.AiApprovalRiskDangerChip(), design.ColorDanger, design.ColorDangerSoft)
				case ap.production:
					chip(locales.AiApprovalRiskProdChip(), design.ColorDanger, design.ColorDangerSoft)
				case ap.kind == approvalInsert:
					chip(locales.AiApprovalRiskInsertChip(), style.Palette.Accent, style.Palette.Accent.Alpha(0.12))
				default:
					chip(locales.AiApprovalRiskNormalChip(), style.Palette.TextMuted, design.ColorChip)
				}
				if ap.cwd != "" {
					chip(locales.AiApprovalCwdLabel(ap.cwd), style.Palette.TextMuted, design.ColorChip)
				}
				if ap.timeoutSec > 0 {
					chip(locales.AiApprovalTimeoutSecLabel(ap.timeoutSec), style.Palette.TextMuted, design.ColorChip)
				}
			})
		}
		if len(ap.riskReasons) > 0 || ap.suspiciousChars {
			ui.Row().Style(style.Gap(4), style.Wrap(true)).Children(func() {
				if ap.suspiciousChars {
					chip(locales.AiHiddenCtrlChars(), design.ColorDanger, design.ColorDangerSoft)
				}
				for _, rr := range ap.riskReasons {
					chip(rr, design.ColorDanger, design.ColorDangerSoft)
				}
			})
		}
		if ap.filePath != "" {
			ui.Text(ap.filePath).Style(style.FontSize(design.TextSmall-0.5), style.Font(design.FontTerminal), style.TextColor(style.Palette.Accent), style.SingleLine(true), style.Ellipsis("…"))
		}
		ui.Box().Style(style.Radius(6), style.Background(design.ColorCard), style.BorderWidth(1), style.BorderColor(design.ColorCardBorder), style.Overflow(style.Clip)).Children(func() {
			ui.ScrollView().Key("aiApprovalCmdScroll").
				Style(style.MaxHeight(cmdMaxH)).
				TrackScroll(ap.scroll).
				KeepScrollbars(true).
				Children(func() {
					ui.Box().Style(style.Padding(6, design.ScrollGutter, 6, 8)).Children(func() {
						if ap.kind == approvalExec {
							ui.DynamicOn(ap.editingSig.Get, func(editing bool) {
								if editing {
									ui.TextArea(ap.commandSig).Key("aiApprovalEditArea").
										Style(style.Height(func() float32 {
											return max(cmdMaxH()-16, 96)
										}), style.Font(design.FontTerminal), style.FontSize(design.TextSmall))
								} else if ap.diff != "" {
									renderUnifiedDiffLines(ap.diff)
								} else {
									displayCmd := ap.commandText()
									if esc, susp := ai.EscapeSuspiciousForDisplay(displayCmd); susp {
										displayCmd = esc
									}
									ui.Text(displayCmd).Style(style.FontSize(design.TextSmall), style.Font(design.FontTerminal), style.BreakAll(true)).Selectable()
								}
							})
						} else if ap.diff != "" {
							renderUnifiedDiffLines(ap.diff)
						} else {
							displayCmd := ap.command
							if esc, susp := ai.EscapeSuspiciousForDisplay(ap.command); susp {
								displayCmd = esc
							}
							ui.Text(displayCmd).Style(style.FontSize(design.TextSmall), style.Font(design.FontTerminal), style.BreakAll(true)).Selectable()
						}
					})
				})
		})
		ui.Show(ap.showDenyInputSig.Get, func() {
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.TextInput(ap.denyFeedbackSig).
					Placeholder(locales.AiDenyFeedbackPH()).
					OnSubmit(func() {
						a.resolveAgentApproval(ap, aiApprovalDecision{feedback: strings.TrimSpace(ap.denyText())})
					}).
					Key("aiDenyFeedbackInput").
					Style(style.Grow(1), style.MinWidth(0)).AutoFocus()
				design.Button(locales.AiDenySubmit()).Key("aiDenyFeedbackSendBtn").Style(style.Height(26), style.Padding(0, 10)).OnClick(func() {
					a.resolveAgentApproval(ap, aiApprovalDecision{feedback: strings.TrimSpace(ap.denyText())})
				})
			})
		})
		ui.Row().Style(style.Gap(8), style.Justify(style.End)).Children(func() {
			design.Button(locales.AiDenyExec()).Key("aiDenyBtn").Style(style.Height(26), style.Padding(0, 12)).OnClick(func() {
				a.resolveAgentApproval(ap, aiApprovalDecision{})
			})
			design.Button(locales.AiDenyWithFeedback()).Key("aiDenyFeedbackToggleBtn").Style(style.Height(26), style.Padding(0, 10)).OnClick(func() {
				next := !ap.showDenyInputSig.Peek()
				ap.showDenyInput = next
				ap.showDenyInputSig.Set(next)
			})
			if !ap.dangerous && !ap.production && ap.kind == approvalExec && ap.baseProg != "" {
				design.Button(locales.AiAllowSessionProg(ap.baseProg)).Key("aiAllowSessionBtn").Style(style.Height(26), style.Padding(0, 10)).OnClick(func() {
					a.resolveAgentApproval(ap, aiApprovalDecision{
						approved:     true,
						editedCmd:    ap.commandText(),
						allowSession: true,
					})
				})
				if ap.hostScope != "" {
					hostTip := ap.hostLabel
					if hostTip == "" {
						hostTip = ap.target
					}
					design.Button(locales.AiAllowHostBtn()).Key("aiAllowHostBtn").
						Tooltip(locales.AiAllowHostTip(hostTip, ap.baseProg)).
						Style(style.Height(26), style.Padding(0, 10)).OnClick(func() {
						a.resolveAgentApproval(ap, aiApprovalDecision{
							approved:  true,
							editedCmd: ap.commandText(),
							allowHost: true,
						})
					})
				}
			}
			if ap.dangerous || ap.production {
				btn := design.Button("").Key("aiApproveBtn").Label(approveLabel).Style(style.Height(26), style.Padding(0, 12), style.Background(design.ColorDangerSoft), style.BorderWidth(1), style.BorderColor(design.ColorDanger.Alpha(0.55))).
					OnClick(func() {
						a.resolveAgentApproval(ap, aiApprovalDecision{
							approved:  true,
							editedCmd: ap.commandText(),
						})
					})
				btn.Children(func() {
					ui.Text(approveLabel).Style(style.FontWeight(600), style.TextColor(design.ColorDanger))
				})
			} else {
				design.PrimaryButton(approveLabel).Key("aiApproveBtn").Style(style.Height(26), style.Padding(0, 12)).OnClick(func() {
					a.resolveAgentApproval(ap, aiApprovalDecision{
						approved:  true,
						editedCmd: ap.commandText(),
					})
				})
			}
		})
		hintText := locales.AiApprovalHintSimple()
		switch {
		case ap.dangerous || ap.production:
			hintText = locales.AiApprovalHintDanger()
		case ap.kind == approvalExec:
			hintText = locales.AiApprovalHintExec()
		}
		ui.Row().Style(style.Justify(style.End)).Children(func() {
			ui.Text(hintText).Style(style.FontSize(design.TextSmall-1.5), style.TextColor(design.ColorTextFaint))
		})
	})
}

func aiMentionToken(q string) (start int, needle string, matched bool) {
	idx := strings.LastIndexByte(q, '@')
	if idx < 0 {
		return 0, "", false
	}
	if idx > 0 {
		prev := q[idx-1]
		if prev != ' ' && prev != '\t' && prev != '\n' && prev != '\r' {
			return 0, "", false
		}
	}
	tail := q[idx+1:]
	if strings.ContainsAny(tail, " \t\r\n") {
		return 0, "", false
	}
	return idx, strings.ToLower(tail), true
}

func (a *app) matchingSlashCommands(q string) []aiSlashCommand {
	qTrim := strings.ToLower(strings.TrimSpace(q))
	all := make([]aiSlashCommand, 0, len(aiSlashCommands)+len(a.settings.AISlashPlaybooks))
	all = append(all, aiSlashCommands...)
	for _, pb := range a.settings.AISlashPlaybooks {
		cmd := strings.TrimSpace(pb.Cmd)
		if cmd == "" {
			continue
		}
		if !strings.HasPrefix(cmd, "/") {
			cmd = "/" + cmd
		}
		title := strings.TrimSpace(pb.Title)
		if title == "" {
			title = strings.TrimPrefix(cmd, "/")
		}
		all = append(all, aiSlashCommand{
			Cmd:    cmd,
			Title:  title,
			Desc:   locales.AiCustomPlaybook(),
			Prompt: pb.Prompt,
		})
	}
	var out []aiSlashCommand
	for _, sc := range all {
		if strings.HasPrefix(q, "/") && len(q) > 1 && !strings.HasPrefix(strings.ToLower(sc.Cmd), qTrim) {
			continue
		}
		out = append(out, sc)
	}
	return out
}

func matchingMentionOptions(mentionMatched bool, needle string) []aiMentionOption {
	var out []aiMentionOption
	for _, opt := range aiMentionOptions {
		if mentionMatched && needle != "" &&
			!strings.Contains(strings.ToLower(opt.ID), needle) &&
			!strings.Contains(strings.ToLower(opt.Label), needle) &&
			!strings.Contains(strings.ToLower(opt.displayLabel()), needle) {
			continue
		}
		out = append(out, opt)
	}
	return out
}

func aiComposerHeight(q string) float32 {
	if q == "" {
		return 54
	}
	lines := 0
	for _, seg := range strings.Split(q, "\n") {
		n := len([]rune(seg))
		wrapped := max(1, (n+35)/36)
		lines += wrapped
	}
	return min(max(float32(lines)*18+16, 54), 140)
}

func (a *app) aiComposer() {
	p := &a.ai

	type aiMentionViewKey struct {
		needle  string
		matched bool
	}

	ui.Column().Style(style.Padding(6, 8, 8, 8), style.Gap(6), style.BorderColor(design.ColorHairline), style.NoShrink(true), style.BorderWidth(1, 0, 0, 0)).Children(func() {
		showSlash := func() bool {
			return p.showSlash.Get() || strings.HasPrefix(p.query.Get(), "/")
		}
		ui.Show(showSlash, func() {
			ui.Column().Style(style.Padding(6), style.Gap(2), style.Radius(design.RadiusRow), style.Background(design.ColorHover), style.BorderWidth(1), style.BorderColor(design.ColorCardBorder)).Children(func() {
				ui.DynamicOn(func() string {
					_ = p.composerRev.Get()
					return p.query.Get()
				}, func(q string) {
					slashItems := a.matchingSlashCommands(q)
					if len(slashItems) == 0 {
						ui.Text(locales.AiNoMatchingSlash()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.Padding(4, 8))
						return
					}
					for idx, sc := range slashItems {
						i := idx
						item := sc
						isSelected := func() bool {
							sel := p.popupIdx.Get()
							if sel < 0 {
								sel = 0
							} else if sel >= len(slashItems) {
								sel = len(slashItems) - 1
							}
							return i == sel
						}
						ui.ButtonBase().Key("aiSlash:"+item.Cmd).
							Style(
								style.Padding(5, 8), style.Radius(6), style.Justify(style.Start), style.Align(style.Stretch),
								design.Hover, style.Hover(style.Background(design.ColorSelected)),
								style.Background(func() style.Color {
									if isSelected() {
										return design.ColorSelected
									}
									return style.Color{}
								}),
							).
							OnClick(func() {
								a.runSlashCommand(item)
							}).
							Children(func() {
								ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
									ui.Text(item.Cmd).Style(style.FontSize(design.TextSmall), style.Font(design.FontTerminal), style.TextColor(style.Palette.Accent), style.NoShrink(true))
									ui.Text(item.displayTitle()).Style(style.FontSize(design.TextSmall), style.FontWeight(500), style.NoShrink(true))
									ui.Text(item.displayDesc()).Style(style.FontSize(design.TextSmall-1), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
								})
							})
					}
				})
			})
		})

		showMentions := func() bool {
			if p.showMentions.Get() {
				return true
			}
			_, _, matched := aiMentionToken(p.query.Get())
			return matched
		}
		ui.Show(showMentions, func() {
			ui.Column().Style(style.Padding(6), style.Gap(2), style.Radius(design.RadiusRow), style.Background(design.ColorHover), style.BorderWidth(1), style.BorderColor(design.ColorCardBorder)).Children(func() {
				ui.DynamicOn(func() aiMentionViewKey {
					_, needle, matched := aiMentionToken(p.query.Get())
					return aiMentionViewKey{needle: needle, matched: matched}
				}, func(k aiMentionViewKey) {
					mentionItems := matchingMentionOptions(k.matched, k.needle)
					if len(mentionItems) == 0 {
						ui.Text(locales.AiNoMatchingMention()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.Padding(4, 8))
						return
					}
					for idx, opt := range mentionItems {
						i := idx
						item := opt
						isSelected := func() bool {
							sel := p.popupIdx.Get()
							if sel < 0 {
								sel = 0
							} else if sel >= len(mentionItems) {
								sel = len(mentionItems) - 1
							}
							return i == sel
						}
						ui.ButtonBase().Key("aiMention:"+item.ID).
							Style(
								style.Padding(5, 8), style.Radius(6), style.Justify(style.Start), style.Align(style.Stretch),
								design.Hover, style.Hover(style.Background(design.ColorSelected)),
								style.Background(func() style.Color {
									if isSelected() {
										return design.ColorSelected
									}
									return style.Color{}
								}),
							).
							OnClick(func() {
								q := p.query.Peek()
								if start, _, ok := aiMentionToken(q); ok {
									p.query.Set(q[:start])
								}
								a.attachAIContext(item.ID)
								p.showMentions.Set(false)
								p.popupIdx.Set(0)
							}).
							Children(func() {
								ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
									ui.Text("@"+item.displayLabel()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.Accent), style.FontWeight(500), style.NoShrink(true))
									ui.Text(item.displayDesc()).Style(style.FontSize(design.TextSmall-1), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
								})
							})
					}
				})
			})
		})

		// 待发送队列（运行中继续输入自动排队）
		ui.Show(func() bool {
			_ = p.composerRev.Get()
			return len(p.queuedPrompts) > 0
		}, func() {
			ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
				ui.DynamicOn(p.composerRev.Get, func(_ int) {
					for qIdx, qp := range p.queuedPrompts {
						idx := qIdx
						ui.Row().Style(style.Padding(2, 6), style.Gap(4), style.Align(style.Center), style.Radius(design.RadiusChip), style.Background(design.ColorHover), style.BorderWidth(1), style.BorderColor(design.ColorHairline)).Children(func() {
							ui.Text(locales.AiQueuedPrefix(qp)).Style(style.FontSize(design.TextSmall-1), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"), style.MaxWidth(220))
							ui.ButtonBase().Key(fmt.Sprintf("aiDropQueue:%d", idx)).Label(locales.AiCancelQueue()).Tooltip(locales.AiCancelQueue()).Style(style.Width(14), style.Height(14), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
								ui.Icon(design.Icon("x")).Style(style.FontSize(10), style.TextColor(design.ColorTextFaint))
							}).OnClick(func() {
								if idx < len(p.queuedPrompts) {
									p.queuedPrompts = slices.Delete(p.queuedPrompts, idx, idx+1)
									if conv := p.convByID(p.convID); conv != nil {
										conv.QueuedPrompts = p.queuedPrompts
									}
									p.touchComposer()
								}
							})
						})
					}
				})
			})
		})

		// 已附加的 @ 上下文标签与图片附件
		ui.Show(func() bool {
			_ = p.composerRev.Get()
			return len(p.attachedContexts) > 0 || len(p.attachedImages) > 0
		}, func() {
			ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
				ui.DynamicOn(p.composerRev.Get, func(_ int) {
					for _, id := range p.attachedContexts {
						ctxID := id
						ui.Row().Style(style.Padding(2, 6), style.Gap(4), style.Align(style.Center), style.Radius(design.RadiusChip), style.Background(style.Palette.Accent.Alpha(0.12)), style.BorderWidth(1), style.BorderColor(style.Palette.Accent.Alpha(0.28))).Children(func() {
							ui.Text(mentionLabel(ctxID)).Style(style.FontSize(design.TextSmall-0.5), style.TextColor(style.Palette.Accent))
							ui.ButtonBase().Key("aiDropCtx:"+ctxID).Label(locales.AiRemoveMention(mentionLabel(ctxID))).Tooltip(locales.AiRemoveMention(mentionLabel(ctxID))).Style(style.Width(14), style.Height(14), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
								ui.Icon(design.Icon("x")).Style(style.FontSize(10), style.TextColor(style.Palette.Accent))
							}).OnClick(func() {
								a.removeAIContext(ctxID)
							})
						})
					}
					for i, img := range p.attachedImages {
						idx := i
						im := img
						ui.Row().Style(style.Padding(2, 6), style.Gap(4), style.Align(style.Center), style.Radius(design.RadiusChip), style.Background(design.ColorChip), style.BorderWidth(1), style.BorderColor(design.ColorCardBorder)).Children(func() {
							ui.Text(locales.AiImageChipPrefix(im.Name)).Style(style.FontSize(design.TextSmall-0.5), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"), style.MaxWidth(140))
							ui.ButtonBase().Key(fmt.Sprintf("aiDropImg:%d", idx)).Label(locales.AiRemoveImage(im.Name)).Tooltip(locales.AiRemoveImage(im.Name)).Style(style.Width(14), style.Height(14), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
								ui.Icon(design.Icon("x")).Style(style.FontSize(10), style.TextColor(design.ColorTextFaint))
							}).OnClick(func() {
								if idx < len(p.attachedImages) {
									p.attachedImages = slices.Delete(p.attachedImages, idx, idx+1)
									p.touchComposer()
								}
							})
						})
					}
				})
			})
		})

		// 外发去向与脱敏状态提示条
		ui.Row().Style(style.Padding(0, 2), style.Gap(6), style.Align(style.Center)).Children(func() {
			ui.Text(func() string {
				_ = a.settingsSig.Get()
				loc := a.localSig.Get()
				_ = p.composerRev.Get()
				cfgHdr := a.activeAIConfig()
				destKind := locales.AiDestExternal()
				if isLoopbackAIBaseURL(cfgHdr.BaseURL) {
					destKind = locales.AiDestLocal()
				}
				destLabel := locales.AiSendingTo(destKind)
				if cfgHdr.Model != "" {
					destLabel += " (" + cfgHdr.Model + ")"
				}
				redactTag := locales.AiRedactOnTag()
				if loc.DisableAIRedact {
					redactTag = locales.AiRedactOffTag()
				}
				return destLabel + " · " + redactTag
			}).Style(style.FontSize(design.TextSmall-1), style.TextColor(design.ColorTextFaint), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
			ui.Show(func() bool {
				_ = p.composerRev.Get()
				return strings.TrimSpace(p.query.Get()) != "" || len(p.attachedContexts) > 0 || p.contextError != ""
			}, func() {
				ui.ButtonBase().Key("aiPreviewOutboundBtn").Style(style.Padding(1, 5), style.Radius(4)).OnClick(func() {
					p.showSendPreview.Set(!p.showSendPreview.Peek())
				}).Children(func() {
					ui.Text(func() string {
						if p.showSendPreview.Get() {
							return locales.AiHidePreview()
						}
						return locales.AiShowPreview()
					}).Style(style.FontSize(design.TextSmall-1), style.TextColor(style.Palette.Accent), style.NoWrap(true))
				})
			})
		})
		ui.Show(p.showSendPreview.Get, func() {
			ui.Column().Key("aiOutboundPreviewBox").Style(style.Padding(6, 8), style.Gap(3), style.Radius(6), style.Background(design.ColorCard), style.BorderWidth(1), style.BorderColor(design.ColorCardBorder)).Children(func() {
				ui.Text(locales.AiPreviewHeader()).Style(style.FontSize(design.TextSmall-1), style.FontWeight(600), style.TextColor(style.Palette.TextMuted))
				ui.Text(func() string {
					_ = p.composerRev.Get()
					_ = a.settingsSig.Get()
					loc := a.localSig.Get()
					previewSrc := p.query.Get()
					if p.contextError != "" {
						previewSrc = locales.AiPreviewTerminalCtx() + p.contextError + "\n" + previewSrc
					}
					if !loc.DisableAIRedact {
						red := a.newAIRedactSession()
						previewSrc, _ = red.Redact(previewSrc)
					}
					if len([]rune(previewSrc)) > 360 {
						previewSrc = string([]rune(previewSrc)[:360]) + "…"
					}
					return previewSrc
				}).Style(style.FontSize(design.TextSmall-1), style.Font(design.FontTerminal), style.BreakAll(true), style.TextColor(style.Palette.TextMuted)).Selectable()
			})
		})

		// 输入卡片：多行文本框（Enter 发送，Shift+Enter 换行）+ 底部工具行
		ui.Column().Style(style.Padding(7, 8), style.Gap(6), style.Radius(design.RadiusRow), style.Background(design.ColorHover), style.BorderWidth(1), style.BorderColor(design.ColorCardBorder)).Children(func() {
			placeholder := func() string {
				_ = p.approvalRev.Get()
				_ = p.streamRev.Get()
				_ = p.composerRev.Get()
				if p.pendingApproval != nil {
					return locales.AiComposerPlaceholderApproval()
				}
				if p.contextError != "" && len(p.turns) == 0 {
					return locales.AiComposerPlaceholderError()
				}
				return locales.AiComposerPlaceholderDefault()
			}
			ui.TextArea(p.query).
				Placeholder(placeholder).
				OnTextKey(func(k ui.TextKey) bool {
					cur := k.Text()
					_, needle, mMatched := aiMentionToken(cur)
					slashOpen := p.showSlash.Peek() || strings.HasPrefix(cur, "/")
					mentionOpen := p.showMentions.Peek() || mMatched
					if k.Key == ui.KeyEscape && (slashOpen || mentionOpen) {
						p.showMentions.Set(false)
						p.showSlash.Set(false)
						p.popupIdx.Set(0)
						return true
					}
					if ap := p.pendingApproval; ap != nil && strings.TrimSpace(cur) == "" && !ap.editingSig.Peek() && !ap.showDenyInputSig.Peek() {
						if k.Key == ui.KeyEscape && k.Mods == 0 {
							a.resolveAgentApproval(ap, aiApprovalDecision{})
							return true
						}
						if k.Key == ui.KeyEnter && k.Mods == chromeShortcut() && !ap.dangerous && !ap.production {
							a.resolveAgentApproval(ap, aiApprovalDecision{
								approved:  true,
								editedCmd: ap.commandText(),
							})
							return true
						}
					}
					if slashOpen {
						items := a.matchingSlashCommands(cur)
						if len(items) > 0 {
							switch k.Key {
							case ui.KeyUp:
								p.popupIdx.Set((p.popupIdx.Peek() - 1 + len(items)) % len(items))
								return true
							case ui.KeyDown:
								p.popupIdx.Set((p.popupIdx.Peek() + 1) % len(items))
								return true
							case ui.KeyTab, ui.KeyEnter:
								if k.Mods == 0 {
									idx := min(max(p.popupIdx.Peek(), 0), len(items)-1)
									p.query.Set(cur)
									a.runSlashCommand(items[idx])
									k.SetText(p.query.Peek())
									p.popupIdx.Set(0)
									return true
								}
							}
						}
					} else if mentionOpen {
						items := matchingMentionOptions(mMatched, needle)
						if len(items) > 0 {
							switch k.Key {
							case ui.KeyUp:
								p.popupIdx.Set((p.popupIdx.Peek() - 1 + len(items)) % len(items))
								return true
							case ui.KeyDown:
								p.popupIdx.Set((p.popupIdx.Peek() + 1) % len(items))
								return true
							case ui.KeyTab, ui.KeyEnter:
								if k.Mods == 0 {
									idx := min(max(p.popupIdx.Peek(), 0), len(items)-1)
									if start, _, ok := aiMentionToken(cur); ok {
										cur = cur[:start]
										k.SetText(cur)
										p.query.Set(cur)
									}
									a.attachAIContext(items[idx].ID)
									p.showMentions.Set(false)
									p.popupIdx.Set(0)
									return true
								}
							}
						}
					}
					if k.Key == ui.KeyUp && k.Mods == 0 && !slashOpen && !mentionOpen && strings.TrimSpace(cur) == "" && len(p.inputHistory) > 0 {
						if p.inputHistIdx <= 0 || p.inputHistIdx > len(p.inputHistory) {
							p.inputHistIdx = len(p.inputHistory)
						}
						if p.inputHistIdx > 0 {
							p.inputHistIdx--
							val := p.inputHistory[p.inputHistIdx]
							p.query.Set(val)
							k.SetText(val)
							return true
						}
					}
					if k.Key == ui.KeyDown && k.Mods == 0 && !slashOpen && !mentionOpen && len(p.inputHistory) > 0 && p.inputHistIdx < len(p.inputHistory) {
						p.inputHistIdx++
						val := ""
						if p.inputHistIdx < len(p.inputHistory) {
							val = p.inputHistory[p.inputHistIdx]
						}
						p.query.Set(val)
						k.SetText(val)
						return true
					}
					if k.Key == ui.KeyEnter && k.Mods == 0 {
						p.query.Set(cur)
						a.submitAIInput()
						k.SetText(p.query.Peek())
						return true
					}
					return false
				}).
				Key("aiQueryInput").
				Label(locales.AiComposerInputLabel()).
				Style(style.Height(func() float32 { return aiComposerHeight(p.query.Get()) })).
				AutoFocus()

			ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
				design.Button("@").Key("aiMentionBtn").Label(locales.AiMentionBtnLabel()).Tooltip(locales.AiMentionBtnTip()).
					Style(style.Height(24), style.Padding(0, 7)).OnClick(func() {
					p.showMentions.Set(!p.showMentions.Peek())
					p.showSlash.Set(false)
					p.popupIdx.Set(0)
				})
				design.Button("/").Key("aiSlashBtn").Label(locales.AiSlashBtnLabel()).Tooltip(locales.AiSlashBtnTip()).
					Style(style.Height(24), style.Padding(0, 7)).OnClick(func() {
					p.showSlash.Set(!p.showSlash.Peek())
					p.showMentions.Set(false)
					p.popupIdx.Set(0)
				})
				design.Button(locales.AiPlanModeBtn()).Key("aiPlanModeBtn").Tooltip(locales.AiPlanModeBtnTip()).
					Style(style.Height(24), style.Padding(0, 7), style.Dynamic(func() style.Attr {
						if p.planMode.Get() {
							return style.Of(style.Background(style.Palette.Accent.Alpha(0.14)), style.BorderColor(style.Palette.Accent.Alpha(0.45)))
						}
						return style.Of()
					})).OnClick(func() {
					next := !p.planMode.Peek()
					p.planMode.Set(next)
					if next {
						p.planApproved = false
						p.planAwaitingReview = false
					}
					if conv := p.convByID(p.convID); conv != nil {
						conv.PlanMode = next
						if next {
							conv.PlanApproved = false
							conv.PlanAwaitingReview = false
						}
					}
					p.touchPlan()
				})
				iconButton("file-plus", locales.AiAttachImgTip(), a.pickAIImageAttachment).Style(style.Width(24), style.Height(24))

				modelLabelFn := func() string {
					_ = a.settingsSig.Get()
					_ = p.composerRev.Get()
					cfg := a.activeAIConfig()
					configured := a.configuredAIProfiles()
					if len(configured) == 0 && len(a.settings.AIProfiles) > 0 {
						return locales.AiNoEnabledModel()
					}
					if cfg.Name != "" && cfg.Model != "" {
						return cfg.Name + " · " + cfg.Model
					}
					if cfg.Name != "" {
						return locales.AiNoModelSelected(cfg.Name)
					}
					if cfg.Model != "" {
						return cfg.Model
					}
					return locales.AiSelectModelLabel()
				}
				design.Button(modelLabelFn).
					Key("aiModelSwitchBtn").
					PopoverMenuButton(func(m *ui.Menu) {
						styleGlassMenu(m)
						cfg := a.activeAIConfig()
						configured := a.configuredAIProfiles()
						hasItems := false
						switch len(configured) {
						case 0:
							// 未启用任何提供商时仅显示配置入口
						case 1:
							prof := configured[0]
							models := a.modelsForProfile(prof.ID, prof.Models, prof.Model)
							isCur := cfg.ID == prof.ID
							if len(models) == 0 {
								hasItems = true
								m.Item(locales.AiProviderFetchModelsItem(prof.Name)).ID("provider:" + prof.ID).OnClick(func() {
									a.openAISettings()
								})
							}
							for _, modelName := range models {
								mv := modelName
								hasItems = true
								m.Item(prof.Name + " · " + mv).ID("model:" + prof.ID + ":" + mv).Radio(isCur && cfg.Model == mv).OnClick(func() {
									_ = a.switchAIProviderModel(prof.ID, mv)
								})
							}
						default:
							for _, prof := range configured {
								item := prof
								isCur := cfg.ID == item.ID
								models := a.modelsForProfile(item.ID, item.Models, item.Model)
								hasItems = true
								switch {
								case len(models) > 1:
									sub := m.Submenu(item.Name, func(sm *ui.Menu) {
										for _, modelName := range models {
											mv := modelName
											sm.Item(mv).ID("model:" + item.ID + ":" + mv).Radio(isCur && cfg.Model == mv).OnClick(func() {
												_ = a.switchAIProviderModel(item.ID, mv)
											})
										}
									}).ID("provider:" + item.ID)
									if isCur {
										sub.Trailing(locales.AiCurrentSuffix())
									}
								case len(models) == 1:
									mv := models[0]
									m.Item(item.Name + " · " + mv).ID("provider:" + item.ID).Radio(isCur).OnClick(func() {
										_ = a.switchAIProviderModel(item.ID, mv)
									})
								default:
									m.Item(item.Name).ID("provider:" + item.ID).Radio(isCur).OnClick(func() {
										_ = a.switchAIProfile(item.ID)
									})
								}
							}
						}
						if hasItems {
							m.Separator()
						}
						m.Item(locales.AiConfigureModelsItem()).ID("openAISettings").OnClick(func() {
							a.openAISettings()
						})
					}, menuButtonOptions()).
					Style(style.Height(24), style.Padding(0, 8), style.MaxWidth(185), style.Shrink(1), style.MinWidth(0)).
					Tooltip(modelLabelFn)

				ui.Box().Style(style.Grow(1))

				design.Button(func() string {
					_ = a.activeSig.Get()
					_ = a.tabsSig.Get()
					if cur := a.current(); cur != nil {
						switch cur.hostSig.Get().AIPolicy {
						case hosts.AIPolicyDisabled:
							return locales.AiPolicyDisabledChip()
						case hosts.AIPolicyReadOnly:
							return locales.AiModeReadOnlyLockedShort()
						}
					}
					return p.mode.Get().label()
				}).
					Key("aiModeSwitchBtn").
					PopoverMenuButton(func(m *ui.Menu) {
						styleGlassMenu(m)
						cur := a.current()
						pol := ""
						if cur != nil {
							pol = cur.host.AIPolicy
						}
						if pol == hosts.AIPolicyReadOnly || pol == hosts.AIPolicyDisabled {
							hint := locales.AiModeLockedHint()
							if pol == hosts.AIPolicyDisabled {
								hint = locales.AiModeDisabledHint()
							}
							m.Item(hint).Disabled(true)
							if cur != nil && !cur.local {
								targetHost := cur.host
								m.Item(locales.AiEditHostPolicyBtn()).ID("editHostAIPolicy").OnClick(func() {
									a.openEdit(targetHost)
								})
							}
							m.Separator()
						}
						curMode := p.mode.Peek()
						for _, md := range []aiPermissionMode{aiModeObserver, aiModeConfirm, aiModeAuto} {
							modeVal := md
							item := m.Item(modeVal.label() + " — " + modeVal.description()).Radio(curMode == modeVal)
							if pol == hosts.AIPolicyReadOnly || pol == hosts.AIPolicyDisabled {
								item.Disabled(true)
							} else {
								item.OnClick(func() {
									p.mode.Set(modeVal)
									if a.devicePath != "" {
										next := a.local
										next.AIMode = uint8(modeVal)
										next.AIModeSet = true
										_ = a.saveLocal(next)
									}
								})
							}
						}
						if conv := p.convByID(p.convID); conv != nil && len(conv.SessionAllowedProgs) > 0 {
							m.Separator()
							m.Item(locales.AiRevokeSessionAuthItem()).ID("revokeSessionAuth").OnClick(func() {
								conv.SessionAllowedProgs = nil
								a.toast(ui.Toast{Title: locales.AiRevokedSessionAuthToast()})
							})
						}
					}, menuButtonOptions()).
					Style(style.Height(24), style.Padding(0, 8), style.NoShrink(true))

				ui.Show(p.loadingSig.Get, func() {
					design.Button(locales.AiTakeoverBtn()).Key("aiTakeoverBtn").Style(style.Height(26), style.Padding(0, 8)).OnClick(a.toggleAITakeover)
					stopBtn := design.Button("").Key("aiStopBtn").Label(locales.AiStop()).Style(style.Height(26), style.Padding(0, 10), style.Background(design.ColorDangerSoft), style.BorderWidth(1), style.BorderColor(design.ColorDanger.Alpha(0.45))).OnClick(a.stopAIRequest)
					stopBtn.Children(func() {
						ui.Text(locales.AiStop()).Style(style.FontSize(design.TextSmall), style.FontWeight(600), style.TextColor(design.ColorDanger), style.NoWrap(true))
					})
				}, func() {
					design.PrimaryButton(func() string {
						_ = p.streamRev.Get()
						_ = p.composerRev.Get()
						if len(p.turns) == 0 && p.contextError != "" && strings.TrimSpace(p.query.Get()) == "" {
							return locales.AiAnalyzeError()
						}
						return locales.AiSubmit()
					}).Key("aiSubmitBtn").Style(style.Height(26), style.Padding(0, 12)).OnClick(a.submitAIInput)
				})
			})
		})
	})
}

func formatIntComma(n int) string {
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		return s
	}
	var out []byte
	rem := len(s) % 3
	if rem > 0 {
		out = append(out, s[:rem]...)
	}
	for i := rem; i < len(s); i += 3 {
		if len(out) > 0 {
			out = append(out, ',')
		}
		out = append(out, s[i:i+3]...)
	}
	return string(out)
}
