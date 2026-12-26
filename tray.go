package main

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"log"
	"runtime"
	"serval/core/vault"
	"serval/locales"
	"strings"
	"sync"

	"github.com/egoist/mygo"
)

type trayMenuItem struct {
	ID        string
	Label     string
	Subtitle  string
	Badge     string
	Checked   bool
	Disabled  bool
	Separator bool
	Submenu   []trayMenuItem
	OnClick   func()
}

type trayHost interface {
	SetEnabled(enabled bool) error
	SetMenuBuilder(fn func() []trayMenuItem)
	Refresh()
	Active() bool
	Destroy()
}

type hotkeyHost interface {
	Register(acc string, fn func()) error
	Unregister(acc string)
	UnregisterAll()
}

var trayIconPNG = sync.OnceValue(func() []byte {
	const size = 32
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	black := color.NRGBA{R: 0, G: 0, B: 0, A: 255}
	set := func(x, y int) {
		if x >= 0 && x < size && y >= 0 && y < size {
			img.SetNRGBA(x, y, black)
		}
	}
	thickDot := func(cx, cy, r int) {
		for dy := -r; dy <= r; dy++ {
			for dx := -r; dx <= r; dx++ {
				if dx*dx+dy*dy <= r*r {
					set(cx+dx, cy+dy)
				}
			}
		}
	}
	drawLine := func(x0, y0, x1, y1, r int) {
		steps := max(absInt(x1-x0), absInt(y1-y0)) * 2
		if steps == 0 {
			thickDot(x0, y0, r)
			return
		}
		for i := 0; i <= steps; i++ {
			x := x0 + (x1-x0)*i/steps
			y := y0 + (y1-y0)*i/steps
			thickDot(x, y, r)
		}
	}
	// 圆角外框（黑底透明模板图标，macOS 自动反色适配浅/深色菜单栏）。
	for x := 5; x <= 26; x++ {
		thickDot(x, 6, 1)
		thickDot(x, 25, 1)
	}
	for y := 8; y <= 23; y++ {
		thickDot(4, y, 1)
		thickDot(27, y, 1)
	}
	// 提示符符号 ">_"
	drawLine(9, 11, 14, 16, 1)
	drawLine(14, 16, 9, 21, 1)
	drawLine(17, 21, 22, 21, 1)

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
})

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

var globalHotkeyChoices = []string{
	"",
	"Alt+Shift+Space",
	"CmdOrCtrl+Shift+Space",
	"Alt+Backquote",
}

func globalHotkeyLabels() []string {
	return []string{
		locales.SetHotkeyOff(),
		"Alt+Shift+Space",
		"CmdOrCtrl+Shift+Space",
		"Alt+`",
	}
}

func (a *app) trayEnabled() bool {
	return !a.local.DisableTray
}

func (a *app) shouldHideOnClose() bool {
	if a.local.DisableTray || a.local.DisableCloseToTray {
		return false
	}
	// macOS 可通过点击 Dock 图标（OnActivate）唤回；其他平台在托盘创建失败时保留正常关窗行为。
	if runtime.GOOS != "darwin" && (a.tray == nil || !a.tray.Active()) {
		return false
	}
	return true
}

func (a *app) showAndFocusWindow() {
	if a.focusWindow != nil {
		a.focusWindow()
	}
}

func (a *app) handleGlobalHotkey() {
	if a.isWindowFocused() {
		a.showAndFocusWindow()
		if a.vault != nil && a.vault.State() != vault.Locked && !a.vaultLocked.Peek() {
			if !a.pal.open.Peek() && !a.hasModalOpenPeek() {
				a.openPalette()
			}
		}
		return
	}
	a.showAndFocusWindow()
}

func (a *app) refreshTrayMenu() {
	if a.tray != nil && a.trayEnabled() {
		a.tray.Refresh()
	}
}

func (a *app) syncDesktopIntegration() error {
	return errors.Join(a.syncTray(), a.syncHotkey())
}

func (a *app) syncTray() error {
	if a.tray == nil {
		return nil
	}
	a.tray.SetMenuBuilder(a.buildTrayMenu)
	return a.tray.SetEnabled(a.trayEnabled())
}

func (a *app) syncHotkey() error {
	if a.hotkeys != nil {
		want := strings.TrimSpace(a.local.GlobalHotkey)
		if want != a.activeHotkey {
			if a.activeHotkey != "" {
				a.hotkeys.Unregister(a.activeHotkey)
				a.activeHotkey = ""
			}
			if want != "" {
				if err := a.hotkeys.Register(want, func() {
					a.post(a.handleGlobalHotkey)
				}); err != nil {
					return err
				}
				a.activeHotkey = want
			}
		}
	}
	return nil
}

func (a *app) teardownDesktopIntegration() {
	if a.hotkeys != nil && a.activeHotkey != "" {
		a.hotkeys.UnregisterAll()
		a.activeHotkey = ""
	}
	if a.tray != nil {
		a.tray.Destroy()
	}
}

// buildTrayMenu 构建系统托盘动态菜单。
// 安全不变量：保险库锁定时严禁暴露任何主机名、会话标签或端口转发规则。
func (a *app) buildTrayMenu() []trayMenuItem {
	if a.vault == nil || a.vault.State() == vault.Locked || a.vaultLocked.Peek() {
		return []trayMenuItem{
			{ID: "show", Label: locales.TrayShowWindow(), OnClick: a.showAndFocusWindow},
			{ID: "unlock", Label: locales.TrayUnlockVault(), OnClick: a.showAndFocusWindow},
			{Separator: true},
			{ID: "quit", Label: locales.TrayQuit(), OnClick: a.requestQuit},
		}
	}
	items := []trayMenuItem{
		{ID: "show", Label: locales.TrayShowWindow(), OnClick: a.showAndFocusWindow},
		{ID: "palette", Label: locales.TrayOpenPalette(), OnClick: func() {
			a.showAndFocusWindow()
			if !a.hasModalOpenPeek() {
				a.openPalette()
			}
		}},
		{ID: "local", Label: locales.LocalTerminal(), OnClick: func() {
			a.showAndFocusWindow()
			a.openLocalTerminal()
		}},
		{Separator: true},
	}

	// 最近连接的主机（最多 6 台）
	recentCount := 0
	for _, id := range a.local.RecentHosts {
		h, ok := a.hostByID(id)
		if !ok {
			continue
		}
		host := h
		items = append(items, trayMenuItem{
			ID:       "recent:" + host.ID,
			Label:    host.Name,
			Subtitle: host.Target(),
			OnClick: func() {
				a.showAndFocusWindow()
				a.open(host)
			},
		})
		recentCount++
		if recentCount >= 6 {
			break
		}
	}
	if recentCount > 0 {
		items = append(items, trayMenuItem{Separator: true})
	}

	// 已打开的会话标签
	if len(a.tabs) > 0 {
		var tabItems []trayMenuItem
		cur := a.current()
		for i, t := range a.tabs {
			tb := t
			tabItems = append(tabItems, trayMenuItem{
				ID:      "tab:" + itoa(tb.id),
				Label:   displayTabTitle(a.tabs, i),
				Checked: tb == cur,
				OnClick: func() {
					a.showAndFocusWindow()
					a.activateTab(tb)
				},
			})
		}
		items = append(items, trayMenuItem{
			ID:      "sessions",
			Label:   locales.TrayOpenSessions(len(a.tabs)),
			Submenu: tabItems,
		})
	}

	// 端口转发一键开关（不暴露秘密，仅规则名与本地端口）
	if len(a.forwards) > 0 {
		var fwdItems []trayMenuItem
		for _, f := range a.forwards {
			fwd := f
			live := a.tunnels[fwd.ID]
			badge := ""
			if fwd.BindPort > 0 {
				badge = ":" + itoa(fwd.BindPort)
			}
			item := trayMenuItem{
				ID:      "fwd:" + fwd.ID,
				Label:   fwd.Name,
				Badge:   badge,
				Checked: a.forwardStarted(fwd.ID),
				OnClick: func() {
					a.toggleForward(fwd)
				},
			}
			if u := localForwardBrowserURL(fwd, live); u != "" {
				item.Submenu = []trayMenuItem{
					{ID: "fwd-open:" + fwd.ID, Label: locales.ForwardOpenBrowserURL(u), OnClick: func() { a.openForwardInBrowser(fwd) }},
					{ID: "fwd-stop:" + fwd.ID, Label: locales.ForwardStop(), OnClick: func() { a.toggleForward(fwd) }},
				}
			}
			fwdItems = append(fwdItems, item)
		}
		items = append(items, trayMenuItem{
			ID:      "forwards",
			Label:   locales.PortForward(),
			Submenu: fwdItems,
		})
	}

	if len(a.tabs) > 0 || len(a.forwards) > 0 {
		items = append(items, trayMenuItem{Separator: true})
	}
	if a.vault.State() == vault.Unlocked {
		items = append(items, trayMenuItem{
			ID:    "lock",
			Label: locales.TrayLockVault(),
			OnClick: func() {
				if len(a.tabs) > 0 {
					a.showAndFocusWindow()
				}
				a.askLockVault()
			},
		})
	}
	items = append(items, trayMenuItem{
		ID:      "quit",
		Label:   locales.TrayQuit(),
		OnClick: a.requestQuit,
	})
	return items
}

func (a *app) requestQuit() {
	if a.quitApp != nil {
		a.quitApp()
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

type mygoTrayHost struct {
	tray    *mygo.Tray
	builder func() []trayMenuItem
	enabled bool
}

func (h *mygoTrayHost) SetMenuBuilder(fn func() []trayMenuItem) {
	h.builder = fn
}

func (h *mygoTrayHost) Refresh() {
	if h.tray != nil && h.enabled && h.builder != nil {
		h.tray.SetMenu(toMygoMenu(h.builder()))
	}
}

func (h *mygoTrayHost) Active() bool {
	return h.tray != nil && h.enabled
}

func (h *mygoTrayHost) SetEnabled(enabled bool) error {
	h.enabled = enabled
	if !enabled {
		if h.tray != nil {
			h.tray.SetVisible(false)
		}
		return nil
	}
	if h.tray == nil {
		tr, err := mygo.NewTray(mygo.TrayOptions{
			ID:             "serval-main",
			Icon:           trayIconPNG(),
			IconIsTemplate: true,
			ToolTip:        "Serval",
		})
		if err != nil {
			return err
		}
		tr.OnMenuWillOpen(func() {
			if h.builder != nil {
				tr.SetMenu(toMygoMenu(h.builder()))
			}
		})
		h.tray = tr
	}
	if h.builder != nil {
		h.tray.SetMenu(toMygoMenu(h.builder()))
	}
	h.tray.SetVisible(true)
	return nil
}

func (h *mygoTrayHost) Destroy() {
	h.enabled = false
	if h.tray != nil {
		h.tray.Destroy()
		h.tray = nil
	}
}

func toMygoMenu(items []trayMenuItem) *mygo.Menu {
	return mygo.NewMenu(toMygoMenuItems(items))
}

func toMygoMenuItems(items []trayMenuItem) []*mygo.MenuItem {
	out := make([]*mygo.MenuItem, 0, len(items))
	for _, it := range items {
		if it.Separator {
			out = append(out, mygo.Separator())
			continue
		}
		item := it
		mi := &mygo.MenuItem{
			ID:       item.ID,
			Label:    item.Label,
			Subtitle: item.Subtitle,
			Badge:    item.Badge,
			Checked:  item.Checked,
			Disabled: item.Disabled,
		}
		if item.Checked && len(item.Submenu) == 0 {
			mi.Type = mygo.MenuItemCheckbox
		}
		if len(item.Submenu) > 0 {
			mi.Submenu = toMygoMenuItems(item.Submenu)
		} else if item.OnClick != nil {
			fn := item.OnClick
			mi.Click = func(*mygo.MenuItem, *mygo.Window) {
				fn()
			}
		}
		out = append(out, mi)
	}
	return out
}

type mygoHotkeyHost struct{}

func (mygoHotkeyHost) Register(acc string, fn func()) error {
	return mygo.GlobalShortcut.Register(acc, fn)
}

func (mygoHotkeyHost) Unregister(acc string) {
	mygo.GlobalShortcut.Unregister(acc)
}

func (mygoHotkeyHost) UnregisterAll() {
	mygo.GlobalShortcut.UnregisterAll()
}

// Linux 上即使没有托盘面板，MyGo 也能创建图标对象。最小化可保留窗口列表入口。
func backgroundWindow(platform string, hide, minimize func()) {
	if platform == "linux" {
		minimize()
		return
	}
	hide()
}

// installDesktopIntegration 把原生通知、系统托盘、全局热键与关窗常驻逻辑统一接到 app 上。
func installDesktopIntegration(a *app, win *mygo.Window) func() {
	stopNotify := a.installNotifications(win)
	a.tray = &mygoTrayHost{}
	a.tray.SetMenuBuilder(a.buildTrayMenu)
	a.hotkeys = mygoHotkeyHost{}
	a.hideWindow = func() {
		if win != nil {
			backgroundWindow(runtime.GOOS, win.Hide, win.Minimize)
		}
	}
	a.quitApp = func() {
		mygo.App.Quit()
	}
	var offClose, offActivate func()
	if win != nil {
		offClose = win.OnClose(func(e *mygo.CloseEvent) {
			if !e.Quitting && a.shouldHideOnClose() {
				e.PreventDefault()
				a.hideWindow()
			}
		})
	}
	offActivate = mygo.App.OnActivate(func(hasVisibleWindows bool) {
		if !hasVisibleWindows {
			a.showAndFocusWindow()
		}
	})
	if win != nil {
		if err := a.syncDesktopIntegration(); err != nil {
			if a.trayEnabled() && !a.tray.Active() {
				log.Print("系统托盘启动失败，请检查桌面环境是否支持托盘")
			}
			if want := strings.TrimSpace(a.local.GlobalHotkey); want != "" && want != a.activeHotkey {
				log.Print("全局热键注册失败，请检查快捷键是否被占用")
			}
		}
	}
	return func() {
		if offClose != nil {
			offClose()
		}
		if offActivate != nil {
			offActivate()
		}
		stopNotify()
		a.teardownDesktopIntegration()
	}
}
