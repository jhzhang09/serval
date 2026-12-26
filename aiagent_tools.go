package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"serval/locales"
	"strings"
	"sync"
	"time"

	"serval/core/ai"
	"serval/core/hosts"
	"serval/core/sshconn"
	"serval/core/vault"
)

func isLoopbackAIBaseURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func aiHostAllowed(policy string, localModel bool) bool {
	return policy != hosts.AIPolicyDisabled && (policy != hosts.AIPolicyLocalOnly || localModel)
}

func detectInteractivePrompt(s string) bool {
	if s == "" {
		return false
	}
	lines := strings.Split(strings.TrimRight(s, "\r\n"), "\n")
	start := len(lines) - 4
	if start < 0 {
		start = 0
	}
	tail := strings.ToLower(strings.Join(lines[start:], "\n"))
	for _, marker := range []string{
		"password:",
		"passcode:",
		"enter passphrase",
		"[y/n]",
		"(y/n)",
		"yes/no",
		"are you sure you want to continue connecting",
		"[sudo] password",
	} {
		if strings.Contains(tail, marker) {
			return true
		}
	}
	return false
}

func (a *app) execAgentSFTPGrep(ctx context.Context, convID string, seq uint64, snap aiSessionSnapshot, mode aiPermissionMode, turnState *aiTurnExecState, toolRec *aiToolRecord, rawPath, pattern string, maxRes int) (string, bool) {
	afs, err := openAgentFS(snap, turnState)
	if err != nil {
		return err.Error(), true
	}
	root := afs.ResolvePath(turnState.restoreIPs(rawPath), snap.liveDir)
	pattern = turnState.restoreIPs(pattern)
	rootCanon, rootBlocked, rootSensitive := checkAgentBlockedAndSensitiveRead(snap, afs, root)
	if rootBlocked {
		return "出于安全策略，禁止 AI 访问 Serval 配置与加密保险库目录。", true
	}
	approvedSensitive := false
	if rootSensitive {
		if mode == aiModeObserver {
			return fmt.Sprintf("路径 %s 属于敏感凭据位置，当前「只读观察」模式已阻止检索。", root), true
		}
		dec, aErr := a.requestAgentApproval(ctx, snap.tabID, convID, seq, toolRec, approvalExec, "sftp_grep "+root, locales.AiApprovalGrepSensitiveReason(), snap.hostName, "", root, "", true, snap.production, locales.AiApprovalGrepSensitiveRisk())
		if aErr != nil || !dec.approved {
			if toolRec != nil {
				_ = a.runMainSync(ctx, func() { toolRec.Status = toolDenied; toolRec.syncUI() })
			}
			return "用户拒绝检索该敏感路径。", true
		}
		if toolRec != nil {
			_ = a.runMainSync(ctx, func() { toolRec.Status = toolRunning; toolRec.syncUI() })
		}
		var reErr string
		var reOK bool
		snap, mode, reErr, reOK = a.revalidateAfterApproval(ctx, snap, mode, turnState, true, false)
		if !reOK {
			return reErr, true
		}
		if mode == aiModeObserver {
			return fmt.Sprintf("路径 %s 属于敏感凭据位置，等待确认期间已切换为「只读观察」，已阻止检索。", root), true
		}
		approvedSensitive = true
	}
	rx, rxErr := regexp.Compile("(?i)" + pattern)
	if rxErr != nil {
		rx = regexp.MustCompile(regexp.QuoteMeta(pattern))
	}
	approvedBase := rootCanon
	if approvedBase == "" {
		approvedBase = root
	}
	inApprovedRoot := func(candCanon, raw string) bool {
		if !approvedSensitive {
			return false
		}
		c := candCanon
		if c == "" {
			c = raw
		}
		if snap.isLocal {
			return isPathWithinDir(c, approvedBase)
		}
		baseClean := path.Clean(approvedBase)
		cClean := path.Clean(c)
		return cClean == baseClean || strings.HasPrefix(cClean, strings.TrimSuffix(baseClean, "/")+"/")
	}

	var matches []string
	var filesScanned int
	const maxFiles = 200
	const maxFileBytes = 512 << 10

	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if len(matches) >= maxRes || filesScanned >= maxFiles || depth > 5 || ctx.Err() != nil {
			return
		}
		dirCanon, blocked, sensitive := checkAgentBlockedAndSensitiveRead(snap, afs, dir)
		if blocked || (sensitive && !inApprovedRoot(dirCanon, dir)) {
			return
		}
		entries, rErr := afs.List(dir)
		if rErr != nil {
			// 可能是单个文件
			if depth == 0 {
				data, _, _, fErr := afs.ReadHead(ctx, dir, maxFileBytes)
				if fErr == nil && !strings.ContainsRune(string(data), '\x00') {
					filesScanned++
					for i, line := range strings.Split(string(data), "\n") {
						if rx.MatchString(line) {
							matches = append(matches, fmt.Sprintf("%s:%d:%s", dir, i+1, strings.TrimRight(line, "\r")))
							if len(matches) >= maxRes {
								return
							}
						}
					}
				}
			}
			return
		}
		for _, ent := range entries {
			if len(matches) >= maxRes || filesScanned >= maxFiles || ctx.Err() != nil {
				return
			}
			name := ent.Name
			if name == "." || name == ".." || name == ".git" || name == "node_modules" {
				continue
			}
			var child string
			if snap.isLocal {
				child = filepath.Join(dir, name)
			} else {
				child = path.Join(dir, name)
			}
			childCanon, blocked, sensitive := checkAgentBlockedAndSensitiveRead(snap, afs, child)
			if blocked || (sensitive && !inApprovedRoot(childCanon, child)) {
				continue
			}
			if ent.IsDir {
				walk(child, depth+1)
				continue
			}
			if ent.Size > maxFileBytes {
				continue
			}
			data, _, _, fErr := afs.ReadHead(ctx, child, maxFileBytes)
			if fErr != nil || strings.ContainsRune(string(data), '\x00') {
				continue
			}
			filesScanned++
			for i, line := range strings.Split(string(data), "\n") {
				if rx.MatchString(line) {
					matches = append(matches, fmt.Sprintf("%s:%d:%s", child, i+1, strings.TrimRight(line, "\r")))
					if len(matches) >= maxRes {
						return
					}
				}
			}
		}
	}
	walk(root, 0)
	if len(matches) == 0 {
		return fmt.Sprintf("在 %s 中未找到匹配 %q 的内容（已扫描 %d 个文件）。", root, pattern, filesScanned), false
	}
	out, _ := ai.StripANSIAndBidi(strings.Join(matches, "\n"))
	redacted, _ := turnState.maybeRedactCount(out)
	return ai.WrapUntrustedOutput("sftp_grep", redacted), false
}

func (a *app) execAgentSFTPFind(ctx context.Context, snap aiSessionSnapshot, turnState *aiTurnExecState, rawPath, pattern string, maxRes int) (string, bool) {
	afs, err := openAgentFS(snap, turnState)
	if err != nil {
		return err.Error(), true
	}
	pattern = turnState.restoreIPs(pattern)
	root := afs.ResolvePath(turnState.restoreIPs(rawPath), snap.liveDir)
	if _, blocked, _ := checkAgentBlockedAndSensitiveRead(snap, afs, root); blocked {
		return "出于安全策略，禁止 AI 访问 Serval 配置与加密保险库目录。", true
	}
	var found []string
	var visited int
	const maxVisited = 600

	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if len(found) >= maxRes || visited >= maxVisited || depth > 6 || ctx.Err() != nil {
			return
		}
		if _, blocked, _ := checkAgentBlockedAndSensitiveRead(snap, afs, dir); blocked {
			return
		}
		entries, rErr := afs.List(dir)
		if rErr != nil {
			return
		}
		for _, ent := range entries {
			if len(found) >= maxRes || visited >= maxVisited || ctx.Err() != nil {
				return
			}
			visited++
			name := ent.Name
			if name == "." || name == ".." || name == ".git" || name == "node_modules" {
				continue
			}
			var child string
			if snap.isLocal {
				child = filepath.Join(dir, name)
			} else {
				child = path.Join(dir, name)
			}
			if _, blocked, _ := checkAgentBlockedAndSensitiveRead(snap, afs, child); blocked {
				continue
			}
			matched, _ := path.Match(pattern, name)
			if !matched && strings.Contains(strings.ToLower(name), strings.ToLower(strings.Trim(pattern, "*"))) {
				matched = !strings.ContainsAny(pattern, "*?[")
			}
			if matched {
				suffix := ""
				if ent.IsDir {
					suffix = "/"
				}
				found = append(found, child+suffix)
			}
			if ent.IsDir {
				walk(child, depth+1)
			}
		}
	}
	walk(root, 0)
	if len(found) == 0 {
		return fmt.Sprintf("在 %s 中未找到匹配 %q 的文件。", root, pattern), false
	}
	out, _ := ai.StripANSIAndBidi(strings.Join(found, "\n"))
	redacted, _ := turnState.maybeRedactCount(out)
	return ai.WrapUntrustedOutput("sftp_find", redacted), false
}

func (a *app) execAgentForwardList(ctx context.Context, snap aiSessionSnapshot, turnState *aiTurnExecState) (string, bool) {
	type fwdItem struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		Kind       string `json:"kind"`
		ListenHost string `json:"listen_host"`
		ListenPort int    `json:"listen_port"`
		TargetHost string `json:"target_host,omitempty"`
		TargetPort int    `json:"target_port,omitempty"`
		Status     string `json:"status"`
	}
	localModel := turnState != nil && turnState.localModel
	var items []fwdItem
	if err := a.runMainSync(ctx, func() {
		for _, f := range a.forwards {
			if f.HostID != "" {
				if h, ok := a.hostByID(f.HostID); ok && !aiHostAllowed(h.AIPolicy, localModel) {
					continue
				}
			}
			items = append(items, fwdItem{
				ID:         f.ID,
				Name:       f.Name,
				Kind:       f.Kind,
				ListenHost: f.BindHost,
				ListenPort: f.BindPort,
				TargetHost: f.TargetHost,
				TargetPort: f.TargetPort,
				Status:     a.forwardStatus(f),
			})
		}
	}); err != nil {
		return "读取端口转发列表失败：" + err.Error(), true
	}
	if len(items) == 0 {
		return "当前没有配置任何端口转发规则。", false
	}
	b, _ := json.MarshalIndent(items, "", "  ")
	return turnState.maybeRedact(string(b)), false
}

func (a *app) execAgentForwardCreate(ctx context.Context, convID string, seq uint64, snap aiSessionSnapshot, mode aiPermissionMode, turnState *aiTurnExecState, toolRec *aiToolRecord, rawArgs string) (string, bool) {
	if snap.takeover {
		return "用户已人工接管终端，Agent 已暂停创建端口转发。", true
	}
	if mode == aiModeObserver {
		return "当前权限模式为「只读观察」，已阻止创建端口转发。", true
	}
	if snap.planMode && !snap.planApproved {
		return "当前处于「规划先行模式（Plan Review）」，已阻止创建端口转发。请先提交方案等待用户批准。", true
	}
	if !snap.hasTab || snap.isLocal || !snap.connected {
		return "创建端口转发需要先连接到一台远程 SSH 主机。", true
	}
	var params struct {
		Kind       string `json:"kind"`
		ListenHost string `json:"listen_host"`
		ListenPort int    `json:"listen_port"`
		TargetHost string `json:"target_host"`
		TargetPort int    `json:"target_port"`
		Name       string `json:"name"`
		Reason     string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(rawArgs), &params); err != nil {
		return "参数解析失败：" + err.Error(), true
	}
	kind := strings.ToLower(strings.TrimSpace(params.Kind))
	switch kind {
	case hosts.ForwardLocal, hosts.ForwardRemote, hosts.ForwardDynamic:
	default:
		return "kind 必须为 local、remote 或 dynamic", true
	}
	if params.ListenPort <= 0 || params.ListenPort > 65535 {
		return "listen_port 必须在 1~65535 之间", true
	}
	if kind != hosts.ForwardDynamic && (params.TargetPort <= 0 || params.TargetPort > 65535) {
		return "local/remote 转发必须指定有效的 target_port", true
	}
	bindHost := strings.TrimSpace(params.ListenHost)
	if bindHost == "" {
		bindHost = "127.0.0.1"
	}
	targetHost := strings.TrimSpace(params.TargetHost)
	if kind != hosts.ForwardDynamic && targetHost == "" {
		targetHost = "127.0.0.1"
	}
	summaryCmd := fmt.Sprintf("%s %s:%d", kind, bindHost, params.ListenPort)
	if kind != hosts.ForwardDynamic {
		summaryCmd += fmt.Sprintf(" -> %s:%d", targetHost, params.TargetPort)
	}
	dec, err := a.requestAgentApproval(ctx, snap.tabID, convID, seq, toolRec, approvalExec, summaryCmd, params.Reason, snap.hostName, "", "", "", false, snap.production, locales.AiApprovalFwdCreateRisk())
	if err != nil || !dec.approved {
		if toolRec != nil {
			_ = a.runMainSync(ctx, func() { toolRec.Status = toolDenied; toolRec.syncUI() })
		}
		a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "forward_create", ApprovedBy: "denied", Summary: summaryCmd, Outcome: "error"})
		return "用户拒绝创建端口转发。", true
	}
	if toolRec != nil {
		_ = a.runMainSync(ctx, func() { toolRec.Status = toolRunning; toolRec.syncUI() })
	}
	var reErr string
	var reOK bool
	snap, mode, reErr, reOK = a.revalidateAfterApproval(ctx, snap, mode, turnState, true, true)
	if !reOK {
		return reErr, true
	}

	var saveErr error
	var fwdID string
	if err := a.runMainSync(ctx, func() {
		t := a.targetTabForSnapshot(snap)
		hostID := ""
		if t != nil {
			hostID = t.host.ID
		}
		name := strings.TrimSpace(params.Name)
		if name == "" {
			name = "AI-" + summaryCmd
		}
		f := hosts.Forward{
			ID:         vault.NewID(),
			Name:       name,
			Kind:       kind,
			HostID:     hostID,
			BindHost:   bindHost,
			BindPort:   params.ListenPort,
			TargetHost: targetHost,
			TargetPort: params.TargetPort,
		}
		fwdID = f.ID
		if err := a.apply(forwardChange(f)); err != nil {
			saveErr = err
			return
		}
		a.ensureForward(f)
	}); err != nil {
		return "创建端口转发失败：" + err.Error(), true
	}
	if saveErr != nil {
		a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "forward_create", ApprovedBy: "user", Summary: summaryCmd, Outcome: "error"})
		return "保存端口转发失败：" + saveErr.Error(), true
	}
	a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "forward_create", ApprovedBy: "user", Summary: summaryCmd, Outcome: "ok"})
	return fmt.Sprintf("已创建并启动端口转发 %s (id=%s)", summaryCmd, fwdID), false
}

func (a *app) execAgentSessionsList(ctx context.Context, turnState *aiTurnExecState) (string, bool) {
	type sessItem struct {
		TabID     int    `json:"tab_id"`
		HostName  string `json:"host_name"`
		Protocol  string `json:"protocol"`
		Connected bool   `json:"connected"`
		Prod      bool   `json:"production,omitempty"`
		AIPolicy  string `json:"ai_policy,omitempty"`
		CWD       string `json:"cwd,omitempty"`
		Active    bool   `json:"active"`
	}
	var items []sessItem
	if err := a.runMainSync(ctx, func() {
		for i, t := range a.tabs {
			if t == nil || !aiHostAllowed(t.host.AIPolicy, turnState != nil && turnState.localModel) {
				continue
			}
			s := snapshotFromTab(t)
			items = append(items, sessItem{
				TabID:     s.tabID,
				HostName:  s.hostName,
				Protocol:  s.protocol,
				Connected: s.connected,
				Prod:      s.production,
				AIPolicy:  s.hostAIPolicy,
				CWD:       s.liveDir,
				Active:    i == a.active,
			})
		}
	}); err != nil {
		return "获取会话列表失败：" + err.Error(), true
	}
	if len(items) == 0 {
		return "当前没有打开的终端标签页。", false
	}
	b, _ := json.MarshalIndent(items, "", "  ")
	return string(b), false
}

func (a *app) execAgentSessionRead(ctx context.Context, turnState *aiTurnExecState, tabID, lines int) (string, bool) {
	if lines <= 0 {
		lines = 40
	}
	if lines > 200 {
		lines = 200
	}
	var text, hostName, policy string
	var found bool
	if err := a.runMainSync(ctx, func() {
		t := a.tabByID(tabID)
		if t == nil || t.focus == nil || t.focus.term == nil {
			return
		}
		found = true
		hostName = tabLabel(t)
		policy = t.host.AIPolicy
		if aiHostAllowed(policy, turnState != nil && turnState.localModel) {
			text = captureTermTail(t.focus.term.Text(), lines)
		}
	}); err != nil {
		return "读取指定会话失败：" + err.Error(), true
	}
	if !found {
		return fmt.Sprintf("未找到 tab_id=%d 的活动终端。", tabID), true
	}
	if !aiHostAllowed(policy, turnState != nil && turnState.localModel) {
		return "目标主机的 AI 策略不允许读取该会话。", true
	}
	clean, _ := ai.StripANSIAndBidi(text)
	if turnState != nil {
		clean, _ = turnState.maybeRedactCount(clean)
	}
	return ai.WrapUntrustedOutput(fmt.Sprintf("session:%d:%s", tabID, hostName), clean), false
}

func (a *app) execAgentMultiHostExec(ctx context.Context, convID string, seq uint64, snap aiSessionSnapshot, mode aiPermissionMode, turnState *aiTurnExecState, toolRec *aiToolRecord, rawArgs string) (string, bool) {
	if snap.takeover {
		return "用户已人工接管终端，Agent 已暂停批量执行。", true
	}
	if mode == aiModeObserver {
		return "当前权限模式为「只读观察」，已阻止批量执行命令。", true
	}
	var params struct {
		TabIDs     []int  `json:"tab_ids"`
		Command    string `json:"command"`
		Reason     string `json:"reason"`
		TimeoutSec int    `json:"timeout_sec"`
	}
	if err := json.Unmarshal([]byte(rawArgs), &params); err != nil {
		return "参数解析失败：" + err.Error(), true
	}
	cmd := strings.TrimSpace(turnState.restoreIPs(params.Command))
	if cmd == "" || len(params.TabIDs) == 0 {
		return "tab_ids 与 command 不能为空", true
	}

	// 先收集目标会话，仅当全部目标皆为本地 Windows 终端时才启用 Windows 规则，
	// 防止 Windows 版 Serval 连接远端 Linux 主机时误走 Fail-Open 分支。
	type targetNode struct {
		snap aiSessionSnapshot
	}
	var candidateTargets []targetNode
	var preSkipped []string
	allLocalWindows := false
	hasLocalWindows := false
	if err := a.runMainSync(ctx, func() {
		seen := map[int]bool{}
		foundAny := false
		allWin := runtime.GOOS == "windows"
		for _, id := range params.TabIDs {
			if seen[id] {
				continue
			}
			seen[id] = true
			t := a.tabByID(id)
			if t == nil {
				preSkipped = append(preSkipped, fmt.Sprintf("tab %d: 不存在", id))
				continue
			}
			foundAny = true
			s := snapshotFromTab(t)
			s.pinnedClient = s.client
			s.servalConfigDir = snap.servalConfigDir
			if t.monitorOpen.Peek() {
				s.monitorStats = t.stats
			}
			if !s.isLocal {
				allWin = false
			} else if runtime.GOOS == "windows" {
				hasLocalWindows = true
			}
			candidateTargets = append(candidateTargets, targetNode{snap: s})
		}
		allLocalWindows = foundAny && allWin
	}); err != nil {
		return "读取目标会话失败：" + err.Error(), true
	}

	anyTargetProd := snap.production
	for _, node := range candidateTargets {
		if node.snap.production {
			anyTargetProd = true
			break
		}
	}
	risk := ai.AnalyzeExecCommand(cmd, ai.SafetyOptions{
		IsWindows:  allLocalWindows,
		Production: anyTargetProd,
		AllowRegex: turnState.allowRegex,
		DenyRegex:  turnState.denyRegex,
	})
	if hasLocalWindows && !allLocalWindows {
		winRisk := ai.AnalyzeExecCommand(cmd, ai.SafetyOptions{
			IsWindows:  true,
			Production: anyTargetProd,
			AllowRegex: turnState.allowRegex,
			DenyRegex:  turnState.denyRegex,
		})
		if winRisk.Level > risk.Level {
			risk.Level = winRisk.Level
			risk.Reasons = append(risk.Reasons, winRisk.Reasons...)
		}
	}
	if snap.planMode && !snap.planApproved && risk.Level != ai.RiskReadOnly {
		return "当前处于「规划先行模式（Plan Review）」，已阻止批量执行变更命令。请先提交方案等待用户批准。", true
	}
	if risk.Level == ai.RiskBlocked {
		a.recordAIAudit(aiAuditEntry{Host: "multi_host", Mode: mode.label(), Tool: "multi_host_exec", ApprovedBy: "blocked", Summary: cmd, Outcome: "error"})
		return "命令命中安全禁止规则，已拦截：" + strings.Join(risk.Reasons, "；"), true
	}

	softEscalate := false
	if risk.SoftGuardReason != "" {
		hits := turnState.recordSoftGuardHit(risk.SoftGuardReason)
		if hits <= 1 {
			a.recordAIAudit(aiAuditEntry{Host: "multi_host", Mode: mode.label(), Tool: "multi_host_exec", ApprovedBy: "soft_guard", Summary: cmd, Outcome: "error"})
			if toolRec != nil {
				_ = a.runMainSync(ctx, func() {
					toolRec.Status = toolSoftGuarded
					toolRec.DecisionTag = "soft_guard"
					toolRec.syncUI()
				})
			}
			return fmt.Sprintf("安全资源护栏已软拦截（未执行）：%s\n建议改写：%s", risk.SoftGuardReason, risk.SoftGuardHint), true
		}
		softEscalate = true
	}

	var targets []targetNode
	skipped := preSkipped
	localModel := turnState != nil && turnState.localModel
	for _, node := range candidateTargets {
		s := node.snap
		if !aiHostAllowed(s.hostAIPolicy, localModel) {
			skipped = append(skipped, fmt.Sprintf("tab %d: 主机策略禁止访问", s.tabID))
			continue
		}
		if s.tabReadOnly {
			skipped = append(skipped, fmt.Sprintf("%s: 终端已开启只读锁定", s.hostName))
			continue
		}
		if s.hostAIPolicy == hosts.AIPolicyReadOnly && risk.Level != ai.RiskReadOnly {
			skipped = append(skipped, fmt.Sprintf("%s: 已配置强制只读策略", s.hostName))
			continue
		}
		if !s.connected || s.protocol == hosts.ProtocolTelnet || s.protocol == hosts.ProtocolSerial || (!s.isLocal && s.client == nil) {
			skipped = append(skipped, fmt.Sprintf("%s: 会话未就绪或不支持 exec", s.hostName))
			continue
		}
		if localCmdTargetsServalVault(s, cmd) {
			skipped = append(skipped, fmt.Sprintf("%s: 命中本地保险库保护", s.hostName))
			continue
		}
		targets = append(targets, node)
	}
	if len(targets) == 0 {
		return "没有可执行的有效目标会话。\n跳过原因：\n- " + strings.Join(skipped, "\n- "), true
	}

	checkHighLoad := func(list []targetNode, c string, r ai.CommandRisk) (bool, []string) {
		var reasons []string
		memHighAny, diskHighAny := false, false
		for _, node := range list {
			st := node.snap.monitorStats
			if st.MemTotalBytes > 0 && float64(st.MemUsedBytes)/float64(st.MemTotalBytes) >= 0.80 && (r.IsHeavyScan || ai.ShouldApplyMemorySandbox(c)) {
				memHighAny = true
			}
			if st.DiskTotalBytes > 0 && float64(st.DiskUsedBytes)/float64(st.DiskTotalBytes) >= 0.90 && r.IsHeavyScan {
				diskHighAny = true
			}
		}
		if memHighAny {
			reasons = append(reasons, locales.AiApprovalHighMemReason())
		}
		if diskHighAny {
			reasons = append(reasons, locales.AiApprovalHighDiskReason())
		}
		return memHighAny || diskHighAny, reasons
	}
	highLoadBrake, highLoadReasons := checkHighLoad(targets, cmd, risk)

	timeout := time.Duration(params.TimeoutSec) * time.Second
	if timeout <= 0 || timeout > 120*time.Second {
		timeout = 20 * time.Second
	}

	// 1. 金丝雀首台验证（不写入 SessionAllowedProgs）
	canary := targets[0].snap
	origCanaryTabID := canary.tabID
	dangerous := risk.Level == ai.RiskDangerous
	needConfirm := dangerous || softEscalate || highLoadBrake || mode == aiModeConfirm || risk.Level != ai.RiskReadOnly || canary.production
	if needConfirm {
		reasons := append([]string(nil), risk.Reasons...)
		if softEscalate {
			reasons = append(reasons, risk.SoftGuardReason)
		}
		reasons = append(reasons, highLoadReasons...)
		dec, err := a.requestAgentApprovalCtx(ctx, snap.tabID, convID, seq, toolRec, approvalExec, cmd, locales.AiApprovalCanaryReason(canary.hostName, params.Reason), canary.hostName, "", "", "", canary.liveDir, canary.hostScope, canary.hostName, int(timeout.Seconds()), dangerous, canary.production, reasons...)
		if err != nil || !dec.approved {
			if toolRec != nil {
				_ = a.runMainSync(ctx, func() { toolRec.Status = toolDenied; toolRec.syncUI() })
			}
			if dec.timedOut {
				return locales.AiApprovalTimeoutErr(), true
			}
			a.recordAIAudit(aiAuditEntry{Host: canary.hostName, Mode: mode.label(), Tool: "multi_host_exec", ApprovedBy: "denied", Summary: cmd, Outcome: "error"})
			return "用户拒绝在金丝雀主机上执行批量命令。", true
		}
		if edited := strings.TrimSpace(dec.editedCmd); edited != "" && edited != cmd {
			// 重验快照使用发起方 tabID（确保高危二次弹窗可见）、allLocalWindows 与 anyTargetProd。
			validateSnap := snap
			validateSnap.isLocal = allLocalWindows
			validateSnap.production = anyTargetProd
			finalCmd, editedRisk, errMsg, ok := a.revalidateEditedExecCommand(ctx, convID, seq, validateSnap, mode, turnState, toolRec, "multi_host_exec", params.Reason, canary.hostName, cmd, edited, dangerous, int(timeout.Seconds()))
			if !ok {
				return errMsg, true
			}
			if snap.planMode && !snap.planApproved && editedRisk.Level != ai.RiskReadOnly {
				return "当前处于「规划先行模式（Plan Review）」，已阻止批量执行编辑后的变更命令。", true
			}
			cmd = finalCmd
			risk = editedRisk
			dangerous = editedRisk.Level == ai.RiskDangerous
			// 重新对所有目标节点校验编辑后的命令（保护保险库路径与强制只读主机）
			filtered := targets[:0]
			for _, node := range targets {
				if localCmdTargetsServalVault(node.snap, cmd) {
					skipped = append(skipped, fmt.Sprintf("%s: 编辑后命中本地保险库保护", node.snap.hostName))
					continue
				}
				if node.snap.tabReadOnly {
					skipped = append(skipped, fmt.Sprintf("%s: 终端已开启只读锁定", node.snap.hostName))
					continue
				}
				if node.snap.hostAIPolicy == hosts.AIPolicyReadOnly && risk.Level != ai.RiskReadOnly {
					skipped = append(skipped, fmt.Sprintf("%s: 已配置强制只读策略", node.snap.hostName))
					continue
				}
				filtered = append(filtered, node)
			}
			targets = filtered
			// 严禁在原金丝雀被过滤后静默换靶到其他主机（可能是生产机）直接执行。
			if len(targets) == 0 || targets[0].snap.tabID != origCanaryTabID {
				return "编辑后的命令在原金丝雀主机上不可执行，已中止批量执行（避免未确认切换目标主机）。", true
			}
			canary = targets[0].snap
		}
		if toolRec != nil {
			_ = a.runMainSync(ctx, func() { toolRec.Status = toolRunning; toolRec.syncUI() })
		}
		var reErr string
		var reOK bool
		snap, mode, reErr, reOK = a.revalidateAfterApproval(ctx, snap, mode, turnState, false, true)
		if !reOK {
			return reErr, true
		}
		canary = a.refreshAISnapshot(ctx, canary)
		if !canary.hasTab || !canary.connected || canary.tabReadOnly || (!canary.isLocal && (canary.client == nil || canary.connectionChanged)) || !aiHostAllowed(canary.hostAIPolicy, localModel) || (canary.hostAIPolicy == hosts.AIPolicyReadOnly && risk.Level != ai.RiskReadOnly) {
			return fmt.Sprintf("等待确认期间金丝雀主机 %s 状态已变更（断连、重连、只读或策略收紧），已中止批量执行。", canary.hostName), true
		}
		targets[0].snap = canary
	}

	runOne := func(s aiSessionSnapshot) (string, bool) {
		eCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		var res sshconn.ExecResult
		var eErr error
		if s.isLocal {
			res, eErr = execLocalCommandStream(eCtx, cmd, s.liveDir, 128<<10, nil)
		} else {
			memLimitKB := 0
			if ai.ShouldApplyMemorySandbox(cmd) {
				memLimitKB = 524288
				if s.monitorStats.MemTotalBytes > 0 && float64(s.monitorStats.MemUsedBytes)/float64(s.monitorStats.MemTotalBytes) >= 0.80 {
					memLimitKB = 262144
				}
			}
			res, eErr = s.client.ExecContextStream(eCtx, wrapRemoteCommandWithSandbox(cmd, s.liveDir, int(timeout.Seconds()), memLimitKB, true), 128<<10, nil)
		}
		if eErr != nil {
			return fmt.Sprintf("### %s (失败)\nerror: %v\n%s", s.hostName, eErr, formatExecResultWithStoreForTab(res, turnState, s.tabID)), true
		}
		return fmt.Sprintf("### %s (exit=%d)\n%s", s.hostName, res.ExitCode, formatExecResultWithStoreForTab(res, turnState, s.tabID)), res.ExitCode != 0
	}

	canaryOut, canaryFailed := runOne(canary)
	if canaryFailed && len(targets) > 1 {
		a.recordAIAudit(aiAuditEntry{Host: canary.hostName, Mode: mode.label(), Tool: "multi_host_exec", ApprovedBy: "user", Summary: cmd, Outcome: "error"})
		return fmt.Sprintf("金丝雀主机 %s 执行失败，已自动中止其余 %d 台执行。\n\n%s", canary.hostName, len(targets)-1, canaryOut), true
	}

	results := []string{canaryOut}
	if len(targets) > 1 {
		anyProd := false
		names := make([]string, 0, len(targets)-1)
		for _, t := range targets[1:] {
			names = append(names, t.snap.hostName)
			if t.snap.production {
				anyProd = true
			}
		}
		if needConfirm || anyProd {
			dec, err := a.requestAgentApproval(ctx, snap.tabID, convID, seq, toolRec, approvalExec, cmd, locales.AiApprovalCanaryPromoReason(len(targets)-1, params.Reason), strings.Join(names, ", "), "", "", "", dangerous, anyProd, risk.Reasons...)
			if err != nil || !dec.approved {
				if toolRec != nil {
					_ = a.runMainSync(ctx, func() { toolRec.Status = toolDenied; toolRec.syncUI() })
				}
				a.recordAIAudit(aiAuditEntry{Host: strings.Join(names, ","), Mode: mode.label(), Tool: "multi_host_exec", ApprovedBy: "denied", Summary: cmd, Outcome: "error"})
				return canaryOut + "\n\n[已取消剩余主机批量执行]", false
			}
			if edited := strings.TrimSpace(dec.editedCmd); edited != "" && edited != cmd {
				return canaryOut + "\n\n[已中止剩余主机执行：第二阶段不支持修改未经过金丝雀验证的命令，请重新发起执行]", true
			}
			if toolRec != nil {
				_ = a.runMainSync(ctx, func() { toolRec.Status = toolRunning; toolRec.syncUI() })
			}
			var reErr string
			var reOK bool
			snap, mode, reErr, reOK = a.revalidateAfterApproval(ctx, snap, mode, turnState, false, true)
			if !reOK {
				return canaryOut + "\n\n[" + reErr + "]", true
			}
		}

		var rest []targetNode
		for _, node := range targets[1:] {
			fresh := a.refreshAISnapshot(ctx, node.snap)
			if !fresh.hasTab || !fresh.connected || fresh.tabReadOnly || (!fresh.isLocal && (fresh.client == nil || fresh.connectionChanged)) || !aiHostAllowed(fresh.hostAIPolicy, localModel) || (fresh.hostAIPolicy == hosts.AIPolicyReadOnly && risk.Level != ai.RiskReadOnly) {
				skipped = append(skipped, fmt.Sprintf("%s: 状态已变更（断连、重连、只读或策略收紧）", node.snap.hostName))
				continue
			}
			node.snap = fresh
			rest = append(rest, node)
		}
		restOut := make([]string, len(rest))
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for i, node := range rest {
			wg.Add(1)
			go func(idx int, s aiSessionSnapshot) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				out, _ := runOne(s)
				restOut[idx] = out
			}(i, node.snap)
		}
		wg.Wait()
		results = append(results, restOut...)
	}

	a.recordAIAudit(aiAuditEntry{Host: fmt.Sprintf("%d 台主机", len(targets)), Mode: mode.label(), Tool: "multi_host_exec", ApprovedBy: "user", Summary: cmd, Outcome: "ok"})
	var b strings.Builder
	b.WriteString(strings.Join(results, "\n\n"))
	if len(skipped) > 0 {
		b.WriteString("\n\n[已跳过]\n- " + strings.Join(skipped, "\n- "))
	}
	return b.String(), false
}
