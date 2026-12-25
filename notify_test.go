package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
)

func TestExtractLastCommandOutput(t *testing.T) {
	before := "$ echo hello\nhello\n$ "
	startLines := len(splitTerminalLines(before))
	anchor := splitTerminalLines(before)[startLines-1]
	after := before + "ls\nfile1.txt\nfile2.txt\n$ "
	got := extractLastCommandOutput(startLines, anchor, after)
	want := "file1.txt\nfile2.txt"
	if got != want {
		t.Fatalf("extractLastCommandOutput = %q, want %q", got, want)
	}

	// 锚点偏移（模拟滚动缓冲裁剪掉顶部旧行）。
	trimmed := "$ ls\nalpha\nbeta\n$ "
	if got := extractLastCommandOutput(100, "$ ", trimmed); got != "" {
		// startLines > len(lines) 且锚点匹配最后一个 "$ " 之后无输出。
		t.Fatalf("expected empty after trailing prompt anchor, got %q", got)
	}
	trimmed2 := "old\n$ echo old\nprev\n$ deploy\nstep 1\nstep 2\n$ "
	if got := extractLastCommandOutput(99, "$ deploy", trimmed2); got != "step 1\nstep 2" {
		t.Fatalf("anchor resync = %q, want %q", got, "step 1\nstep 2")
	}
}

func TestNextPromptTarget(t *testing.T) {
	rows := []int{0, 12, 30, 48}
	if got, ok := nextPromptTarget(rows, 30, -1); !ok || got != 12 {
		t.Fatalf("prev from 30 = (%d, %v), want (12, true)", got, ok)
	}
	if got, ok := nextPromptTarget(rows, 0, -1); ok {
		t.Fatalf("prev from 0 should fail, got (%d, true)", got)
	}
	if got, ok := nextPromptTarget(rows, 12, 1); !ok || got != 30 {
		t.Fatalf("next from 12 = (%d, %v), want (30, true)", got, ok)
	}
	if got, ok := nextPromptTarget(rows, 48, 1); ok {
		t.Fatalf("next from 48 should fail, got (%d, true)", got)
	}
}

func TestLongCommandNotificationAndClickSwitch(t *testing.T) {
	h := newHarness(t)
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	h.a.nowFn = func() time.Time { return now }
	active := true
	h.a.windowActive = func() bool { return active }
	var sent []desktopNotification
	h.a.sendNotification = func(n desktopNotification) error {
		sent = append(sent, n)
		return nil
	}
	focused := false
	h.a.focusWindow = func() { focused = true }

	tb := h.connectDev()
	h.a.openLocalTerminal()
	h.tt.Frame()
	if len(h.a.tabs) != 2 || h.a.current() == tb {
		t.Fatalf("预期当前已切到第二个本地标签，tabs=%d", len(h.a.tabs))
	}

	p := tb.focus
	// 窗口激活且当前在前台时，即使耗时超过阈值也不应发送通知。
	h.a.onPaneShellStatus(tb, p, terminal.ShellStatus{Phase: terminal.ShellRunning})
	now = now.Add(15 * time.Second)
	h.tt.Frame()
	h.a.onPaneShellStatus(tb, p, terminal.ShellStatus{Phase: terminal.ShellIdle, ExitCode: 0, HasExitCode: true})
	h.tt.Frame()
	// tb 是后台标签，所以应该已经触发通知和未读角标。
	if len(sent) != 1 || sent[0].ID == "" || !strings.Contains(sent[0].Title, "dev") {
		t.Fatalf("后台标签长命令完成应发送通知，sent=%+v", sent)
	}
	if tb.unreadBadge.Peek() != "ok" {
		t.Fatalf("后台标签成功完成应显示 ok 角标，got=%q", tb.unreadBadge.Peek())
	}

	// 失焦后失败命令通知并标红。
	active = false
	h.a.onPaneShellStatus(tb, p, terminal.ShellStatus{Phase: terminal.ShellRunning})
	now = now.Add(12 * time.Second)
	h.tt.Frame()
	h.a.onPaneShellStatus(tb, p, terminal.ShellStatus{Phase: terminal.ShellIdle, ExitCode: 2, HasExitCode: true})
	h.tt.Frame()
	if len(sent) != 2 || tb.unreadBadge.Peek() != "err" || !strings.Contains(sent[1].Body, "2") {
		t.Fatalf("失败命令应发错误通知并标 err，sent=%+v badge=%q", sent, tb.unreadBadge.Peek())
	}

	// 耗时不足阈值不发通知。
	h.a.onPaneShellStatus(tb, p, terminal.ShellStatus{Phase: terminal.ShellRunning})
	now = now.Add(2 * time.Second)
	h.tt.Frame()
	h.a.onPaneShellStatus(tb, p, terminal.ShellStatus{Phase: terminal.ShellIdle, ExitCode: 0, HasExitCode: true})
	h.tt.Frame()
	if len(sent) != 2 {
		t.Fatalf("短命令不应发送通知，sent=%+v", sent)
	}

	// 点击通知切回目标标签、聚焦窗口并清空未读角标。
	h.a.handleNotificationClick(sent[1].ID)
	h.tt.Frame()
	if !focused || h.a.current() != tb || tb.unreadBadge.Peek() != "" {
		t.Fatalf("点击通知应切回并清空角标: focused=%v cur=%v badge=%q", focused, h.a.current() == tb, tb.unreadBadge.Peek())
	}

	// AI 待审批通知（须先脱敏敏感令牌）与点击展开 AI 面板。
	active = false
	cleared := 0
	h.a.clearNotifications = func() { cleared++ }
	h.a.notifyAIApproval(tb.id, "curl -H 'Authorization: Bearer sk-secret-token-12345' https://example.com")
	if len(sent) != 3 || !strings.HasSuffix(sent[2].ID, ":ai") {
		t.Fatalf("AI 待审批应发送通知，sent=%+v", sent)
	}
	if strings.Contains(sent[2].Body, "sk-secret-token-12345") {
		t.Fatalf("AI 待审批通知正文泄露了敏感令牌: %q", sent[2].Body)
	}
	h.a.ai.open.Set(false)
	h.a.handleNotificationAction(sent[2].ID, "review")
	h.tt.Frame()
	if !h.a.ai.open.Peek() {
		t.Fatal("点击 AI 审批通知动作应展开 AI 面板")
	}

	// BEL 响铃冷却保护。
	active = false
	h.a.onPaneBell(tb, p)
	h.a.onPaneBell(tb, p)
	if len(sent) != 4 {
		t.Fatalf("冷却期内响铃只应发送一次通知，sent=%d", len(sent))
	}
	now = now.Add(4 * time.Second)
	h.a.onPaneBell(tb, p)
	if len(sent) != 5 {
		t.Fatalf("超过冷却期后响铃应再次发送通知，sent=%d", len(sent))
	}

	// 锁库时必须清理已投递的系统通知。
	h.a.lockVault()
	if cleared != 1 {
		t.Fatalf("lockVault 后应调用 clearNotifications，实际 %d", cleared)
	}
}

func TestRecordPromptRowsAndCopyLastOutput(t *testing.T) {
	h := newHarness(t)
	tb := h.connectDev()
	p := tb.focus
	p.recordPromptRow(0)
	p.recordPromptRow(0)
	p.recordPromptRow(5)
	p.recordPromptRow(18)
	if !slices.Equal(p.promptRows, []int{0, 5, 18}) {
		t.Fatalf("promptRows = %v, want [0 5 18]", p.promptRows)
	}
	// 清屏重置后行号回退，旧标记被丢弃。
	p.recordPromptRow(2)
	if !slices.Equal(p.promptRows, []int{2}) {
		t.Fatalf("promptRows after reset = %v, want [2]", p.promptRows)
	}

	p.lastCmdOutput = "line-a\nline-b"
	p.hasLastCmdOutput = true
	h.a.copyLastCommandOutput(tb)
	h.tt.Frame()
	if got := h.tt.Clipboard(); got != "line-a\nline-b" {
		t.Fatalf("剪贴板内容 = %q, want %q", got, "line-a\nline-b")
	}
}
