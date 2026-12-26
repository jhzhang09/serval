package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"serval/core/ai"
	"serval/core/hosts"
	"serval/locales"

	"github.com/egoist/mygo/ui"
)

func TestInlineAIRespectsPolicyCustomRedactAndDenylist(t *testing.T) {
	var seenBody atomic.Value
	var nextCmd atomic.Value
	nextCmd.Store(`{"command":"echo ok","explanation":"测试"}`)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		raw, _ := json.Marshal(req)
		seenBody.Store(string(raw))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"content": nextCmd.Load().(string)}},
			},
		})
	}))
	defer ts.Close()

	h := newHarness(t)
	h.a.settings.AIBaseURL = ts.URL
	h.a.settings.AIModel = "gpt-4o"
	h.a.settings.AIRedactRules = []string{`corp-secret-[0-9]+`}
	h.a.settings.AIDenyRules = []string{`\bdanger-inline\b`}
	h.a.setAIKey("test-sk")
	h.a.openLocalTerminal()
	h.pump("等待本地终端就绪", func() bool {
		return len(h.a.tabs) > 0 && h.a.tabs[0].focus != nil && h.a.tabs[0].focus.term != nil
	})
	h.a.tabs[0].focus.term.Feed([]byte("TOKEN=corp-secret-1111\r\n"))
	h.tt.Frame()

	// 1. disabled 策略阻止请求
	h.a.tabs[0].host.AIPolicy = hosts.AIPolicyDisabled
	h.a.openInlineAI()
	h.a.aiInline.query.Set("检查进程")
	h.a.runInlineAI()
	if !strings.Contains(h.a.aiInline.err.Peek(), locales.AiPolicyDisabledErr()) {
		t.Fatalf("disabled 策略应拦截行内 AI，实际 err=%q", h.a.aiInline.err.Peek())
	}

	// 2. local_only 策略阻止云端端点
	h.a.tabs[0].host.AIPolicy = hosts.AIPolicyLocalOnly
	h.a.settings.AIBaseURL = "https://api.openai.com/v1"
	h.a.runInlineAI()
	if !strings.Contains(h.a.aiInline.err.Peek(), locales.AiPolicyLocalOnlyErr()) {
		t.Fatalf("local_only 策略应拦截云端行内 AI，实际 err=%q", h.a.aiInline.err.Peek())
	}

	// 3. 恢复本地端点，校验自定义脱敏覆盖用户输入与终端输出
	h.a.settings.AIBaseURL = ts.URL
	h.a.tabs[0].host.AIPolicy = hosts.AIPolicyDefault
	h.a.aiInline.query.Set("查询 corp-secret-2222 状态")
	h.a.runInlineAI()
	h.pump("等待行内 AI 返回", func() bool {
		return !h.a.aiInline.loading.Peek() && h.a.aiInline.command.Peek() == "echo ok"
	})
	body, _ := seenBody.Load().(string)
	if strings.Contains(body, "corp-secret-1111") || strings.Contains(body, "corp-secret-2222") {
		t.Fatalf("行内 AI 请求未应用自定义脱敏规则：%s", body)
	}

	// 4. 生成命令命中 Denylist 时拒绝展示为可执行命令
	nextCmd.Store(`{"command":"danger-inline --force","explanation":"禁止"}`)
	h.a.aiInline.query.Set("执行危险指令")
	h.a.runInlineAI()
	h.pump("等待行内 AI 返回并被拦截", func() bool {
		return !h.a.aiInline.loading.Peek() && h.a.aiInline.err.Peek() != ""
	})
	if h.a.aiInline.command.Peek() != "" || !strings.Contains(h.a.aiInline.err.Peek(), "禁止规则") {
		t.Fatalf("Denylist 应拦截行内 AI 生成的命令，cmd=%q err=%q", h.a.aiInline.command.Peek(), h.a.aiInline.err.Peek())
	}
}

func TestAIRulesValidationAndRuleTester(t *testing.T) {
	h := newHarness(t)
	h.tt.Resize(1200, 980)
	h.a.openSettingsAt(settingsTabAI, false)
	h.a.settingsPanel.aiShowRules.Set(true)
	h.tt.Frame()

	// 非法 Denylist 正则应拒绝保存并明确报错
	h.a.settingsPanel.aiDenyDraft.Set("^ok$\n[invalid(")
	h.tt.Frame()
	scrollToText := func(label string) {
		for i := 0; i < 6; i++ {
			if err := h.tt.Click(label); err == nil {
				return
			}
			for _, n := range h.tt.AccessAll() {
				if n.Role == ui.RoleScroll && n.Bounds.W > 300 {
					h.tt.Scroll(n.Bounds.Center(), 0, 260)
				}
			}
			h.tt.Frame()
		}
		h.click(label)
	}
	scrollToText(locales.AiSetSaveRules())
	h.tt.Frame()
	if h.a.settingsPanel.aiRulesErr.Peek() == "" || !strings.Contains(h.a.settingsPanel.aiRulesErr.Peek(), "2") {
		t.Fatalf("非法正则应报错并指出行号，实际 err=%q", h.a.settingsPanel.aiRulesErr.Peek())
	}
	if len(h.a.settings.AIDenyRules) != 0 {
		t.Fatalf("非法正则不应被静默保存，实际=%v", h.a.settings.AIDenyRules)
	}

	// 规则测试器应实时反馈结果
	h.a.settingsPanel.aiDenyDraft.Set(`\bdrop\s+table\b`)
	h.a.settingsPanel.aiRuleTestInput.Set("psql -c 'DROP TABLE users'")
	h.tt.Frame()
	if !h.tt.HasText(locales.AiSetRuleTestDanger()) && !h.tt.HasText(locales.AiSetRuleTestBlocked()) {
		t.Fatalf("规则测试器应标识危险/拦截结果: %v", h.tt.Texts())
	}

	// 合法正则保存成功且清空错误
	scrollToText(locales.AiSetSaveRules())
	h.tt.Frame()
	if h.a.settingsPanel.aiRulesErr.Peek() != "" || len(h.a.settings.AIDenyRules) != 1 {
		t.Fatalf("合法正则应保存成功，err=%q rules=%v", h.a.settingsPanel.aiRulesErr.Peek(), h.a.settings.AIDenyRules)
	}
}

func TestAIDefaultModeConfirmAndAIModeSetPersistence(t *testing.T) {
	h := newHarness(t)
	// 新用户默认应为平衡确认模式（aiModeConfirm）
	if h.a.ai.mode.Peek() != aiModeConfirm {
		t.Fatalf("新建应用默认 AI 权限模式应为 aiModeConfirm，实际=%v", h.a.ai.mode.Peek())
	}

	// 旧配置没有 AIModeSet 且 AIMode=0 时应迁移为 aiModeConfirm
	_ = h.a.saveLocal(deviceSettings{AIMode: 0, AIModeSet: false})
	h.a.ai.mode.Set(aiModeAuto)
	h.a.loadLocal()
	if h.a.ai.mode.Peek() != aiModeConfirm {
		t.Fatalf("未设置 AIModeSet 的默认配置应为 aiModeConfirm，实际=%v", h.a.ai.mode.Peek())
	}

	// 显式选择 aiModeAuto 并标记 AIModeSet=true 后应持久化恢复
	_ = h.a.saveLocal(deviceSettings{AIMode: uint8(aiModeAuto), AIModeSet: true})
	h.a.ai.mode.Set(aiModeObserver)
	h.a.loadLocal()
	if h.a.ai.mode.Peek() != aiModeAuto {
		t.Fatalf("显式设置的 aiModeAuto 应被恢复，实际=%v", h.a.ai.mode.Peek())
	}
}

func TestAIApprovalQueueFIFOAndTimeout(t *testing.T) {
	h := newHarness(t)
	h.a.openLocalTerminal()
	h.pump("等待本地终端就绪", func() bool {
		return len(h.a.tabs) > 0 && h.a.tabs[0].focus != nil
	})
	h.a.openAI()
	h.tt.Frame()
	tabID := h.a.tabs[0].id
	convID := h.a.ai.convID
	seq := h.a.ai.reqSeq

	var dec1, dec2 aiApprovalDecision
	var done1, done2 atomic.Bool
	go func() {
		d, _ := h.a.requestAgentApprovalCtx(context.Background(), tabID, convID, seq, &aiToolRecord{Name: "ssh_exec"}, approvalExec, "echo first", "第一条", "local", "", "", "echo", "/tmp", "local", "本机", 20, false, false)
		dec1 = d
		done1.Store(true)
	}()
	h.pump("等待第一条审批入队", func() bool {
		return h.a.ai.pendingApproval != nil && h.a.ai.pendingApproval.command == "echo first"
	})
	go func() {
		d, _ := h.a.requestAgentApprovalCtx(context.Background(), tabID, convID, seq, &aiToolRecord{Name: "ssh_exec"}, approvalExec, "echo second", "第二条", "local", "", "", "echo", "/tmp", "local", "本机", 20, false, false)
		dec2 = d
		done2.Store(true)
	}()
	h.pump("等待第二条审批排队", func() bool {
		return len(h.a.ai.pendingApprovals) == 2 && h.tt.HasText(locales.AiApprovalQueueBadge(1, 2))
	})
	if h.a.ai.pendingApproval.command != "echo first" {
		t.Fatalf("队列应保持 FIFO，队首应为 echo first，实际=%q", h.a.ai.pendingApproval.command)
	}
	_, waiting, _ := h.a.aiGlobalPendingCount()
	if waiting != 2 {
		t.Fatalf("aiGlobalPendingCount 应统计全部排队审批数=2，实际=%d", waiting)
	}

	// 批准第一条后第二条应自动顶上
	h.click(locales.AiApproveExec())
	h.pump("等待第一条完成并展示第二条", func() bool {
		return done1.Load() && h.a.ai.pendingApproval != nil && h.a.ai.pendingApproval.command == "echo second"
	})
	if !dec1.approved {
		t.Fatal("第一条审批应为 approved=true")
	}
	h.click(locales.AiDenyExec())
	h.pump("等待第二条完成", func() bool { return done2.Load() && h.a.ai.pendingApproval == nil })
	if dec2.approved {
		t.Fatal("第二条审批应为 approved=false")
	}

	// 超时自动拒绝并记审计（seq=0 && convID=="" 按 MCP 路由，覆盖对应超时）
	h.a.aiApprovalTimeoutOverride = 80 * time.Millisecond
	h.a.mcpApprovalTimeoutOverride = 80 * time.Millisecond
	defer func() {
		h.a.aiApprovalTimeoutOverride = 0
		h.a.mcpApprovalTimeoutOverride = 0
	}()
	tl := &aiToolRecord{Name: "ssh_exec"}
	var toDec aiApprovalDecision
	var toErr error
	var toDone atomic.Bool
	go func() {
		toDec, toErr = h.a.requestAgentApprovalCtx(context.Background(), tabID, convID, seq, tl, approvalExec, "echo timeout", "超时测试", "local", "", "", "echo", "/tmp", "local", "本机", 20, false, false)
		toDone.Store(true)
	}()
	h.pump("等待审批超时清理", func() bool { return toDone.Load() && h.a.ai.pendingApproval == nil })
	if toErr == nil || !toDec.timedOut || tl.DecisionTag != "timeout" {
		t.Fatalf("审批超时应返回错误并标记 timedOut/timeout，err=%v dec=%+v tag=%q", toErr, toDec, tl.DecisionTag)
	}
	foundTimeoutAudit := false
	for _, e := range h.a.snapshotAIAudit() {
		if e.ApprovedBy == "timeout" && strings.Contains(e.Summary, "echo timeout") {
			foundTimeoutAudit = true
			break
		}
	}
	if !foundTimeoutAudit {
		t.Fatal("审批超时应写入 approvedBy=timeout 的审计日志")
	}
}

func TestAIPersistentHostGrantsAndRevalidation(t *testing.T) {
	h := newHarness(t)
	h.a.settings.AIDenyRules = []string{`\bforbidden-edit\b`}
	h.a.openLocalTerminal()
	h.pump("等待本地终端就绪", func() bool {
		return len(h.a.tabs) > 0 && h.a.tabs[0].focus != nil
	})
	h.a.openAI()
	h.a.ai.mode.Set(aiModeConfirm)
	h.tt.Frame()
	snap := h.a.captureAISessionSnapshot()

	// 1. 首次执行 mkdir 弹窗 -> 点击「此主机记住」
	var out1 string
	var err1, done1 atomic.Bool
	tmpDir := t.TempDir()
	cmd1 := "mkdir -p " + tmpDir + "/g1"
	turnState := &aiTurnExecState{
		outputStore: ai.NewToolOutputStore(),
		denyRegex:   compileLinesLenient(h.a.settings.AIDenyRules),
	}
	go func() {
		o, e := h.a.executeAgentToolStream(context.Background(), h.a.ai.convID, h.a.ai.reqSeq, snap, aiModeConfirm, turnState, &aiToolRecord{Name: "ssh_exec"}, ai.ToolCall{
			ID:       "grant_1",
			Type:     "function",
			Function: ai.ToolCallFunction{Name: "ssh_exec", Arguments: `{"command":"` + cmd1 + `"}`},
		}, nil)
		out1 = o
		err1.Store(e)
		done1.Store(true)
	}()
	h.pump("等待审批卡片出现此主机记住按钮", func() bool {
		return h.a.ai.pendingApproval != nil && h.tt.HasText(locales.AiAllowHostBtn())
	})
	h.click(locales.AiAllowHostBtn())
	h.pump("等待首次执行完成", func() bool { return done1.Load() })
	if err1.Load() || len(h.a.settings.AIPermissionGrants) != 1 {
		t.Fatalf("应保存 1 条主机放行规则，err=%v out=%s grants=%+v", err1.Load(), out1, h.a.settings.AIPermissionGrants)
	}

	// 2. 新会话（无 sessionAllowed）再次执行同作用域命令应直接自动放行
	freshState := &aiTurnExecState{
		outputStore: ai.NewToolOutputStore(),
		hostGrants:  h.a.settings.AIPermissionGrants,
	}
	tl2 := &aiToolRecord{Name: "ssh_exec"}
	var out2 string
	var err2, done2 atomic.Bool
	go func() {
		o, e := h.a.executeAgentToolStream(context.Background(), h.a.ai.convID, h.a.ai.reqSeq, snap, aiModeConfirm, freshState, tl2, ai.ToolCall{
			ID:       "grant_2",
			Type:     "function",
			Function: ai.ToolCallFunction{Name: "ssh_exec", Arguments: `{"command":"mkdir -p ` + tmpDir + `/g2"}`},
		}, nil)
		out2 = o
		err2.Store(e)
		done2.Store(true)
	}()
	h.pump("等待命中持久化规则自动放行", func() bool { return done2.Load() })
	if err2.Load() || tl2.DecisionTag != "grant" {
		t.Fatalf("命中持久化主机规则应自动放行并标记 grant，err=%v tag=%q out=%s", err2.Load(), tl2.DecisionTag, out2)
	}

	// 3. 已保存的持久化主机规则在生产主机上绝不自动放行
	h.a.tabs[0].host.Production = true
	h.a.tabs[0].hostSig.Set(h.a.tabs[0].host)
	prodSnap := h.a.captureAISessionSnapshot()
	var prodOut string
	var prodDone atomic.Bool
	go func() {
		o, _ := h.a.executeAgentToolStream(context.Background(), h.a.ai.convID, h.a.ai.reqSeq, prodSnap, aiModeConfirm, freshState, &aiToolRecord{Name: "ssh_exec"}, ai.ToolCall{
			ID:       "grant_prod",
			Type:     "function",
			Function: ai.ToolCallFunction{Name: "ssh_exec", Arguments: `{"command":"mkdir -p ` + tmpDir + `/gprod"}`},
		}, nil)
		prodOut = o
		prodDone.Store(true)
	}()
	h.pump("等待生产主机强制拦截弹窗", func() bool {
		return h.a.ai.pendingApproval != nil && h.a.ai.pendingApproval.production
	})
	h.click(locales.AiDenyExec())
	h.pump("等待生产主机拒绝返回", func() bool { return prodDone.Load() })
	if !strings.Contains(prodOut, "拒绝") {
		t.Fatalf("生产主机不应被持久化放行规则绕过，实际=%s", prodOut)
	}
	h.a.tabs[0].host.Production = false
	h.a.tabs[0].hostSig.Set(h.a.tabs[0].host)

	// 4. exec_start 编辑为命中 Denylist 的命令应被统一复检拦截
	var esOut string
	var esErr, esDone atomic.Bool
	go func() {
		o, e := h.a.executeAgentToolStream(context.Background(), h.a.ai.convID, h.a.ai.reqSeq, snap, aiModeConfirm, turnState, &aiToolRecord{Name: "exec_start"}, ai.ToolCall{
			ID:       "es_1",
			Type:     "function",
			Function: ai.ToolCallFunction{Name: "exec_start", Arguments: `{"command":"echo safe-bg"}`},
		}, nil)
		esOut = o
		esErr.Store(e)
		esDone.Store(true)
	}()
	h.pump("等待 exec_start 审批卡片", func() bool {
		return h.a.ai.pendingApproval != nil && h.tt.HasText(locales.AiApproveExec())
	})
	h.a.ai.pendingApproval.commandSig.Set("echo forbidden-edit")
	h.click(locales.AiApproveExec())
	h.pump("等待 exec_start 编辑后被拦截", func() bool { return esDone.Load() })
	if !esErr.Load() || !strings.Contains(esOut, "禁止规则") {
		t.Fatalf("exec_start 编辑为 Denylist 命令应被拦截，err=%v out=%s", esErr.Load(), esOut)
	}

	// 5. terminal_insert 编辑为命中 Denylist 的命令应被拦截
	var insOut string
	var insErr, insDone atomic.Bool
	go func() {
		o, e := h.a.executeAgentToolStream(context.Background(), h.a.ai.convID, h.a.ai.reqSeq, snap, aiModeConfirm, turnState, &aiToolRecord{Name: "terminal_insert"}, ai.ToolCall{
			ID:       "ins_1",
			Type:     "function",
			Function: ai.ToolCallFunction{Name: "terminal_insert", Arguments: `{"command":"echo safe"}`},
		}, nil)
		insOut = o
		insErr.Store(e)
		insDone.Store(true)
	}()
	h.pump("等待填入终端专属审批文案", func() bool {
		return h.a.ai.pendingApproval != nil && h.tt.HasText(locales.AiApprovalInsertTitle()) && h.tt.HasText(locales.AiApproveInsert())
	})
	h.a.ai.pendingApproval.commandSig.Set("echo forbidden-edit")
	h.click(locales.AiApproveInsert())
	h.pump("等待编辑后的填入命令被拦截", func() bool { return insDone.Load() })
	if !insErr.Load() || !strings.Contains(insOut, "禁止规则") {
		t.Fatalf("terminal_insert 编辑为 Denylist 命令应被拦截，err=%v out=%s", insErr.Load(), insOut)
	}
}

func TestAIHeaderPolicyLockProdBannerSoftGuardAndAuditFilters(t *testing.T) {
	h := newHarness(t)
	h.a.openLocalTerminal()
	h.pump("等待本地终端就绪", func() bool {
		return len(h.a.tabs) > 0 && h.a.tabs[0].focus != nil
	})
	h.a.tabs[0].host.Production = true
	h.a.tabs[0].host.AIPolicy = hosts.AIPolicyReadOnly
	h.a.tabs[0].hostSig.Set(h.a.tabs[0].host)
	h.a.ai.mode.Set(aiModeAuto)
	h.a.openAI()
	h.tt.Frame()

	if !h.tt.HasText(locales.AiModeReadOnlyLockedShort()) {
		t.Fatalf("只读策略锁定应展示统一锁定标签: %v", h.tt.Texts())
	}
	if !h.tt.HasText(locales.AiProdGuardBanner()) {
		t.Fatalf("生产主机应展示生产保护横幅: %v", h.tt.Texts())
	}

	// L2 软拦截应置 toolSoftGuarded 而非 toolError
	h.a.tabs[0].host.Production = false
	h.a.tabs[0].host.AIPolicy = hosts.AIPolicyDefault
	h.a.tabs[0].hostSig.Set(h.a.tabs[0].host)
	snap := h.a.captureAISessionSnapshot()
	tl := &aiToolRecord{Name: "ssh_exec", Summary: "$ grep -r foo /var"}
	turnState := &aiTurnExecState{outputStore: ai.NewToolOutputStore()}
	var sgDone atomic.Bool
	go func() {
		_, _ = h.a.executeAgentToolStream(context.Background(), h.a.ai.convID, h.a.ai.reqSeq, snap, aiModeAuto, turnState, tl, ai.ToolCall{
			ID:       "sg_1",
			Type:     "function",
			Function: ai.ToolCallFunction{Name: "ssh_exec", Arguments: `{"command":"grep -r foo /var"}`},
		}, nil)
		sgDone.Store(true)
	}()
	h.pump("等待软拦截执行完成", func() bool { return sgDone.Load() })
	if tl.Status != toolSoftGuarded || tl.DecisionTag != "soft_guard" {
		t.Fatalf("L2 软拦截应标记 toolSoftGuarded/soft_guard，实际 status=%v tag=%q", tl.Status, tl.DecisionTag)
	}

	// 审计日志空 Source 默认 builtin，且筛选器可按来源过滤
	h.a.recordAIAudit(aiAuditEntry{Host: "h1", Tool: "ssh_exec", ApprovedBy: "user", Summary: "ls", Outcome: "ok"})
	h.a.recordAIAudit(aiAuditEntry{Source: "mcp", Host: "h2", Tool: "host_info", ApprovedBy: "mcp-gate", Summary: "{}", Outcome: "ok"})
	h.a.ai.auditOpen.Set(true)
	h.tt.Frame()
	if !h.tt.HasText(locales.AiAuditSourceBuiltin()) || !h.tt.HasText(locales.AiAuditSourceMCP()) {
		t.Fatalf("审计弹窗应显示本地化内置/MCP 来源: %v", h.tt.Texts())
	}
	h.a.ai.auditFilter.Set("mcp")
	h.tt.Frame()
	if h.tt.HasText("ls") && !h.tt.HasText("host_info") {
		t.Fatalf("MCP 筛选器应仅显示 MCP 条目: %v", h.tt.Texts())
	}
}

func TestAIRedactSessionIPRestoreAndCIDRValidation(t *testing.T) {
	var seenPrompt atomic.Value
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		raw, _ := json.Marshal(req)
		seenPrompt.Store(string(raw))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": "ok"}}},
		})
	}))
	defer ts.Close()

	h := newHarness(t)
	h.a.settings.AIBaseURL = ts.URL
	h.a.settings.AIModel = "gpt-4o"
	h.a.settings.AIRedactPrivateIPs = true
	h.a.settings.AIRedactCIDRs = []string{"203.0.113.0/24"}
	h.a.setAIKey("test-sk")
	h.a.openLocalTerminal()
	h.pump("等待本地终端就绪", func() bool {
		return len(h.a.tabs) > 0 && h.a.tabs[0].focus != nil
	})
	h.a.openAI()
	h.tt.Frame()

	// 发送包含内网 IP 和自定义 CIDR 的提问，云端只应看到 [IP_1] / [IP_2]
	h.a.ai.query.Set("检查 10.20.30.40 和 203.0.113.9")
	h.a.runAIGenerate()
	h.pump("等待请求完成", func() bool { return !h.a.ai.loading })
	body, _ := seenPrompt.Load().(string)
	if strings.Contains(body, "10.20.30.40") || strings.Contains(body, "203.0.113.9") || !strings.Contains(body, "[IP_1]") {
		t.Fatalf("私有 IP 与自定义 CIDR 应脱敏为 [IP_N]: %s", body)
	}

	// 工具执行前自动还原 [IP_1]
	turnState := &aiTurnExecState{
		outputStore: ai.NewToolOutputStore(),
		redact:      true,
		redactor:    h.a.ai.redactor,
	}
	snap := h.a.captureAISessionSnapshot()
	var execOut string
	var execErr, execDone atomic.Bool
	go func() {
		o, e := h.a.executeAgentToolStream(context.Background(), h.a.ai.convID, h.a.ai.reqSeq, snap, aiModeAuto, turnState, &aiToolRecord{Name: "ssh_exec"}, ai.ToolCall{
			ID:       "ip_restore_1",
			Type:     "function",
			Function: ai.ToolCallFunction{Name: "ssh_exec", Arguments: `{"command":"printf [IP_1]"}`},
		}, nil)
		execOut = o
		execErr.Store(e)
		execDone.Store(true)
	}()
	h.pump("等待还原 IP 执行完成", func() bool { return execDone.Load() })
	if execErr.Load() || !strings.Contains(execOut, "[IP_1]") {
		t.Fatalf("命令应成功执行并再次将输出脱敏为 [IP_1]，err=%v out=%s", execErr.Load(), execOut)
	}

	// 验证设置页非法 CIDR 阻断保存
	h.a.openSettingsAt(settingsTabAI, false)
	h.a.settingsPanel.aiShowRules.Set(true)
	h.tt.Frame()
	h.a.settingsPanel.aiRedactCIDRsDraft.Set("not-a-cidr")
	h.tt.Frame()
	for i := 0; i < 6; i++ {
		if err := h.tt.Click(locales.AiSetSaveRules()); err == nil {
			break
		}
		for _, n := range h.tt.AccessAll() {
			if n.Role == ui.RoleScroll && n.Bounds.W > 300 {
				h.tt.Scroll(n.Bounds.Center(), 0, 260)
			}
		}
		h.tt.Frame()
	}
	h.tt.Frame()
	if !strings.Contains(h.a.settingsPanel.aiRulesErr.Peek(), "CIDR") {
		t.Fatalf("非法 CIDR 应报错并阻止保存，实际 err=%q", h.a.settingsPanel.aiRulesErr.Peek())
	}
}

func TestAIPlanReviewWorkflow(t *testing.T) {
	h := newHarness(t)
	h.a.openLocalTerminal()
	h.pump("等待本地终端就绪", func() bool {
		return len(h.a.tabs) > 0 && h.a.tabs[0].focus != nil
	})
	h.a.openAI()
	h.a.ai.mode.Set(aiModeConfirm)
	h.tt.Frame()

	// 启用规划先行模式
	h.click(locales.AiPlanModeBtn())
	h.tt.Frame()
	if !h.a.ai.planMode.Peek() {
		t.Fatal("点击规划按钮应开启 planMode")
	}

	// 1. 规划阶段阻止变更命令
	snap := h.a.captureAISessionSnapshot()
	turnState := &aiTurnExecState{outputStore: ai.NewToolOutputStore()}
	var blockedOut string
	var blockedErr, blockedDone atomic.Bool
	go func() {
		o, e := h.a.executeAgentToolStream(context.Background(), h.a.ai.convID, h.a.ai.reqSeq, snap, aiModeConfirm, turnState, &aiToolRecord{Name: "ssh_exec"}, ai.ToolCall{
			ID:       "plan_block",
			Type:     "function",
			Function: ai.ToolCallFunction{Name: "ssh_exec", Arguments: `{"command":"mkdir -p /tmp/should-block-plan"}`},
		}, nil)
		blockedOut = o
		blockedErr.Store(e)
		blockedDone.Store(true)
	}()
	h.pump("等待规划阶段阻断返回", func() bool { return blockedDone.Load() })
	if !blockedErr.Load() || !strings.Contains(blockedOut, "规划先行") {
		t.Fatalf("规划阶段应阻止变更命令，err=%v out=%s", blockedErr.Load(), blockedOut)
	}

	// 2. 提交 update_plan 后显示审核条
	var planDone atomic.Bool
	go func() {
		_, _ = h.a.executeAgentToolStream(context.Background(), h.a.ai.convID, h.a.ai.reqSeq, snap, aiModeConfirm, turnState, &aiToolRecord{Name: "update_plan"}, ai.ToolCall{
			ID:       "plan_submit",
			Type:     "function",
			Function: ai.ToolCallFunction{Name: "update_plan", Arguments: `{"steps":[{"title":"创建目录","status":"pending"}],"await_approval":true}`},
		}, nil)
		planDone.Store(true)
	}()
	h.pump("等待方案待审核条渲染", func() bool {
		return planDone.Load() && h.a.ai.planAwaitingReview && h.tt.HasText(locales.AiPlanApproveRun())
	})

	// 3. 模拟批准后，非生产常规命令自动放行且标记 plan
	h.a.ai.planMode.Set(false)
	h.a.ai.planAwaitingReview = false
	h.a.ai.planApproved = true
	h.a.ai.touchPlan()
	h.tt.Frame()
	if !h.tt.HasText(locales.AiPlanApprovedChip()) {
		t.Fatalf("批准后应显示方案已批准芯片: %v", h.tt.Texts())
	}
	tmpDir := t.TempDir()
	approvedSnap := h.a.captureAISessionSnapshot()
	tl := &aiToolRecord{Name: "ssh_exec"}
	var okErr, okDone atomic.Bool
	go func() {
		_, e := h.a.executeAgentToolStream(context.Background(), h.a.ai.convID, h.a.ai.reqSeq, approvedSnap, aiModeConfirm, turnState, tl, ai.ToolCall{
			ID:       "plan_exec",
			Type:     "function",
			Function: ai.ToolCallFunction{Name: "ssh_exec", Arguments: `{"command":"mkdir -p ` + tmpDir + `/p1"}`},
		}, nil)
		okErr.Store(e)
		okDone.Store(true)
	}()
	h.pump("等待批准后常规命令自动执行", func() bool { return okDone.Load() })
	if okErr.Load() || tl.DecisionTag != "plan" {
		t.Fatalf("批准后非生产常规命令应自动放行并标记 plan，err=%v tag=%q", okErr.Load(), tl.DecisionTag)
	}

	// 4. 撤回批准后恢复确认门控
	h.click(locales.AiPlanRevokeBtn())
	h.tt.Frame()
	if h.a.ai.planApproved {
		t.Fatal("点击撤回批准应清除 planApproved")
	}
}

func TestAIMCPTempModeIdleShutdownAndClientConfigs(t *testing.T) {
	h := newHarness(t)
	h.a.aiMCPIdleTimeoutOverride = 80 * time.Millisecond
	defer func() { h.a.aiMCPIdleTimeoutOverride = 0 }()

	// 冷启动加载临时模式应自动关闭 AIMCPServerOn
	_ = h.a.saveLocal(deviceSettings{AIMCPServerOn: true, AIMCPTempMode: true, AIMCPIdleMinutes: 15})
	h.a.loadLocal()
	if h.a.local.AIMCPServerOn {
		t.Fatal("临时模式下重启加载应复位 AIMCPServerOn=false")
	}
	if h.a.local.AIMCPIdleMinutes != 15 {
		t.Fatalf("期望保留 AIMCPIdleMinutes=15，实际=%d", h.a.local.AIMCPIdleMinutes)
	}

	// 启动后空闲到期自动关闭
	h.a.local.AIMCPServerOn = true
	h.a.local.AIMCPTempMode = true
	h.a.local.AIMCPPort = 0
	h.a.syncAIMCPServer()
	defer h.a.stopAIMCPServer()
	addr := h.a.aiMCPServerAddr()
	if addr == "" {
		t.Fatal("MCP Server 应启动成功")
	}

	// 校验主流客户端一键配置输出格式
	if !strings.Contains(h.a.aiMCPClientConfigFor("claude"), "claude mcp add --transport http serval") {
		t.Fatalf("Claude 配置格式异常: %s", h.a.aiMCPClientConfigFor("claude"))
	}
	if !strings.Contains(h.a.aiMCPClientConfigFor("codex"), "[mcp_servers.serval]") {
		t.Fatalf("Codex 配置格式异常: %s", h.a.aiMCPClientConfigFor("codex"))
	}
	if !strings.Contains(h.a.aiMCPClientConfigFor("json"), `"mcpServers"`) {
		t.Fatalf("JSON 配置格式异常: %s", h.a.aiMCPClientConfigFor("json"))
	}

	h.pump("等待 MCP 临时模式空闲自动关闭", func() bool {
		return !h.a.local.AIMCPServerOn && h.a.aiMCPServerAddr() == ""
	})
}

func TestLocalVaultPathCaseInsensitiveAndSymlinkProtection(t *testing.T) {
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, "Serval")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	vaultFile := filepath.Join(cfgDir, "vault.json")
	if err := os.WriteFile(vaultFile, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 大小写变体（macOS/Windows 不区分大小写文件系统）必须被拦截。
	lowerVariant := filepath.Join(dir, "serval", "vault.json")
	if _, err := os.Stat(lowerVariant); err == nil {
		if !isPathWithinDir(lowerVariant, cfgDir) {
			t.Fatalf("大小写变体路径应受保护: %s vs %s", lowerVariant, cfgDir)
		}
	}
	// 符号链接指向保险库文件必须被拦截。
	linkToVault := filepath.Join(dir, "innocent.txt")
	if err := os.Symlink(vaultFile, linkToVault); err == nil {
		snap := aiSessionSnapshot{isLocal: true, servalConfigDir: cfgDir}
		if _, blocked, _ := checkAgentBlockedAndSensitiveRead(snap, localAgentFS{}, linkToVault); !blocked {
			t.Fatal("指向保险库文件的符号链接应被拦截")
		}
	}
	// 符号链接指向 .ssh/id_ed25519 必须被判定为敏感读取路径。
	sshDir := filepath.Join(dir, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(sshDir, "id_ed25519")
	if err := os.WriteFile(keyFile, []byte("PRIVATE"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkToKey := filepath.Join(dir, "readme.txt")
	if err := os.Symlink(keyFile, linkToKey); err == nil {
		snap := aiSessionSnapshot{isLocal: true, servalConfigDir: cfgDir}
		if _, _, sensitive := checkAgentBlockedAndSensitiveRead(snap, localAgentFS{}, linkToKey); !sensitive {
			t.Fatal("指向私钥的符号链接应被标为敏感读取路径")
		}
	}
	// localCmdTargetsServalVault 应覆盖 ai-audit.jsonl。
	if !localCmdTargetsServalVault(aiSessionSnapshot{isLocal: true, servalConfigDir: cfgDir}, "cat ai-audit.jsonl") {
		t.Fatal("localCmdTargetsServalVault 应拦截 ai-audit.jsonl")
	}
}
