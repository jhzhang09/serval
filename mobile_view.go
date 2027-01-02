package main

import (
	"fmt"
	"slices"

	"serval/core/hosts"
	"serval/core/vault"
	"serval/design"
	"serval/locales"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"
)

// mobileView 是 Android 与 iOS 共用的移动端根视图。
// 该文件不加平台构建标签，以便在桌面端测试套件中用 ui.NewTester 模拟手机视口完整回归。
func (a *app) mobileView() {
	a.mobileMode = true
	a.mobile.init()
	c := ui.Current()
	a.uiCtx = c
	if len(a.pendingToasts) > 0 {
		pending := a.pendingToasts
		a.pendingToasts = nil
		c.Post(func() {
			for _, t := range pending {
				c.AddToast(t)
			}
		})
	}
	ui.Effect(func() {
		switch a.appearanceSig.Get() {
		case appearanceLight:
			c.SetTheme(design.Theme(false))
		case appearanceDark:
			c.SetTheme(design.Theme(true))
		default:
			c.SetThemes(design.Theme(false), design.Theme(true))
		}
	})
	backdrop()
	ui.Show(a.vaultLocked, a.mobileLockScreen, a.mobileUnlockedView)
}

// mobileLockScreen 是移动端保险库锁定页：自适应窄屏宽度并兼容主密码与生物识别解锁。
func (a *app) mobileLockScreen() {
	u := &a.unlock
	winSize := ui.Current().Size()
	submit := func() {
		if !u.busy.Peek() {
			a.submitUnlock()
		}
	}
	ui.Column().Key("mobileLockScreen").Style(
		style.Size(style.Fill), style.Align(style.Center), style.Justify(style.Center),
		style.Padding(16),
	).Children(func() {
		ui.Column().Style(
			style.Width(func() float32 {
				if w := winSize.Get().Width; w > 0 {
					return min(max(w-32, 260), 360)
				}
				return 340
			}),
			style.Padding(24), style.Gap(16), sheetRadiusAttr, sheetShadowAttr,
		).Material(glass.Glass{}).Children(func() {
			sheetBackdrop()
			design.BrandView(52)
			ui.Column().Style(style.Gap(4)).Children(func() {
				ui.Text(locales.SheetLocked()).Style(design.TextHeadingStyle, style.FontWeight(600))
				ui.Text(locales.SheetUnlockPrompt()).Style(design.TextMutedStyle)
			})
			ui.Field(locales.MasterPassword(), func() {
				passwordInput("unlockPassword", locales.MasterPassword(), u.password, u.showPassword, func(ti *ui.TextInputElement) {
					ti.OnSubmit(submit).AutoFocus()
				})
			}).Error(u.err)
			if a.deviceAvailable() {
				ui.Checkbox(u.remember, locales.SheetRememberDevice()).Key("unlockRemember")
			}
			btnLabel := func() string {
				if u.busy.Get() {
					return locales.SheetUnlocking()
				}
				return locales.SheetUnlock()
			}
			ui.Show(func() bool {
				return a.localSig.Get().BiometricUnlock && a.supportsPresenceUnlock()
			}, func() {
				ui.ButtonBase().Key("unlockBiometric").Label(locales.BiometricUnlockButton()).Disabled(u.busy).
					Style(
						style.Width(style.Fill), style.Height(42), style.Radius(design.RadiusRow),
						style.Align(style.Center), style.Justify(style.Center), style.Gap(8),
						style.Background(design.ColorChip),
						style.BorderWidth(1), style.BorderColor(design.ColorHairline),
					).
					Children(func() {
						ui.Icon(design.Icon("shield-check")).Style(style.FontSize(16), style.TextColor(style.Palette.Accent))
						ui.Text(locales.BiometricUnlockButton()).Style(style.FontWeight(500), style.TextColor(style.Palette.Text))
					}).
					OnClick(a.unlockWithBiometric)
			})
			loadingButton("unlockSubmit", btnLabel, true, u.busy, submit)
		})
	})
}

func mobileStrokeIcon(draw func(p *ui.Path, r ui.Rect)) func(p *ui.Painter, r ui.Rect, color style.Color) {
	return func(p *ui.Painter, r ui.Rect, color style.Color) {
		var path ui.Path
		draw(&path, r)
		p.StrokePath(&path, 1.8, color)
	}
}

func (a *app) mobileUnlockedView() {
	a.mobile.init()
	ui.Column().Key("mobileRoot").Style(style.Size(style.Fill)).Children(func() {
		// 主机页、终端页与设置页独立保留各自滚动位置与运行中的终端视图。
		ui.Box().Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0)).
			Hidden(func() bool { return a.mobile.tab.Get() != mobileTabHosts }).
			Children(a.mobileHostsScreen)

		ui.Box().Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0)).
			Hidden(func() bool { return a.mobile.tab.Get() != mobileTabTerminal }).
			Children(a.mobileTerminalScreen)

		ui.Box().Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0)).
			Hidden(func() bool { return a.mobile.tab.Get() != mobileTabSettings }).
			Children(a.mobileSettingsScreen)

		// 底部导航栏：使用 MyGo mobile.BottomBar，软键盘弹出时自动隐藏，底色自动延伸至安全区。
		ui.DynamicOn(func() int { return len(a.tabsSig.Get()) }, func(tabCount int) {
			badge := ""
			if tabCount > 0 {
				badge = fmt.Sprintf("%d", tabCount)
			}
			mobile.BottomBar(a.mobile.tab,
				mobile.BarButton{
					Label: locales.MobileTabHosts(),
					Icon: mobileStrokeIcon(func(p *ui.Path, r ui.Rect) {
						// 服务器叠层图标
						p.MoveTo(r.X+4, r.Y+5).LineTo(r.X+20, r.Y+5).LineTo(r.X+20, r.Y+10).LineTo(r.X+4, r.Y+10).Close()
						p.MoveTo(r.X+4, r.Y+14).LineTo(r.X+20, r.Y+14).LineTo(r.X+20, r.Y+19).LineTo(r.X+4, r.Y+19).Close()
					}),
				},
				mobile.BarButton{
					Label: locales.MobileTabTerminal(),
					Badge: badge,
					Icon: mobileStrokeIcon(func(p *ui.Path, r ui.Rect) {
						// 终端 >_ 图标
						p.MoveTo(r.X+5, r.Y+7).LineTo(r.X+11, r.Y+12).LineTo(r.X+5, r.Y+17)
						p.MoveTo(r.X+12, r.Y+17).LineTo(r.X+19, r.Y+17)
					}),
				},
				mobile.BarButton{
					Label: locales.MobileTabSettings(),
					Icon: mobileStrokeIcon(func(p *ui.Path, r ui.Rect) {
						// 滑块设置图标
						p.MoveTo(r.X+4, r.Y+7).LineTo(r.X+20, r.Y+7)
						p.MoveTo(r.X+4, r.Y+12).LineTo(r.X+20, r.Y+12)
						p.MoveTo(r.X+4, r.Y+17).LineTo(r.X+20, r.Y+17)
						p.Circle(r.X+9, r.Y+7, 2)
						p.Circle(r.X+15, r.Y+12, 2)
						p.Circle(r.X+10, r.Y+17, 2)
					}),
				},
			).Key("mobileBottomBar")
		})
	})

	// 移动端专属底部操作表与抽屉。
	a.mobileHostActionSheet()
	a.mobileSessionsSheet()
	a.mobileSyncSettingsSheet()

	// 复用核心安全与同步弹窗（未知主机指纹、密码/口令、多步验证、主密码设置、云端恢复/合并、主机表单、删除/锁定确认）。
	a.hostKeyDialog()
	a.authDialog()
	a.challengeDialog()
	a.hostDialog()
	a.setupDialog()
	a.restoreDialog()
	a.syncMergeDialog()
	a.syncOverwriteDialog()
	a.syncConflictDialog()
	a.deleteDialog()
	a.lockConfirmDialog()
}

// mobileHostsScreen 渲染移动端主机列表页：支持搜索、下拉触发同步、空库云端恢复引导与分组列表。
func (a *app) mobileHostsScreen() {
	visibleGroupNames := func() []string {
		allGroups := a.groupsMemo.Get()
		filtered := a.filteredHostsMemo.Get()
		out := make([]string, 0, len(allGroups))
		for _, g := range allGroups {
			if len(filtered[g]) > 0 {
				out = append(out, g)
			}
		}
		return out
	}

	ui.Column().Key("mobileHostsScreen").Style(style.Size(style.Fill)).Children(func() {
		mobile.TopBar(mobile.TopBarOptions{
			Title: locales.MobileTabHosts(),
			Trailing: func() {
				ui.Row().Style(style.Gap(4), style.Align(style.Center)).Children(func() {
					ui.Show(func() bool {
						_ = a.syncRev.Get()
						_ = a.localSig.Get()
						return a.syncConfigured()
					}, func() {
						iconButton("refresh-cw", locales.SetSyncNowBtn(), func() {
							a.syncNow(true)
						}).Key("mobileSyncNowTopBtn")
					})
					iconButton("plus", locales.AddHost(), a.openAdd).Key("mobileAddHostTopBtn")
				})
			},
		})

		// 搜索框。
		ui.Box().Style(style.Padding(6, 16, 10, 16), style.NoShrink(true)).Children(func() {
			ui.SearchField(a.hostFilter).
				Placeholder(locales.ViewFilterHosts()).
				Capitalize(ui.CapitalizeNone).
				Autocorrect(false).
				Key("mobileHostSearch").
				Label(locales.ViewFilterHosts()).
				Style(style.Height(38), style.Width(style.Fill))
		})

		// 全局提示（如连接失败提示）。
		ui.Show(func() bool { return a.notice.Get() != "" }, func() {
			ui.Row().Key("mobileNoticeBar").Style(
				style.Padding(8, 16), style.Gap(8), style.Align(style.Center), style.NoShrink(true),
				style.Background(design.ColorDangerSoft),
			).Children(func() {
				ui.Text(a.notice).Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorDanger), style.Grow(1), style.MinWidth(0))
				iconButton("x", locales.Done(), func() { a.notice.Set("") }).Key("mobileNoticeClose")
			})
		})

		// 可下拉刷新的主机列表区域。
		ui.ScrollView().Key("mobileHostsScroll").
			Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0)).
			PullToRefresh(a.mobile.syncing, func() {
				if a.syncConfigured() {
					a.syncNow(true)
				} else {
					a.mobile.syncing.Set(false)
					a.mobile.tab.Set(mobileTabSettings)
				}
			}).
			Children(func() {
				ui.Column().Style(style.Padding(4, 0, 24, 0), style.Gap(16)).Children(func() {
					ui.Show(func() bool { return len(a.hostsSig.Get()) == 0 }, func() {
						// 空保险库引导卡片：优先支持老用户从云端恢复保险库，或直接添加首台主机。
						ui.Column().Key("mobileEmptyHosts").Style(
							style.Padding(28, 20), style.Gap(12), style.Align(style.Center),
						).Children(func() {
							ui.Box().Style(
								style.Width(52), style.Height(52), style.Radius(14),
								style.Background(design.ColorAccentSoft),
								style.Align(style.Center), style.Justify(style.Center),
							).Children(func() {
								ui.Icon(design.Icon("server")).Style(style.FontSize(24), style.TextColor(style.Palette.Accent))
							})
							ui.Text(locales.MobileEmptyHostsTitle()).Style(design.TextHeadingStyle, style.FontWeight(600))
							ui.Text(locales.MobileEmptyHostsDesc()).Style(
								design.TextMutedStyle, style.TextAlign(style.Center), style.MaxWidth(300),
							)
							ui.Column().Style(style.Width(style.Fill), style.MaxWidth(280), style.Gap(8), style.Padding(6, 0, 0, 0)).Children(func() {
								design.PrimaryButton(locales.MobileRestoreFromCloud()).Key("mobileRestoreEmptyBtn").
									Style(style.Width(style.Fill), style.Height(42)).
									OnClick(a.openRestore)
								design.Button(locales.AddHost()).Key("mobileAddHostEmptyBtn").
									Style(style.Width(style.Fill), style.Height(42)).
									OnClick(a.openAdd)
							})
						})
					}, func() {
						ui.Show(func() bool { return len(visibleGroupNames()) == 0 }, func() {
							ui.Box().Style(style.Padding(24, 16), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
								ui.Text(locales.ViewNoMatchingHosts()).Style(design.TextMutedStyle)
							})
						}, func() {
							ui.For(visibleGroupNames, func(g string) string { return g }, func(group string) {
								rowsFn := func() []hosts.Host { return a.filteredHostsMemo.Get()[group] }
								mobile.Section(group, func() {
									ui.For(rowsFn, func(h hosts.Host) string { return h.ID }, func(h hosts.Host) {
										a.mobileHostRow(h)
									})
								})
							})
						})
					})
				})
			})
	})
}

// mobileHostRow 使用外层容器包两个并排按钮（点击行连接 + 行尾操作按钮），避免按钮嵌套按钮。
func (a *app) mobileHostRow(h hosts.Host) {
	host := h
	ui.Row().Key("mobileHostWrap:"+host.ID).Style(
		style.Width(style.Fill), style.MinHeight(58), style.Align(style.Center),
		style.Padding(4, 8, 4, 12), style.Gap(4),
	).Children(func() {
		ui.ButtonBase().Key("mobileHost:"+host.ID).Label(host.Name).
			Style(
				style.Grow(1), style.MinWidth(0), style.MinHeight(50),
				style.Padding(6, 6), style.Gap(12), style.Radius(design.RadiusRow),
				style.Align(style.Center), style.Justify(style.Start),
				design.Hover, style.Hover(style.Background(design.ColorHover)),
			).
			Children(func() {
				design.DistroCoatView(host.ID, host.Distro, host.Production, 32)
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
					ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
						ui.Text(host.Name).Style(style.FontWeight(600), style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0))
						if host.Production {
							chip(locales.MobileProdBadge(), design.ColorDanger, design.ColorDangerSoft)
						}
						ui.Show(func() bool { return a.isHostTabLive(host.ID) }, func() {
							chip(locales.MobileLiveBadge(), design.ColorLive, design.ColorLive.Alpha(0.12))
						})
						ui.Show(func() bool {
							_ = a.connectingKeys.Get()
							return a.isHostConnecting(host.ID)
						}, func() {
							chip(locales.MobileConnectingBadge(), style.Palette.Accent, design.ColorAccentSoft)
						})
					})
					ui.Text(host.Target()).Style(
						style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted),
						style.SingleLine(true), style.Ellipsis("…"),
					)
				})
			}).
			OnClick(func() {
				a.triggerHapticLight()
				a.open(host)
			})

		iconButton("ellipsis", locales.MobileHostActions(), func() {
			hc := host
			a.mobile.hostMenuTarget.Set(&hc)
			a.mobile.hostMenuOpen.Set(true)
		}).Key("mobileHostMore:" + host.ID)
	})
}

func (a *app) mobileHostActionSheet() {
	ui.DynamicOn(func() *hosts.Host { return a.mobile.hostMenuTarget.Get() }, func(hp *hosts.Host) {
		if hp == nil || hp.ID == "" {
			return
		}
		h := *hp
		mobile.ActionSheet(a.mobile.hostMenuOpen, mobile.ActionSheetOptions{
			Title:   h.Name,
			Message: h.Target(),
			Cancel:  locales.Cancel(),
		},
			mobile.Action{
				Label: locales.Connect(),
				OnTap: func() { a.open(h) },
			},
			mobile.Action{
				Label: locales.Edit(),
				OnTap: func() { a.openEdit(h) },
			},
			mobile.Action{
				Label: locales.MobileResetHostKey(),
				OnTap: func() { a.resetHostKey(h) },
			},
			mobile.Action{
				Label:       locales.Delete(),
				Destructive: true,
				OnTap:       func() { a.askDelete(h) },
			},
		)
	})
}

func (a *app) mobileSessionsSheet() {
	mobile.Sheet(a.mobile.sessionSheetOpen, mobile.SheetOptions{
		Detents: []float32{0.5, 0.85},
		Label:   locales.MobileSessionsTitle(),
	}, func() {
		ui.Column().Style(style.Size(style.Fill), style.Padding(8, 16, 16, 16), style.Gap(10)).Children(func() {
			ui.Text(locales.MobileSessionsTitle()).Style(design.TextHeadingStyle, style.FontWeight(600))
			ui.ScrollView().Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0)).Children(func() {
				ui.Column().Style(style.Gap(4)).Children(func() {
					ui.For(a.tabsSig, func(t *tab) int { return t.id }, func(t *tab) {
						t.initSignals()
						ui.Row().Key(fmt.Sprintf("mobileSessRow:%d", t.id)).Style(
							style.Width(style.Fill), style.MinHeight(48), style.Align(style.Center), style.Gap(6),
						).Children(func() {
							ui.ButtonBase().Key(fmt.Sprintf("mobileSessPick:%d", t.id)).Label(tabLabel(t)).
								Style(
									style.Grow(1), style.MinWidth(0), style.MinHeight(44),
									style.Padding(8, 10), style.Radius(design.RadiusRow),
									style.Align(style.Center), style.Justify(style.Start), style.Gap(8),
									style.Dynamic(func() style.Attr {
										if a.activeTabMemo.Get() == t {
											return style.Background(design.ColorAccentSoft)
										}
										return style.Background(style.Transparent)
									}),
								).
								Children(func() {
									ui.Text(tabLabel(t)).Style(style.FontWeight(500), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
									ui.Show(func() bool { return t.latencySig.Get() > 0 }, func() {
										ui.Text(func() string { return formatLatency(t.latencySig.Get()) }).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
									})
								}).
								OnClick(func() {
									a.activateTab(t)
									a.mobile.sessionSheetOpen.Set(false)
								})
							design.Button(locales.MobileCloseThisSession()).Key(fmt.Sprintf("mobileSessClose:%d", t.id)).
								Style(
									style.Height(32), style.Padding(0, 10), style.NoShrink(true),
									style.Background(design.ColorDangerSoft), style.TextColor(design.ColorDanger),
									style.BorderColor(design.ColorDanger.Alpha(0.28)),
								).
								OnClick(func() {
									a.closeTab(t)
									if len(a.tabs) == 0 {
										a.mobile.sessionSheetOpen.Set(false)
									}
								})
						})
					})
				})
			})
		})
	})
}

func (a *app) mobileSyncSettingsSheet() {
	mobile.Sheet(a.mobile.syncSheetOpen, mobile.SheetOptions{
		Detents: []float32{0.85, 0.95},
		Label:   locales.MobileSyncSheetTitle(),
	}, func() {
		ui.Column().Style(style.Size(style.Fill), style.Padding(8, 16, 16, 16), style.Gap(10)).Children(func() {
			ui.Row().Style(style.Align(style.Center), style.NoShrink(true)).Children(func() {
				ui.Text(locales.MobileSyncSheetTitle()).Style(design.TextHeadingStyle, style.FontWeight(600), style.Grow(1))
				design.Button(locales.Done()).Key("mobileSyncSheetDone").OnClick(func() {
					a.mobile.syncSheetOpen.Set(false)
				})
			})
			ui.ScrollView().Key("mobileSyncSheetScroll").Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0)).Children(func() {
				ui.Column().Style(style.Gap(12), style.Padding(0, 0, 24, 0)).Children(func() {
					a.syncSettingsSection()
				})
			})
		})
	})
}

// mobileSettingsScreen 渲染移动端设置页：云端同步、安全锁定、外观与终端字号/对比度/只读保护。
func (a *app) mobileSettingsScreen() {
	lockOnSleep := syncedSignal(func() bool { return a.localSig.Get().LockOnSleep })
	biometricSig := syncedSignal(func() bool { return a.localSig.Get().BiometricUnlock })
	prodReadOnly := syncedSignal(func() bool { return a.settingsSig.Get().ProdReadOnlyOnConnect })

	appearanceIdx := syncedSignal(func() int {
		return max(slices.Index(appearanceModes, a.settingsSig.Get().Appearance), 0)
	})
	minContrastIdx := syncedSignal(func() int {
		return indexOr(minContrastChoices, a.settingsSig.Get().TerminalMinContrast, 0)
	})

	ui.Column().Key("mobileSettingsScreen").Style(style.Size(style.Fill)).Children(func() {
		mobile.TopBar(mobile.TopBarOptions{Title: locales.MobileTabSettings()})
		ui.ScrollView().Key("mobileSettingsScroll").Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0)).Children(func() {
			ui.Column().Style(style.Padding(12, 0, 28, 0), style.Gap(18)).Children(func() {
				// 1. 云端同步
				mobile.Section(locales.MobileSyncSection(), func() {
					ui.Column().Style(style.Padding(12, 16), style.Gap(10)).Children(func() {
						ui.Text(func() string {
							_ = a.syncRev.Get()
							_ = a.localSig.Get()
							if !a.syncConfigured() {
								return locales.MobileSyncNotConfigured()
							}
							if a.syncErr != "" {
								return a.syncErr
							}
							return locales.MobileSyncConfigured() + " · " + syncKindDisplay(a.local.SyncKind)
						}).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))

						ui.Row().Style(style.Gap(8), style.Wrap(true)).Children(func() {
							design.PrimaryButton(locales.MobileSyncConfigureBtn()).Key("mobileOpenSyncConfig").
								Style(style.Height(36), style.Padding(0, 14)).
								OnClick(func() {
									a.populateSyncSettingsPanel()
									a.mobile.syncSheetOpen.Set(true)
								})
							ui.Show(func() bool {
								_ = a.syncRev.Get()
								_ = a.localSig.Get()
								return a.syncConfigured()
							}, func() {
								design.Button(locales.SetSyncNowBtn()).Key("mobileSettingsSyncNow").
									Style(style.Height(36), style.Padding(0, 14)).
									OnClick(func() { a.syncNow(true) })
							})
							design.Button(locales.MobileRestoreFromCloud()).Key("mobileSettingsRestore").
								Style(style.Height(36), style.Padding(0, 14)).
								OnClick(a.openRestore)
						})
					})
				})

				// 2. 安全与锁定
				mobile.Section(locales.MobileSecuritySection(), func() {
					ui.Column().Style(style.Padding(8, 16), style.Gap(12)).Children(func() {
						ui.Row().Style(style.Align(style.Center), style.Gap(12)).Children(func() {
							ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
								ui.Text(locales.SetLockOnSleepField()).Style(style.FontWeight(500))
								ui.Text(locales.SetLockOnSleepToggle()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
							})
							mobile.Switch(lockOnSleep, locales.SetLockOnSleepToggle()).Key("mobileLockOnSleepSwitch")
						})
						ui.Watch(lockOnSleep.Get, func(cur, _ bool) {
							if cur == a.local.LockOnSleep {
								return
							}
							next := a.local
							next.LockOnSleep = cur
							_ = a.saveLocal(next)
						})

						ui.Show(func() bool {
							return a.deviceAvailable() && a.supportsPresenceUnlock()
						}, func() {
							ui.Divider()
							ui.Row().Style(style.Align(style.Center), style.Gap(12)).Children(func() {
								ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
									ui.Text(locales.SetBiometricUnlock()).Style(style.FontWeight(500))
									ui.Text(locales.SetBiometricUnlockHint()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
								})
								mobile.Switch(biometricSig, locales.SetBiometricUnlock()).Key("mobileBiometricSwitch")
							})
						})
						ui.Watch(biometricSig.Get, func(cur, _ bool) {
							if cur == a.local.BiometricUnlock {
								return
							}
							actual := a.setBiometricUnlock(cur)
							if actual != cur {
								biometricSig.Set(actual)
							}
						})

						ui.Show(func() bool {
							_ = a.vaultLocked.Get()
							return a.vault != nil && a.vault.State() == vault.Unlocked
						}, func() {
							ui.Divider()
							design.Button(locales.SheetLockVault()).Key("mobileLockVaultBtn").
								Style(
									style.Width(style.Fill), style.Height(38),
									style.Background(design.ColorDangerSoft), style.TextColor(design.ColorDanger),
									style.BorderColor(design.ColorDanger.Alpha(0.28)),
								).
								OnClick(a.askLockVault)
						})
					})
				})

				// 3. 外观与终端
				mobile.Section(locales.MobileTerminalSection(), func() {
					ui.Column().Style(style.Padding(12, 16), style.Gap(14)).Children(func() {
						ui.Field(locales.SetAppearance(), func() {
							configChoice(appearanceIdx, locales.FollowSystem(), locales.AppearanceLight(), locales.AppearanceDark()).
								Key("mobileAppearanceChoice").
								OnChange(func() {
									a.setAppearance(appearanceModes[appearanceIdx.Peek()])
								})
						})

						ui.Row().Style(style.Align(style.Center), style.Gap(10)).Children(func() {
							ui.Text(locales.SetFontSize()).Style(style.FontWeight(500), style.Grow(1))
							design.Button("−").Key("mobileFontDec").Label(locales.MobileDecreaseFont()).
								Style(style.Width(36), style.Height(34)).
								OnClick(func() {
									cur := a.terminalBaseFontSize()
									if cur > 10 {
										a.setTerminalFontSize(cur - 1)
									}
								})
							ui.Text(func() string {
								s := a.settingsSig.Get().TerminalFontSize
								if s <= 0 {
									s = 13
								}
								return locales.MobileFontSizeStep(fmt.Sprintf("%g", s))
							}).Key("mobileFontSizeValue").Style(style.FontWeight(600), style.FontFeatures("tnum"), style.MinWidth(48), style.TextAlign(style.Center))
							design.Button("+").Key("mobileFontInc").Label(locales.MobileIncreaseFont()).
								Style(style.Width(36), style.Height(34)).
								OnClick(func() {
									cur := a.terminalBaseFontSize()
									if cur < 24 {
										a.setTerminalFontSize(cur + 1)
									}
								})
						})

						ui.Field(locales.SetMinContrastField(), func() {
							configChoice(minContrastIdx, minContrastLabels()...).
								Key("mobileMinContrastChoice").
								OnChange(func() {
									a.setTerminalMinContrast(minContrastChoices[minContrastIdx.Peek()])
								})
						})

						ui.Divider()
						ui.Row().Style(style.Align(style.Center), style.Gap(12)).Children(func() {
							ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
								ui.Text(locales.SetProdReadOnlyField()).Style(style.FontWeight(500))
								ui.Text(locales.SetProdReadOnlyDesc()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
							})
							mobile.Switch(prodReadOnly, locales.SetProdReadOnlyField()).Key("mobileProdReadOnlySwitch")
						})
						ui.Watch(prodReadOnly.Get, func(cur, _ bool) {
							if cur == a.settings.ProdReadOnlyOnConnect {
								return
							}
							a.saveProdReadOnlyOnConnect(cur)
						})
					})
				})

				// 4. 关于
				mobile.Section(locales.MobileAboutSection(), func() {
					ui.Row().Style(style.Padding(12, 16), style.Align(style.Center)).Children(func() {
						ui.Text("Serval").Style(style.FontWeight(600), style.Grow(1))
						ui.Text("v"+appVersion).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
					})
				})
			})
		})
	})
}
