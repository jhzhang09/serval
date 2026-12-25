package main

import (
	"slices"
	"strings"
	"testing"

	"serval/core/engine"
	"serval/core/hosts"
)

func TestMonitorDetailTabsAndQuickForward(t *testing.T) {
	h := newHarness(t)
	tb := h.connectDev()
	h.a.openMonitorDetail(tb)
	h.pump("等待进程列表加载", func() bool { return h.a.monitorDetail.open.Peek() && !h.a.monitorDetail.loading.Peek() })
	if !h.a.hasModalOpenPeek() {
		t.Fatal("监控详情打开时 hasModalOpenPeek 应为 true")
	}
	if len(h.a.monitorDetail.procs.Peek()) == 0 {
		t.Fatal("本机 devsshd 上应该能采到至少一条进程")
	}

	// 终止进程二次确认弹窗状态与模态判定。
	req := killProcRequest{pid: 99999, cmd: "sleep 10", signal: "TERM"}
	h.a.monitorDetail.killAsk.Set(&req)
	h.tt.Frame()
	if !h.a.hasModalOpenPeek() {
		t.Fatal("终止确认框打开时 hasModalOpenPeek 应为 true")
	}
	h.a.monitorDetail.killAsk.Set(nil)

	// 切换到监听端口页并创建一键本地转发。
	h.a.monitorDetail.tab.Set(monitorTabPorts)
	h.a.refreshMonitorDetail()
	h.pump("等待监听端口加载", func() bool { return !h.a.monitorDetail.loading.Peek() })

	lp := engine.ListenPort{LocalAddr: "0.0.0.0", Port: 19443, Process: "demo", PID: 123}
	h.a.createQuickLocalForward(tb, lp)
	h.tt.Frame()
	idx := slices.IndexFunc(h.a.forwards, func(f hosts.Forward) bool { return f.TargetPort == 19443 && f.Kind == hosts.ForwardLocal })
	if idx < 0 {
		t.Fatalf("应已创建本地转发规则: forwards=%+v", h.a.forwards)
	}
	if h.a.forwards[idx].TargetHost != "127.0.0.1" {
		t.Fatalf("0.0.0.0 应归一化为 127.0.0.1，got=%q", h.a.forwards[idx].TargetHost)
	}

	// 注入非法 Systemd 单元名应被拒绝。
	h.a.monitorDetail.tab.Set(monitorTabServices)
	h.a.openServiceJournal("nginx;id")
	if !strings.Contains(h.a.monitorDetail.err.Peek(), "无效") {
		t.Fatalf("非法单元名应报错，got=%q", h.a.monitorDetail.err.Peek())
	}

	h.a.monitorDetail.reset()
	h.tt.Frame()
}
