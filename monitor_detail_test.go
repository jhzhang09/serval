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

func TestMonitorTableSortAndFilter(t *testing.T) {
	h := newHarness(t)
	tab := h.connectDev()
	m := &h.a.monitorDetail
	m.targetTab = tab
	m.procs.Set([]engine.ProcessInfo{{PID: 12, User: "svc", Command: "large-memory", CPUPct: 2, MemPct: 11}, {PID: 101, User: "root", Command: "cpu-worker", CPUPct: 10, MemPct: 2}})
	m.open.Set(true)
	h.tt.Frame()
	before := func(first, second string) {
		t.Helper()
		h.tt.Frame()
		a, ok := h.tt.Find(first)
		b, found := h.tt.Find(second)
		if !ok || !found || a.Y >= b.Y {
			t.Fatalf("顺序错误 %s %s: %v %v", first, second, a, b)
		}
	}
	before("cpu-worker", "large-memory")
	h.click("内存")
	before("large-memory", "cpu-worker")
	h.click("内存 ↓")
	before("cpu-worker", "large-memory")
	h.click("PID")
	before("large-memory", "cpu-worker")
	m.filter.Set("ROOT")
	h.tt.Frame()
	if h.tt.HasText("large-memory") || !h.tt.HasText("1/2") {
		t.Fatal("筛选或计数错误")
	}
	m.filter.Set("missing")
	h.tt.Frame()
	if !h.tt.HasText("未找到匹配项，请调整筛选条件") {
		t.Fatal("没有空结果提示")
	}
	m.filter.Set("")
	m.ports.Set([]engine.ListenPort{{LocalAddr: "::1", Port: 1024, Process: "cache", PID: 42}, {LocalAddr: "127.0.0.1", Port: 80, Process: "web", PID: 55}})
	m.tab.Set(monitorTabPorts)
	before("web", "cache")
	h.click("端口 ↑")
	before("cache", "web")
	m.filter.Set("42")
	h.tt.Frame()
	if !h.tt.HasText("cache") || h.tt.HasText("web") {
		t.Fatal("端口 PID 筛选失败")
	}
	m.filter.Set("")
	m.services.Set([]engine.ServiceUnit{{Name: "z.service", Active: "failed", Sub: "failed"}, {Name: "a.service", Active: "active", Sub: "running"}})
	m.tab.Set(monitorTabServices)
	h.tt.Frame()
	h.click("服务名称")
	before("a.service", "z.service")
	m.reset()
}

func TestMonitorForwardMatchesAddressAndSession(t *testing.T) {
	a := newApp()
	tab := &tab{id: 3, host: hosts.Host{ID: "dev"}}
	a.forwards = []hosts.Forward{{ID: "f", Kind: hosts.ForwardLocal, HostID: "dev", TargetPort: 8080, TargetHost: "127.0.0.1"}}
	a.tunnels["f"] = &liveTunnel{tabID: tab.id}
	lp := engine.ListenPort{LocalAddr: "0.0.0.0", Port: 8080}
	if _, _, ok := a.findActiveLocalForward(tab, lp); !ok {
		t.Fatal("未匹配回环目标")
	}
	lp.LocalAddr = "10.0.0.1"
	if _, _, ok := a.findActiveLocalForward(tab, lp); ok {
		t.Fatal("错误复用其他监听地址")
	}
	lp.LocalAddr = "127.0.0.1"
	tab.id++
	if _, _, ok := a.findActiveLocalForward(tab, lp); ok {
		t.Fatal("错误复用其他会话")
	}
}
