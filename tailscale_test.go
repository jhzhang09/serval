package main

import (
	"context"
	"testing"

	"serval/core/engine"
	"serval/locales"
)

func TestTailscaleDiscoverFilterSaveAndErrors(t *testing.T) {
	h := newHarness(t)
	h.a.runTailscaleStatus = func(context.Context) ([]byte, error) {
		return []byte(`{
			"BackendState": "Running",
			"Self": {"ID": "self-id", "HostName": "laptop", "TailscaleIPs": ["100.64.0.1"], "OS": "macOS", "Online": true},
			"Peer": {
				"p1": {"ID": "p1", "HostName": "prod-api", "DNSName": "prod-api.ts.net.", "TailscaleIPs": ["100.64.0.10"], "OS": "linux", "Online": true},
				"p2": {"ID": "p2", "HostName": "sleepy-nas", "DNSName": "sleepy-nas.ts.net.", "TailscaleIPs": ["100.64.0.11"], "OS": "linux", "Online": false}
			}
		}`), nil
	}

	h.a.openTailscale()
	h.pump("等待 Tailscale 节点加载", func() bool { return h.a.tailscale.open.Peek() && !h.a.tailscale.loading.Peek() })
	if !h.tt.HasText("prod-api") {
		t.Fatal("应展示在线节点 prod-api")
	}
	if h.tt.HasText("sleepy-nas") {
		t.Fatal("默认仅在线时不应展示离线节点 sleepy-nas")
	}

	// 取消“仅显示在线”后可见离线节点。
	h.a.tailscale.onlineOnly.Set(false)
	h.tt.Frame()
	if !h.tt.HasText("sleepy-nas") {
		t.Fatal("关闭仅在线筛选后应展示 sleepy-nas")
	}

	// 搜索过滤。
	h.a.tailscale.filter.Set("api")
	h.tt.Frame()
	if !h.tt.HasText("prod-api") || h.tt.HasText("sleepy-nas") {
		t.Fatal("过滤关键词 api 应仅保留 prod-api")
	}

	// 保存为主机应预填 Tailscale 分组与地址。
	h.a.tailscale.username.Set("ops")
	h.tt.Frame()
	h.click(locales.TailscaleSaveHost())
	h.tt.Frame()
	if !h.a.form.open.Peek() {
		t.Fatal("点击保存为主机应打开主机编辑表单")
	}
	if h.a.form.address.Peek() != "100.64.0.10" || h.a.form.user.Peek() != "ops" || h.a.form.group.Peek() != "Tailscale" {
		t.Fatalf("预填主机信息不正确: addr=%q user=%q group=%q", h.a.form.address.Peek(), h.a.form.user.Peek(), h.a.form.group.Peek())
	}
	h.a.form.reset()
	h.tt.Frame()

	// 未安装错误提示。
	h.a.runTailscaleStatus = func(context.Context) ([]byte, error) {
		return nil, engine.ErrTailscaleNotInstalled
	}
	h.a.openTailscale()
	h.pump("等待未安装错误", func() bool { return !h.a.tailscale.loading.Peek() })
	if h.a.tailscale.err.Peek() != locales.TailscaleNotInstalled() {
		t.Fatalf("未安装错误文案不符: %q", h.a.tailscale.err.Peek())
	}

	// 未运行错误提示。
	h.a.runTailscaleStatus = func(context.Context) ([]byte, error) {
		return nil, engine.ErrTailscaleNotRunning
	}
	h.a.refreshTailscale()
	h.pump("等待未运行错误", func() bool { return !h.a.tailscale.loading.Peek() })
	if h.a.tailscale.err.Peek() != locales.TailscaleNotRunning() {
		t.Fatalf("未运行错误文案不符: %q", h.a.tailscale.err.Peek())
	}
	h.a.tailscale.reset()
}
