package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	"serval/locales"

	"github.com/egoist/mygo/ui"
)

func TestLocalTerminalOnTextReadOnlyBlocksInput(t *testing.T) {
	h := newHarness(t)
	h.a.openLocalTerminal()
	h.tt.Frame()
	if len(h.a.tabs) != 1 || h.a.tabs[0].focus == nil || h.a.tabs[0].focus.term == nil {
		t.Fatalf("未能创建本地终端标签: tabs=%d", len(h.a.tabs))
	}
	tb := h.a.tabs[0]
	p := tb.focus

	// 等待本机 shell 就绪并确保终端持有焦点。
	p.term.Send([]byte("echo local-ready-ro\n"))
	h.pump("等待本机终端就绪", func() bool {
		return strings.Contains(p.term.Text(), "local-ready-ro")
	})

	// 开启只读锁定后，经 OnText 到达的输入法/纯文本输入应被拦截，不能写入本机 shell。
	h.a.togglePaneReadOnly(tb, p)
	h.tt.Frame()
	if !h.a.isPaneReadOnly(p) {
		t.Fatal("本机终端应处于只读锁定状态")
	}

	h.tt.Type("echo blocked_ime_text")
	h.tt.Key(0, ui.KeyEnter)
	h.tt.Frame()
	settle := time.Now().Add(350 * time.Millisecond)
	h.pump("等待确认只读文本未写入本机终端", func() bool {
		return time.Now().After(settle) || strings.Contains(p.term.Text(), "blocked_ime_text")
	})
	if strings.Contains(p.term.Text(), "blocked_ime_text") {
		t.Fatalf("只读锁定时 OnText 输入不应到达本机 shell: %q", p.term.Text())
	}

	// 解除只读锁定后，经 OnText 到达的文本应正常写入本机 shell。
	h.a.togglePaneReadOnly(tb, p)
	h.tt.Frame()
	h.tt.Type("echo allowed_ime_text")
	h.tt.Key(0, ui.KeyEnter)
	h.pump("解除只读后文本应写入本机终端", func() bool {
		return strings.Contains(p.term.Text(), "allowed_ime_text")
	})
}

func TestLocalTerminalOnTextBroadcastMirrorsIME(t *testing.T) {
	h := newHarness(t)
	remoteTab := h.connectDev()
	remotePane := remoteTab.focus

	h.a.openLocalTerminal()
	h.tt.Frame()
	if len(h.a.tabs) != 2 {
		t.Fatalf("应存在远程与本地两个标签，got=%d", len(h.a.tabs))
	}
	localTab := h.a.tabs[1]
	localPane := localTab.focus

	localPane.term.Send([]byte("echo local-bcast-ready\n"))
	h.pump("等待本机终端就绪", func() bool {
		return strings.Contains(localPane.term.Text(), "local-bcast-ready")
	})

	// 将本机终端设为当前焦点与广播源，并把远程窗格加入广播组。
	h.a.toggleBroadcast()
	h.a.addBroadcast(remotePane)
	h.tt.Frame()
	if h.a.broadcastSource.Load() != int64(localPane.id) {
		t.Fatalf("广播源应为本地窗格 %d，got=%d", localPane.id, h.a.broadcastSource.Load())
	}

	// 使用 tt.Type 发送不经过 OnKey 的输入法/纯文本（含中文），再按回车执行。
	h.tt.Type("echo 你好广播-beta20")
	h.tt.Key(0, ui.KeyEnter)
	h.pump("本机与远程窗格均应收到输入法广播文本", func() bool {
		return strings.Contains(localPane.term.Text(), "你好广播-beta20") &&
			strings.Contains(remotePane.term.Text(), "你好广播-beta20")
	})
	if n := strings.Count(remotePane.term.Text(), "你好广播-beta20"); n > 4 {
		t.Fatalf("远程窗格不应重复收到同一输入法广播，count=%d", n)
	}
}

func TestPopoverMenuDrivenByTesterMenu(t *testing.T) {
	h := newHarness(t)
	h.tt.Frame()

	// 点击侧栏“新建”弹出菜单按钮，使用 beta.20 的 Tester.Menu / ChooseMenuItem / CloseMenu 驱动自绘菜单。
	h.click(locales.ViewNewMenu())
	h.tt.Frame()
	items := h.tt.Menu()
	if !slices.Contains(items, locales.AddHost()) || !slices.Contains(items, locales.LocalTerminal()) {
		t.Fatalf("自绘弹出菜单项不完整: %v", items)
	}

	// 测试 CloseMenu 关闭自绘菜单。
	h.tt.CloseMenu()
	if got := h.tt.Menu(); len(got) != 0 {
		t.Fatalf("CloseMenu 后自绘菜单应已关闭，got=%v", got)
	}

	// 重新打开并选择“添加主机”，确认弹窗正确打开。
	h.click(locales.ViewNewMenu())
	h.tt.Frame()
	if err := h.tt.ChooseMenuItem(locales.AddHost()); err != nil {
		t.Fatalf("ChooseMenuItem 选择添加主机失败: %v", err)
	}
	h.tt.Frame()
	if !h.a.form.open.Peek() {
		t.Fatal("从自绘弹出菜单选择添加主机后，主机表单弹窗应打开")
	}
}
