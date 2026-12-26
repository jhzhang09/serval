package main

import (
	"bytes"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"serval/core/hosts"
	"serval/locales"

	"github.com/egoist/mygo/ui"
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

func (f *fakeTrayHost) Active() bool {
	return f.enabled
}

func (f *fakeTrayHost) Destroy() {
	f.enabled = false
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
	if !h.a.trayEnabled() {
		t.Fatal("默认应开启系统托盘")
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

	// 默认开启系统托盘与关窗常驻后台；非 macOS 下若托盘尚未可用则不隐藏窗口防止无法唤回。
	if !h.a.trayEnabled() {
		t.Fatal("默认应开启系统托盘")
	}
	if runtime.GOOS != "darwin" && h.a.shouldHideOnClose() {
		t.Fatal("非 macOS 下托盘未激活时不应隐藏窗口")
	}
	if err := h.a.syncDesktopIntegration(); err != nil {
		t.Fatal(err)
	}
	if !tr.enabled || !h.a.shouldHideOnClose() {
		t.Fatalf("默认同步后应启用托盘与关窗常驻: enabled=%v hide=%v", tr.enabled, h.a.shouldHideOnClose())
	}

	// 仅关闭常驻后台时保留托盘图标。
	next := h.a.local
	next.DisableCloseToTray = true
	if err := h.a.saveLocal(next); err != nil {
		t.Fatal(err)
	}
	if err := h.a.syncDesktopIntegration(); err != nil {
		t.Fatal(err)
	}
	if !tr.enabled || h.a.shouldHideOnClose() {
		t.Fatalf("仅关闭关窗常驻时应保留托盘: enabled=%v hide=%v", tr.enabled, h.a.shouldHideOnClose())
	}

	// 关闭系统托盘时同步停止关窗常驻。
	next.DisableTray = true
	if err := h.a.saveLocal(next); err != nil {
		t.Fatal(err)
	}
	if err := h.a.syncDesktopIntegration(); err != nil {
		t.Fatal(err)
	}
	if tr.enabled || h.a.shouldHideOnClose() {
		t.Fatalf("关闭系统托盘后应禁用托盘和关窗常驻: enabled=%v hide=%v", tr.enabled, h.a.shouldHideOnClose())
	}

	// 验证非 macOS 下托盘创建失败且 !Active() 时不隐藏窗口。
	next.DisableTray = false
	next.DisableCloseToTray = false
	if err := h.a.saveLocal(next); err != nil {
		t.Fatal(err)
	}
	tr.fail = errors.New("tray unavailable")
	if err := h.a.syncDesktopIntegration(); err == nil {
		t.Fatal("托盘创建失败应返回错误")
	}
	if runtime.GOOS != "darwin" && h.a.shouldHideOnClose() {
		t.Fatal("非 macOS 下托盘创建失败且不可用时不应隐藏窗口")
	}
	tr.fail = nil

	// 恢复默认开启并测试设置页复选框联动。
	h.a.openSettings()
	h.tt.Frame()
	if err := h.a.syncDesktopIntegration(); err != nil {
		t.Fatal(err)
	}
	if !tr.enabled || !h.a.shouldHideOnClose() {
		t.Fatalf("恢复默认后应启用托盘与关窗常驻: enabled=%v hide=%v", tr.enabled, h.a.shouldHideOnClose())
	}
	scrollClick := func(label string) {
		for range 8 {
			if err := h.tt.Click(label); err == nil {
				return
			}
			for _, n := range h.tt.AccessAll() {
				if n.Role == ui.RoleScroll && n.Bounds.W > 300 {
					h.tt.Scroll(n.Bounds.Center(), 0, 260)
				}
			}
			h.tt.Frame()
		}
		h.click(label)
	}
	// 关闭托盘复选框应同步关闭关窗常驻；重新勾选关窗常驻应同步开启托盘。
	scrollClick(locales.SetTrayToggle())
	h.tt.Frame()
	if !h.a.local.DisableTray || !h.a.local.DisableCloseToTray || tr.enabled {
		t.Fatalf("关闭系统托盘应联动关闭常驻后台: disableTray=%v disableClose=%v enabled=%v",
			h.a.local.DisableTray, h.a.local.DisableCloseToTray, tr.enabled)
	}
	scrollClick(locales.SetCloseToTrayToggle())
	h.tt.Frame()
	if h.a.local.DisableTray || h.a.local.DisableCloseToTray || !tr.enabled {
		t.Fatalf("开启关窗常驻应联动开启系统托盘: disableTray=%v disableClose=%v enabled=%v",
			h.a.local.DisableTray, h.a.local.DisableCloseToTray, tr.enabled)
	}
	h.a.settingsPanel.reset()
	h.tt.Frame()

	// 配置全局热键。
	next = h.a.local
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

func TestTrayFailureDoesNotBlockHotkey(t *testing.T) {
	tr := &fakeTrayHost{fail: errors.New("托盘不可用")}
	hk := &fakeHotkeyHost{}
	a := &app{tray: tr, hotkeys: hk}
	a.local.GlobalHotkey = "Alt+Shift+Space"
	if err := a.syncDesktopIntegration(); !errors.Is(err, tr.fail) {
		t.Fatalf("未返回托盘错误: %v", err)
	}
	if hk.reg[a.local.GlobalHotkey] == nil {
		t.Fatal("托盘失败时仍应注册全局热键")
	}
}

func TestTrayLegacySettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device.json")
	for _, tc := range []struct {
		data          string
		disable, exit bool
	}{
		{`{}`, false, false},
		{`{"disableTray":true,"disableCloseToTray":true}`, true, true},
		{`{"disableCloseToTray":true}`, false, true},
		{`{"trayEnabled":true}`, false, true},
		{`{"trayEnabled":true,"closeToTray":true}`, false, false},
		{`{"trayEnabled":false}`, true, true},
		{`{"trayEnabled":true,"disableCloseToTray":false}`, false, false},
	} {
		if err := os.WriteFile(path, []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		d, err := loadDeviceSettings(path)
		if err != nil {
			t.Fatal(err)
		}
		if d.DisableTray != tc.disable || d.DisableCloseToTray != tc.exit {
			t.Errorf("%s: 禁用托盘=%v，关闭退出=%v", tc.data, d.DisableTray, d.DisableCloseToTray)
		}
	}
}

func TestTrayBackgroundWindow(t *testing.T) {
	for _, platform := range []string{"linux", "darwin", "windows"} {
		var actions []string
		backgroundWindow(platform, func() { actions = append(actions, "hide") }, func() { actions = append(actions, "minimize") })
		want := "hide"
		if platform == "linux" {
			want = "minimize"
		}
		if !slices.Equal(actions, []string{want}) {
			t.Errorf("%s 关窗动作 %v，预期 %s", platform, actions, want)
		}
	}
}
