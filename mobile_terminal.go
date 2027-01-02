package main

import (
	"fmt"
	"slices"

	"serval/core/hosts"
	"serval/design"
	"serval/locales"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	mobileTabHosts    = 0
	mobileTabTerminal = 1
	mobileTabSettings = 2
)

// mobileState 保存移动端界面状态，按需延迟初始化，桌面端零开销。
type mobileState struct {
	tab              *ui.Signal[int]
	ctrlLatch        *ui.Signal[bool]
	altLatch         *ui.Signal[bool]
	syncing          *ui.Signal[bool]
	hostMenuOpen     *ui.Signal[bool]
	hostMenuTarget   *ui.Signal[*hosts.Host]
	sessionSheetOpen *ui.Signal[bool]
	syncSheetOpen    *ui.Signal[bool]
}

func (m *mobileState) init() {
	if m.tab != nil {
		return
	}
	m.tab = ui.NewSignal(mobileTabHosts)
	m.ctrlLatch = ui.NewSignal(false)
	m.altLatch = ui.NewSignal(false)
	m.syncing = ui.NewSignal(false)
	m.hostMenuOpen = ui.NewSignal(false)
	m.hostMenuTarget = ui.NewSignal[*hosts.Host](nil)
	m.sessionSheetOpen = ui.NewSignal(false)
	m.syncSheetOpen = ui.NewSignal(false)
}

func (m *mobileState) resetOnLock() {
	if m.tab == nil {
		return
	}
	m.tab.Set(mobileTabHosts)
	m.ctrlLatch.Set(false)
	m.altLatch.Set(false)
	m.syncing.Set(false)
	m.hostMenuOpen.Set(false)
	m.hostMenuTarget.Set(nil)
	m.sessionSheetOpen.Set(false)
	m.syncSheetOpen.Set(false)
}

func (a *app) triggerHapticLight() {
	if a.hapticLight != nil {
		a.hapticLight()
	}
}

func (a *app) triggerHapticSelection() {
	if a.hapticSelection != nil {
		a.hapticSelection()
	}
}

// applyMobileModifierText 将移动端软键盘提交的字符与粘滞 Ctrl / Alt 组合为终端控制字节。
func applyMobileModifierText(ctrl, alt bool, text string) ([]byte, bool) {
	if (!ctrl && !alt) || text == "" {
		return nil, false
	}
	if ctrl {
		if len(text) != 1 {
			return nil, false
		}
		ch := text[0]
		var code byte
		switch {
		case ch >= 'a' && ch <= 'z':
			code = ch - 'a' + 1
		case ch >= 'A' && ch <= 'Z':
			code = ch - 'A' + 1
		case ch == '@' || ch == ' ':
			code = 0x00
		case ch == '[':
			code = 0x1b
		case ch == '\\':
			code = 0x1c
		case ch == ']':
			code = 0x1d
		case ch == '^':
			code = 0x1e
		case ch == '_':
			code = 0x1f
		case ch == '?':
			code = 0x7f
		default:
			return nil, false
		}
		if alt {
			return []byte{0x1b, code}, true
		}
		return []byte{code}, true
	}
	// 仅 Alt 粘滞：在文本前加 ESC 前缀（Meta 序列）。
	out := make([]byte, 0, 1+len(text))
	out = append(out, 0x1b)
	out = append(out, text...)
	return out, true
}

// applyMobileModifierKey 将外接键盘或测试按键与移动端粘滞 Ctrl / Alt 组合为终端控制字节。
func applyMobileModifierKey(ctrl, alt bool, key ui.Key) ([]byte, bool) {
	if !ctrl && !alt {
		return nil, false
	}
	switch key {
	case ui.KeyEnter:
		if alt {
			return []byte{0x1b, '\r'}, true
		}
		return nil, false
	case ui.KeyBackspace:
		if alt {
			return []byte{0x1b, 0x7f}, true
		}
		return nil, false
	case ui.KeyUp, ui.KeyDown, ui.KeyRight, ui.KeyLeft:
		mod := 1
		if alt {
			mod += 2
		}
		if ctrl {
			mod += 4
		}
		var dir byte
		switch key {
		case ui.KeyUp:
			dir = 'A'
		case ui.KeyDown:
			dir = 'B'
		case ui.KeyRight:
			dir = 'C'
		case ui.KeyLeft:
			dir = 'D'
		}
		return []byte(fmt.Sprintf("\x1b[1;%d%c", mod, dir)), true
	}
	var text string
	switch {
	case key >= ui.KeyA && key <= ui.KeyZ:
		text = string(rune('a' + (key - ui.KeyA)))
	case key >= ui.Key0 && key <= ui.Key9:
		text = string(rune('0' + (key - ui.Key0)))
	case key == ui.KeySpace:
		text = " "
	case key == ui.KeyBracketLeft:
		text = "["
	case key == ui.KeyBackslash:
		text = "\\"
	case key == ui.KeyBracketRight:
		text = "]"
	case key == ui.KeyMinus:
		text = "-"
	case key == ui.KeySlash:
		text = "/"
	default:
		return nil, false
	}
	return applyMobileModifierText(ctrl, alt, text)
}

func (a *app) consumeMobileModifiersForText(p *pane, text string) bool {
	if a.mobile.ctrlLatch == nil || p == nil || p.term == nil {
		return false
	}
	ctrl := a.mobile.ctrlLatch.Peek()
	alt := a.mobile.altLatch.Peek()
	if !ctrl && !alt {
		return false
	}
	seq, ok := applyMobileModifierText(ctrl, alt, text)
	a.mobile.ctrlLatch.Set(false)
	a.mobile.altLatch.Set(false)
	if !ok {
		return false
	}
	p.term.Send(seq)
	a.triggerHapticLight()
	return true
}

func (a *app) consumeMobileModifiersForKey(p *pane, key ui.Key) bool {
	if a.mobile.ctrlLatch == nil || p == nil || p.term == nil {
		return false
	}
	ctrl := a.mobile.ctrlLatch.Peek()
	alt := a.mobile.altLatch.Peek()
	if !ctrl && !alt {
		return false
	}
	seq, ok := applyMobileModifierKey(ctrl, alt, key)
	if !ok {
		return false
	}
	a.mobile.ctrlLatch.Set(false)
	a.mobile.altLatch.Set(false)
	p.term.Send(seq)
	a.triggerHapticLight()
	return true
}

// sendMobileTerminalKey 从移动端顶部快捷键盘栏发送按键到当前窗格，
// 保持只读保护与粘滞 Ctrl/Alt 修饰键语义一致。
func (a *app) sendMobileTerminalKey(p *pane, data []byte) {
	if p == nil || p.term == nil || len(data) == 0 {
		return
	}
	if a.isPaneReadOnly(p) {
		a.notifyReadOnlyBlocked(p)
		return
	}
	if a.mobile.ctrlLatch != nil {
		ctrl := a.mobile.ctrlLatch.Peek()
		alt := a.mobile.altLatch.Peek()
		if (ctrl || alt) && len(data) == 1 {
			if seq, ok := applyMobileModifierText(ctrl, alt, string(data)); ok {
				data = seq
			}
			a.mobile.ctrlLatch.Set(false)
			a.mobile.altLatch.Set(false)
		}
	}
	p.term.Send(data)
	a.triggerHapticLight()
}

// mobileTerminalScreen 渲染移动端全屏 SSH 终端页、顶栏状态控制以及不收起软键盘的快捷按键栏。
func (a *app) mobileTerminalScreen() {
	a.mobile.init()
	ui.Column().Key("mobileTerminalScreen").Style(style.Size(style.Fill)).Children(func() {
		ui.Show(func() bool { return len(a.tabsSig.Get()) == 0 }, func() {
			// 无活动会话时的空状态，引导回到主机列表连接。
			ui.Column().Style(
				style.Size(style.Fill), style.Align(style.Center), style.Justify(style.Center),
				style.Padding(24), style.Gap(14),
			).Children(func() {
				ui.Box().Style(
					style.Width(52), style.Height(52), style.Radius(14),
					style.Background(design.ColorAccentSoft),
					style.Align(style.Center), style.Justify(style.Center),
				).Children(func() {
					ui.Icon(design.Icon("terminal")).Style(style.FontSize(24), style.TextColor(style.Palette.Accent))
				})
				ui.Text(locales.MobileNoActiveSession()).Style(design.TextHeadingStyle, style.FontWeight(600))
				ui.Text(locales.MobileNoActiveSessionDesc()).Style(
					design.TextMutedStyle, style.TextAlign(style.Center), style.MaxWidth(280),
				)
				design.PrimaryButton(locales.MobilePickHost()).Key("mobilePickHostBtn").
					Style(style.Height(40), style.Padding(0, 20)).
					OnClick(func() {
						a.mobile.tab.Set(mobileTabHosts)
					})
			})
		}, func() {
			// 顶栏：返回主机、当前会话名与状态（点按切换会话）、只读锁定与断开按钮。
			a.mobileTerminalTopBar()
			// 重连 / 断开横幅。
			a.mobileTerminalStatusBanner()
			// 每个标签保留独立挂载的 terminal.View，切标签或切底部页时不销毁重建。
			ui.Box().Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0)).Children(func() {
				ui.For(a.tabsSig, func(t *tab) int { return t.id }, func(t *tab) {
					t.initSignals()
					isActive := func() bool { return a.activeTabMemo.Get() == t }
					ui.Column().Key(fmt.Sprintf("mobileTabPane:%d", t.id)).
						Hidden(func() bool { return !isActive() }).
						Style(style.Position(style.Absolute), style.Insets(0)).
						Children(func() {
							ui.DynamicOn(func() *pane { return t.focusSig.Get() }, func(p *pane) {
								if p == nil {
									return
								}
								p.initSignals()
								ui.DynamicOn(p.termRev.Get, func(_ int) {
									term := p.term
									if term == nil {
										return
									}
									termEl := terminal.View(term).Ref(&p.termEl).
										Key(fmt.Sprintf("mobileTerminal:%d", p.id)).
										Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0))
									if a.mobile.tab.Peek() == mobileTabTerminal && a.activeTabMemo.Peek() == t {
										termEl.AutoFocus()
									}
								})
							})
						})
				})
			})
			// 软键盘上方快捷按键栏：整栏与每个按钮均带 KeepFocus()，点按时不抢焦点、不收起软键盘。
			a.mobileExtraKeysBar()
		})
	})
}

func (a *app) mobileTerminalTopBar() {
	ui.Row().Key("mobileTermTopBar").Style(
		style.Height(46), style.NoShrink(true), style.Width(style.Fill),
		style.Padding(0, 8), style.Gap(6), style.Align(style.Center),
		style.Background(design.ColorCard),
		style.BorderWidth(0, 0, 1, 0), style.BorderColor(design.ColorHairline),
	).Children(func() {
		iconButton("arrow-left", locales.MobileBackToHosts(), func() {
			a.mobile.tab.Set(mobileTabHosts)
		}).Key("mobileBackHostsBtn")

		// 中间标题按钮：显示当前主机与延迟/状态，点按打开活动会话切换表。
		ui.ButtonBase().Key("mobileSessionSwitchBtn").Label(locales.MobileSwitchSession()).
			Style(
				style.Grow(1), style.MinWidth(0), style.Height(36),
				style.Padding(0, 8), style.Radius(design.RadiusRow),
				style.Align(style.Center), style.Gap(6), design.Hover,
				style.Hover(style.Background(design.ColorHover)),
			).
			Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
					ui.Text(func() string {
						t := a.activeTabMemo.Get()
						if t == nil {
							return "Serval"
						}
						return tabLabel(t)
					}).Style(style.FontWeight(600), style.FontSize(design.TextBody), style.SingleLine(true), style.Ellipsis("…"))
					ui.Text(func() string {
						t := a.activeTabMemo.Get()
						if t == nil {
							return ""
						}
						t.initSignals()
						if t.reconnectingSig.Get() {
							return locales.MobileReconnectingBadge()
						}
						if p := t.focusSig.Get(); p != nil {
							p.initSignals()
							if p.endedSig.Get() {
								return locales.MobileDisconnectedBadge()
							}
						}
						if lat := t.latencySig.Get(); lat > 0 {
							return formatLatency(lat)
						}
						return locales.MobileLiveBadge()
					}).Style(style.FontSize(design.TextSmall-1), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"))
				})
				ui.Show(func() bool { return len(a.tabsSig.Get()) > 1 }, func() {
					chip(func() string { return fmt.Sprintf("%d", len(a.tabsSig.Get())) }, style.Palette.Accent, design.ColorAccentSoft)
				})
			}).
			OnClick(func() {
				a.mobile.sessionSheetOpen.Set(true)
			})

		// 只读锁开关按钮。
		isReadOnly := func() bool {
			t := a.activeTabMemo.Get()
			if t == nil {
				return false
			}
			if p := t.focusSig.Get(); p != nil {
				p.initSignals()
				return p.readOnly != nil && p.readOnly.Get()
			}
			return false
		}
		ui.ButtonBase().Key("mobileReadOnlyBtn").
			Label(func() string {
				if isReadOnly() {
					return locales.MobileReadOnlyOn()
				}
				return locales.MobileReadOnlyOff()
			}).
			Style(
				style.Width(34), style.Height(34), style.Radius(design.RadiusRow),
				style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true),
				style.Dynamic(func() style.Attr {
					if isReadOnly() {
						return style.Background(design.ColorDangerSoft)
					}
					return style.Background(style.Transparent)
				}),
			).
			Children(func() {
				ui.Icon(design.Icon("lock")).Style(style.FontSize(15), style.Dynamic(func() style.Attr {
					if isReadOnly() {
						return style.TextColor(design.ColorDanger)
					}
					return style.TextColor(style.Palette.TextMuted)
				}))
			}).
			OnClick(func() {
				t := a.current()
				if t != nil && t.focus != nil {
					a.togglePaneReadOnly(t, t.focus)
					a.triggerHapticSelection()
				}
			})

		iconButton("x", locales.MobileCloseSession(), func() {
			if t := a.current(); t != nil {
				a.closeTab(t)
			}
		}).Key("mobileCloseSessionBtn")
	})
}

func (a *app) mobileTerminalStatusBanner() {
	ui.Show(func() bool {
		t := a.activeTabMemo.Get()
		if t == nil {
			return false
		}
		t.initSignals()
		if t.reconnectingSig.Get() {
			return true
		}
		if p := t.focusSig.Get(); p != nil {
			p.initSignals()
			return p.endedSig.Get()
		}
		return false
	}, func() {
		ui.Row().Key("mobileReconnectBanner").Style(
			style.Width(style.Fill), style.Padding(8, 12), style.Gap(8),
			style.Align(style.Center), style.NoShrink(true),
			style.Background(design.ColorAccentSoft),
			style.BorderWidth(0, 0, 1, 0), style.BorderColor(design.ColorHairline),
		).Children(func() {
			ui.Text(func() string {
				t := a.activeTabMemo.Get()
				if t == nil {
					return ""
				}
				t.initSignals()
				if t.reconnectingSig.Get() {
					return locales.MobileReconnectingBadge()
				}
				return locales.MobileDisconnectedBadge()
			}).Style(style.FontSize(design.TextSmall), style.FontWeight(500), style.Grow(1), style.MinWidth(0))
			design.PrimaryButton(locales.MobileReconnectNow()).Key("mobileReconnectNowBtn").
				Style(style.Height(28), style.Padding(0, 12), style.NoShrink(true)).
				OnClick(func() {
					if t := a.current(); t != nil {
						a.reconnect(t)
					}
				})
		})
	})
}

type mobileExtraKey struct {
	key   string
	label string
	a11y  string
	seq   []byte
}

func (a *app) mobileExtraKeysBar() {
	c := ui.Current()
	extraKeys := []mobileExtraKey{
		{key: "Esc", label: "Esc", a11y: "Esc", seq: []byte{0x1b}},
		{key: "Tab", label: "Tab", a11y: "Tab", seq: []byte{'\t'}},
		{key: "Up", label: "↑", a11y: locales.MobileKeyUp(), seq: []byte("\x1b[A")},
		{key: "Down", label: "↓", a11y: locales.MobileKeyDown(), seq: []byte("\x1b[B")},
		{key: "Left", label: "←", a11y: locales.MobileKeyLeft(), seq: []byte("\x1b[D")},
		{key: "Right", label: "→", a11y: locales.MobileKeyRight(), seq: []byte("\x1b[C")},
		{key: "CtrlC", label: "^C", a11y: "Ctrl+C", seq: []byte{0x03}},
		{key: "Pipe", label: "|", a11y: "|", seq: []byte{'|'}},
		{key: "Slash", label: "/", a11y: "/", seq: []byte{'/'}},
		{key: "Dash", label: "-", a11y: "-", seq: []byte{'-'}},
		{key: "Tilde", label: "~", a11y: "~", seq: []byte{'~'}},
		{key: "Home", label: "Home", a11y: "Home", seq: []byte("\x1b[H")},
		{key: "End", label: "End", a11y: "End", seq: []byte("\x1b[F")},
		{key: "PgUp", label: "PgUp", a11y: "PgUp", seq: []byte("\x1b[5~")},
		{key: "PgDn", label: "PgDn", a11y: "PgDn", seq: []byte("\x1b[6~")},
	}

	bar := ui.Row().Key("mobileExtraKeysBar").KeepFocus().Style(
		style.Width(style.Fill), style.Height(42), style.NoShrink(true),
		style.Background(design.ColorCard),
		style.BorderWidth(1, 0, 0, 0), style.BorderColor(design.ColorHairline),
		style.Align(style.Center),
	)
	bar.Children(func() {
		ui.ScrollView().KeepFocus().Style(
			style.Grow(1), style.Height(42), style.MinWidth(0),
			style.Overflow(style.ScrollX),
		).Children(func() {
			ui.Row().KeepFocus().Style(
				style.Padding(4, 8), style.Gap(6), style.Align(style.Center), style.Height(42),
			).Children(func() {
				// 粘滞 Ctrl / Alt 修饰键放最前，方便高频组合。
				a.mobileLatchButton("mobileKeyCtrl", "Ctrl", locales.MobileCtrlLatchLabel(), a.mobile.ctrlLatch)
				a.mobileLatchButton("mobileKeyAlt", "Alt", locales.MobileAltLatchLabel(), a.mobile.altLatch)

				for _, item := range extraKeys {
					k := item
					ui.ButtonBase().Key("mobileKey"+k.key).Label(k.a11y).KeepFocus().
						Style(
							style.MinWidth(38), style.Height(32), style.Padding(0, 10),
							style.Radius(8), style.NoShrink(true),
							style.Align(style.Center), style.Justify(style.Center),
							style.Background(design.ColorChip),
							style.BorderWidth(1), style.BorderColor(design.ColorHairline),
						).
						Children(func() {
							ui.Text(k.label).Style(
								style.Font(design.FontTerminal), style.FontSize(12.5),
								style.FontWeight(600), style.NoWrap(true),
							)
						}).
						OnClick(func() {
							if t := a.current(); t != nil && t.focus != nil {
								a.sendMobileTerminalKey(t.focus, k.seq)
							}
						})
				}
			})
		})

		// 粘贴按钮固定在扩展栏右侧，无需横向滚动即可一键粘贴，且带 KeepFocus 避免收起软键盘。
		ui.Box().KeepFocus().Style(
			style.Padding(4, 8, 4, 6), style.NoShrink(true),
			style.BorderWidth(0, 0, 0, 1), style.BorderColor(design.ColorHairline),
			style.Align(style.Center), style.Justify(style.Center),
		).Children(func() {
			ui.ButtonBase().Key("mobileKeyPaste").Label(locales.MobilePaste()).KeepFocus().
				Style(
					style.MinWidth(44), style.Height(32), style.Padding(0, 10),
					style.Radius(8), style.NoShrink(true),
					style.Align(style.Center), style.Justify(style.Center),
					style.Background(design.ColorChip),
					style.BorderWidth(1), style.BorderColor(design.ColorHairline),
				).
				Children(func() {
					ui.Text(locales.MobilePaste()).Style(style.FontSize(12), style.FontWeight(500), style.NoWrap(true))
				}).
				OnClick(func() {
					t := a.current()
					if t == nil || t.focus == nil || t.focus.term == nil {
						return
					}
					if a.isPaneReadOnly(t.focus) {
						a.notifyReadOnlyBlocked(t.focus)
						return
					}
					if text := c.Clipboard().Text(); text != "" {
						t.focus.term.Paste(text)
						a.triggerHapticLight()
					}
				})
		})
	})
}

func (a *app) mobileLatchButton(key, text, a11y string, sig *ui.Signal[bool]) {
	ui.ButtonBase().Key(key).Label(a11y).KeepFocus().AccessSelected(sig.Get).
		Style(
			style.MinWidth(44), style.Height(32), style.Padding(0, 10),
			style.Radius(8), style.NoShrink(true),
			style.Align(style.Center), style.Justify(style.Center),
			style.BorderWidth(1),
			style.Dynamic(func() style.Attr {
				if sig.Get() {
					return style.Of(
						style.Background(style.Palette.Accent),
						style.BorderColor(style.Palette.Accent),
					)
				}
				return style.Of(
					style.Background(design.ColorChip),
					style.BorderColor(design.ColorHairline),
				)
			}),
		).
		Children(func() {
			ui.Text(text).Style(
				style.Font(design.FontTerminal), style.FontSize(12.5), style.FontWeight(600), style.NoWrap(true),
				style.Dynamic(func() style.Attr {
					if sig.Get() {
						return style.TextColor(design.ColorActionText)
					}
					return style.TextColor(style.Palette.Text)
				}),
			)
		}).
		OnClick(func() {
			sig.Set(!sig.Peek())
			a.triggerHapticSelection()
		})
}

// isHostTabLive 判断某台主机当前是否已有运行中的会话标签。
func (a *app) isHostTabLive(hostID string) bool {
	return slices.ContainsFunc(a.tabsSig.Get(), func(t *tab) bool {
		return t != nil && t.host.ID == hostID
	})
}
