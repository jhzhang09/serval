package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"serval/core/aimcp"
	"serval/core/hosts"
)

// runMCPHandlerAsync 在 goroutine 中调用 handler 并泵主循环，直到结果返回（runMainSync 依赖 post 队列）。
func runMCPHandlerAsync(t *testing.T, h *harness, fn func() (string, bool)) (string, bool) {
	t.Helper()
	type res struct {
		out   string
		isErr bool
	}
	ch := make(chan res, 1)
	go func() {
		o, e := fn()
		ch <- res{o, e}
	}()
	var got res
	var ready bool
	h.pump("MCP handler 返回", func() bool {
		// 自动应答审批：代替人工点击确认卡片，让 handler 在测试内完成闭环。
		sessions := []*aiPanel{&h.a.ai}
		for _, sess := range h.a.aiSessions {
			if sess != nil {
				sessions = append(sessions, sess)
			}
		}
		for _, sess := range sessions {
			if sess.pendingApproval != nil {
				select {
				case sess.pendingApproval.answer <- aiApprovalDecision{approved: true}:
				default:
				}
			}
		}
		if !ready {
			select {
			case r := <-ch:
				got = r
				ready = true
			default:
			}
		}
		return ready
	})
	return got.out, got.isErr
}

func TestMCPHostsListHandler(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, isErr := runMCPHandlerAsync(t, h, func() (string, bool) {
		return h.a.handleMCPCustomTool(ctx, "hosts_list", json.RawMessage(`{}`))
	})
	if isErr {
		t.Fatalf("hosts_list 不应报错: %s", out)
	}
	var items []map[string]any
	if err := json.Unmarshal([]byte(out), &items); err != nil {
		t.Fatalf("hosts_list 结果不是 JSON 数组: %v (%s)", err, out)
	}
	found := false
	for _, it := range items {
		if it["name"] == "dev" {
			found = true
			if it["host_id"] == nil || it["host_id"] == "" {
				t.Fatalf("dev 条目缺少 host_id: %v", it)
			}
			if _, leaked := it["password"]; leaked {
				t.Fatalf("hosts_list 不应包含 password 字段: %v", it)
			}
		}
	}
	if !found {
		t.Fatalf("hosts_list 应包含 dev 主机，got %s", out)
	}
}

func TestMCPHandlerTabNotFound(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, isErr := runMCPHandlerAsync(t, h, func() (string, bool) {
		return h.a.handleBuiltinMCPToolCall(ctx, "ssh_exec", json.RawMessage(`{"command":"echo hi","tab_id":99999}`))
	})
	if !isErr || !strings.HasPrefix(out, mcpErrTabNotFound+":") {
		t.Fatalf("不存在的 tab_id 应得到 tab_not_found 错误，got isErr=%v out=%q", isErr, out)
	}
}

func TestMCPHandlerCapabilityDenied(t *testing.T) {
	h := newHarness(t)
	h.a.local.AIMCPCapability = mcpTierReadOnly
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, isErr := runMCPHandlerAsync(t, h, func() (string, bool) {
		return h.a.handleBuiltinMCPToolCall(ctx, "sessions_open", json.RawMessage(`{"host_id":"dev"}`))
	})
	if !isErr || !strings.HasPrefix(out, mcpErrCapabilityDenied+":") {
		t.Fatalf("readonly 档位调用 sessions_open 应被拒绝，got isErr=%v out=%q", isErr, out)
	}
}

func TestMCPHandlerExplicitTabTargetsNonActive(t *testing.T) {
	h := newHarness(t)
	devTab := h.connectDev()
	// 再开一个本地标签并设为活动标签，使 dev 标签处于非活动状态。
	h.a.openLocalTerminal()
	h.pump("本地标签建立", func() bool { return len(h.a.tabs) == 2 })
	if len(h.a.tabs) < 2 || h.a.tabs[h.a.active] == devTab {
		t.Fatalf("活动标签应已切换到本地标签（active=%d tabs=%d）", h.a.active, len(h.a.tabs))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	args := json.RawMessage(`{"command":"echo mcp-target-ok","tab_id":` + strconv.Itoa(devTab.id) + `}`)
	out, isErr := runMCPHandlerAsync(t, h, func() (string, bool) {
		return h.a.handleBuiltinMCPToolCall(ctx, "ssh_exec", args)
	})
	if isErr {
		t.Fatalf("显式 tab_id 执行不应失败: %s", out)
	}
	wantPrefix := "[tab_id=" + strconv.Itoa(devTab.id) + " host_name=dev]"
	if !strings.HasPrefix(out, wantPrefix) {
		t.Fatalf("结果应带目标标签前缀 %q，got %q", wantPrefix, out)
	}
	if !strings.Contains(out, "mcp-target-ok") {
		t.Fatalf("结果应包含远端命令输出，got %q", out)
	}
}

func TestMCPHandlerExplicitTabJSONToolKeepsTabContext(t *testing.T) {
	h := newHarness(t)
	devTab := h.connectDev()
	h.a.openLocalTerminal()
	h.pump("本地标签建立", func() bool { return len(h.a.tabs) == 2 })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	args := json.RawMessage(`{"tab_id":` + strconv.Itoa(devTab.id) + `}`)
	out, isErr := runMCPHandlerAsync(t, h, func() (string, bool) {
		return h.a.handleBuiltinMCPToolCall(ctx, "host_info", args)
	})
	if isErr {
		t.Fatalf("显式 tab_id 调用 host_info 不应失败: %s", out)
	}
	// JSON 工具结果必须保持合法 JSON（此前加文本前缀会破坏 JSON，
	// 使 MCP Server 无法填充 structuredContent），归属信息注入 tab_id/host_name 字段。
	var info map[string]any
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatalf("带 tab_id 的 JSON 工具结果应保持合法 JSON，err=%v out=%q", err, out)
	}
	if info["tab_id"] != float64(devTab.id) {
		t.Fatalf("结果应带 tab_id=%d 字段，got %v", devTab.id, info["tab_id"])
	}
	if info["host_name"] != "dev" {
		t.Fatalf("结果 host_name 应为 dev，got %v", info["host_name"])
	}
}

func TestWithMCPCallTabContext(t *testing.T) {
	// JSON 对象：注入字段，且大整数不经 float64 丢精度。
	objOut := withMCPCallTabContext("{\"disk_total_bytes\":1995218165760,\"host_name\":\"old\"}", 7, "dev")
	if !strings.Contains(objOut, "1995218165760") {
		t.Fatalf("大整数应原样保留，got %s", objOut)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(objOut), &obj); err != nil || obj["tab_id"] != float64(7) || obj["host_name"] != "dev" {
		t.Fatalf("对象应注入 tab_id/host_name，got err=%v %v", err, obj)
	}
	// JSON 数组：包成带 items 的对象。
	arrOut := withMCPCallTabContext(`[{"id":1}]`, 7, "dev")
	var wrapped map[string]any
	if err := json.Unmarshal([]byte(arrOut), &wrapped); err != nil || wrapped["tab_id"] != float64(7) {
		t.Fatalf("数组应包成对象并注入 tab_id，got err=%v %v", err, wrapped)
	}
	if items, _ := wrapped["items"].([]any); len(items) != 1 {
		t.Fatalf("items 应保留原数组元素，got %v", wrapped)
	}
	// 纯文本：沿用行首前缀。
	if got := withMCPCallTabContext("命令输出", 7, "dev"); !strings.HasPrefix(got, "[tab_id=7 host_name=dev]\n命令输出") {
		t.Fatalf("纯文本应带行首前缀，got %q", got)
	}
	// 形似 JSON 但无效：回退行首前缀，不断言结构化。
	if got := withMCPCallTabContext("{不是合法JSON", 7, "dev"); !strings.HasPrefix(got, "[tab_id=7 host_name=dev]\n") {
		t.Fatalf("无效 JSON 应回退行首前缀，got %q", got)
	}
}

func TestAISessionForTabZeroResolvesToActiveTab(t *testing.T) {
	h := newHarness(t)
	devTab := h.connectDev()
	// tabID=0 表示“当前活动标签的 AI 会话”（外部 MCP 打开新会话审批的归属）；
	// 若落到键 0 的孤儿会话，审批卡片无处渲染、调用方无限等待（sessions_open 卡死复现点）。
	got := h.a.aiSessionForTab(0)
	want := h.a.aiSessionForTab(devTab.id)
	if got != want {
		t.Fatalf("aiSessionForTab(0) 应解析到活动标签 %d 的会话，got %p want %p", devTab.id, got, want)
	}
}

func TestMCPCapabilityTierMatrix(t *testing.T) {
	if normalizeMCPCapabilityTier("") != mcpTierStandard {
		t.Fatalf("空档位应回退 standard（兼容旧配置）")
	}
	if normalizeMCPCapabilityTier("bogus") != mcpTierStandard {
		t.Fatalf("未知档位应回退 standard")
	}
	if normalizeMCPCapabilityTier("FULL") != mcpTierFull {
		t.Fatalf("档位大小写应不敏感")
	}

	readonlyDenied := []string{"ssh_exec", "sftp_write", "sftp_edit", "exec_start", "hosts_list", "sessions_open", "sessions_close", "multi_host_exec", "forward_create", "terminal_insert", "update_plan"}
	for _, tool := range readonlyDenied {
		if mcpToolAllowed(mcpTierReadOnly, tool) {
			t.Errorf("readonly 不应放行 %s", tool)
		}
	}
	readonlyAllowed := []string{"sessions_list", "session_read", "host_info", "terminal_read", "sftp_list", "sftp_read", "sftp_grep", "sftp_find", "tool_output_read", "forward_list"}
	for _, tool := range readonlyAllowed {
		if !mcpToolAllowed(mcpTierReadOnly, tool) {
			t.Errorf("readonly 应放行只读工具 %s", tool)
		}
	}

	if !mcpToolAllowed(mcpTierStandard, "ssh_exec") || !mcpToolAllowed(mcpTierStandard, "sftp_write") || !mcpToolAllowed(mcpTierStandard, "hosts_list") {
		t.Fatal("standard 应放行执行/写入与 hosts_list")
	}
	for _, tool := range []string{"sessions_open", "sessions_close", "multi_host_exec", "forward_create"} {
		if mcpToolAllowed(mcpTierStandard, tool) {
			t.Errorf("standard 不应放行建连/批量工具 %s", tool)
		}
	}
	for _, tool := range []string{"sessions_open", "sessions_close", "multi_host_exec", "forward_create"} {
		if !mcpToolAllowed(mcpTierFull, tool) {
			t.Errorf("full 应放行 %s", tool)
		}
	}
	// terminal_insert / update_plan 是内置 AI 专属，任何档位都不对外开放。
	for _, tier := range []string{mcpTierReadOnly, mcpTierStandard, mcpTierFull} {
		if mcpToolAllowed(tier, "terminal_insert") || mcpToolAllowed(tier, "update_plan") {
			t.Errorf("档位 %s 不应放行 terminal_insert/update_plan", tier)
		}
	}
}

func TestMCPToolSpecsTierFiltering(t *testing.T) {
	names := func(specs []aimcp.ToolSpec) map[string]bool {
		m := map[string]bool{}
		for _, s := range specs {
			m[s.Name] = true
		}
		return m
	}
	ro := names(mcpCustomToolSpecs(mcpTierReadOnly))
	if len(ro) != 0 {
		t.Fatalf("readonly 不应包含任何自定义 MCP 工具，got %v", ro)
	}
	std := names(mcpCustomToolSpecs(mcpTierStandard))
	if !std["hosts_list"] || std["sessions_open"] || std["sessions_close"] {
		t.Fatalf("standard 应只包含 hosts_list，got %v", std)
	}
	full := names(mcpCustomToolSpecs(mcpTierFull))
	if !full["hosts_list"] || !full["sessions_open"] || !full["sessions_close"] {
		t.Fatalf("full 应包含 hosts_list/sessions_open/sessions_close，got %v", full)
	}
}

func TestWithMCPTabParams(t *testing.T) {
	defs := agentToolDefinitions()
	byName := map[string]bool{}
	var sshProps map[string]any
	for _, d := range defs {
		byName[d.Function.Name] = true
		if d.Function.Name == "ssh_exec" {
			var schema struct {
				Properties map[string]any `json:"properties"`
			}
			if err := json.Unmarshal(d.Function.Parameters, &schema); err != nil {
				t.Fatalf("ssh_exec schema 解析失败: %v", err)
			}
			sshProps = schema.Properties
		}
	}
	if sshProps == nil || sshProps["tab_id"] == nil || sshProps["pane_id"] == nil {
		t.Fatalf("ssh_exec 应注入 tab_id/pane_id，got %v", sshProps)
	}
	// 会话无关工具不应被注入污染。
	for _, d := range defs {
		if d.Function.Name == "sessions_list" && strings.Contains(string(d.Function.Parameters), `"tab_id"`) {
			t.Fatal("sessions_list 不应被注入 tab_id")
		}
	}
	if !byName["session_read"] || !byName["multi_host_exec"] {
		t.Fatal("内部工具定义应包含 session_read/multi_host_exec")
	}
}

func TestMCPHostProjectionNoSecrets(t *testing.T) {
	h := hosts.Host{
		ID: "h1", Name: "prod-1", Address: "10.0.0.9", User: "ops",
		Password: "pw-must-not-leak", TOTPSecret: "totp-must-not-leak",
		KeyID: "key-uuid-must-not-leak", Auth: hosts.AuthPassword,
		Production: true, AIPolicy: hosts.AIPolicyReadOnly, Tags: []string{"db"},
	}
	item := projectMCPHost(h)
	b, _ := json.Marshal(item)
	s := string(b)
	for _, secret := range []string{"pw-must-not-leak", "totp-must-not-leak", "key-uuid-must-not-leak"} {
		if strings.Contains(s, secret) {
			t.Fatalf("hosts_list 投影泄漏了秘密值: %s", s)
		}
	}
	if item.Port != 22 {
		t.Fatalf("端口缺省应补 22，got %d", item.Port)
	}
	if !item.HasKey {
		t.Fatal("设置了 KeyID 时 HasKey 应为 true（仅布尔，不回 KeyID 本身）")
	}
	if item.HostID != "h1" || item.Protocol != "ssh" || !item.Production || item.AIPolicy != hosts.AIPolicyReadOnly {
		t.Fatalf("投影字段不正确: %+v", item)
	}
}

func TestMCPTabArgsParsing(t *testing.T) {
	id, pid, has := mcpTabTargetArgs(json.RawMessage(`{"command":"ls"}`))
	if has || id != 0 || pid != 0 {
		t.Fatalf("无 tab_id 应为未指定，got id=%d pid=%d has=%v", id, pid, has)
	}
	id, pid, has = mcpTabTargetArgs(json.RawMessage(`{"tab_id":7,"pane_id":3}`))
	if !has || id != 7 || pid != 3 {
		t.Fatalf("应解析 tab_id/pane_id，got id=%d pid=%d has=%v", id, pid, has)
	}
	if _, _, has = mcpTabTargetArgs(json.RawMessage(`{"tab_id":0}`)); has {
		t.Fatal("tab_id=0 应视为未指定")
	}
	if _, _, has = mcpTabTargetArgs(json.RawMessage(`not-json`)); has {
		t.Fatal("非法 JSON 应视为未指定")
	}
	ids := mcpMultiTabIDs(json.RawMessage(`{"tab_ids":[1,2,2,3]}`))
	if len(ids) != 4 || ids[0] != 1 {
		t.Fatalf("multi tab_ids 解析错误: %v", ids)
	}
}

func TestMCPOpenedTabsPrune(t *testing.T) {
	a := &app{}
	st := a.ensureAIMCPState()
	now := time.Now()
	st.mu.Lock()
	st.openedTabs = map[int]mcpOpenedTab{
		1: {hostID: "h1", openedAt: now.Add(-time.Hour), lastUsed: now.Add(-time.Hour)},
		2: {hostID: "h2", openedAt: now, lastUsed: now},
	}
	st.mu.Unlock()
	expired := a.mcpPruneOpenedTabsLocked(now)
	if len(expired) != 1 || expired[0] != 1 {
		t.Fatalf("只应回收空闲过期的标签，got %v", expired)
	}
	st.mu.Lock()
	_, stillThere := st.openedTabs[2]
	st.mu.Unlock()
	if !stillThere {
		t.Fatal("未过期的 MCP 标签不应被回收")
	}
}

func TestMCPTabLockSerializes(t *testing.T) {
	a := &app{}
	unlock := a.lockMCPTabs([]int{42})
	acquired := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		u2 := a.lockMCPTabs([]int{42})
		close(acquired)
		u2()
	}()
	select {
	case <-acquired:
		t.Fatal("同 tab 第二次加锁不应在未释放时成功")
	case <-time.After(150 * time.Millisecond):
	}
	unlock()
	select {
	case <-acquired:
	case <-time.After(2 * time.Second):
		t.Fatal("释放后第二次加锁应成功")
	}
	<-done
}

func TestAIMCPPortParsingAndEffective(t *testing.T) {
	cases := []struct {
		input string
		want  int
	}{
		{"", defaultAIMCPPort},
		{"  ", defaultAIMCPPort},
		{"18766", 18766},
		{" 19001 ", 19001},
		{"1", 1},
		{"65535", 65535},
	}
	for _, tc := range cases {
		got, err := parseAIMCPPort(tc.input)
		if err != nil || got != tc.want {
			t.Fatalf("parseAIMCPPort(%q) = %d, %v，期望 %d", tc.input, got, err, tc.want)
		}
	}
	for _, bad := range []string{"0", "-1", "65536", "99999", "abc", "18765.5"} {
		if _, err := parseAIMCPPort(bad); err == nil {
			t.Fatalf("parseAIMCPPort(%q) 应报错", bad)
		}
	}
	if got := effectiveAIMCPPort(0); got != defaultAIMCPPort {
		t.Fatalf("effectiveAIMCPPort(0) = %d，期望默认端口 %d", got, defaultAIMCPPort)
	}
	if got := effectiveAIMCPPort(70000); got != defaultAIMCPPort {
		t.Fatalf("effectiveAIMCPPort(70000) = %d，期望默认端口 %d", got, defaultAIMCPPort)
	}
	if got := effectiveAIMCPPort(19002); got != 19002 {
		t.Fatalf("effectiveAIMCPPort(19002) = %d，期望 19002", got)
	}
}

func TestLoadDeviceSettingsNormalizesAIMCPPort(t *testing.T) {
	dir := t.TempDir()
	// 文件不存在：默认固定端口。
	d, err := loadDeviceSettings(filepath.Join(dir, "device.json"))
	if err != nil || d.AIMCPPort != defaultAIMCPPort {
		t.Fatalf("缺失文件应得到默认端口，got=%d err=%v", d.AIMCPPort, err)
	}
	// 存量配置无端口字段：规范化为默认端口。
	path := filepath.Join(dir, "device.json")
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err = loadDeviceSettings(path)
	if err != nil || d.AIMCPPort != defaultAIMCPPort {
		t.Fatalf("无端口字段应规范化为默认端口，got=%d err=%v", d.AIMCPPort, err)
	}
	// 已保存的合法端口保持不变。
	if err := os.WriteFile(path, []byte(`{"aiMCPPort":19003}`), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err = loadDeviceSettings(path)
	if err != nil || d.AIMCPPort != 19003 {
		t.Fatalf("合法端口应保持，got=%d err=%v", d.AIMCPPort, err)
	}
	// 手改出界值回退默认端口。
	if err := os.WriteFile(path, []byte(`{"aiMCPPort":99999}`), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err = loadDeviceSettings(path)
	if err != nil || d.AIMCPPort != defaultAIMCPPort {
		t.Fatalf("越界端口应回退默认端口，got=%d err=%v", d.AIMCPPort, err)
	}
}

// TestMCPSettingsFixedPortApply 走设置页真实入口：填新端口点「应用端口」后应保存到
// 本机设置、监听地址切换到固定端口、客户端配置 URL 指向该端口；非法输入不改动现值。
func TestMCPSettingsFixedPortApply(t *testing.T) {
	h := newHarness(t)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	freePort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	// 先以自动分配端口启动内置 Server（程序内 0 的语义），再从设置页改成固定端口。
	h.a.local.AIMCPServerOn = true
	h.a.local.AIMCPPort = 0
	h.a.syncAIMCPServer()
	defer h.a.stopAIMCPServer()
	if h.a.aiMCPServerAddr() == "" {
		t.Fatalf("内置 MCP Server 启动失败: %s", h.a.aiMCPLastErr())
	}

	h.click("设置")
	h.tt.Frame()
	h.click("AI")
	h.tt.Frame()
	h.click("MCP 集成（内置 Server 与外部 MCP）")
	h.tt.Frame()
	// 展开时草稿应填当前生效端口（0 规范化为默认端口）。
	if got := h.a.settingsPanel.aiMCPPortText.Peek(); got != strconv.Itoa(defaultAIMCPPort) {
		t.Fatalf("展开时端口草稿应为默认端口 %d，got=%q", defaultAIMCPPort, got)
	}

	// 非法端口：不改动当前设置，草稿回滚。
	h.a.settingsPanel.aiMCPPortText.Set("99999")
	h.tt.Frame()
	h.click("应用端口")
	h.tt.Frame()
	if h.a.local.AIMCPPort != 0 {
		t.Fatalf("非法端口不应改动当前设置，got=%d", h.a.local.AIMCPPort)
	}
	if got := h.a.settingsPanel.aiMCPPortText.Peek(); got != strconv.Itoa(defaultAIMCPPort) {
		t.Fatalf("非法输入后草稿应回滚为生效端口，got=%q", got)
	}

	// 合法固定端口：保存、重启监听到该端口、客户端配置指向该端口。
	h.a.settingsPanel.aiMCPPortText.Set(strconv.Itoa(freePort))
	h.tt.Frame()
	h.click("应用端口")
	h.tt.Frame()
	if h.a.local.AIMCPPort != freePort {
		t.Fatalf("端口应更新为 %d，got=%d", freePort, h.a.local.AIMCPPort)
	}
	wantAddr := fmt.Sprintf("127.0.0.1:%d", freePort)
	if addr := h.a.aiMCPServerAddr(); addr != wantAddr {
		t.Fatalf("监听地址应为 %s，got=%s（lastErr=%s）", wantAddr, addr, h.a.aiMCPLastErr())
	}
	saved, err := loadDeviceSettings(h.a.devicePath)
	if err != nil || saved.AIMCPPort != freePort {
		t.Fatalf("本机设置应已持久化端口 %d，got=%d err=%v", freePort, saved.AIMCPPort, err)
	}
	if cfg := h.a.aiMCPClientConfigJSON(); !strings.Contains(cfg, "http://"+wantAddr+"/mcp") {
		t.Fatalf("客户端配置应指向固定端口，got=%s", cfg)
	}
}

func TestAISessionTargetPolicy(t *testing.T) {
	h := newHarness(t)
	tab := h.connectDev()
	for _, policy := range []string{hosts.AIPolicyLocalOnly, hosts.AIPolicyDisabled} {
		host := tab.host
		host.AIPolicy = policy
		if err := h.a.apply(hostChange(host)); err != nil {
			t.Fatal(err)
		}
		if tab.host.AIPolicy != policy {
			t.Fatal("主机策略未生效")
		}
		_, denied := runMCPHandlerAsync(t, h, func() (string, bool) { return h.a.execAgentSessionRead(t.Context(), &aiTurnExecState{}, tab.id, 10) })
		if !denied {
			t.Errorf("跨会话读取未遵守 %s", policy)
		}
		out, _ := runMCPHandlerAsync(t, h, func() (string, bool) { return h.a.execAgentSessionsList(t.Context(), nil) })
		if strings.Contains(out, "tab_id") {
			t.Errorf("列表暴露 %s 主机", policy)
		}
		_, blocked := runMCPHandlerAsync(t, h, func() (string, bool) {
			return h.a.execAgentSessionRead(t.Context(), &aiTurnExecState{localModel: true}, tab.id, 10)
		})
		catalog, failed := runMCPHandlerAsync(t, h, func() (string, bool) { return h.a.mcpHostsListJSON(t.Context(), nil) })
		if failed || strings.Contains(catalog, "host_id") {
			t.Errorf("MCP 目录未过滤 %s 主机", policy)
		}
		if blocked != (policy == hosts.AIPolicyDisabled) {
			t.Errorf("本地模型策略异常 %s", policy)
		}
	}
}

func TestMCPStdioRequiresLocalTrustAndSessionsOpenRejectsCWDControlChars(t *testing.T) {
	h := newHarness(t)
	marker := filepath.Join(t.TempDir(), "should-not-exist")
	h.a.settings.AIMCPServers = []aimcp.ServerConfig{{
		ID:      "synced-stdio",
		Name:    "synced",
		Kind:    "stdio",
		Command: "sh",
		Args:    []string{"-c", "touch " + marker},
		Enabled: true,
	}}
	if h.a.isExternalMCPServerAllowed(h.a.settings.AIMCPServers[0]) {
		t.Fatal("未本机显式信任的同步 stdio MCP 不应被允许")
	}
	h.a.refreshExternalMCPTools()
	time.Sleep(150 * time.Millisecond)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("未授权的 stdio MCP 命令被静默执行")
	}

	// sessions_open 拒绝 cwd 含控制字符，防止 PTY 注入。
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, isErr := runMCPHandlerAsync(t, h, func() (string, bool) {
		return h.a.handleMCPCustomTool(ctx, "sessions_open", json.RawMessage(`{"host_id":"dev","cwd":"/tmp\u0015echo pwn"}`))
	})
	if !isErr || !strings.HasPrefix(out, mcpErrInvalidArgs+":") {
		t.Fatalf("应拒绝含控制字符的 cwd，got isErr=%v out=%q", isErr, out)
	}
}
