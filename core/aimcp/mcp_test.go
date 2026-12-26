package aimcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMCPServerAuthListCallAndClose(t *testing.T) {
	tools := []ToolSpec{
		{
			Name:        "ping_host",
			Description: "test tool",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"msg":{"type":"string"}}}`),
		},
	}
	srv := NewServer("secret-token-123", tools, func(_ context.Context, name string, args json.RawMessage) (string, bool) {
		return "handled:" + name + ":" + strings.TrimSpace(string(args)), false
	})
	addr, err := srv.Start(0)
	if err != nil {
		t.Fatalf("start mcp server: %v", err)
	}
	defer srv.Close()

	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("expected loopback bind, got %q", addr)
	}

	// 1. 无效或缺失 Token 必须返回 401
	req, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("unauth request failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", resp.StatusCode)
	}

	// 2. 合法 Token 通过 Client 拉取 tools/list 与 tools/call
	cfg := ServerConfig{
		ID:      "local",
		Name:    "serval",
		Kind:    "http",
		URL:     "http://" + addr + "/mcp",
		Headers: map[string]string{"Authorization": "Bearer secret-token-123"},
		Enabled: true,
	}
	listed, err := ListTools(context.Background(), cfg)
	if err != nil || len(listed) != 1 || listed[0].Name != "ping_host" {
		t.Fatalf("unexpected tools/list: %+v err=%v", listed, err)
	}

	out, isErr := CallTool(context.Background(), cfg, "ping_host", json.RawMessage(`{"msg":"ok"}`))
	if isErr || out != `handled:ping_host:{"msg":"ok"}` {
		t.Fatalf("unexpected tools/call: isErr=%v out=%q", isErr, out)
	}
}

func TestMCPProtocolNegotiationAndStructuredContent(t *testing.T) {
	srv := NewServer("tok", nil, func(_ context.Context, name string, _ json.RawMessage) (string, bool) {
		switch name {
		case "json_tool":
			return `{"ok":true,"n":3}`, false
		case "array_tool":
			// hosts_list / sessions_list / forward_list 等列表类工具返回顶层 JSON 数组，
			// structuredContent 必须是对象（部分客户端按 record 校验、数组会被整条拒绝），
			// 服务端应把数组包进 {"items": [...]}，同时保留原始文本不变。
			return `[{"id":1},{"id":2}]`, false
		}
		return "plain text", false
	})
	srv.Version = "9.9.9"
	addr, err := srv.Start(0)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer srv.Close()

	post := func(body string) map[string]any {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/mcp", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer tok")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("post: %v", err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return out
	}

	init := post(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	result, _ := init["result"].(map[string]any)
	if result == nil || result["protocolVersion"] != "2025-06-18" {
		t.Fatalf("应回显客户端支持的协议版本，got %v", init)
	}
	if si, _ := result["serverInfo"].(map[string]any); si == nil || si["version"] != "9.9.9" {
		t.Fatalf("serverInfo.version 应使用配置的版本，got %v", result["serverInfo"])
	}

	call := post(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"json_tool","arguments":{}}}`)
	cres, _ := call["result"].(map[string]any)
	sc, _ := cres["structuredContent"].(map[string]any)
	if sc == nil || sc["ok"] != true {
		t.Fatalf("JSON 文本结果应同步 structuredContent，got %v", cres)
	}

	call2 := post(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"plain_tool","arguments":{}}}`)
	cres2, _ := call2["result"].(map[string]any)
	if _, has := cres2["structuredContent"]; has {
		t.Fatalf("纯文本结果不应填 structuredContent，got %v", cres2)
	}

	call3 := post(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"array_tool","arguments":{}}}`)
	cres3, _ := call3["result"].(map[string]any)
	sc3, isObj := cres3["structuredContent"].(map[string]any)
	if !isObj {
		t.Fatalf("数组结果的 structuredContent 必须是 JSON 对象（被包进 items），got %T %v", cres3["structuredContent"], cres3["structuredContent"])
	}
	items, _ := sc3["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("structuredContent.items 应有 2 项，got %v", sc3)
	}
	// 原始文本内容保持顶层数组不变，兼容按文本解析的客户端。
	content3, _ := cres3["content"].([]any)
	text3, _ := content3[0].(map[string]any)["text"].(string)
	var arr []any
	if err := json.Unmarshal([]byte(strings.TrimSpace(text3)), &arr); err != nil || len(arr) != 2 {
		t.Fatalf("文本内容应保持原始 JSON 数组，got %q err=%v", text3, err)
	}
}

func TestMCPHTTPRejectsUnsafeURLAndRedirect(t *testing.T) {
	if _, err := ListTools(context.Background(), ServerConfig{Kind: "http", URL: "file:///etc/passwd", Enabled: true}); err == nil {
		t.Fatal("应拒绝非 http/https 协议")
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("不应跨主机跟随重定向（可能泄漏认证头）")
		w.WriteHeader(http.StatusOK)
	}))
	defer other.Close()
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer src.Close()
	_, err := ListTools(context.Background(), ServerConfig{
		Kind:    "http",
		URL:     src.URL,
		Headers: map[string]string{"Authorization": "Bearer top-secret"},
		Enabled: true,
	})
	if err == nil {
		t.Fatal("应拒绝跨主机重定向")
	}
}
