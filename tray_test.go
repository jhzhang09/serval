package main

import (
	"bytes"
	"errors"
	"image/png"
	"slices"
	"testing"

	"serval/core/hosts"
)

type fakeTrayHost struct {
	enabled      bool
	builder      func() []trayMenuItem
	refreshCount int
	lastMenu     []trayMenuItem
	destroy      int
	fail         error
}

func (f *fakeTrayHost) SetEnabled(enabled bool) error {
	if f.fail != nil {
		return f.fail
	}
	f.enabled = enabled
	return nil
}

func (f *fakeTrayHost) SetMenuBuilder(fn func() []trayMenuItem) {
	f.builder = fn
}

func (f *fakeTrayHost) Refresh() {
	f.refreshCount++
	if f.builder != nil {
		f.lastMenu = f.builder()
	}
}

func (f *fakeTrayHost) Destroy() {
	f.destroy++
}

type fakeHotkeyHost struct {
	reg   map[string]func()
	unreg []string
	clear int
	fail  error
}

func (f *fakeHotkeyHost) Register(acc string, fn func()) error {
	if f.fail != nil {
		return f.fail
	}
	if f.reg == nil {
		f.reg = map[string]func(){}
	}
	f.reg[acc] = fn
	return nil
}

func (f *fakeHotkeyHost) Unregister(acc string) {
	delete(f.reg, acc)
	f.unreg = append(f.unreg, acc)
}

func (f *fakeHotkeyHost) UnregisterAll() {
	f.reg = map[string]func(){}
	f.clear++
}

func TestTrayIconPNGValid(t *testing.T) {
	data := trayIconPNG()
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("trayIconPNG decode error: %v", err)
	}
	if cfg.Width != 32 || cfg.Height != 32 {
		t.Fatalf("trayIconPNG size = %dx%d, want 32x32", cfg.Width, cfg.Height)
	}
}

func TestTrayMenuPrivacyAndActions(t *testing.T) {
	h := newHarness(t)
	tr := &fakeTrayHost{}
	h.a.tray = tr
	next := h.a.local
	next.TrayEnabled = true
	if err := h.a.saveLocal(next); err != nil {
		t.Fatal(err)
	}
	if err := h.a.syncDesktopIntegration(); err != nil {
		t.Fatal(err)
	}
	tb := h.connectDev()
	devHost := h.a.hosts[0]
	if err := h.a.apply(forwardChange(hosts.Forward{
		ID: "fwd-tray-1", Name: "Web8080", Kind: hosts.ForwardLocal,
		HostID: devHost.ID, BindHost: "127.0.0.1", BindPort: 8080, TargetHost: "127.0.0.1", TargetPort: 80,
	})); err != nil {
		t.Fatal(err)
	}
	focused := 0
	quit := 0
	h.a.focusWindow = func() { focused++ }
	h.a.quitApp = func() { quit++ }

	items := h.a.buildTrayMenu()
	var labels []string
	for _, it := range items {
		labels = append(labels, it.Label)
	}
	if !slices.Contains(labels, devHost.Name) {
		t.Fatalf("解锁态托盘应包含最近主机 %q，got=%v", devHost.Name, labels)
	}
	var sessionsItem, fwdItem, lockItem *trayMenuItem
	for i := range items {
		switch items[i].ID {
		case "sessions":
			sessionsItem = &items[i]
		case "forwards":
			fwdItem = &items[i]
		case "lock":
			lockItem = &items[i]
		case "quit":
			items[i].OnClick()
		}
	}
	if sessionsItem == nil || len(sessionsItem.Submenu) != 1 || !sessionsItem.Submenu[0].Checked {
		t.Fatalf("已打开会话子菜单不正确: %+v", sessionsItem)
	}
	if fwdItem == nil || len(fwdItem.Submenu) != 1 || fwdItem.Submenu[0].Badge != ":8080" {
		t.Fatalf("端口转发子菜单不正确: %+v", fwdItem)
	}
	sessionsItem.Submenu[0].OnClick()
	if focused != 1 || h.a.current() != tb || quit != 1 {
		t.Fatalf("托盘动作结果异常: focused=%d quit=%d", focused, quit)
	}
	// 有打开标签时点击托盘“锁定”应先聚焦窗口再弹出确认框。
	if lockItem == nil {
		t.Fatal("已解锁态托盘应包含锁定菜单项")
	}
	lockItem.OnClick()
	if focused != 2 || !h.a.askingLock.Peek() {
		t.Fatalf("有打开标签点击托盘锁定应先聚焦窗口并弹确认框: focused=%d askingLock=%v", focused, h.a.askingLock.Peek())
	}
	h.a.askingLock.Set(false)

	// 锁定保险库后，应主动刷新托盘菜单且严禁泄露任何主机名、会话标签或端口转发规则。
	beforeRefresh := tr.refreshCount
	h.a.lockVault()
	if tr.refreshCount <= beforeRefresh {
		t.Fatalf("lockVault 后应主动调用托盘 Refresh: before=%d after=%d", beforeRefresh, tr.refreshCount)
	}
	for _, it := range tr.lastMenu {
		if it.Label == devHost.Name || it.ID == "sessions" || it.ID == "forwards" || it.ID == "recent:"+devHost.ID {
			t.Fatalf("锁库刷新后的托盘菜单泄露了敏感信息: %+v", it)
		}
	}
}

func TestTrayEnableCloseToTrayAndHotkey(t *testing.T) {
	h := newHarness(t)
	tr := &fakeTrayHost{}
	hk := &fakeHotkeyHost{}
	h.a.tray = tr
	h.a.hotkeys = hk
	focused := false
	h.a.windowActive = func() bool { return false }
	h.a.focusWindow = func() { focused = true }

	if h.a.shouldHideOnClose() {
		t.Fatal("默认不应关窗常驻托盘")
	}
	next := h.a.local
	next.TrayEnabled = true
	next.CloseToTray = true
	next.GlobalHotkey = "Alt+Shift+Space"
	if err := h.a.saveLocal(next); err != nil {
		t.Fatal(err)
	}
	if err := h.a.syncDesktopIntegration(); err != nil {
		t.Fatal(err)
	}
	if !tr.enabled || !h.a.shouldHideOnClose() || hk.reg["Alt+Shift+Space"] == nil {
		t.Fatalf("桌面集成未生效: enabled=%v hide=%v reg=%v", tr.enabled, h.a.shouldHideOnClose(), hk.reg)
	}

	// 失焦时全局热键唤起窗口；存在其他模态时前台热键不叠开命令面板；无模态时打开命令面板。
	h.a.handleGlobalHotkey()
	if !focused || h.a.pal.open.Peek() {
		t.Fatalf("失焦热键应仅聚焦窗口: focused=%v pal=%v", focused, h.a.pal.open.Peek())
	}
	h.a.windowActive = func() bool { return true }
	h.a.settingsPanel.open.Set(true)
	h.a.handleGlobalHotkey()
	h.tt.Frame()
	if h.a.pal.open.Peek() {
		t.Fatal("已有模态弹窗时前台热键不应叠开命令面板")
	}
	h.a.settingsPanel.open.Set(false)
	h.a.handleGlobalHotkey()
	h.tt.Frame()
	if !h.a.pal.open.Peek() {
		t.Fatal("前台热键应打开命令面板")
	}

	// 切换热键时注销旧热键；注册失败时返回错误。
	hk.fail = errors.New("occupied")
	next.GlobalHotkey = "Alt+Backquote"
	_ = h.a.saveLocal(next)
	if err := h.a.syncDesktopIntegration(); err == nil {
		t.Fatal("热键被占用应返回错误")
	}
	if !slices.Contains(hk.unreg, "Alt+Shift+Space") {
		t.Fatalf("应先注销旧热键: unreg=%v", hk.unreg)
	}

	// 恢复可用热键后退出时应调用 UnregisterAll 与托盘 Destroy。
	hk.fail = nil
	if err := h.a.syncDesktopIntegration(); err != nil {
		t.Fatal(err)
	}
	h.a.teardownDesktopIntegration()
	if tr.destroy != 1 || hk.clear != 1 {
		t.Fatalf("销毁清理次数异常: destroy=%d clear=%d", tr.destroy, hk.clear)
	}
}
