package main

import (
	"strings"
	"testing"

	"serval/core/engine"
)

func TestCmdHistoryCapturePersistInsertAndWipe(t *testing.T) {
	h := newHarness(t)
	tb := h.connectDev()

	// 捕获时自动脱敏并过滤空格开头命令。
	h.a.recordCommandHistory(" secret-ignore", tb.host.ID, tb.host.Name, "terminal")
	h.a.recordCommandHistory("curl -H 'Authorization: Bearer mytopsecretvalue' https://example.com", tb.host.ID, tb.host.Name, "snippet")
	h.a.recordCommandHistory("systemctl status nginx", tb.host.ID, tb.host.Name, "terminal")
	h.a.flushCmdHistoryNow()

	if len(h.a.cmdHistory) != 2 {
		t.Fatalf("期望 2 条历史记录，实际 %d", len(h.a.cmdHistory))
	}
	if strings.Contains(h.a.cmdHistory[1].Command, "mytopsecretvalue") {
		t.Fatalf("历史命令未脱敏: %q", h.a.cmdHistory[1].Command)
	}

	// reload 从保险库恢复。
	h.a.cmdHistory = nil
	h.a.reload()
	if len(h.a.cmdHistory) != 2 {
		t.Fatalf("reload 后期望恢复 2 条历史，实际 %d", len(h.a.cmdHistory))
	}

	// 打开面板、筛选与一键存为代码片段。
	h.a.openCmdHistory()
	h.tt.Frame()
	if !h.tt.HasText("systemctl status nginx") {
		t.Fatal("历史面板应显示记录命令")
	}
	h.a.cmdHistoryPanel.query.Set("nginx")
	h.tt.Frame()
	if h.tt.HasText("curl -H") {
		t.Fatal("筛选 nginx 后不应显示 curl 命令")
	}
	h.a.cmdHistoryPanel.reset()
	h.a.openSnippetAddWithBody("systemctl status nginx")
	h.tt.Frame()
	if !h.a.snippetPanel.open.Peek() || !h.a.snippetPanel.editing.Peek() || h.a.snippetPanel.body.Peek() != "systemctl status nginx" {
		t.Fatal("一键存为片段应打开片段编辑页并预填命令")
	}
	h.a.snippetPanel.reset()

	// 只读锁定时插入被拦截。
	tb.focus.setReadOnly(true)
	h.a.insertCmdHistoryEntry(h.a.cmdHistory[0])
	tb.focus.setReadOnly(false)

	// 删除单条与清空全部。
	delID := h.a.cmdHistory[0].ID
	h.a.deleteCmdHistoryEntry(delID)
	if len(h.a.cmdHistory) != 1 {
		t.Fatalf("删除单条后期望剩余 1 条，实际 %d", len(h.a.cmdHistory))
	}
	h.a.clearAllCmdHistory()
	if len(h.a.cmdHistory) != 0 {
		t.Fatal("清空后历史应为空")
	}

	// 验证 2 秒防抖期内 lockVault 仍先加密落盘再清空内存，解锁 reload 后可恢复。
	h.a.recordCommandHistory("ls /中文目录/这是一个非常长的路径用于校验按字符截断不会损坏UTF8字符集", tb.host.ID, tb.host.Name, "terminal")
	h.a.recordCommandHistory("pwd", "local", "local", "terminal")
	h.a.cmdHistoryPanel.scopeIdx.Set(1)
	if got := h.a.filteredCmdHistory(false); len(got) != 1 || got[0].HostID != tb.host.ID {
		t.Fatalf("远程标签下当前主机作用域应只返回该主机命令: got=%+v", got)
	}
	h.a.openLocalTerminal()
	h.tt.Frame()
	if got := h.a.filteredCmdHistory(false); len(got) != 1 || got[0].Command != "pwd" {
		t.Fatalf("本机标签下当前主机作用域应只返回本机命令: got=%+v", got)
	}
	h.a.lockVault()
	if len(h.a.cmdHistory) != 0 {
		t.Fatal("lockVault 后应清空内存中的命令历史")
	}
	if got := h.a.filteredCmdHistory(false); len(got) != 0 {
		t.Fatalf("无打开标签时当前主机作用域应返回空: got=%+v", got)
	}
	if err := h.a.vault.Unlock(masterPassword); err != nil {
		t.Fatal(err)
	}
	h.a.reload()
	if len(h.a.cmdHistory) != 2 {
		t.Fatalf("防抖期内 lockVault 应先落盘，重新解锁 reload 后期望 2 条，实际 %d", len(h.a.cmdHistory))
	}

	// 行缓冲区转义序列与退格测试。
	p := &pane{}
	out := p.feedCmdInput([]byte("lss\x7f\x1b[A\x1b[B -la\r"))
	if len(out) != 1 || out[0] != "ls -la" {
		t.Fatalf("feedCmdInput = %q, want [\"ls -la\"]", out)
	}
	if got := p.feedCmdInput([]byte("rm -rf /\x03whoami\n")); len(got) != 1 || got[0] != "whoami" {
		t.Fatalf("Ctrl+C should reset line buffer, got %q", got)
	}
	var _ = engine.MaxCommandHistory
}
