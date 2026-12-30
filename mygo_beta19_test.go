package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"serval/core/engine"
	"serval/core/hosts"
	"serval/core/vault"
	"serval/locales"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

func TestSyncDirUsesEventWatcherAndFallsBack(t *testing.T) {
	// 1. 事件监听生效时，即使轮询周期很长也应能近实时合并。
	h := newHarness(t)
	dir := t.TempDir()
	t.Cleanup(h.a.stopSyncDir)
	h.a.syncDirEvery = 0 // 验证监听成功时走低频兜底（30s）而非高频轮询

	var notifyMu sync.Mutex
	var notify func()
	watched := make(chan struct{}, 1)
	h.a.watchSyncDir = func(ctx context.Context, gotDir string, onChange func()) error {
		if gotDir != dir {
			t.Errorf("watchSyncDir dir = %q, want %q", gotDir, dir)
		}
		notifyMu.Lock()
		notify = onChange
		notifyMu.Unlock()
		watched <- struct{}{}
		return nil
	}
	if err := h.a.setSyncDir(dir); err != nil {
		t.Fatal(err)
	}
	select {
	case <-watched:
	case <-time.After(2 * time.Second):
		t.Fatal("startSyncDir 未调用 watchSyncDir")
	}

	edited := editFolderVault(t, filepath.Join(dir, "vault.json"), h.a.vault.Key(), "from-watch", `{"name":"from-watch","address":"10.8.8.8","port":22,"user":"u","group":"我的主机"}`)
	if err := writePrivateFile(filepath.Join(dir, "vault.json"), edited); err != nil {
		t.Fatal(err)
	}
	notifyMu.Lock()
	fn := notify
	notifyMu.Unlock()
	fn()
	h.pump("事件监听触发合并", func() bool { return h.tt.HasText("from-watch") })

	// 2. watchSyncDir 返回错误时，应自动回退到定时轮询并完成合并。
	h2 := newHarness(t)
	dir2 := t.TempDir()
	h2.a.syncDirEvery = 25 * time.Millisecond
	t.Cleanup(h2.a.stopSyncDir)
	var watchErrCalled atomic.Bool
	h2.a.watchSyncDir = func(context.Context, string, func()) error {
		watchErrCalled.Store(true)
		return errors.New("watch unsupported")
	}
	if err := h2.a.setSyncDir(dir2); err != nil {
		t.Fatal(err)
	}
	if !watchErrCalled.Load() {
		t.Fatal("应尝试调用 watchSyncDir")
	}
	edited2 := editFolderVault(t, filepath.Join(dir2, "vault.json"), h2.a.vault.Key(), "from-fallback", `{"name":"from-fallback","address":"10.9.9.9","port":22,"user":"u","group":"我的主机"}`)
	if err := writePrivateFile(filepath.Join(dir2, "vault.json"), edited2); err != nil {
		t.Fatal(err)
	}
	h2.pump("监听失败回退轮询合并", func() bool { return h2.tt.HasText("from-fallback") })
}

func TestSystemLockOnSleepSettingAndHandler(t *testing.T) {
	h := newHarness(t)
	h.tt.Frame()

	// 默认关闭时，收到锁屏/休眠事件不应锁定保险库。
	h.a.handleSystemLockOrSuspend()
	if h.a.vault.State() != vault.Unlocked {
		t.Fatalf("默认关闭 LockOnSleep 时不应锁定，got %v", h.a.vault.State())
	}

	h.click("设置")
	h.tt.Frame()
	h.click("安全")
	h.tt.Frame()
	h.click(locales.SetLockOnSleepToggle())
	h.tt.Frame()

	if !h.a.local.LockOnSleep {
		t.Fatal("点击开关后 local.LockOnSleep 应为 true")
	}
	raw, err := os.ReadFile(h.a.devicePath)
	if err != nil {
		t.Fatal(err)
	}
	var dev deviceSettings
	if err := json.Unmarshal(raw, &dev); err != nil {
		t.Fatal(err)
	}
	if !dev.LockOnSleep {
		t.Fatalf("device.json 应持久化 lockOnSleep=true: %s", string(raw))
	}

	h.a.handleSystemLockOrSuspend()
	if h.a.vault.State() != vault.Locked {
		t.Fatalf("开启 LockOnSleep 后收到锁屏/休眠事件应立即锁定，got %v", h.a.vault.State())
	}
}

func TestNetworkResumeNudgesReconnectAndSync(t *testing.T) {
	h := newHarness(t)
	var syncHits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		syncHits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	h.a.local.SyncOn = true
	h.a.local.SyncURL = srv.URL + "/vault.json"
	h.a.local.SyncUser = "u"
	h.a.syncErr = "offline"
	h.a.syncPassCached = true
	h.a.syncPassValue = "pw"
	h.a.syncPassDev = h.a.device
	t.Cleanup(h.a.stopSyncLoop)

	// 构造一个处于退避定时器等待中的重连标签。
	tb := h.connectDev()
	tb.reconnecting = true
	ctx, cancel := context.WithCancel(h.a.vaultContext())
	defer cancel()
	tb.reconnectCtx = ctx
	tb.reconnectCancel = cancel
	tb.reconnectTimer = time.AfterFunc(30*time.Second, func() {})
	tb.reconnectAttempt = 4
	tb.emitReconnect()

	h.a.handleNetworkOrResume()
	if tb.reconnectTimer != nil {
		t.Fatal("网络/唤醒恢复应立即取消并触发退避定时器")
	}
	if tb.reconnectAttempt != 1 {
		t.Fatalf("网络/唤醒恢复应从第 1 次重连开始立即重试，got attempt=%d", tb.reconnectAttempt)
	}
	h.pump("恢复重连完成且触发同步", func() bool {
		return !tb.reconnecting && syncHits.Load() >= 1
	})
}

func TestActivityIndicatorsKeepAwakeAndProgressBar(t *testing.T) {
	h := newHarness(t)
	tb := h.connectDev()

	var acquired, released int
	var bars []mygo.ProgressBar
	h.a.keepAwake = func(string, bool) func() {
		acquired++
		var once sync.Once
		return func() {
			once.Do(func() { released++ })
		}
	}
	h.a.setProgressBar = func(pb mygo.ProgressBar) {
		bars = append(bars, pb)
	}
	lastBar := func() mygo.ProgressBar {
		if len(bars) == 0 {
			return mygo.ProgressBar{}
		}
		return bars[len(bars)-1]
	}

	// 1. 活跃传输 -> 持有 KeepAwake 并显示正常进度。
	tr := &fileTransfer{id: 901, kind: transferUpload, fileName: "a.bin"}
	tr.total.Store(100)
	tr.transferred.Store(25)
	tb.transfers = []*fileTransfer{tr}
	tb.emitTransfers()
	if acquired != 1 || released != 0 {
		t.Fatalf("活跃传输应获取防休眠: acquired=%d released=%d", acquired, released)
	}
	if got := lastBar(); got.State != mygo.ProgressNormal || got.Value != 0.25 {
		t.Fatalf("活跃传输进度错误: %+v", got)
	}

	// 2. 暂停传输 -> 释放 KeepAwake 并切换为 ProgressPaused。
	tr.paused.Store(true)
	tb.emitTransfers()
	if acquired != 1 || released != 1 {
		t.Fatalf("暂停后应释放防休眠: acquired=%d released=%d", acquired, released)
	}
	if got := lastBar(); got.State != mygo.ProgressPaused || got.Value != 0.25 {
		t.Fatalf("暂停传输进度错误: %+v", got)
	}

	// 3. 传输完成 -> 清除进度条。
	tr.paused.Store(false)
	tr.done.Store(true)
	tb.emitTransfers()
	if got := lastBar(); got.State != mygo.ProgressNone || got.Value != 0 {
		t.Fatalf("完成后应清除进度条: %+v", got)
	}

	// 4. 自更新下载 -> 持有 KeepAwake 并显示下载进度，取消后释放。
	h.a.update.init()
	h.a.update.installing.Set(true)
	h.a.update.downloaded.Set(50)
	h.a.update.total.Set(200)
	h.a.syncActivityIndicators()
	if acquired != 2 || released != 1 {
		t.Fatalf("更新下载应获取防休眠: acquired=%d released=%d", acquired, released)
	}
	if got := lastBar(); got.State != mygo.ProgressNormal || got.Value != 0.25 {
		t.Fatalf("更新下载进度错误: %+v", got)
	}
	h.a.cancelInstallUpdate()
	if released != 2 || lastBar().State != mygo.ProgressNone {
		t.Fatalf("取消更新应释放防休眠并清除进度条: released=%d bar=%+v", released, lastBar())
	}

	// 5. 批量执行 -> 不确定进度 -> 部分完成正常进度 -> 结束释放。
	h.a.batchExec.init()
	h.a.batchExec.running.Set(true)
	h.a.batchExec.items.Set([]batchExecItem{
		{HostID: "h1", State: batchExecRunning},
		{HostID: "h2", State: batchExecQueued},
	})
	h.a.syncActivityIndicators()
	if acquired != 3 || released != 2 || lastBar().State != mygo.ProgressIndeterminate {
		t.Fatalf("批量执行初始状态错误: acquired=%d released=%d bar=%+v", acquired, released, lastBar())
	}
	h.a.updateBatchExecItem("h1", func(it *batchExecItem) { it.State = batchExecOK }, false)
	if got := lastBar(); got.State != mygo.ProgressNormal || got.Value != 0.5 {
		t.Fatalf("批量执行半程进度错误: %+v", got)
	}
	h.a.cancelBatchExec()
	if released != 3 || lastBar().State != mygo.ProgressNone {
		t.Fatalf("批量执行结束应释放防休眠并清除进度条: released=%d bar=%+v", released, lastBar())
	}

	// 6. 活跃传输期间锁库 -> 必须释放 KeepAwake 并清除进度条。
	tr2 := &fileTransfer{id: 902, kind: transferDownload, fileName: "b.bin"}
	tr2.total.Store(100)
	tr2.transferred.Store(50)
	tb.transfers = []*fileTransfer{tr2}
	tb.emitTransfers()
	if acquired != 4 || released != 3 {
		t.Fatalf("锁库前应持有防休眠: acquired=%d released=%d", acquired, released)
	}
	h.a.lockVault()
	if acquired != 4 || released != 4 || lastBar().State != mygo.ProgressNone {
		t.Fatalf("锁库后应释放防休眠并清空进度条: acquired=%d released=%d bar=%+v", acquired, released, lastBar())
	}
}

func TestTerminalMinContrastAndZoom(t *testing.T) {
	h := newHarness(t)
	h.connectDev()
	h.tt.Frame()

	// 1. 最低对比度设置持久化并即时计算。
	if h.a.terminalMinimumContrast() != 0 {
		t.Fatalf("默认最低对比度应为 0，got %v", h.a.terminalMinimumContrast())
	}
	h.click("设置")
	h.tt.Frame()
	h.click("终端")
	h.tt.Frame()
	if box, ok := h.tt.Find("终端字号"); ok {
		h.tt.Scroll(ui.Point{X: box.X + 50, Y: box.Y + 50}, 0, 320)
		h.tt.Frame()
	}
	h.click(locales.SetMinContrastStandard())
	h.tt.Frame()
	if h.a.settings.TerminalMinContrast != 4.5 || h.a.terminalMinimumContrast() != 4.5 {
		t.Fatalf("最低对比度未生效: %v", h.a.settings.TerminalMinContrast)
	}
	h.click("完成")
	h.tt.Frame()

	h.a.rememberOnDevice(true)
	h.reopen()
	if h.a.settings.TerminalMinContrast != 4.5 {
		t.Fatalf("重启后应保留最低对比度设置: %v", h.a.settings.TerminalMinContrast)
	}

	// 2. 终端临时缩放：上下夹紧 [9, 28]，Reset 归零，显式改设置字号也归零。
	h.a.zoomTerminals(terminal.Zoom{Steps: 2})
	if got := h.a.terminalFont().Size; got != 15 {
		t.Fatalf("放大 2 步后字号应为 15，got %v", got)
	}
	if h.a.settings.TerminalFontSize != 0 {
		t.Fatalf("临时缩放不应修改已保存基础字号: %v", h.a.settings.TerminalFontSize)
	}
	h.a.zoomTerminals(terminal.Zoom{Steps: 100})
	if got := h.a.terminalFont().Size; got != 28 {
		t.Fatalf("放大上限应夹紧为 28，got %v", got)
	}
	h.a.zoomTerminals(terminal.Zoom{Steps: -100})
	if got := h.a.terminalFont().Size; got != 9 {
		t.Fatalf("缩小下限应夹紧为 9，got %v", got)
	}
	h.a.zoomTerminals(terminal.Zoom{Reset: true})
	if got := h.a.terminalFont().Size; got != 13 || h.a.terminalZoomOffset != 0 {
		t.Fatalf("重置后应恢复默认 13 pt: size=%v offset=%v", got, h.a.terminalZoomOffset)
	}
	h.a.zoomTerminals(terminal.Zoom{Steps: 3})
	h.a.setTerminalFontSize(13)
	if h.a.terminalZoomOffset != 0 || h.a.terminalFont().Size != 13 {
		t.Fatalf("显式设置基础字号应清除临时缩放偏移: size=%v offset=%v", h.a.terminalFont().Size, h.a.terminalZoomOffset)
	}
}

func TestTerminalOnDirChangeChunkSplit(t *testing.T) {
	h := newHarness(t)
	tb := h.connectDev()
	p := tb.focus

	p.term.Send([]byte("printf '\\033]7;file://vm/tmp'; sleep 0.15; printf '/splitdir\\007'\n"))
	h.pump("跨分片 OSC 7 经 OnDirChange 更新目录", func() bool {
		return p.promptDirSig.Get() == "/tmp/splitdir"
	})
}

func TestAIStreamingCodeBlockButtonsDisabledWhileOpen(t *testing.T) {
	h := newHarness(t)
	h.a.toggleAI()
	h.tt.Frame()

	step := &aiStepRecord{
		Step:    1,
		Content: "```bash\necho hello",
	}
	step.init(false)
	turn := aiTurn{
		query:   "test stream",
		steps:   []*aiStepRecord{step},
		running: true,
	}
	turn.init()
	h.a.ai.turns = []aiTurn{turn}
	h.a.ai.streamRev.Update(func(n int) int { return n + 1 })
	h.tt.Frame()

	for _, label := range []string{locales.AiCopyCommand(), locales.AiSaveAsSnippet(), locales.AiInsertTerminal()} {
		node, ok := h.tt.AccessByRole(ui.RoleButton, label)
		if !ok {
			t.Fatalf("未闭合流式代码块应渲染按钮 %q", label)
		}
		if !node.Disabled {
			t.Fatalf("流式未闭合代码块期间按钮 %q 应为禁用状态", label)
		}
	}

	// 代码块闭合后按钮应恢复可点击。
	step.Content = "```bash\necho hello\n```\n"
	step.syncContent(true)
	turn.running = false
	turn.syncStatus()
	h.tt.Frame()

	for _, label := range []string{locales.AiCopyCommand(), locales.AiSaveAsSnippet(), locales.AiInsertTerminal()} {
		node, ok := h.tt.AccessByRole(ui.RoleButton, label)
		if !ok {
			t.Fatalf("闭合后应渲染按钮 %q", label)
		}
		if node.Disabled {
			t.Fatalf("代码块闭合后按钮 %q 应恢复可用", label)
		}
	}
}

func TestVirtualizedCmdHistoryAndPaletteLargeList(t *testing.T) {
	var extra []hosts.Host
	for i := range 80 {
		extra = append(extra, hosts.Host{
			ID:      fmt.Sprintf("vhost-%03d", i),
			Name:    fmt.Sprintf("node-%03d", i),
			Address: fmt.Sprintf("10.10.0.%d", i+1),
			Port:    22,
			User:    "ops",
			Group:   defaultGroup,
		})
	}
	h := newHarness(t, extra...)

	// 1. 150 条命令历史在 ui.List 中渲染、上下移动与过滤无响应式泄漏。
	entries := make([]engine.CommandHistoryEntry, 0, 150)
	for i := range 150 {
		entries = append(entries, engine.CommandHistoryEntry{
			ID:       fmt.Sprintf("cmd-%03d", i),
			Command:  fmt.Sprintf("echo command-%03d", i),
			HostID:   "dev",
			HostName: "dev",
			Count:    1,
		})
	}
	h.a.cmdHistory = entries
	h.a.openCmdHistory()
	h.tt.Frame()
	if !h.tt.HasText("echo command-000") {
		t.Fatal("命令历史首项应可见")
	}
	h.tt.Key(0, ui.KeyDown)
	h.tt.Key(0, ui.KeyDown)
	h.tt.Frame()
	if h.a.cmdHistoryPanel.selected.Peek() != 2 {
		t.Fatalf("命令历史下键移动选中索引错误: got %d", h.a.cmdHistoryPanel.selected.Peek())
	}
	h.a.cmdHistoryPanel.query.Set("command-149")
	h.tt.Frame()
	if !h.tt.HasText("echo command-149") {
		t.Fatal("筛选后命令历史末项应可见")
	}
	h.a.cmdHistoryPanel.reset()
	h.tt.Frame()

	// 2. 80 台主机在命令面板 ui.List 中渲染、上下移动与过滤无响应式泄漏。
	h.a.openPalette()
	h.tt.Frame()
	h.tt.Key(0, ui.KeyDown)
	h.tt.Key(0, ui.KeyDown)
	h.tt.Frame()
	h.a.pal.query.Set("node-079")
	h.tt.Frame()
	if !h.tt.HasText("node-079") {
		t.Fatal("命令面板筛选后应显示 node-079")
	}
	h.a.pal.open.Set(false)
	h.tt.Frame()
}

func TestShutdownWaitsForClosedLocalTerminal(t *testing.T) {
	opts := appBootstrapOptions{
		ConfigDir: t.TempDir(),
		Device:    &memDevice{m: map[string][]byte{}},
		LocalUser: "tester",
	}
	a, err := bootstrapApp(opts)
	if err != nil {
		t.Fatal(err)
	}
	a.local.DisableAutoCheckUpdate = true
	var mu sync.Mutex
	var q []func()
	startAppLifecycle(a, func(fn func()) {
		mu.Lock()
		q = append(q, fn)
		mu.Unlock()
	}, func() time.Duration { return 0 }, opts)

	a.openLocalTerminal()
	if len(a.tabs) != 1 || a.tabs[0].focus == nil || a.tabs[0].focus.term == nil {
		t.Fatalf("未能创建本地终端标签: tabs=%d", len(a.tabs))
	}
	shutdownApp(a)
	if !terminal.WaitClosed(0) {
		t.Fatal("shutdownApp 返回后已关闭的本地终端子进程应已退出")
	}
}
