package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"serval/locales"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"serval/core/ai"
	"serval/core/aimcp"
	"serval/core/hosts"

	"github.com/egoist/mygo/ui"
)

const aiMCPTokenSecretKey = "ai-mcp-token"

// defaultAIMCPPort 是内置 MCP Server 的默认固定监听端口。固定端口让外部客户端
// 配置（URL + Bearer 令牌）重启应用后无需重抄；服务仍只监听回环并校验令牌，
// 端口可预测不降低安全性。0 仅表示未设置，加载本机设置时规范化为此端口。
const defaultAIMCPPort = 18765

const (
	defaultAIMCPIdleMinutes = 30
	minAIMCPIdleMinutes     = 5
	maxAIMCPIdleMinutes     = 240
)

func effectiveAIMCPIdleMinutes(mins int) int {
	if mins >= minAIMCPIdleMinutes && mins <= maxAIMCPIdleMinutes {
		return mins
	}
	return defaultAIMCPIdleMinutes
}

func parseAIMCPIdleMinutes(text string) (int, error) {
	t := strings.TrimSpace(text)
	if t == "" {
		return defaultAIMCPIdleMinutes, nil
	}
	n, err := strconv.Atoi(t)
	if err != nil || n < minAIMCPIdleMinutes || n > maxAIMCPIdleMinutes {
		return 0, fmt.Errorf("%s", locales.AiMCPIdleInvalid())
	}
	return n, nil
}

// effectiveAIMCPPort 把端口规范化为可用值：合法端口原样返回，0 或越界值回退默认端口。
func effectiveAIMCPPort(port int) int {
	if port >= 1 && port <= 65535 {
		return port
	}
	return defaultAIMCPPort
}

// parseAIMCPPort 解析设置页输入的监听端口：空文本恢复默认端口，其余必须在 1–65535 内。
func parseAIMCPPort(text string) (int, error) {
	t := strings.TrimSpace(text)
	if t == "" {
		return defaultAIMCPPort, nil
	}
	n, err := strconv.Atoi(t)
	if err != nil || n < 1 || n > 65535 {
		return 0, fmt.Errorf("%s", locales.McpPortInvalid(strconv.Quote(t)))
	}
	return n, nil
}

// applyAIMCPPort 保存新监听端口并即时重启内置 MCP Server。
// 校验失败或保存失败时返回中文原因且不改动当前监听；端口未变化时不重启。
func (a *app) applyAIMCPPort(text string) (int, bool, error) {
	port, err := parseAIMCPPort(text)
	if err != nil {
		return 0, false, err
	}
	if port == a.local.AIMCPPort {
		return port, false, nil
	}
	next := a.local
	next.AIMCPPort = port
	if err := a.saveLocal(next); err != nil {
		return port, false, fmt.Errorf("%s", locales.McpPortSaveFailed(err.Error()))
	}
	a.syncAIMCPServer()
	if a.local.AIMCPServerOn && a.vaultOpen() {
		if msg := a.aiMCPLastErr(); msg != "" {
			return port, true, fmt.Errorf("%s", locales.McpPortBindFailed(msg))
		}
	}
	return port, true, nil
}

type aiMCPExternalTool struct {
	Server   aimcp.ServerConfig
	Spec     aimcp.ToolSpec
	FullName string // mcp__<serverID>__<toolName>
}

type aiMCPState struct {
	mu          sync.Mutex
	server      *aimcp.Server
	token       string
	extTools    []aiMCPExternalTool
	outputStore *ai.ToolOutputStore
	redactor    *ai.RedactSession
	idleTimer   *time.Timer
	tabLocks    map[int]*sync.Mutex
	openedTabs  map[int]mcpOpenedTab
	lastErr     string
}

func generateRandomMCPToken() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("serval-mcp-%d", time.Now().UnixNano())
}

func (a *app) ensureAIMCPState() *aiMCPState {
	a.aiMCPOnce.Do(func() {
		if a.aiMCP == nil {
			a.aiMCP = &aiMCPState{}
		}
	})
	return a.aiMCP
}

func (a *app) aiMCPToken() string {
	st := a.ensureAIMCPState()
	st.mu.Lock()
	if st.token != "" {
		tok := st.token
		st.mu.Unlock()
		return tok
	}
	st.mu.Unlock()

	if a.device != nil && a.deviceAvailable() {
		if v, err := a.device.Get(aiMCPTokenSecretKey); err == nil && strings.TrimSpace(string(v)) != "" {
			st.mu.Lock()
			st.token = strings.TrimSpace(string(v))
			st.mu.Unlock()
			return st.token
		}
	}
	tok := generateRandomMCPToken()
	if a.device != nil && a.deviceAvailable() {
		_ = a.device.Set(aiMCPTokenSecretKey, []byte(tok))
	}
	st.mu.Lock()
	st.token = tok
	st.mu.Unlock()
	return tok
}

func (a *app) resetAIMCPToken() {
	tok := generateRandomMCPToken()
	if a.device != nil && a.deviceAvailable() {
		_ = a.device.Set(aiMCPTokenSecretKey, []byte(tok))
	}
	st := a.ensureAIMCPState()
	st.mu.Lock()
	st.token = tok
	st.mu.Unlock()
	a.stopAIMCPServer()
	a.syncAIMCPServer()
}

func (a *app) aiMCPServerAddr() string {
	st := a.ensureAIMCPState()
	st.mu.Lock()
	srv := st.server
	st.mu.Unlock()
	if srv == nil {
		return ""
	}
	return srv.Addr()
}

func (a *app) aiMCPClientConfigJSON() string {
	addr := a.aiMCPServerAddr()
	tok := a.aiMCPToken()
	cfg := map[string]any{
		"mcpServers": map[string]any{
			"serval": map[string]any{
				"url": "http://" + addr + "/mcp",
				"headers": map[string]string{
					"Authorization": "Bearer " + tok,
				},
			},
		},
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	return string(b)
}

func (a *app) aiMCPClaudeCommand() string {
	addr := a.aiMCPServerAddr()
	tok := a.aiMCPToken()
	return fmt.Sprintf(`claude mcp add --transport http serval http://%s/mcp --header "Authorization: Bearer %s"`, addr, tok)
}

func (a *app) aiMCPCodexConfigTOML() string {
	addr := a.aiMCPServerAddr()
	tok := a.aiMCPToken()
	return fmt.Sprintf("[mcp_servers.serval]\nurl = \"http://%s/mcp\"\nhttp_headers = { Authorization = \"Bearer %s\" }", addr, tok)
}

func (a *app) aiMCPClientConfigFor(kind string) string {
	switch kind {
	case "claude":
		return a.aiMCPClaudeCommand()
	case "codex":
		return a.aiMCPCodexConfigTOML()
	default:
		return a.aiMCPClientConfigJSON()
	}
}

func (a *app) mcpIdleTimeout() time.Duration {
	if a.aiMCPIdleTimeoutOverride > 0 {
		return a.aiMCPIdleTimeoutOverride
	}
	return time.Duration(effectiveAIMCPIdleMinutes(a.local.AIMCPIdleMinutes)) * time.Minute
}

func (a *app) resetAIMCPIdleTimerLocked(st *aiMCPState) {
	if st.idleTimer != nil {
		st.idleTimer.Stop()
		st.idleTimer = nil
	}
	if !a.local.AIMCPTempMode || st.server == nil {
		return
	}
	timeout := a.mcpIdleTimeout()
	mins := effectiveAIMCPIdleMinutes(a.local.AIMCPIdleMinutes)
	srv := st.server
	st.idleTimer = time.AfterFunc(timeout, func() {
		a.post(func() {
			if !a.local.AIMCPServerOn || !a.local.AIMCPTempMode {
				return
			}
			cur := a.ensureAIMCPState()
			cur.mu.Lock()
			stillSame := cur.server == srv
			cur.mu.Unlock()
			if !stillSame {
				return
			}
			next := a.local
			next.AIMCPServerOn = false
			_ = a.saveLocal(next)
			a.stopAIMCPServer()
			a.toast(ui.Toast{Title: locales.AiMCPIdleStoppedToast(mins)})
		})
	})
}

func (a *app) touchAIMCPActivity() {
	if a.aiMCP == nil || !a.local.AIMCPTempMode {
		return
	}
	st := a.ensureAIMCPState()
	st.mu.Lock()
	a.resetAIMCPIdleTimerLocked(st)
	st.mu.Unlock()
}

func (a *app) aiMCPLastErr() string {
	st := a.ensureAIMCPState()
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.lastErr
}

func (a *app) setAIMCPLastErr(msg string) {
	st := a.ensureAIMCPState()
	st.mu.Lock()
	st.lastErr = msg
	st.mu.Unlock()
}

// mcpCustomToolSpecs 返回 MCP 专属工具（非内部 Agent 工具）的规格，按档位裁剪。
func mcpCustomToolSpecs(tier string) []aimcp.ToolSpec {
	var specs []aimcp.ToolSpec
	if mcpToolAllowed(tier, "hosts_list") {
		specs = append(specs, aimcp.ToolSpec{
			Name:        "hosts_list",
			Description: "列出保险库中保存的主机目录（名称、地址、端口、协议、用户、生产标记、AI 策略等元数据，不含密码、私钥与验证码秘密）。先用此工具获取 host_id，再用 sessions_open 打开会话。",
			InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
		})
	}
	if mcpToolAllowed(tier, "sessions_open") {
		specs = append(specs, aimcp.ToolSpec{
			Name:        "sessions_open",
			Description: "在 Serval 中为指定已保存主机打开一个新终端会话（需人工审批确认）。只接受 hosts_list 返回的 host_id，不接受任意地址或密码；需要补录凭据或确认主机指纹时返回 needs_user_action 而非挂起。",
			InputSchema: json.RawMessage(`{
				"type":"object",
				"properties":{
					"host_id":{"type":"string","description":"hosts_list 返回的主机 ID"},
					"activate":{"type":"boolean","description":"打开后是否切换到该标签，默认 true"},
					"cwd":{"type":"string","description":"可选初始目录，就绪后在终端执行 cd"},
					"reason":{"type":"string","description":"打开会话的原因（中文）"}
				},
				"required":["host_id"]
			}`),
		})
	}
	if mcpToolAllowed(tier, "sessions_close") {
		specs = append(specs, aimcp.ToolSpec{
			Name:        "sessions_close",
			Description: "关闭一个由 MCP sessions_open 打开的终端标签。只能关闭 MCP 自己打开的标签，用户手动打开的标签会被拒绝。",
			InputSchema: json.RawMessage(`{
				"type":"object",
				"properties":{
					"tab_id":{"type":"integer","description":"sessions_open 返回的 tab_id"},
					"reason":{"type":"string","description":"关闭原因（中文）"}
				},
				"required":["tab_id"]
			}`),
		})
	}
	return specs
}

func (a *app) syncAIMCPServer() {
	if !a.local.AIMCPServerOn || !a.vaultOpen() {
		a.stopAIMCPServer()
		return
	}
	// 每次同步都按当前端口/档位重启监听：避免改端口或改档位后旧监听残留、tools/list 不刷新。
	a.stopAIMCPServer()

	tok := a.aiMCPToken()
	tier := a.mcpCapabilityTier()
	var specs []aimcp.ToolSpec
	for _, td := range agentToolDefinitions() {
		if mcpToolAllowed(tier, td.Function.Name) {
			specs = append(specs, aimcp.ToolSpec{
				Name:        td.Function.Name,
				Description: td.Function.Description,
				InputSchema: td.Function.Parameters,
			})
		}
	}
	specs = append(specs, mcpCustomToolSpecs(tier)...)

	srv := aimcp.NewServer(tok, specs, a.handleBuiltinMCPToolCall)
	srv.Version = appVersion
	if _, err := srv.Start(a.local.AIMCPPort); err != nil {
		a.setAIMCPLastErr(err.Error())
		return
	}
	a.setAIMCPLastErr("")
	st := a.ensureAIMCPState()
	st.mu.Lock()
	st.server = srv
	st.redactor = a.newAIRedactSession()
	a.resetAIMCPIdleTimerLocked(st)
	st.mu.Unlock()
}

func (a *app) stopAIMCPServer() {
	if a.aiMCP == nil {
		return
	}
	a.aiMCP.mu.Lock()
	srv := a.aiMCP.server
	a.aiMCP.server = nil
	if a.aiMCP.idleTimer != nil {
		a.aiMCP.idleTimer.Stop()
		a.aiMCP.idleTimer = nil
	}
	if a.aiMCP.redactor != nil {
		a.aiMCP.redactor.Reset()
		a.aiMCP.redactor = nil
	}
	if a.aiMCP.outputStore != nil {
		a.aiMCP.outputStore.Clear()
		a.aiMCP.outputStore = nil
	}
	a.aiMCP.mu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
}

// clearAIMCPState 在锁库时彻底清理内置 MCP 的令牌、外部工具定义（含 Header 秘密）、输出缓存与会话状态。
func (a *app) clearAIMCPState() {
	if a.aiMCP == nil {
		return
	}
	a.aiMCP.mu.Lock()
	a.aiMCP.token = ""
	a.aiMCP.extTools = nil
	if a.aiMCP.outputStore != nil {
		a.aiMCP.outputStore.Clear()
		a.aiMCP.outputStore = nil
	}
	a.aiMCP.openedTabs = nil
	a.aiMCP.tabLocks = nil
	a.aiMCP.lastErr = ""
	a.aiMCP.mu.Unlock()
}

// withMCPCallTabContext 给显式指定目标标签的工具结果加上归属信息，方便多标签时分清来源。
// JSON 对象把 tab_id/host_name 注入字段、JSON 数组包成带 items 的对象，保持结果仍是
// 合法 JSON（否则文本前缀会让 MCP Server 无法同步填充 structuredContent）；
// 纯文本沿用行首前缀。用 UseNumber 解码，避免大整数（磁盘字节数等）在 float64 中丢精度。
func withMCPCallTabContext(out string, tabID int, hostName string) string {
	trimmed := strings.TrimSpace(out)
	switch {
	case strings.HasPrefix(trimmed, "{"):
		dec := json.NewDecoder(strings.NewReader(trimmed))
		dec.UseNumber()
		var obj map[string]any
		if dec.Decode(&obj) == nil {
			obj["tab_id"] = json.Number(strconv.Itoa(tabID))
			obj["host_name"] = hostName
			if b, err := json.MarshalIndent(obj, "", "  "); err == nil {
				return string(b)
			}
		}
	case strings.HasPrefix(trimmed, "["):
		dec := json.NewDecoder(strings.NewReader(trimmed))
		dec.UseNumber()
		var arr []any
		if dec.Decode(&arr) == nil {
			wrapped := map[string]any{
				"tab_id":    json.Number(strconv.Itoa(tabID)),
				"host_name": hostName,
				"items":     arr,
			}
			if b, err := json.MarshalIndent(wrapped, "", "  "); err == nil {
				return string(b)
			}
		}
	}
	return fmt.Sprintf("[tab_id=%d host_name=%s]\n%s", tabID, hostName, out)
}

func (a *app) handleBuiltinMCPToolCall(ctx context.Context, name string, args json.RawMessage) (string, bool) {
	// 档位、活跃定时器、锁库状态全部在主线程读取，避免 HTTP goroutine 直读 a.vault / a.local / a.settings 竞态。
	var tier string
	var vaultLocked bool
	if err := a.runMainSync(ctx, func() {
		if !a.vaultOpen() {
			vaultLocked = true
			return
		}
		a.touchAIMCPActivity()
		tier = a.mcpCapabilityTier()
	}); err != nil {
		return "读取 MCP 能力档位失败：" + err.Error(), true
	}
	if vaultLocked {
		return "vault_locked: Serval 保险库已锁定，无法访问会话", true
	}
	if !mcpToolAllowed(tier, name) {
		return fmt.Sprintf("%s: 工具 %q 未在当前能力档位 (%s) 开放", mcpErrCapabilityDenied, name, tier), true
	}
	switch name {
	case "hosts_list", "sessions_open", "sessions_close":
		a.pruneMCPOpenedTabs(ctx)
		return a.handleMCPCustomTool(ctx, name, args)
	}

	tabID, paneID, hasTabArg := mcpTabTargetArgs(args)
	var snap aiSessionSnapshot
	var mode aiPermissionMode
	var redact bool
	var hostID string
	var tabMissing bool
	var denyRe, customRedactRe []*regexp.Regexp
	if err := a.runMainSync(ctx, func() {
		if !a.vaultOpen() {
			vaultLocked = true
			return
		}
		mode = a.ai.mode.Peek()
		redact = !a.local.DisableAIRedact
		_, denyRe, customRedactRe = a.compiledAIRegexes()
		if hasTabArg {
			t := a.tabByID(tabID)
			if t == nil {
				tabMissing = true
				return
			}
			hostID = t.host.ID
			snap = a.buildMCPSnapshotForTab(t, paneID)
		} else {
			snap = a.captureAISessionSnapshot()
			if cur := a.current(); cur != nil {
				hostID = cur.host.ID
			}
		}
		snap.isMCP = true
		snap.planApproved = false
		snap.liveSessionAllowed = nil
	}); err != nil {
		return "获取活动会话失败：" + err.Error(), true
	}
	if vaultLocked {
		return "vault_locked: Serval 保险库已锁定，无法访问会话", true
	}
	if tabMissing {
		a.recordAIAudit(aiAuditEntry{Source: "mcp", Tool: name, Mode: mode.label(), ApprovedBy: "blocked", Summary: fmt.Sprintf("tab_id=%d", tabID), Outcome: "error"})
		return fmt.Sprintf("%s: 未找到 tab_id=%d 的终端标签（先用 sessions_list 查看）", mcpErrTabNotFound, tabID), true
	}
	if !aiHostAllowed(snap.hostAIPolicy, false) && name != "sessions_list" {
		a.recordAIAudit(aiAuditEntry{Source: "mcp", Host: snap.hostName, Mode: mode.label(), Tool: name, ApprovedBy: "blocked", Summary: "host AIPolicy=" + snap.hostAIPolicy, Outcome: "error", TabID: snap.tabID, HostID: hostID})
		return fmt.Sprintf("%s: 当前主机策略禁止外部 MCP 访问", mcpErrPolicyDisabled), true
	}

	// 外部 MCP 调用的非只读操作强制走 Confirm 审批门（绝不静默自动执行）
	mcpMode := mode
	if snap.liveMode > mcpMode {
		mcpMode = snap.liveMode
	}
	if mcpMode == aiModeAuto {
		mcpMode = aiModeConfirm
	}
	if snap.hostAIPolicy == hosts.AIPolicyReadOnly || snap.tabReadOnly {
		mcpMode = aiModeObserver
	}

	// 按目标标签串行化：同一标签上的 MCP 调用不与彼此交错（与用户/AP 面板为不同通道，仍受其模式约束）。
	lockIDs := mcpLockIDsForTool(name, args, snap)
	unlock := a.lockMCPTabs(lockIDs)
	defer unlock()

	st := a.ensureAIMCPState()
	st.mu.Lock()
	mcpRedactor := st.redactor
	st.mu.Unlock()
	turnState := &aiTurnExecState{
		isMCP:        true,
		explicitTab:  hasTabArg,
		outputStore:  a.mcpSharedOutputStore(),
		redact:       redact,
		customRedact: customRedactRe,
		redactor:     mcpRedactor,
		denyRegex:    denyRe,
	}
	defer turnState.close()

	call := ai.ToolCall{
		ID:   "mcp_" + name,
		Type: "function",
		Function: ai.ToolCallFunction{
			Name:      name,
			Arguments: strings.TrimSpace(string(args)),
		},
	}
	if call.Function.Arguments == "" {
		call.Function.Arguments = "{}"
	}

	out, isErr := a.executeAgentToolStream(ctx, "", 0, snap, mcpMode, turnState, nil, call, nil)
	if snap.tabID > 0 {
		a.mcpMarkTabUsed(snap.tabID)
	}
	outcome := "ok"
	if isErr {
		outcome = "error"
	}
	a.recordAIAudit(aiAuditEntry{
		Source:     "mcp",
		Host:       snap.hostName,
		TabID:      snap.tabID,
		HostID:     hostID,
		Mode:       mcpMode.label(),
		Tool:       name,
		ApprovedBy: "mcp-gate",
		Summary:    name + " " + call.Function.Arguments,
		Outcome:    outcome,
	})
	if hasTabArg && !isErr && name != "sessions_list" {
		out = withMCPCallTabContext(out, tabID, snap.hostName)
	}
	return out, isErr
}

// mcpLockIDsForTool 返回本次调用需要串行化的标签集合。
func mcpLockIDsForTool(name string, args json.RawMessage, snap aiSessionSnapshot) []int {
	switch name {
	case "sessions_list", "tool_output_read":
		return nil
	case "session_read":
		if id, _, has := mcpTabTargetArgs(args); has {
			return []int{id}
		}
		return nil
	case "multi_host_exec":
		return mcpMultiTabIDs(args)
	default:
		if snap.hasTab && snap.tabID > 0 {
			return []int{snap.tabID}
		}
		if id, _, has := mcpTabTargetArgs(args); has {
			return []int{id}
		}
		return nil
	}
}

// mcpStdioFingerprint 计算外部 stdio MCP Server 配置的稳定指纹，用于本机显式信任校验。
func mcpStdioFingerprint(cfg aimcp.ServerConfig) string {
	sum := sha256.Sum256([]byte(cfg.ID + "\x00" + strings.TrimSpace(cfg.Command) + "\x00" + strings.Join(cfg.Args, "\x00")))
	return hex.EncodeToString(sum[:])
}

// isExternalMCPServerAllowed 判断外部 MCP Server 在本机是否允许连接（仅主线程调用）。
// stdio 命令必须已在本机 device.json 的 TrustedMCPStdio 中显式授权，防止同步来的配置静默执行本机命令。
func (a *app) isExternalMCPServerAllowed(srv aimcp.ServerConfig) bool {
	if !srv.Enabled {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(srv.Kind), "stdio") {
		return slices.Contains(a.local.TrustedMCPStdio, mcpStdioFingerprint(srv))
	}
	u := strings.ToLower(strings.TrimSpace(srv.URL))
	return strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")
}

func (a *app) refreshExternalMCPTools() {
	var servers []aimcp.ServerConfig
	for _, srv := range a.settings.AIMCPServers {
		if a.isExternalMCPServerAllowed(srv) {
			servers = append(servers, srv)
		}
	}
	parentCtx := a.vaultContext()
	go func() {
		var collected []aiMCPExternalTool
		for _, srv := range servers {
			if parentCtx.Err() != nil {
				return
			}
			ctx, cancel := context.WithTimeout(parentCtx, 10*time.Second)
			tools, err := aimcp.ListTools(ctx, srv)
			cancel()
			if err != nil {
				continue
			}
			for _, sp := range tools {
				full := "mcp__" + srv.ID + "__" + sp.Name
				collected = append(collected, aiMCPExternalTool{
					Server:   srv,
					Spec:     sp,
					FullName: full,
				})
			}
		}
		if parentCtx.Err() != nil {
			return
		}
		st := a.ensureAIMCPState()
		st.mu.Lock()
		st.extTools = collected
		st.mu.Unlock()
	}()
}

func (a *app) externalMCPToolDefinitions() []ai.ToolDefinition {
	st := a.ensureAIMCPState()
	st.mu.Lock()
	ext := slices.Clone(st.extTools)
	st.mu.Unlock()
	if len(ext) == 0 {
		return nil
	}
	defs := make([]ai.ToolDefinition, 0, len(ext))
	for _, t := range ext {
		schema := t.Spec.InputSchema
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		defs = append(defs, ai.ToolDefinition{
			Type: "function",
			Function: ai.ToolFunction{
				Name:        t.FullName,
				Description: fmt.Sprintf("[外部 MCP:%s] %s", t.Server.Name, t.Spec.Description),
				Parameters:  schema,
			},
		})
	}
	return defs
}

func (a *app) findExternalMCPTool(fullName string) (aiMCPExternalTool, bool) {
	st := a.ensureAIMCPState()
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, t := range st.extTools {
		if t.FullName == fullName {
			return t, true
		}
	}
	return aiMCPExternalTool{}, false
}
