package main

import (
	"fmt"
	"net"
	"slices"
	"strconv"
	"testing"
	"time"

	"serval/core/hosts"
	"serval/locales"

	"github.com/egoist/mygo/ui"
)

func TestTabManagement(t *testing.T) {
	h := newHarness(t)
	firstTab := h.connectDev()

	// 初始状态：连上 dev 主机（1 个标签）
	if len(h.a.tabs) != 1 {
		t.Fatalf("初始应有 1 个标签，实际 %d", len(h.a.tabs))
	}

	// 1. 复制标签页：使用 duplicateTab 开启同一个主机的第二个连接
	h.a.duplicateTab(firstTab)
	h.pump("第 2 个标签建立连接", func() bool {
		return len(h.a.tabs) == 2 && h.a.tabs[1].client != nil
	})
	secondTab := h.a.tabs[1]

	// 2. 复制本地终端
	h.a.openLocalTerminal()
	h.tt.Frame()
	if len(h.a.tabs) != 3 {
		t.Fatalf("打开本地终端后应有 3 个标签，实际 %d", len(h.a.tabs))
	}
	localTab := h.a.tabs[2]

	// 3. 复制本地终端标签
	h.a.duplicateTab(localTab)
	h.tt.Frame()
	if len(h.a.tabs) != 4 {
		t.Fatalf("复制本地终端后应有 4 个标签，实际 %d", len(h.a.tabs))
	}

	// 4. 测试关闭右侧标签页：关闭 secondTab (index 1) 右侧的所有标签页
	h.a.closeTabsToRight(secondTab)
	h.tt.Frame()
	if len(h.a.tabs) != 2 {
		t.Fatalf("关闭右侧标签页后应剩余 2 个标签，实际 %d", len(h.a.tabs))
	}
	if h.a.tabs[0] != firstTab || h.a.tabs[1] != secondTab {
		t.Fatal("剩余标签页不匹配")
	}

	// 5. 打开新的本地终端，测试关闭其他标签页
	h.a.openLocalTerminal()
	h.tt.Frame()
	if len(h.a.tabs) != 3 {
		t.Fatalf("应有 3 个标签，实际 %d", len(h.a.tabs))
	}
	h.a.closeOtherTabs(secondTab)
	h.tt.Frame()
	if len(h.a.tabs) != 1 || h.a.tabs[0] != secondTab {
		t.Fatalf("关闭其他标签页后应只保留 secondTab，实际 len=%d", len(h.a.tabs))
	}

	// 6. 测试关闭全部标签页
	if !h.a.closeAllTabs() {
		t.Fatal("无未保存修改时 closeAllTabs 应返回 true")
	}
	h.tt.Frame()
	if len(h.a.tabs) != 0 {
		t.Fatalf("关闭全部标签页后应为空，实际 %d", len(h.a.tabs))
	}
}

func TestCloseAllTabsDoesNotLoopOnDirtyEditorAndLockKeepsKnownHosts(t *testing.T) {
	h := newHarness(t)
	tb := h.connectDev()
	h.a.knownHosts = []string{"/tmp/mock_known_hosts"}
	h.a.editor.init()
	h.a.editor.tab = tb
	h.a.editor.open.Set(true)
	h.a.editor.dirty.Set(true)
	if h.a.closeAllTabs() {
		t.Fatal("存在未保存编辑器时 closeAllTabs 应暂停并返回 false")
	}
	if !h.a.editor.askDiscard.Peek() || len(h.a.tabs) != 1 {
		t.Fatalf("应触发放弃确认并保留标签，askDiscard=%v tabs=%d", h.a.editor.askDiscard.Peek(), len(h.a.tabs))
	}
	h.a.editor.open.Set(false)
	h.a.editor.dirty.Set(false)
	h.a.lockVault()
	if len(h.a.knownHosts) != 1 || h.a.knownHosts[0] != "/tmp/mock_known_hosts" {
		t.Fatalf("lockVault 不应清空只读 knownHosts 路径，got %v", h.a.knownHosts)
	}
}

// 回归：所有标签都关闭后，继续按 Cmd+W / Ctrl+Shift+W 必须被应用层拦截，不能触发系统关闭窗口。
func TestEmptyStateKeyWDoesNotCloseWindow(t *testing.T) {
	h := newHarness(t)
	h.a.openLocalTerminal()
	h.tt.Frame()
	if len(h.a.tabs) != 1 {
		t.Fatalf("打开本地终端失败: tabs=%d", len(h.a.tabs))
	}

	// 确认按 KeyW 能关闭当前唯一标签页回到空状态，且随后在空状态再按 KeyW 仍稳定留在空状态。
	h.tt.Key(chromeShortcut(), ui.KeyW)
	h.tt.Frame()
	if len(h.a.tabs) != 0 {
		t.Fatalf("关闭唯一标签后应为 0 个标签，实际 %d", len(h.a.tabs))
	}

	// 验证快捷键处理器仍然已注册（即使 a.current() == nil），不会透传到底层默认关闭窗口。
	h.tt.Key(chromeShortcut(), ui.KeyW)
	h.tt.Frame()
	if len(h.a.tabs) != 0 || !h.tt.HasText("连接一台主机") {
		t.Fatalf("空状态下按 KeyW 后界面异常: tabs=%d texts=%q", len(h.a.tabs), h.tt.Texts())
	}
}

func TestTabReorderShortcutsAndMenu(t *testing.T) {
	h := newHarness(t)
	first := h.connectDev()
	h.a.openLocalTerminal()
	h.tt.Frame()
	second := h.a.tabs[1]
	if h.a.active != 1 {
		t.Fatalf("新打开标签应激活在下标 1，实际 %d", h.a.active)
	}

	// 快捷键切换上一/下一标签页
	h.tt.Key(chromeShortcut(), ui.KeyBracketLeft)
	h.tt.Frame()
	if h.a.active != 0 || h.a.current() != first {
		t.Fatalf("Cmd+[ 后应切到第 0 个标签，实际 active=%d", h.a.active)
	}
	h.tt.Key(chromeShortcut(), ui.KeyBracketRight)
	h.tt.Frame()
	if h.a.active != 1 || h.a.current() != second {
		t.Fatalf("Cmd+] 后应切到第 1 个标签，实际 active=%d", h.a.active)
	}

	// 快捷键左移标签页（Cmd+Alt+[）：[first, second] -> [second, first]，active 变为 0
	h.tt.Key(chromeShortcut()|ui.Alt, ui.KeyBracketLeft)
	h.tt.Frame()
	if h.a.tabs[0] != second || h.a.tabs[1] != first || h.a.active != 0 {
		t.Fatalf("左移标签后顺序或激活索引错误: tabs=[%d,%d] active=%d", h.a.tabs[0].id, h.a.tabs[1].id, h.a.active)
	}

	// 快捷键右移标签页（Cmd+Alt+]）：[second, first] -> [first, second]，active 变为 1
	h.tt.Key(chromeShortcut()|ui.Alt, ui.KeyBracketRight)
	h.tt.Frame()
	if h.a.tabs[0] != first || h.a.tabs[1] != second || h.a.active != 1 {
		t.Fatalf("右移标签后顺序或激活索引错误: tabs=[%d,%d] active=%d", h.a.tabs[0].id, h.a.tabs[1].id, h.a.active)
	}

	// 右键标签页菜单“左移标签页”
	if err := h.tt.RightClick("本机"); err != nil {
		t.Fatalf("右键标签页失败: %v", err)
	}
	if err := h.chooseMenu("左移标签页"); err != nil {
		t.Fatalf("选择左移标签页失败: %v，菜单=%q", err, h.menuItems())
	}
	h.tt.Frame()
	if h.a.tabs[0] != second || h.a.tabs[1] != first || h.a.active != 0 {
		t.Fatalf("菜单左移后顺序或激活索引错误: tabs=[%d,%d] active=%d", h.a.tabs[0].id, h.a.tabs[1].id, h.a.active)
	}

	// 右键标签页菜单“右移标签页”
	if err := h.tt.RightClick("本机"); err != nil {
		t.Fatalf("右键标签页失败: %v", err)
	}
	if err := h.chooseMenu("右移标签页"); err != nil {
		t.Fatalf("选择右移标签页失败: %v，菜单=%q", err, h.menuItems())
	}
	h.tt.Frame()
	if h.a.tabs[0] != first || h.a.tabs[1] != second || h.a.active != 1 {
		t.Fatalf("菜单右移后顺序或激活索引错误: tabs=[%d,%d] active=%d", h.a.tabs[0].id, h.a.tabs[1].id, h.a.active)
	}
}

func TestCloseAllStopsTabMonitor(t *testing.T) {
	h := newHarness(t)
	tb := h.connectDev()
	stopCh := tb.monitorStop
	if stopCh == nil {
		t.Fatal("连接 SSH 主机后应自动启动服务器监控")
	}
	h.a.closeAll()
	if tb.monitorStop != nil {
		t.Fatal("closeAll 后应清空 monitorStop")
	}
	select {
	case <-stopCh:
	default:
		t.Fatal("closeAll 后应关闭监控停止通道")
	}
}

func TestTabBarConnectingIndicatorWhenTabsOpen(t *testing.T) {
	h := newHarness(t)
	h.a.openLocalTerminal()
	h.tt.Frame()
	if len(h.a.tabs) != 1 {
		t.Fatalf("应先打开 1 个标签，实际 %d", len(h.a.tabs))
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c
		}
	}()

	hostAddr, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	stallHost := hosts.Host{
		ID:      "h-stall",
		Name:    "等待握手节点",
		Address: hostAddr,
		Port:    port,
		User:    "root",
	}
	h.a.connect(stallHost, nil)
	h.tt.Frame()
	if !h.tt.HasText("等待握手节点") {
		t.Fatalf("已有标签时连接新主机，标签栏应展示连接中胶囊: %q", h.tt.Texts())
	}

	h.click("取消连接 等待握手节点")
	h.pump("取消连接", func() bool { return len(h.a.connecting) == 0 })
	h.tt.Frame()
	if h.tt.HasText("等待握手节点") {
		t.Fatalf("取消连接后连接中胶囊应消失: %q", h.tt.Texts())
	}
}

func TestTabBarNewTabButtonAndOverflowScroll(t *testing.T) {
	h := newHarness(t)
	h.tt.Resize(760, 420)
	h.tt.Frame()

	for i := 0; i < 8; i++ {
		h.click("新建标签页")
		h.tt.Frame()
	}
	if len(h.a.tabs) != 8 {
		t.Fatalf("点击 8 次新建标签页后应有 8 个标签，实际 %d", len(h.a.tabs))
	}

	newBtn, ok := h.tt.Find("新建标签页")
	if !ok {
		t.Fatal("找不到新建标签页 + 按钮")
	}
	if newBtn.X+newBtn.W > 760 {
		t.Fatalf("窄窗口大量标签下新建按钮被挤出窗口: %+v", newBtn)
	}
	searchBtn, ok := h.tt.Find("查找（" + shortcutText("F") + "）")
	if !ok {
		t.Fatal("找不到查找按钮")
	}
	if searchBtn.X+searchBtn.W > 760 {
		t.Fatalf("窄窗口大量标签下右侧查找按钮被挤出窗口: %+v", searchBtn)
	}
}

func TestPaneMoreMenuSplitReconnectAndClose(t *testing.T) {
	h := newHarness(t)
	tb := h.connectDev()

	h.click("窗格操作")
	h.tt.Frame()
	menuItems := h.menuItems()
	if slices.Contains(menuItems, "用 AI 分析终端输出") {
		t.Fatalf("窗格更多菜单不应再重复 AI 分析按钮: %q", menuItems)
	}
	if !slices.Contains(menuItems, "向右拆分") || !slices.Contains(menuItems, "重新连接会话") || !slices.Contains(menuItems, "关闭窗格") {
		t.Fatalf("窗格更多菜单缺少拆分/重连/关闭操作: %q", menuItems)
	}

	if err := h.chooseMenu("向右拆分"); err != nil {
		t.Fatalf("从窗格菜单拆分失败: %v", err)
	}
	h.pump("等待拆分完成", func() bool { return tb.root.leaves() == 2 })

	second := tb.focus
	h.click(fmt.Sprintf("窗格操作 %d", paneOrdinal(tb.root, second)))
	h.tt.Frame()
	if err := h.chooseMenu("关闭窗格"); err != nil {
		t.Fatalf("从窗格菜单关闭窗格失败: %v", err)
	}
	h.tt.Frame()
	if tb.root.leaves() != 1 {
		t.Fatalf("关闭窗格后应恢复单窗格，实际 %d", tb.root.leaves())
	}
}

// 回归：Windows / Linux 隐藏标题栏下右上角存在原生控制按钮区（bar.Right），
// 标签栏右侧的文件 / AI / 查找按钮必须为其让出安全间距，且侧栏搜索栏快捷键按钮不能换行溢出。
func TestWindowsTitleBarCaptionButtonsDoNotOverlapTabActions(t *testing.T) {
	h := newHarness(t)
	h.tt.SetTitleBar(ui.TitleBar{Height: 32, Right: 138, Bottom: 32})
	h.tt.Frame()
	h.connectDev()
	h.tt.Frame()

	safeRight := float32(1180 - 138)
	for _, label := range []string{
		locales.ViewFindShortcut(shortcutText("F")),
		locales.ViewFilesShortcut(shortcutText("J")),
		"AI Agent（" + shortcutText("I") + "）",
	} {
		box, ok := h.tt.Find(label)
		if !ok {
			t.Fatalf("找不到顶栏按钮 %q", label)
		}
		if box.X+box.W > safeRight {
			t.Fatalf("按钮 %q 与 Windows 右上角标题栏控制按钮重叠: box=%+v safeRight=%.0f", label, box, safeRight)
		}
	}

	h.click(locales.ViewFilesShortcut(shortcutText("J")))
	h.tt.Frame()
	if !h.a.filesOpen.Peek() {
		t.Fatal("避让右上角控制区后应能正常点击打开 SFTP 文件抽屉")
	}

	h.click("AI Agent（" + shortcutText("I") + "）")
	h.tt.Frame()
	if !h.a.ai.open.Peek() {
		t.Fatal("避让右上角控制区后应能正常点击打开 AI Agent 抽屉")
	}

	cmdBox, ok := h.tt.Find(locales.ViewSearchHostsAndActions())
	if !ok {
		t.Fatal("找不到侧栏命令面板触发按钮")
	}
	addBox, ok := h.tt.Find("新建")
	if !ok {
		t.Fatal("找不到侧栏新建按钮")
	}
	if cmdBox.H > 24 || cmdBox.X+cmdBox.W > addBox.X {
		t.Fatalf("侧栏搜索栏快捷键按钮异常换行或溢出到新建按钮: cmd=%+v add=%+v", cmdBox, addBox)
	}
}

func assertPaneTreeInvariants(t *testing.T, root *pane) {
	t.Helper()
	leaves := root.leafList()
	splits := root.splitList()
	if root.leaves() != len(leaves) {
		t.Fatalf("叶子计数不一致: leaves()=%d leafList()=%d", root.leaves(), len(leaves))
	}
	if len(splits) != len(leaves)-1 {
		t.Fatalf("内部拆分节点数应为叶子数-1: splits=%d leaves=%d", len(splits), len(leaves))
	}
}

// 回归：终端聚焦与非终端聚焦下按拆分快捷键均只能触发一次，不能因 OnKey 与 ui.Shortcut 叠发生成多余窗格。
func TestSplitShortcutSingleTriggerWithTerminalFocused(t *testing.T) {
	h := newHarness(t)
	tb := h.connectDev()
	tb.focus.termEl.Focus()
	h.tt.Frame()

	h.tt.Key(chromeShortcut(), ui.KeyD)
	h.pump("终端聚焦时首次拆分", func() bool { return !tb.splitting && tb.root.leaves() >= 2 })
	settle := time.Now().Add(300 * time.Millisecond)
	h.pump("等待稳定", func() bool { return time.Now().After(settle) })
	if n := tb.root.leaves(); n != 2 {
		t.Fatalf("终端聚焦按一次拆分键得到 %d 个窗格，期望 2", n)
	}
	assertPaneTreeInvariants(t, tb.root)

	// 焦点切到侧栏过滤框（非终端）再按一次拆分键。
	if err := h.tt.Click("过滤主机"); err != nil {
		t.Fatalf("点击侧栏过滤框失败: %v", err)
	}
	h.tt.Frame()
	h.tt.Key(chromeShortcut(), ui.KeyD)
	h.pump("非终端聚焦时第二次拆分", func() bool { return !tb.splitting && tb.root.leaves() >= 3 })
	settle = time.Now().Add(300 * time.Millisecond)
	h.pump("等待二次稳定", func() bool { return time.Now().After(settle) })
	if n := tb.root.leaves(); n != 3 {
		t.Fatalf("非终端聚焦按一次拆分键得到 %d 个窗格，期望 3", n)
	}
	assertPaneTreeInvariants(t, tb.root)
}

// 回归：异步打开新 shell 期间切换焦点仍拆分发起时的目标窗格；若期间进入重连态则安全中止且不残留 splitting。
func TestSplitPreservesTargetAndAbortsOnReconnect(t *testing.T) {
	h := newHarness(t)
	tb := h.connectDev()
	first := tb.focus
	h.a.split(tb, false)
	h.pump("先拆成两个窗格", func() bool { return !tb.splitting && tb.root.leaves() == 2 })
	second := tb.focus
	if second == first {
		t.Fatal("第一次拆分后焦点应移动到新窗格")
	}
	assertPaneTreeInvariants(t, tb.root)

	// 场景 1：焦点在 first 时发起拆分，在后台 post 回调执行前把焦点切到 second；新窗格仍应挂在 first 旁。
	tb.setFocus(first)
	h.tt.Frame()
	h.a.split(tb, true)
	tb.setFocus(second)
	h.pump("等待异步拆分完成", func() bool { return !tb.splitting })
	if tb.root.leaves() != 3 {
		t.Fatalf("拆分后状态异常: splitting=%v leaves=%d", tb.splitting, tb.root.leaves())
	}
	assertPaneTreeInvariants(t, tb.root)
	// 验证发起目标 first 与新叶子在同一个 vertical 拆分节点下。
	foundPair := false
	for _, sp := range tb.root.splitList() {
		if sp.vertical && sp.first == first && sp.second == tb.focus {
			foundPair = true
			break
		}
	}
	if !foundPair {
		t.Fatal("异步拆分回调期间切换焦点后，新窗格未挂在发起时的目标窗格旁")
	}

	// 场景 2：异步打开 shell 期间进入重连态，回调必须中止并清理 splitting。
	h.a.split(tb, false)
	tb.reconnecting = true
	tb.reconnectingSig.Set(true)
	h.pump("等待重连态拆分回调中止", func() bool { return !tb.splitting })
	tb.reconnecting = false
	tb.reconnectingSig.Set(false)
	h.tt.Frame()
	if tb.splitting || tb.root.leaves() != 3 {
		t.Fatalf("重连态下拆分未中止或残留标志: splitting=%v leaves=%d", tb.splitting, tb.root.leaves())
	}
	assertPaneTreeInvariants(t, tb.root)
}
