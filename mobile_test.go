package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"serval/core/hosts"
	"serval/core/vault"
	"serval/design"
	"serval/internal/devsshd"
	"serval/locales"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"
)

// newMobileHarness 在 390×844 手机视口下构造移动端测试环境，可切换 iOS（Cupertino）与 Android（Material）外观。
func newMobileHarness(t *testing.T, look mobile.Look, protected, includeDev bool, extra ...hosts.Host) *harness {
	t.Helper()
	t.Setenv("SSH_AUTH_SOCK", "")
	design.RegisterFonts()
	mobile.SetLook(look)

	var server *devsshd.Server
	if includeDev {
		serverDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(serverDir, "go.mod"), []byte("module serval\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var err error
		server, err = devsshd.Start(devsshd.Options{Password: testPassword, Dir: serverDir})
		if err != nil {
			t.Fatal(err)
		}
	}

	dir := t.TempDir()
	h := &harness{t: t, a: newApp(), server: server, device: &memDevice{m: map[string][]byte{}}, dir: dir}
	h.a.mobileMode = true
	h.a.devicePath = filepath.Join(dir, "device.json")
	h.a.device = h.device
	h.a.localUser = "tester"
	var err error
	if h.a.vault, err = vault.Open(filepath.Join(dir, "vault.json"), "mobile-test"); err != nil {
		t.Fatal(err)
	}
	var changes []vault.Change
	if includeDev && server != nil {
		dev := hosts.Host{ID: "dev", Name: "dev", Address: "127.0.0.1", Port: server.Addr().Port, User: "tester", Group: defaultGroup}
		changes = append(changes, hostChange(dev))
	}
	for _, x := range extra {
		if x.Group == "" {
			x.Group = defaultGroup
		}
		changes = append(changes, hostChange(x))
	}
	if len(changes) > 0 {
		if err := h.a.apply(changes...); err != nil {
			t.Fatal(err)
		}
	}
	if protected {
		if err := h.a.vault.Protect(masterPassword); err != nil {
			t.Fatal(err)
		}
		h.a.emitVaultData()
	}
	h.a.loadLocal()
	h.a.unlock.remember.Set(true)
	h.a.openURL = func(url string) error {
		h.mu.Lock()
		h.openedURLs = append(h.openedURLs, url)
		h.mu.Unlock()
		return nil
	}
	h.a.updateURL = ""
	h.a.setPost(func(fn func()) {
		h.mu.Lock()
		h.queue = append(h.queue, fn)
		h.mu.Unlock()
	})
	h.tt = ui.NewTester(h.a.mobileView, 390, 844)
	h.tt.SetLocale(testLocale)
	h.tt.Frame()
	t.Cleanup(func() {
		if msgs := h.tt.Untracked(); len(msgs) > 0 {
			t.Errorf("移动端检测到未追踪的响应式读取 Untracked: %v", msgs)
		}
		if msgs := h.tt.StaticEffects(); len(msgs) > 0 {
			t.Errorf("移动端检测到静态 Effect 误用 StaticEffects: %v", msgs)
		}
		if msgs := h.tt.OwnedWrites(); len(msgs) > 0 {
			t.Errorf("移动端检测到所有权违规写入 OwnedWrites: %v", msgs)
		}
		if msgs := h.tt.StoreWrites(); len(msgs) > 0 {
			t.Errorf("移动端检测到同步 Store 违规写入 StoreWrites: %v", msgs)
		}
		mobile.SetLook(mobile.Automatic)
		h.a.stopSSHAgent()
		h.a.releaseKeepAwake()
		h.a.releaseKeepRunning()
		h.a.setPost(nil)
		h.a.closeAll()
		if server != nil {
			server.Close()
		}
	})
	return h
}

func clickMobileKey(h *harness, key string) {
	h.t.Helper()
	if h.tt.FrameRequested() {
		h.tt.Frame()
	}
	if err := h.tt.Click(key); err != nil {
		h.t.Fatalf("点击移动端控件 %q 失败: %v，当前界面文字: %q", key, err, h.tt.Texts())
	}
	h.tt.Frame()
}

// settleMobileAnim 推进时间以完成 mobile.Sheet / mobile.ActionSheet 的滑入与收起弹簧过渡。
func settleMobileAnim(h *harness) {
	for range 12 {
		h.tt.Advance(50 * time.Millisecond)
		h.tt.Frame()
	}
}

// TestApplyMobileModifierTextAndKey 验证移动端粘性 Ctrl / Alt 修饰键到终端字节序列的转换。
func TestApplyMobileModifierTextAndKey(t *testing.T) {
	textCases := []struct {
		name string
		text string
		ctrl bool
		alt  bool
		want []byte
		ok   bool
	}{
		{"未激活修饰键不拦截", "a", false, false, nil, false},
		{"Ctrl+c", "c", true, false, []byte{0x03}, true},
		{"Ctrl+C", "C", true, false, []byte{0x03}, true},
		{"Ctrl+d", "d", true, false, []byte{0x04}, true},
		{"Ctrl+左括号", "[", true, false, []byte{0x1b}, true},
		{"Ctrl+空格", " ", true, false, []byte{0x00}, true},
		{"Alt+b", "b", false, true, []byte{0x1b, 'b'}, true},
		{"Ctrl+Alt+x", "x", true, true, []byte{0x1b, 0x18}, true},
		{"Ctrl+汉字忽略", "中", true, false, nil, false},
		{"Alt+UTF8", "é", false, true, append([]byte{0x1b}, []byte("é")...), true},
	}
	for _, tc := range textCases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := applyMobileModifierText(tc.ctrl, tc.alt, tc.text)
			if ok != tc.ok || !bytes.Equal(got, tc.want) {
				t.Fatalf("applyMobileModifierText(%v, %v, %q) = (%x, %v), want (%x, %v)",
					tc.ctrl, tc.alt, tc.text, got, ok, tc.want, tc.ok)
			}
		})
	}

	keyCases := []struct {
		name string
		key  ui.Key
		ctrl bool
		alt  bool
		want []byte
		ok   bool
	}{
		{"未激活不拦截", ui.KeyC, false, false, nil, false},
		{"Ctrl+KeyC", ui.KeyC, true, false, []byte{0x03}, true},
		{"Ctrl+KeyBracketLeft", ui.KeyBracketLeft, true, false, []byte{0x1b}, true},
		{"Alt+KeyB", ui.KeyB, false, true, []byte{0x1b, 'b'}, true},
		{"Alt+Enter", ui.KeyEnter, false, true, []byte{0x1b, '\r'}, true},
		{"Alt+Backspace", ui.KeyBackspace, false, true, []byte{0x1b, 0x7f}, true},
		{"Alt+ArrowUp", ui.KeyUp, false, true, []byte("\x1b[1;3A"), true},
		{"Ctrl+ArrowRight", ui.KeyRight, true, false, []byte("\x1b[1;5C"), true},
	}
	for _, tc := range keyCases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := applyMobileModifierKey(tc.ctrl, tc.alt, tc.key)
			if ok != tc.ok || !bytes.Equal(got, tc.want) {
				t.Fatalf("applyMobileModifierKey(%v, %v, %v) = (%x, %v), want (%x, %v)",
					tc.ctrl, tc.alt, tc.key, got, ok, tc.want, tc.ok)
			}
		})
	}
}

// TestMobileUnlockAndLockFlow 验证移动端保险库锁定隔离、主密码解锁与设置页重新锁定。
func TestMobileUnlockAndLockFlow(t *testing.T) {
	h := newMobileHarness(t, mobile.Cupertino, true, true)
	// 先模拟冷启动锁定：清空内存中的已解锁状态并锁定保险库。
	h.a.lockVault()
	h.tt.Frame()

	if _, ok := h.tt.Find(locales.SheetLocked()); !ok {
		t.Fatalf("锁定后应显示移动端锁定页，当前界面文字：%v", h.tt.Texts())
	}
	if _, ok := h.tt.Find("dev"); ok {
		t.Fatal("锁定时不应暴露任何主机名")
	}

	h.a.unlock.password.Set(masterPassword)
	h.tt.Frame()
	clickMobileKey(h, locales.SheetUnlock())
	h.pump("保险库解锁", func() bool { return !h.a.vaultLocked.Peek() })

	if _, ok := h.tt.Find(locales.MobileTabHosts()); !ok {
		t.Fatalf("解锁后应进入移动端主机列表，当前界面文字：%v", h.tt.Texts())
	}
	if _, ok := h.tt.Find("dev"); !ok {
		t.Fatalf("解锁后应展示主机 dev，当前界面文字：%v", h.tt.Texts())
	}

	// 制造一些移动端临时浮层与修饰键状态，确认锁定后统一复位。
	h.a.mobile.ctrlLatch.Set(true)
	h.a.mobile.altLatch.Set(true)
	h.a.mobile.tab.Set(mobileTabSettings)
	h.tt.Frame()

	clickMobileKey(h, locales.SheetLockVault())
	h.pump("回到锁定页", func() bool { return h.a.vaultLocked.Peek() })
	if h.a.mobile.ctrlLatch.Peek() || h.a.mobile.altLatch.Peek() {
		t.Fatal("锁定保险库后应复位移动端 Ctrl/Alt 粘性状态")
	}
	if _, ok := h.tt.Find("dev"); ok {
		t.Fatal("重新锁定后不应再显示主机名")
	}
}

// TestMobileDualPlatformSSHAndExtraKeys 在 iOS（Cupertino）与 Android（Material）双外观下
// 端到端跑通搜索、真实 SSH 握手连接、KeepRunning 保活、粘性修饰键、剪贴板粘贴、只读保护与会话关闭。
func TestMobileDualPlatformSSHAndExtraKeys(t *testing.T) {
	looks := []struct {
		name string
		look mobile.Look
	}{
		{"iOS_Cupertino", mobile.Cupertino},
		{"Android_Material", mobile.Material},
	}

	for _, tc := range looks {
		t.Run(tc.name, func(t *testing.T) {
			extra := hosts.Host{
				ID: "prod-web", Name: "prod-web", Address: "10.0.0.9", Port: 22, User: "ops",
				Group: "生产", Production: true,
			}
			h := newMobileHarness(t, tc.look, true, true, extra)

			var keepRunningActive atomic.Int32
			var keepRunningCalls atomic.Int32
			var haptics atomic.Int32
			h.a.keepRunning = func(reason string) func() {
				if reason == "" {
					t.Error("KeepRunning 原因不应为空")
				}
				keepRunningCalls.Add(1)
				keepRunningActive.Add(1)
				var released atomic.Bool
				return func() {
					if released.CompareAndSwap(false, true) {
						keepRunningActive.Add(-1)
					}
				}
			}
			h.a.hapticLight = func() { haptics.Add(1) }
			h.a.hapticSelection = func() { haptics.Add(1) }

			// 1. 搜索过滤与无匹配提示。
			h.a.hostFilter.Set("nonexistent-xyz")
			h.tt.Frame()
			if _, ok := h.tt.Find(locales.ViewNoMatchingHosts()); !ok {
				t.Fatalf("无匹配搜索时应显示空匹配文案，实际：%v", h.tt.Texts())
			}
			h.a.hostFilter.Set("")
			h.tt.Frame()
			if _, ok := h.tt.Find("dev"); !ok {
				t.Fatalf("清空搜索后应显示主机 dev，实际：%v", h.tt.Texts())
			}
			if _, ok := h.tt.Find(locales.MobileProdBadge()); !ok {
				t.Fatalf("生产主机应显示生产标记，实际：%v", h.tt.Texts())
			}

			// 2. 点击主机建立真实 SSH 会话（密码认证 + 信任未知主机指纹）。
			clickMobileKey(h, "dev")
			h.pump("密码弹窗", func() bool { return h.a.auth.open.Peek() })
			h.a.auth.secret.Set(testPassword)
			h.tt.Frame()
			h.click(locales.Connect())
			h.pump("主机密钥确认", func() bool { return len(h.a.prompts) > 0 })
			h.click("信任并连接")
			h.pump("SSH 会话建立", func() bool { return len(h.a.tabs) == 1 && h.a.mobile.tab.Peek() == mobileTabTerminal })

			tab := h.a.tabs[0]
			if keepRunningActive.Load() != 1 || keepRunningCalls.Load() < 1 {
				t.Fatalf("存在活动 SSH 会话时应持有 KeepRunning，active=%d calls=%d", keepRunningActive.Load(), keepRunningCalls.Load())
			}
			if _, ok := h.tt.Find(locales.MobileCtrlLatchLabel()); !ok {
				t.Fatalf("终端页应显示扩展键工具条，实际：%v", h.tt.Texts())
			}

			// 3. 测试粘性 Ctrl 修饰键：点亮 Ctrl 后输入字母应自动复位并消费。
			clickMobileKey(h, locales.MobileCtrlLatchLabel())
			if !h.a.mobile.ctrlLatch.Peek() {
				t.Fatal("点击 Ctrl 键后应激活粘性状态")
			}
			if !h.a.consumeMobileModifiersForText(tab.focus, "c") {
				t.Fatal("粘性 Ctrl 状态下输入 c 应被消费并转为 0x03")
			}
			if h.a.mobile.ctrlLatch.Peek() {
				t.Fatal("粘性 Ctrl 消费一次输入后应自动复位")
			}

			// 4. 测试扩展键与剪贴板粘贴到真实 SSH 终端。
			beforeHaptics := haptics.Load()
			clickMobileKey(h, "Esc")
			if haptics.Load() <= beforeHaptics {
				t.Fatal("点击移动端扩展键应触发轻触感反馈")
			}
			h.tt.SetClipboard("echo mobile_paste_verified\r")
			clickMobileKey(h, locales.MobilePaste())
			h.pump("等待粘贴命令回显", func() bool {
				return tab.focus != nil && tab.focus.term != nil && strings.Contains(tab.focus.term.Text(), "mobile_paste_verified")
			})

			// 5. 测试移动端只读保护开关：开启后粘贴被拦截并显示提示。
			clickMobileKey(h, locales.MobileReadOnlyOff())
			if !h.a.isPaneReadOnly(tab.focus) {
				t.Fatal("点击只读按钮后应启用当前窗格只读锁定")
			}
			hapticsBeforeBlock := haptics.Load()
			h.tt.SetClipboard("echo blocked_cmd\r")
			clickMobileKey(h, locales.MobilePaste())
			if haptics.Load() != hapticsBeforeBlock {
				t.Fatal("只读锁定期间点击粘贴不应发送数据或触发成功触感")
			}
			clickMobileKey(h, locales.MobileReadOnlyOn())
			if h.a.isPaneReadOnly(tab.focus) {
				t.Fatal("再次点击只读按钮应解除只读锁定")
			}

			// 6. 打开会话切换抽屉并关闭会话，验证 KeepRunning 释放。
			clickMobileKey(h, locales.MobileSwitchSession())
			if !h.a.mobile.sessionSheetOpen.Peek() {
				t.Fatal("点击会话标题栏应打开会话切换抽屉")
			}
			settleMobileAnim(h)
			clickMobileKey(h, locales.MobileCloseThisSession())
			h.pump("关闭全部会话", func() bool { return len(h.a.tabs) == 0 })
			if keepRunningActive.Load() != 0 {
				t.Fatalf("全部会话关闭后应释放 KeepRunning，active=%d", keepRunningActive.Load())
			}
		})
	}
}

// TestMobileEmptyVaultOnboardingAndSettings 验证空保险库云端恢复引导、主机操作表、同步抽屉与设置项持久化。
func TestMobileEmptyVaultOnboardingAndSettings(t *testing.T) {
	h := newMobileHarness(t, mobile.Material, false, false)

	// 1. 空保险库引导页：点击“从云端恢复保险库”能打开恢复浮层。
	if _, ok := h.tt.Find(locales.MobileEmptyHostsTitle()); !ok {
		t.Fatalf("空保险库应展示移动端引导页，实际：%v", h.tt.Texts())
	}
	clickMobileKey(h, locales.MobileRestoreFromCloud())
	if !h.a.restore.open.Peek() {
		t.Fatal("点击空状态云端恢复按钮后应打开云端恢复浮层")
	}
	h.a.restore.open.Set(false)
	settleMobileAnim(h)

	// 2. 添加一台主机后验证主机操作表（mobile.ActionSheet）。
	sample := hosts.Host{ID: "h1", Name: "staging", Address: "192.0.2.10", Port: 2222, User: "ubuntu", Group: defaultGroup}
	if err := h.a.apply(hostChange(sample)); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	clickMobileKey(h, locales.MobileHostActions())
	if !h.a.mobile.hostMenuOpen.Peek() {
		t.Fatal("点击行尾更多按钮应打开移动端主机操作表")
	}
	if target := h.a.mobile.hostMenuTarget.Peek(); target == nil || target.ID != "h1" {
		t.Fatalf("主机操作表目标不匹配：%v", target)
	}
	h.a.mobile.hostMenuOpen.Set(false)
	settleMobileAnim(h)

	// 3. 切到设置页，验证同步配置抽屉、字号步进与开关持久化。
	clickMobileKey(h, locales.MobileTabSettings())
	if h.a.mobile.tab.Peek() != mobileTabSettings {
		t.Fatalf("点击底部导航设置标签应切换到设置页，实际 tab=%d", h.a.mobile.tab.Peek())
	}

	clickMobileKey(h, locales.MobileSyncConfigureBtn())
	if !h.a.mobile.syncSheetOpen.Peek() {
		t.Fatal("点击配置云端同步应打开移动端同步抽屉")
	}
	settleMobileAnim(h)
	clickMobileKey(h, locales.Done())
	if h.a.mobile.syncSheetOpen.Peek() {
		t.Fatal("点击完成应关闭移动端同步抽屉")
	}
	settleMobileAnim(h)

	beforeFont := h.a.terminalBaseFontSize()
	clickMobileKey(h, locales.MobileIncreaseFont())
	if got := h.a.terminalBaseFontSize(); got != beforeFont+1 {
		t.Fatalf("点击增大字号后应为 %g，实际 %g", beforeFont+1, got)
	}
	clickMobileKey(h, locales.MobileDecreaseFont())
	if got := h.a.terminalBaseFontSize(); got != beforeFont {
		t.Fatalf("点击减小字号后应恢复 %g，实际 %g", beforeFont, got)
	}

	// 验证后台/锁屏自动锁定开关与生产主机默认只读开关。
	beforeSleep := h.a.local.LockOnSleep
	clickMobileKey(h, locales.SetLockOnSleepToggle())
	if h.a.local.LockOnSleep == beforeSleep {
		t.Fatal("切换睡眠/锁屏自动锁定开关应写入本机配置")
	}
	beforeProd := h.a.settings.ProdReadOnlyOnConnect
	clickMobileKey(h, locales.SetProdReadOnlyField())
	if h.a.settings.ProdReadOnlyOnConnect == beforeProd {
		t.Fatal("切换生产主机连接时默认只读开关应写入保险库设置")
	}

	// 验证 releaseKeepRunning 释放已持有的后台保活句柄。
	var released atomic.Bool
	h.a.keepRunning = func(string) func() {
		return func() { released.Store(true) }
	}
	h.a.syncing = true
	h.a.syncActivityIndicators()
	h.a.releaseKeepRunning()
	if !released.Load() {
		t.Fatal("releaseKeepRunning 应释放已获取的后台保活句柄")
	}
	h.a.syncing = false
}
