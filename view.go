package main

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"runtime"
	"serval/core/vault"
	"serval/design"
	"strings"
)

// chromeShortcut 返回应用快捷键的修饰键。
//
// macOS 用 Command，不和终端冲突。其他平台不能直接用 Ctrl：Ctrl+D、Ctrl+W、Ctrl+K
// 都是终端里的常用键，所以用 Ctrl+Shift，和主流终端的习惯一致。
func chromeShortcut() ui.Modifiers {
	if runtime.GOOS == "darwin" {
		return ui.Cmd
	}
	return ui.Ctrl | ui.Shift
}

// shortcutText 返回显示给用户的快捷键文字。
func shortcutText(key string) string {
	if runtime.GOOS == "darwin" {
		return "⌘" + key
	}
	return "Ctrl+Shift+" + strings.ReplaceAll(key, "⌥", "Alt+")
}

// 非 macOS 的工作区快捷键已含 Shift，行内 AI 必须使用独立组合。
func inlineAIShortcut(platform string) (ui.Modifiers, string) {
	if platform == "darwin" {
		return ui.Cmd | ui.Shift, "⌘⇧I"
	}
	return ui.Ctrl | ui.Alt, "Ctrl+Alt+I"
}

var (
	lightSelectionCardBorder = style.LightDark(design.Of(false).CardBorder, style.Transparent)
	prodBroadcastHover       = style.Hover(style.Background(design.ColorDanger.Alpha(0.22)))
	accentBroadcastHover     = style.Hover(style.Background(style.Palette.Accent.Alpha(0.22)))
	hoverBgAttr              = style.Hover(style.Background(design.ColorHover))
	noStyleAttr              = style.Of()
)

func (a *app) view() {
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
	// 保险库锁定时只显示解锁页面：解锁前连主机名都不该看到。
	ui.Show(a.vaultLocked, a.lockScreen, a.unlockedView)
}

func (a *app) unlockedView() {
	a.shortcuts()
	ui.Row().
		Style(style.Size(style.Fill), style.Align(style.Stretch), ui.GradientFill(design.Glow)).
		OnDrop(func(paneDrag, ui.Point) {}).
		OnDragOver(func(v paneDrag, inside bool) { a.notePaneDragTarget(v, inside) }).
		Children(func() {
			ui.Show(a.sidebarOpen, func() {
				a.sidebar()
				a.sidebarResizeHandle()
			})
			ui.Column().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
				a.tabBar()
				ui.Show(a.broadcastOn, a.broadcastBar)
				a.workspace()
			})
		})
	a.hostKeyDialog()
	a.authDialog()
	a.challengeDialog()
	a.sshAgentApprovalDialog()
	a.hostDialog()
	a.groupDialog()
	a.proxiesDialog()
	a.identitiesDialog()
	a.forwardsDialog()
	a.keysDialog()
	a.snippetsDialog()
	a.workspacesDialog()
	a.batchExecDialog()
	a.settingsDialog()
	a.restoreDialog()
	a.syncMergeDialog()
	a.syncOverwriteDialog()
	a.syncConflictDialog()
	a.setupDialog()
	a.deleteDialog()
	a.uploadConfirmDialog()
	a.downloadConfirmDialog()
	a.remoteCopyConfirmDialog()
	a.folderConflictDialog()
	a.lockConfirmDialog()
	a.fileOpDialog()
	a.fileDeleteDialog()
	a.fileDiffDialog()
	a.filePropsDialog()
	a.monitorDetailDialog()
	a.tailscaleDialog()
	a.containersDialog()
	a.castPlayDialog()
	a.cmdHistoryDialog()
	a.editorDialog()
	a.paletteDialog()
	a.broadcastDialog()
	a.updateDialog()
	a.aiDialogs()
}

// backdrop 给窗口铺上底色渐变。开启毛玻璃时渐变略透明，让桌面的颜色微微透出来，
// 文字仍然有足够的对比度。
func backdrop() {
	c := ui.Current()
	c.Root().Style(style.Dynamic(func() style.Attr {
		// 开启“减少透明度”时窗口已经不用毛玻璃（见 vibrancyFor），这里再保证底色完全不透明，
		// 防止设置刚切换、窗口还没来得及更新时透出桌面。
		if c.Vibrancy().Get() && !c.Preferences().ReduceTransparency {
			return ui.GradientFill(design.WashTranslucent)
		}
		return ui.GradientFill(design.Wash)
	}))
}

func (a *app) hasModalOpen() bool {
	return a.hasModalOpenState(true)
}

func (a *app) hasModalOpenPeek() bool {
	return a.hasModalOpenState(false)
}

func (a *app) hasModalOpenState(track bool) bool {
	readBool := func(sig *ui.Signal[bool]) bool {
		if sig == nil {
			return false
		}
		if track {
			return sig.Get()
		}
		return sig.Peek()
	}

	if readBool(a.setup.open) ||
		readBool(a.restore.open) ||
		readBool(a.auth.open) ||
		readBool(a.pal.open) ||
		readBool(a.form.open) ||
		readBool(a.groupSheet.open) ||
		readBool(a.keyPanel.open) ||
		readBool(a.proxyPanel.open) ||
		readBool(a.identityPanel.open) ||
		readBool(a.forwardPanel.open) ||
		readBool(a.snippetPanel.open) ||
		readBool(a.snippetPanel.confirming) ||
		readBool(a.workspacePanel.open) ||
		readBool(a.batchExec.open) ||
		readBool(a.batchExec.confirmProd) ||
		readBool(a.settingsPanel.open) ||
		readBool(a.settingsPanel.askSyncMerge) ||
		readBool(a.editor.open) ||
		readBool(a.fileOp.open) ||
		readBool(a.fileDiff.open) ||
		readBool(a.fileProps.open) ||
		readBool(a.monitorDetail.open) ||
		readBool(a.tailscale.open) ||
		readBool(a.containers.open) ||
		readBool(a.castPlay.open) ||
		readBool(a.cmdHistoryPanel.open) ||
		readBool(a.cmdHistoryPanel.askClear) ||
		readBool(a.update.sheetOpen) ||
		readBool(a.askingLock) ||
		readBool(a.syncOverwriteAskSig) ||
		readBool(a.askConflictsSig) ||
		readBool(a.ai.confirmDanger) ||
		readBool(a.ai.rollbackOpen) ||
		readBool(a.ai.fullOutputOpen) ||
		readBool(a.ai.diffModalOpen) ||
		readBool(a.ai.auditOpen) {
		return true
	}
	if track {
		return (a.keyPanel.deleting != nil && a.keyPanel.deleting.Get() != nil) ||
			(a.proxyPanel.deleting != nil && a.proxyPanel.deleting.Get() != nil) ||
			(a.identityPanel.deleting != nil && a.identityPanel.deleting.Get() != nil) ||
			(a.forwardPanel.deleting != nil && a.forwardPanel.deleting.Get() != nil) ||
			(a.snippetPanel.deleting != nil && a.snippetPanel.deleting.Get() != nil) ||
			(a.workspacePanel.deleting != nil && a.workspacePanel.deleting.Get() != nil) ||
			(a.workspacePanel.replacing != nil && a.workspacePanel.replacing.Get() != nil) ||
			(a.monitorDetail.killAsk != nil && a.monitorDetail.killAsk.Get() != nil) ||
			(a.containers.ask != nil && a.containers.ask.Get() != nil) ||
			(a.deleting != nil && a.deleting.Get() != nil) ||
			(a.fileDelete != nil && a.fileDelete.Get() != nil) ||
			(a.promptsHead != nil && a.promptsHead.Get() != nil) ||
			(a.challengesHead != nil && a.challengesHead.Get() != nil) ||
			(a.sshAgentAsksHead != nil && a.sshAgentAsksHead.Get() != nil) ||
			(a.broadcastAsk != nil && a.broadcastAsk.Get() != nil) ||
			(a.pendingUploadsHead != nil && a.pendingUploadsHead.Get() != nil) ||
			(a.pendingDownloadsHead != nil && a.pendingDownloadsHead.Get() != nil) ||
			(a.pendingRemoteCopiesHead != nil && a.pendingRemoteCopiesHead.Get() != nil) ||
			(a.pendingFoldersHead != nil && a.pendingFoldersHead.Get() != nil)
	}
	return (a.keyPanel.deleting != nil && a.keyPanel.deleting.Peek() != nil) ||
		(a.proxyPanel.deleting != nil && a.proxyPanel.deleting.Peek() != nil) ||
		(a.identityPanel.deleting != nil && a.identityPanel.deleting.Peek() != nil) ||
		(a.forwardPanel.deleting != nil && a.forwardPanel.deleting.Peek() != nil) ||
		(a.snippetPanel.deleting != nil && a.snippetPanel.deleting.Peek() != nil) ||
		(a.workspacePanel.deleting != nil && a.workspacePanel.deleting.Peek() != nil) ||
		(a.workspacePanel.replacing != nil && a.workspacePanel.replacing.Peek() != nil) ||
		(a.monitorDetail.killAsk != nil && a.monitorDetail.killAsk.Peek() != nil) ||
		(a.containers.ask != nil && a.containers.ask.Peek() != nil) ||
		(a.deleting != nil && a.deleting.Peek() != nil) ||
		(a.fileDelete != nil && a.fileDelete.Peek() != nil) ||
		(a.promptsHead != nil && a.promptsHead.Peek() != nil) ||
		(a.challengesHead != nil && a.challengesHead.Peek() != nil) ||
		(a.sshAgentAsksHead != nil && a.sshAgentAsksHead.Peek() != nil) ||
		(a.broadcastAsk != nil && a.broadcastAsk.Peek() != nil) ||
		(a.pendingUploadsHead != nil && a.pendingUploadsHead.Peek() != nil) ||
		(a.pendingDownloadsHead != nil && a.pendingDownloadsHead.Peek() != nil) ||
		(a.pendingRemoteCopiesHead != nil && a.pendingRemoteCopiesHead.Peek() != nil) ||
		(a.pendingFoldersHead != nil && a.pendingFoldersHead.Peek() != nil)
}

func (a *app) shortcuts() {
	mods := chromeShortcut()
	inlineMods, _ := inlineAIShortcut(runtime.GOOS)
	ui.Show(func() bool { return !a.hasModalOpen() }, func() {
		ui.Shortcut(mods, ui.KeyK, a.openPalette)
		ui.Shortcut(mods, ui.KeyI, a.toggleAI)
		ui.Shortcut(inlineMods, ui.KeyI, a.openInlineAI)
		ui.Shortcut(mods, ui.KeyBackslash, a.toggleSidebar)
		ui.Shortcut(mods, ui.KeyJ, a.toggleFiles)
		ui.Shortcut(mods, ui.KeyComma, func() {
			if !a.settingsPanel.open.Peek() {
				a.openSettings()
			}
		})
		ui.Shortcut(mods, ui.KeyE, a.openAIExplainFromActivePane)
		ui.Shortcut(mods, ui.KeyBracketLeft, func() { a.switchTabStep(-1) })
		ui.Shortcut(mods, ui.KeyBracketRight, func() { a.switchTabStep(1) })
		ui.Shortcut(mods|ui.Alt, ui.KeyBracketLeft, func() { a.moveTabStep(-1) })
		ui.Shortcut(mods|ui.Alt, ui.KeyBracketRight, func() { a.moveTabStep(1) })
		ui.Shortcut(mods, ui.KeyT, a.openLocalTerminal)
		ui.Shortcut(mods, ui.KeyN, a.openAdd)
		ui.Shortcut(mods, ui.KeyR, a.openCmdHistory)
		for i, k := range []ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5, ui.Key6, ui.Key7, ui.Key8, ui.Key9} {
			n := i + 1
			ui.Shortcut(mods, k, func() { a.switchToTabNumber(n) })
		}
		// KeyW 始终拦截在应用层：没有任何标签页时也不交给系统默认关闭整个窗口。
		ui.Shortcut(mods, ui.KeyW, func() {
			if t := a.current(); t != nil {
				a.closeFocused(t)
			}
		})
		ui.Show(func() bool { return a.activeTabMemo.Get() != nil }, func() {
			ui.Shortcut(mods, ui.KeyF, func() {
				if t := a.current(); t != nil {
					a.openSearch(t)
				}
			})
			ui.Shortcut(mods, ui.KeyUp, func() {
				if t := a.current(); t != nil {
					a.jumpPrompt(t, -1)
				}
			})
			ui.Shortcut(mods, ui.KeyDown, func() {
				if t := a.current(); t != nil {
					a.jumpPrompt(t, 1)
				}
			})
			ui.Shortcut(mods, ui.KeyL, func() {
				if t := a.current(); t != nil {
					a.togglePaneReadOnly(t, t.focus)
				}
			})
			ui.Show(func() bool {
				t := a.activeTabMemo.Get()
				return t != nil && t.rootSig.Get().leaves() > 1
			}, func() {
				ui.Shortcut(mods|ui.Alt, ui.KeyLeft, func() {
					if t := a.current(); t != nil {
						a.focusPaneStep(t, -1)
					}
				})
				ui.Shortcut(mods|ui.Alt, ui.KeyRight, func() {
					if t := a.current(); t != nil {
						a.focusPaneStep(t, 1)
					}
				})
			})
			ui.Show(func() bool {
				t := a.activeTabMemo.Get()
				return t != nil && (t.local || (t.client != nil && !t.reconnectingSig.Get())) && !t.splittingSig.Get()
			}, func() {
				ui.Shortcut(mods, ui.KeyD, func() {
					if t := a.current(); t != nil {
						a.split(t, false)
					}
				})
				ui.Shortcut(mods|ui.Alt, ui.KeyD, func() {
					if t := a.current(); t != nil {
						a.split(t, true)
					}
				})
			})
		})
	}, func() {
		// 弹窗打开时只拦截关闭快捷键防止透传关闭整个窗口，其余工作区快捷键不触发。
		ui.Shortcut(mods, ui.KeyW, func() {})
	})
}

// handleChromeShortcut 先于终端默认按键处理截获应用级工作区快捷键。
func (a *app) handleChromeShortcut(mods ui.Modifiers, key ui.Key) bool {
	baseMods := chromeShortcut()
	inlineMods, _ := inlineAIShortcut(runtime.GOOS)
	if mods != baseMods && mods != baseMods|ui.Alt && mods != inlineMods {
		return false
	}
	if a.vault == nil || a.vault.State() == vault.Locked {
		return false
	}
	if a.hasModalOpenPeek() {
		return mods == baseMods && key == ui.KeyW
	}
	switch {
	case mods == baseMods && key == ui.KeyK:
		a.openPalette()
		return true
	case mods == baseMods && key == ui.KeyR:
		a.openCmdHistory()
		return true
	case mods == baseMods && key == ui.KeyI:
		a.toggleAI()
		return true
	case mods == inlineMods && key == ui.KeyI:
		a.openInlineAI()
		return true
	case mods == baseMods && key == ui.KeyBackslash:
		a.toggleSidebar()
		return true
	case mods == baseMods && key == ui.KeyJ:
		a.toggleFiles()
		return true
	case mods == baseMods && key == ui.KeyComma:
		if !a.settingsPanel.open.Peek() {
			a.openSettings()
		}
		return true
	case mods == baseMods && key == ui.KeyE:
		a.openAIExplainFromActivePane()
		return true
	case mods == baseMods && key == ui.KeyBracketLeft:
		a.switchTabStep(-1)
		return true
	case mods == baseMods && key == ui.KeyBracketRight:
		a.switchTabStep(1)
		return true
	case mods == (baseMods|ui.Alt) && key == ui.KeyBracketLeft:
		a.moveTabStep(-1)
		return true
	case mods == (baseMods|ui.Alt) && key == ui.KeyBracketRight:
		a.moveTabStep(1)
		return true
	case mods == baseMods && key == ui.KeyT:
		a.openLocalTerminal()
		return true
	case mods == baseMods && key == ui.KeyN:
		a.openAdd()
		return true
	case mods == baseMods && key == ui.KeyW:
		if t := a.current(); t != nil {
			a.closeFocused(t)
		}
		return true
	case mods == baseMods && key >= ui.Key1 && key <= ui.Key9:
		a.switchToTabNumber(int(key-ui.Key1) + 1)
		return true
	}
	t := a.current()
	if t == nil {
		return false
	}
	switch {
	case mods == baseMods && key == ui.KeyF:
		a.openSearch(t)
		return true
	case mods == baseMods && key == ui.KeyUp:
		a.jumpPrompt(t, -1)
		return true
	case mods == baseMods && key == ui.KeyDown:
		a.jumpPrompt(t, 1)
		return true
	case mods == baseMods && key == ui.KeyL:
		a.togglePaneReadOnly(t, t.focus)
		return true
	case mods == (baseMods|ui.Alt) && key == ui.KeyLeft && t.root.leaves() > 1:
		a.focusPaneStep(t, -1)
		return true
	case mods == (baseMods|ui.Alt) && key == ui.KeyRight && t.root.leaves() > 1:
		a.focusPaneStep(t, 1)
		return true
	case mods == baseMods && key == ui.KeyD && (t.local || (t.client != nil && !t.reconnecting)) && !t.splitting:
		a.split(t, false)
		return true
	case mods == (baseMods|ui.Alt) && key == ui.KeyD && (t.local || (t.client != nil && !t.reconnecting)) && !t.splitting:
		a.split(t, true)
		return true
	}
	return false
}

// iconButton 是工具栏上的图标按钮。图标没有文字，所以必须带标签和提示。
func iconButton[L ui.StringValue](icon string, label L, fn func()) ui.Element {
	return ui.ButtonBase().Label(label).Tooltip(label).
		Style(design.IconButtonStyle, design.Hover).
		OnClick(fn).
		Children(func() {
			ui.Icon(design.Icon(icon)).Style(style.FontSize(15), style.TextColor(style.Palette.TextMuted))
		})
}

// raised 让一个元素像卡片一样浮起：细边加两层阴影，一层贴近、一层散开。
func raised(e ui.Element, radius float32) ui.Element {
	return e.Style(design.Raised(radius))
}

// pillMatch 是选中高亮的共享身份：同一个列表里只有一枚高亮，选中项变化时，
// 新的高亮从旧的位置滑过去，而不是在新位置突然出现。
type pillMatch struct{ list string }

// selectionPill 在选中的行里画一枚高亮，铺在行的内容下面。
// raised 为 true 时是浅色下的白色浮起胶囊（深色下是一层提亮）；否则是一层淡淡的底色。
func selectionPill(list string, bg style.Color, raised bool) {
	// 绝对定位的元素默认画在同级元素上面，必须用负的 ZIndex 压到文字下面，否则会盖住内容。
	attrs := []style.Attr{
		style.Position(style.Absolute), style.Top(0), style.Left(0), style.Right(0), style.Bottom(0),
		style.ZIndex(-1), style.Radius(design.RadiusRow), style.Background(bg),
		ui.Animate(&ui.Transition{Position: true, Size: true, Colors: true, Shadow: true, Animation: design.Glide, Match: pillMatch{list}}),
	}
	if raised {
		attrs = append(attrs,
			style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 2, Color: design.ColorSelectedShadow}),
			style.BorderWidth(1),
			style.BorderColor(lightSelectionCardBorder),
		)
	}
	ui.Box().Key("pill").Style(attrs...).AccessHidden(true).PassThrough(true)
}

func noticeBanner(key, dismissKey, dismissLabel string, message *ui.Signal[string], dismiss func()) {
	ui.Show(func() bool { return message.Get() != "" }, func() {
		ui.Row().Key(key).Style(style.Padding(6, 6, 6, 10), style.Margin(0, 0, 4, 0), style.Gap(6), style.Align(style.Start), style.Radius(design.RadiusRow), style.Background(design.ColorDangerSoft)).Children(func() {
			ui.Text(message).Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorDanger), style.Grow(1), style.MinWidth(0)).Selectable()
			ui.ButtonBase().Key(dismissKey).
				Style(style.Width(20), style.Height(20), style.Align(style.Center), style.Justify(style.Center), style.Radius(4), style.NoShrink(true), design.Hover, style.Hover(style.Background(design.ColorDanger.Alpha(0.14)))).
				Label(dismissLabel).Tooltip(dismissLabel).
				OnClick(dismiss).
				Children(func() {
					ui.Icon(design.Icon("x")).Style(style.FontSize(12), style.TextColor(design.ColorDanger))
				})
		})
	})
}

// chip 是一枚小标签。
func chip[V ui.StringValue](text V, fg, bg style.Color) ui.Element {
	return ui.Row().Style(style.Height(20), style.Padding(0, 8), style.Radius(design.RadiusChip), style.Align(style.Center), style.NoShrink(true), style.Background(bg)).Children(func() {
		ui.Text(text).Style(style.TextColor(fg), style.FontWeight(600), style.FontSize(design.TextSmall-0.5), style.SingleLine(true), style.Ellipsis("…"), style.MaxWidth(140))
	})
}
