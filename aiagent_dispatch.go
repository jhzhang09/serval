package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"runtime"
	"serval/core/ai"
	"serval/core/aimcp"
	"serval/core/hosts"
	"serval/core/sshconn"
	"serval/locales"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

func (a *app) revalidateEditedExecCommand(ctx context.Context, convID string, seq uint64, snap aiSessionSnapshot, mode aiPermissionMode, turnState *aiTurnExecState, toolRec *aiToolRecord, toolName, reason, target, origCmd, editedRaw string, wasDangerous bool, timeoutSec int) (finalCmd string, risk ai.CommandRisk, errMsg string, ok bool) {
	edited := strings.TrimSpace(editedRaw)
	if edited == "" || edited == origCmd {
		return origCmd, ai.AnalyzeExecCommand(origCmd, ai.SafetyOptions{
			IsWindows:  snap.isLocal && runtime.GOOS == "windows",
			Production: snap.production,
			AllowRegex: turnState.allowRegex,
			DenyRegex:  turnState.denyRegex,
		}), "", true
	}
	if localCmdTargetsServalVault(snap, edited) {
		a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: toolName, ApprovedBy: "blocked", Summary: edited, Outcome: "error"})
		if toolRec != nil {
			_ = a.runMainSync(ctx, func() { toolRec.Status = toolDenied; toolRec.DecisionTag = "blocked"; toolRec.syncUI() })
		}
		return "", ai.CommandRisk{}, "编辑后的命令命中 Serval 配置/保险库保护规则，已拦截。", false
	}
	editedRisk := ai.AnalyzeExecCommand(edited, ai.SafetyOptions{
		IsWindows:  snap.isLocal && runtime.GOOS == "windows",
		Production: snap.production,
		AllowRegex: turnState.allowRegex,
		DenyRegex:  turnState.denyRegex,
	})
	if editedRisk.Level == ai.RiskBlocked {
		a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: toolName, ApprovedBy: "blocked", Summary: edited, Outcome: "error"})
		if toolRec != nil {
			_ = a.runMainSync(ctx, func() { toolRec.Status = toolDenied; toolRec.DecisionTag = "blocked"; toolRec.syncUI() })
		}
		return "", editedRisk, "编辑后的命令命中安全禁止规则，已拦截：" + strings.Join(editedRisk.Reasons, "；"), false
	}
	if toolRec != nil {
		_ = a.runMainSync(ctx, func() {
			toolRec.Summary = "$ " + edited
			if reason != "" {
				toolRec.Args = reason + "\n$ " + edited
			} else {
				toolRec.Args = "$ " + edited
			}
			toolRec.syncUI()
		})
	}
	if !wasDangerous && editedRisk.Level == ai.RiskDangerous {
		dec2, err2 := a.requestAgentApprovalCtx(ctx, snap.tabID, convID, seq, toolRec, approvalExec, edited, locales.AiApprovalEditedDangerReason(), target, "", "", editedRisk.AllowScope, snap.liveDir, snap.hostScope, snap.hostName, timeoutSec, true, snap.production, editedRisk.Reasons...)
		if err2 != nil || !dec2.approved {
			if toolRec != nil {
				_ = a.runMainSync(ctx, func() { toolRec.Status = toolDenied; toolRec.syncUI() })
			}
			a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: toolName, ApprovedBy: "denied", Summary: edited, Outcome: "error"})
			if err2 != nil && strings.Contains(err2.Error(), locales.AiApprovalTimeoutErr()) {
				return "", editedRisk, locales.AiApprovalTimeoutErr(), false
			}
			return "", editedRisk, "用户取消执行编辑后的高危命令。", false
		}
		if toolRec != nil {
			_ = a.runMainSync(ctx, func() { toolRec.Status = toolRunning; toolRec.syncUI() })
		}
	}
	return edited, editedRisk, "", true
}

func (a *app) executeAgentTool(ctx context.Context, convID string, seq uint64, snap aiSessionSnapshot, mode aiPermissionMode, toolRec *aiToolRecord, tc ai.ToolCall) (string, bool) {
	return a.executeAgentToolStream(ctx, convID, seq, snap, mode, nil, toolRec, tc, nil)
}

func (a *app) executeAgentToolStream(ctx context.Context, convID string, seq uint64, snap aiSessionSnapshot, mode aiPermissionMode, turnState *aiTurnExecState, toolRec *aiToolRecord, tc ai.ToolCall, onProgress func(string)) (string, bool) {
	if turnState == nil {
		var allowRx, denyRx, redactRx []*regexp.Regexp
		var hostGrants []aiPermissionGrant
		if a.hasPost() {
			_ = a.runMainSync(ctx, func() {
				allowRx, denyRx, redactRx = a.compiledAIRegexes()
				hostGrants = slices.Clone(a.settings.AIPermissionGrants)
			})
		} else {
			allowRx, denyRx, redactRx = a.compiledAIRegexes()
			hostGrants = slices.Clone(a.settings.AIPermissionGrants)
		}
		turnState = &aiTurnExecState{
			outputStore:  ai.NewToolOutputStore(),
			redact:       !a.disableAIRedact.Load(),
			allowRegex:   allowRx,
			denyRegex:    denyRx,
			customRedact: redactRx,
			hostGrants:   hostGrants,
		}
		defer turnState.close()
	}
	// 尊重调用方显式指定的 tab_id/pane_id：仅外部 MCP 路径（convID="" 且 seq=0）启用，
	// 内置 AI 面板按其会话所属标签执行、审批弹窗归属不变，避免跨标签串扰。
	if tid, pid, has := mcpTabTargetArgs(json.RawMessage(tc.Function.Arguments)); has && convID == "" && seq == 0 && (tid != snap.tabID || (pid > 0 && pid != snap.paneID)) {
		ns, _, found, aerr := a.snapshotForTabID(ctx, tid, pid)
		if aerr != nil {
			return "获取目标会话失败：" + aerr.Error(), true
		}
		if !found {
			return fmt.Sprintf("%s: 未找到 tab_id=%d 的终端标签", mcpErrTabNotFound, tid), true
		}
		snap = ns
	}
	snap = a.refreshAISnapshot(ctx, snap)
	if tc.Function.Name != "sessions_list" && !aiHostAllowed(snap.hostAIPolicy, turnState != nil && turnState.localModel) {
		return "目标主机的 AI 策略不允许此操作。", true
	}
	if snap.liveMode > mode {
		mode = snap.liveMode
	}
	if snap.hostAIPolicy == hosts.AIPolicyReadOnly || snap.tabReadOnly {
		mode = aiModeObserver
	}
	isMCP := snap.isMCP || (turnState != nil && turnState.isMCP)

	switch tc.Function.Name {
	case "host_info":
		if !snap.hasTab {
			return "当前没有打开的终端标签页。", true
		}
		info := map[string]any{
			"is_local":        snap.isLocal,
			"protocol":        snap.protocol,
			"connected":       snap.connected,
			"term_alive":      snap.termAlive,
			"host_name":       snap.hostName,
			"host_address":    snap.hostAddr,
			"port":            snap.hostPort,
			"user":            snap.liveUser,
			"cwd":             snap.liveDir,
			"sftp_dir":        snap.sftpDir,
			"distro":          snap.distro,
			"production":      snap.production,
			"jump_count":      snap.jumpCount,
			"jump_chain":      snap.jumpChain,
			"active_forwards": snap.activeForwards,
			"pane_count":      snap.paneCount,
		}
		if snap.monitorStats.HasCPU || snap.monitorStats.MemTotalBytes > 0 || snap.monitorStats.DiskTotalBytes > 0 {
			info["monitor_stats"] = map[string]any{
				"cpu_pct":          snap.monitorStats.CPUPercent,
				"mem_used_bytes":   snap.monitorStats.MemUsedBytes,
				"mem_total_bytes":  snap.monitorStats.MemTotalBytes,
				"disk_used_bytes":  snap.monitorStats.DiskUsedBytes,
				"disk_total_bytes": snap.monitorStats.DiskTotalBytes,
				"load_1":           snap.monitorStats.Load1,
				"net_rx_bps":       snap.monitorStats.NetRxBytesPerSec,
				"net_tx_bps":       snap.monitorStats.NetTxBytesPerSec,
			}
		}
		b, _ := json.MarshalIndent(info, "", "  ")
		return string(b), false

	case "terminal_read":
		var params struct {
			Lines int `json:"lines"`
		}
		_ = json.Unmarshal([]byte(tc.Function.Arguments), &params)
		lines := params.Lines
		if lines <= 0 {
			lines = 60
		}
		if lines > 200 {
			lines = 200
		}
		var text, user, dir string
		var found, closed bool
		if err := a.runMainSync(ctx, func() {
			t := a.targetTabForSnapshot(snap)
			if t == nil {
				return
			}
			var targetPane *pane
			if snap.paneID > 0 && t.root != nil {
				targetPane, _, _ = paneLeafIndexAndFind(t.root, snap.paneID)
				if targetPane == nil {
					closed = true
					return
				}
			} else {
				targetPane = t.focus
			}
			if targetPane == nil || targetPane.term == nil {
				return
			}
			found = true
			user, dir = paneUserAndDir(t, targetPane)
			text = captureTermTail(targetPane.term.Text(), lines)
		}); err != nil {
			return "读取终端超时或已取消", true
		}
		if closed {
			return "已绑定的终端窗格已关闭，操作已中止，避免误读其他分屏窗格。", true
		}
		if !found {
			return "当前没有可用的活动终端窗格。", true
		}
		if strings.TrimSpace(text) == "" {
			return fmt.Sprintf("user=%s cwd=%s\n（当前终端屏幕暂无输出）", user, dir), false
		}
		cleanText, _ := ai.StripANSIAndBidi(text)
		redactedText, rc := turnState.maybeRedactCount(cleanText)
		if rc > 0 && toolRec != nil {
			_ = a.runMainSync(ctx, func() { toolRec.RedactedCount += rc; toolRec.syncUI() })
		}
		return fmt.Sprintf("user=%s cwd=%s\n%s", user, dir, ai.WrapUntrustedOutput("terminal_read", redactedText)), false

	case "ssh_exec":
		var params struct {
			Command    string `json:"command"`
			Reason     string `json:"reason"`
			TimeoutSec int    `json:"timeout_sec"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &params); err != nil {
			return "参数解析失败：" + err.Error(), true
		}
		cmd := strings.TrimSpace(turnState.restoreIPs(params.Command))
		if cmd == "" {
			return "command 不能为空", true
		}
		if !snap.hasTab || !snap.connected {
			return "当前没有已连接的终端会话，无法执行命令。", true
		}
		if snap.protocol == hosts.ProtocolTelnet || snap.protocol == hosts.ProtocolSerial {
			return fmt.Sprintf("当前会话协议为 %s，不支持后台 ssh_exec。请使用 terminal_read 读取屏幕输出，或用 terminal_insert 将单行命令填入终端供用户确认后执行。", snap.protocol), true
		}
		if !snap.isLocal && snap.client == nil {
			return "当前 SSH 客户端尚未就绪或已断开，无法执行命令。", true
		}
		if !snap.isLocal && snap.connectionChanged {
			return "当前标签页的 SSH 连接已发生变更（重连），为避免在非预期连接上执行操作，请重新发起确认。", true
		}
		if snap.takeover {
			return "用户已人工接管终端，Agent 已暂停派发命令；如需继续请点击「交回 AI」。", true
		}
		if mode == aiModeObserver {
			return "当前权限模式为「只读观察」，已阻止执行命令。如需执行请提示用户切换到「确认执行」或「自动执行」。", true
		}
		if localCmdTargetsServalVault(snap, cmd) {
			return "出于安全策略，禁止 AI 访问 Serval 配置与加密保险库目录。", true
		}

		risk := ai.AnalyzeExecCommand(cmd, ai.SafetyOptions{
			IsWindows:  snap.isLocal && runtime.GOOS == "windows",
			Production: snap.production,
			AllowRegex: turnState.allowRegex,
			DenyRegex:  turnState.denyRegex,
		})
		if snap.planMode && !snap.planApproved && risk.Level != ai.RiskReadOnly {
			return "当前处于「规划先行模式（Plan Review）」，已阻止执行变更命令。请先仅使用只读工具完成调研，再调用 `update_plan`（设置 `await_approval: true`）提交方案等待用户批准。", true
		}
		if risk.Level == ai.RiskBlocked {
			a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "ssh_exec", ApprovedBy: "blocked", Summary: cmd, Outcome: "error"})
			if toolRec != nil {
				_ = a.runMainSync(ctx, func() { toolRec.Status = toolDenied; toolRec.DecisionTag = "blocked"; toolRec.syncUI() })
			}
			return "命令命中安全禁止规则，已拦截：" + strings.Join(risk.Reasons, "；"), true
		}

		// L2 软拦截：对无边界只读扫描默认不打扰用户，直接打回给 AI 在下一轮改写为安全命令；连续命中两次则升级为人工确认逃生通道。
		softEscalate := false
		if risk.SoftGuardReason != "" {
			hits := turnState.recordSoftGuardHit(risk.SoftGuardReason)
			if hits <= 1 {
				a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "ssh_exec", ApprovedBy: "soft_guard", Summary: cmd, Outcome: "error"})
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

		// L3 高负载动态刹车：当监控显示内存 >= 80% 或磁盘 >= 90% 时，对重型扫描/打包命令强制人工确认。
		memHigh := snap.monitorStats.MemTotalBytes > 0 && float64(snap.monitorStats.MemUsedBytes)/float64(snap.monitorStats.MemTotalBytes) >= 0.80
		diskHigh := snap.monitorStats.DiskTotalBytes > 0 && float64(snap.monitorStats.DiskUsedBytes)/float64(snap.monitorStats.DiskTotalBytes) >= 0.90
		highLoadBrake := false
		var highLoadReasons []string
		if memHigh && (risk.IsHeavyScan || ai.ShouldApplyMemorySandbox(cmd)) {
			highLoadBrake = true
			highLoadReasons = append(highLoadReasons, locales.AiApprovalHighMemReason())
		}
		if diskHigh && risk.IsHeavyScan {
			highLoadBrake = true
			highLoadReasons = append(highLoadReasons, locales.AiApprovalHighDiskReason())
		}

		timeout := time.Duration(params.TimeoutSec) * time.Second
		if timeout <= 0 {
			timeout = 20 * time.Second
		}
		if timeout > 300*time.Second {
			timeout = 300 * time.Second
		}
		timeoutSec := int(timeout.Seconds())

		dangerous := risk.Level == ai.RiskDangerous
		allowScope := risk.AllowScope
		sessionGranted := !isMCP && allowScope != "" && !snap.production && !highLoadBrake && !softEscalate && turnState.isAllowedProg(allowScope) && (snap.liveSessionAllowed == nil || snap.liveSessionAllowed[allowScope])
		_, hostGrantMatched := matchAIPermissionGrant(turnState.hostGrants, snap.hostScope, allowScope)
		grantGranted := !isMCP && allowScope != "" && !snap.production && !dangerous && !highLoadBrake && !softEscalate && hostGrantMatched
		planGranted := !isMCP && snap.planApproved && risk.Level == ai.RiskNormal && !snap.production && !dangerous && !highLoadBrake && !softEscalate
		// 纯只读探针在非生产主机上自动放行：风险引擎已按 AST 白名单证明无写操作、无替换
		//（见 IsReadOnlyProbeCommand），确认模式下逐条弹窗纯属噪音；审计以 rule_readonly 留痕。
		// 生产主机、危险命令、软拦截升级与高负载重型扫描维持强制确认不变。
		readonlyAutoPass := risk.Level == ai.RiskReadOnly && !snap.production && !highLoadBrake && !softEscalate
		needConfirm := dangerous || softEscalate || highLoadBrake || (!sessionGranted && !grantGranted && !planGranted && !readonlyAutoPass && (mode == aiModeConfirm || (snap.production && risk.Level != ai.RiskReadOnly)))
		approvedBy := "auto"
		decisionTag := ""
		switch {
		case sessionGranted:
			approvedBy = "session"
			decisionTag = "session"
		case grantGranted:
			approvedBy = "rule_grant"
			decisionTag = "grant"
		case planGranted:
			approvedBy = "plan_approved"
			decisionTag = "plan"
		case readonlyAutoPass && mode == aiModeConfirm:
			approvedBy = "rule_readonly"
			decisionTag = "readonly"
		case readonlyAutoPass:
			decisionTag = "readonly"
		}
		if needConfirm {
			approvedBy = "user"
			decisionTag = "user"
			reasons := append([]string(nil), risk.Reasons...)
			if softEscalate {
				reasons = append(reasons, risk.SoftGuardReason)
			}
			reasons = append(reasons, highLoadReasons...)
			if snap.production {
				reasons = append(reasons, locales.AiApprovalProdHostReason())
			}
			target := snap.hostName
			if snap.liveUser != "" && snap.hostAddr != "" {
				target = snap.liveUser + "@" + snap.hostAddr
			}
			dec, err := a.requestAgentApprovalCtx(ctx, snap.tabID, convID, seq, toolRec, approvalExec, cmd, params.Reason, target, "", "", allowScope, snap.liveDir, snap.hostScope, snap.hostName, timeoutSec, dangerous, snap.production, reasons...)
			if err != nil {
				if dec.timedOut {
					return locales.AiApprovalTimeoutErr(), true
				}
				return "等待确认已取消", true
			}
			if !dec.approved {
				a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "ssh_exec", ApprovedBy: "denied", Summary: cmd, Outcome: "error"})
				if toolRec != nil {
					_ = a.runMainSync(ctx, func() { toolRec.Status = toolDenied; toolRec.syncUI() })
				}
				if fb := strings.TrimSpace(dec.feedback); fb != "" {
					return "用户拒绝执行该命令，补充反馈：" + fb, true
				}
				return "用户拒绝执行该命令。", true
			}
			if edited := strings.TrimSpace(dec.editedCmd); edited != "" && edited != cmd {
				finalCmd, editedRisk, errMsg, ok := a.revalidateEditedExecCommand(ctx, convID, seq, snap, mode, turnState, toolRec, "ssh_exec", params.Reason, target, cmd, edited, dangerous, timeoutSec)
				if !ok {
					return errMsg, true
				}
				cmd = finalCmd
				allowScope = editedRisk.AllowScope
				dangerous = editedRisk.Level == ai.RiskDangerous
			}
			var reErr string
			var reOK bool
			snap, mode, reErr, reOK = a.revalidateAfterApproval(ctx, snap, mode, turnState, true, true)
			if !reOK {
				return reErr, true
			}
			if dec.allowSession && !dangerous && allowScope != "" && !snap.production {
				turnState.allowProg(allowScope)
				_ = a.runMainSync(ctx, func() {
					sess := a.aiSessionForTab(snap.tabID)
					if conv := sess.convByID(convID); conv != nil {
						if conv.SessionAllowedProgs == nil {
							conv.SessionAllowedProgs = map[string]bool{}
						}
						conv.SessionAllowedProgs[allowScope] = true
					}
				})
			}
			if dec.allowHost && !dangerous && allowScope != "" && !snap.production && snap.hostScope != "" {
				turnState.allowProg(allowScope)
				scopeToSave := allowScope
				hostScope := snap.hostScope
				hostLabel := snap.hostName
				_ = a.runMainSync(ctx, func() {
					if a.saveHostPermissionGrant(hostScope, hostLabel, scopeToSave) {
						turnState.mu.Lock()
						turnState.hostGrants = append(turnState.hostGrants, aiPermissionGrant{HostScope: hostScope, HostLabel: hostLabel, CommandRule: scopeToSave})
						turnState.mu.Unlock()
						a.toast(ui.Toast{Title: locales.AiSetGrantSavedToast(hostLabel, scopeToSave)})
					}
				})
			}
			if toolRec != nil {
				_ = a.runMainSync(ctx, func() { toolRec.Status = toolRunning; toolRec.DecisionTag = decisionTag; toolRec.syncUI() })
			}
		} else if toolRec != nil && decisionTag != "" {
			tag := decisionTag
			_ = a.runMainSync(ctx, func() { toolRec.DecisionTag = tag; toolRec.syncUI() })
		}

		execCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		var liveMu sync.Mutex
		var liveBuf strings.Builder
		var lastEmit time.Time
		emitChunk := func(stream, chunk string) {
			if onProgress == nil || chunk == "" {
				return
			}
			liveMu.Lock()
			if liveBuf.Len() < 8192 {
				if stream == "stderr" && liveBuf.Len() == 0 {
					liveBuf.WriteString("[stderr] ")
				}
				liveBuf.WriteString(chunk)
			}
			now := time.Now()
			shouldEmit := now.Sub(lastEmit) >= 120*time.Millisecond
			var snapshot string
			if shouldEmit {
				lastEmit = now
				snapshot = liveBuf.String()
			}
			liveMu.Unlock()
			if shouldEmit {
				onProgress(turnState.maybeRedact(snapshot))
			}
		}

		var res sshconn.ExecResult
		var err error
		if snap.isLocal {
			res, err = execLocalCommandStream(execCtx, cmd, snap.liveDir, 256<<10, emitChunk)
		} else {
			memLimitKB := 0
			if ai.ShouldApplyMemorySandbox(cmd) {
				memLimitKB = 524288 // 512 MB 单进程虚拟内存硬顶
				if memHigh {
					memLimitKB = 262144 // 256 MB 高负载收紧上限
				}
			}
			remoteCmd := wrapRemoteCommandWithSandbox(cmd, snap.liveDir, int(timeout.Seconds()), memLimitKB, true)
			res, err = snap.client.ExecContextStream(execCtx, remoteCmd, 256<<10, emitChunk)
		}
		if err != nil {
			a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "ssh_exec", ApprovedBy: approvedBy, Summary: cmd, Outcome: "error"})
			unknownPrefix := ""
			if risk.Level != ai.RiskReadOnly && isUnknownDisconnectErr(err) {
				unknownPrefix = "[结果未知] 命令已派发但连接中断或超时，远端状态可能已变更，请先只读检查再决定是否重做。\n"
				if toolRec != nil {
					_ = a.runMainSync(ctx, func() { toolRec.Status = toolUnknown; toolRec.syncUI() })
				}
			}
			partial := formatExecResultWithStoreForTab(res, turnState, snap.tabID)
			if detectInteractivePrompt(res.Stdout + "\n" + res.Stderr) {
				partial += "\n[提示] 检测到命令可能正在等待交互输入（如密码或 [y/N]），请使用 `terminal_insert` 填入交互终端执行。"
			}
			if strings.TrimSpace(res.Stdout) != "" || strings.TrimSpace(res.Stderr) != "" {
				return unknownPrefix + "命令执行失败：" + err.Error() + "\n[已采集的部分输出]\n" + partial, true
			}
			return unknownPrefix + "命令执行失败：" + err.Error(), true
		}
		outcome := "ok"
		if res.ExitCode != 0 {
			outcome = "error"
		}
		a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "ssh_exec", ApprovedBy: approvedBy, Summary: cmd, Outcome: outcome})
		formatted := formatExecResultWithStoreForTab(res, turnState, snap.tabID)
		if res.Truncated {
			formatted += "\n（输出超过安全上限已自动早停远端读取，请缩小查询范围或改用 head/tail/tool_output_read）"
		}
		combinedLow := strings.ToLower(res.Stdout + "\n" + res.Stderr)
		if res.ExitCode == 124 || res.ExitCode == 137 || strings.Contains(combinedLow, "memory exhausted") || strings.Contains(combinedLow, "cannot allocate memory") {
			formatted += "\n[资源护栏提示] 命令触及内存或超时上限被安全沙箱终止，请先用 `ls -lh` 检查大小并改用 `tail -n 200` / `grep -I -m 50` / `sftp_grep`。"
		}
		if detectInteractivePrompt(res.Stdout + "\n" + res.Stderr) {
			formatted += "\n[提示] 检测到命令可能正在等待交互输入，建议改用 `terminal_insert` 填入交互终端。"
		}
		return formatted, res.ExitCode != 0

	case "sftp_list":
		if !snap.hasTab || !snap.connected {
			return "当前没有已连接的终端会话。", true
		}
		if snap.protocol == hosts.ProtocolTelnet || snap.protocol == hosts.ProtocolSerial {
			return fmt.Sprintf("当前会话协议为 %s，不支持 SFTP 文件浏览。", snap.protocol), true
		}
		var params struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal([]byte(tc.Function.Arguments), &params)
		afs, err := openAgentFS(snap, turnState)
		if err != nil {
			return err.Error(), true
		}
		targetPath := afs.ResolvePath(strings.TrimSpace(turnState.restoreIPs(params.Path)), snap.liveDir)
		if _, blocked, _ := checkAgentBlockedAndSensitiveRead(snap, afs, targetPath); blocked {
			return "出于安全策略，禁止 AI 访问 Serval 配置与加密保险库目录。", true
		}
		entries, err := afs.List(targetPath)
		if err != nil {
			return fmt.Sprintf("列出%s目录失败：%v", afs.Label(), err), true
		}
		lines := make([]string, 0, min(len(entries), 121))
		for i, e := range entries {
			if i >= 120 {
				lines = append(lines, fmt.Sprintf("... 仅展示前 120 项（共 %d 项）", len(entries)))
				break
			}
			kind := "file"
			if e.IsDir {
				kind = "dir "
			}
			lines = append(lines, fmt.Sprintf("%s  %-10d  %s", kind, e.Size, e.Name))
		}
		return fmt.Sprintf("目录 %s：\n%s", targetPath, strings.Join(lines, "\n")), false

	case "sftp_read":
		if !snap.hasTab || !snap.connected {
			return "当前没有已连接的终端会话。", true
		}
		if snap.protocol == hosts.ProtocolTelnet || snap.protocol == hosts.ProtocolSerial {
			return fmt.Sprintf("当前会话协议为 %s，不支持 SFTP 文件读取。", snap.protocol), true
		}
		var params struct {
			Path     string `json:"path"`
			MaxBytes int    `json:"max_bytes"`
			Tail     bool   `json:"tail"`
		}
		_ = json.Unmarshal([]byte(tc.Function.Arguments), &params)
		p := strings.TrimSpace(turnState.restoreIPs(params.Path))
		if p == "" {
			return "path 不能为空", true
		}
		limit := int64(params.MaxBytes)
		if limit <= 0 {
			limit = 16 << 10
		}
		if limit > 32<<10 {
			limit = 32 << 10
		}
		afs, err := openAgentFS(snap, turnState)
		if err != nil {
			return err.Error(), true
		}
		p = afs.ResolvePath(p, snap.liveDir)
		canon, blocked, sensitive := checkAgentBlockedAndSensitiveRead(snap, afs, p)
		if blocked {
			return "出于安全策略，禁止 AI 读取 Serval 配置与加密保险库目录。", true
		}
		if sensitive {
			if mode == aiModeObserver {
				return fmt.Sprintf("文件 %s 属于敏感凭据路径，当前「只读观察」模式已阻止读取。", p), true
			}
			target := snap.hostName
			if snap.liveUser != "" && snap.hostAddr != "" {
				target = snap.liveUser + "@" + snap.hostAddr
			}
			displayPath := p
			if canon != "" && canon != p {
				displayPath = fmt.Sprintf("%s -> %s", p, canon)
			}
			dec, aErr := a.requestAgentApproval(ctx, snap.tabID, convID, seq, toolRec, approvalExec, locales.AiApprovalReadSensitiveCmd(displayPath), locales.AiApprovalReadSensitiveReason(), target, "", displayPath, "", true, snap.production, locales.AiApprovalReadSensitiveRisk())
			if aErr != nil || !dec.approved {
				if toolRec != nil {
					_ = a.runMainSync(ctx, func() { toolRec.Status = toolDenied; toolRec.syncUI() })
				}
				return "用户拒绝读取敏感文件。", true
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
				return fmt.Sprintf("文件 %s 属于敏感凭据路径，当前「只读观察」模式已阻止读取。", p), true
			}
		}
		readPath := p
		if snap.isLocal && canon != "" {
			readPath = canon
		}
		// 先在更大窗口（上限 256 KiB）上剥离 ANSI/BiDi 并执行脱敏，再按 limit 截断，
		// 避免 PEM/PGP 私钥跨 16 KiB 边界被截断而绕过脱敏匹配。
		const redactWindow int64 = 256 << 10
		readLimit := max(limit, redactWindow)
		if params.Tail {
			readLimit = min(limit+(16<<10), redactWindow)
		}
		var data []byte
		var totalSize int64
		var truncated bool
		if params.Tail {
			data, totalSize, truncated, err = afs.ReadTail(ctx, readPath, readLimit)
		} else {
			data, totalSize, truncated, err = afs.ReadHead(ctx, readPath, readLimit)
			if errors.Is(err, sshconn.ErrFileTooLarge) {
				return fmt.Sprintf("文件 %s 体积较大（%d 字节，超过 %d 字节上限），请设置 tail=true 读取末尾日志，或使用 ssh_exec 配合 head/grep 查看。", p, totalSize, readLimit), true
			}
		}
		if err != nil {
			return fmt.Sprintf("读取%s文件失败：%v", afs.Label(), err), true
		}
		if bytes.IndexByte(data, 0) >= 0 {
			return fmt.Sprintf("文件 %s 包含二进制内容，已拒绝读取。", p), true
		}
		cleanText, _ := ai.StripANSIAndBidi(string(data))
		redactedFull, rc := turnState.maybeRedactCount(cleanText)
		if rc > 0 && toolRec != nil {
			_ = a.runMainSync(ctx, func() { toolRec.RedactedCount += rc; toolRec.syncUI() })
		}
		wasTrimmed := truncated || int64(len(redactedFull)) > limit
		preview := redactedFull
		if int64(len(preview)) > limit {
			if params.Tail {
				cut := len(preview) - int(limit)
				for cut < len(preview) && !utf8.RuneStart(preview[cut]) {
					cut++
				}
				preview = preview[cut:]
			} else {
				cut := int(limit)
				for cut > 0 && !utf8.RuneStart(preview[cut]) {
					cut--
				}
				preview = preview[:cut]
			}
		}
		if wasTrimmed {
			hid := ""
			if turnState.outputStore != nil {
				hid = turnState.outputStore.PutForTab(snap.tabID, "sftp_read:"+p, redactedFull)
			}
			if hid != "" {
				return fmt.Sprintf("[文件 %s 共 %d 字节，已按 tail=%v 截取（%d 字节）；handle_id: %s，可用 tool_output_read 分页/检索]\n%s",
					p, totalSize, params.Tail, len(preview), hid, ai.WrapUntrustedOutput("sftp_read", preview)), false
			}
			return fmt.Sprintf("[文件 %s 共 %d 字节，已截取 %d 字节]\n%s", p, totalSize, len(preview), ai.WrapUntrustedOutput("sftp_read", preview)), false
		}
		return ai.WrapUntrustedOutput("sftp_read", preview), false

	case "sftp_write":
		if !snap.hasTab || !snap.connected {
			return "当前没有已连接的终端会话。", true
		}
		if snap.protocol == hosts.ProtocolTelnet || snap.protocol == hosts.ProtocolSerial {
			return fmt.Sprintf("当前会话协议为 %s，不支持 SFTP 文件写入。", snap.protocol), true
		}
		if mode == aiModeObserver {
			return "当前权限模式为「只读观察」，已阻止写入文件。", true
		}
		if snap.planMode && !snap.planApproved {
			return "当前处于「规划先行模式（Plan Review）」，已阻止写入文件。请先调用 `update_plan`（设置 `await_approval: true`）提交方案等待用户批准。", true
		}
		var params struct {
			Path    string `json:"path"`
			Content string `json:"content"`
			Reason  string `json:"reason"`
			Mode    string `json:"mode"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &params); err != nil {
			return "参数解析失败：" + err.Error(), true
		}
		p := strings.TrimSpace(turnState.restoreIPs(params.Path))
		params.Content = turnState.restoreIPs(params.Content)
		if p == "" {
			return "path 不能为空", true
		}
		if strings.ContainsRune(params.Content, '\x00') {
			return "拒绝写入包含二进制 NUL 字节的内容", true
		}
		var fileMode fs.FileMode
		if mStr := strings.TrimSpace(params.Mode); mStr != "" {
			parsed, mErr := strconv.ParseUint(mStr, 8, 32)
			if mErr != nil {
				return "无效的文件权限 mode：" + mStr, true
			}
			fileMode = fs.FileMode(parsed)
		}
		afs, err := openAgentFS(snap, turnState)
		if err != nil {
			return err.Error(), true
		}
		p = afs.ResolvePath(p, snap.liveDir)
		_, writeBlocked, writeSensitive := checkAgentBlockedAndSensitiveWrite(snap, afs, p)
		if writeBlocked {
			return "出于安全策略，禁止 AI 修改 Serval 配置与加密保险库目录。", true
		}
		var before string
		var beforeReadable bool
		var expectExists bool
		var expectSize, expectUnix int64
		if size, mod, fMode, sErr := afs.Stat(p); sErr == nil {
			if !fMode.IsRegular() {
				return afs.Label() + "路径不是普通文件，无法写入", true
			}
			expectExists = true
			expectSize = size
			expectUnix = mod.Unix()
			if size <= 256<<10 {
				if raw, _, _, rErr := afs.ReadHead(ctx, p, 256<<10); rErr == nil && bytes.IndexByte(raw, 0) < 0 {
					before = string(raw)
					beforeReadable = true
				}
			}
		}

		var diffText string
		if expectExists && !beforeReadable {
			if expectSize > 256<<10 {
				diffText = fmt.Sprintf("--- a/%s\n+++ b/%s\n@@ 原文件超过 256KB（%d 字节），将直接覆盖写入 %d 字节 @@", p, p, expectSize, len(params.Content))
			} else {
				diffText = fmt.Sprintf("--- a/%s\n+++ b/%s\n@@ 原文件为二进制或无法读取（%d 字节），将直接覆盖写入 %d 字节 @@", p, p, expectSize, len(params.Content))
			}
		} else {
			diffText = ai.UnifiedDiff(p, before, params.Content, 3)
			if diffText == "" {
				return "文件内容未发生变化，无需写入。", false
			}
		}
		sensitive := writeSensitive
		needConfirm := sensitive || mode == aiModeConfirm || snap.production || expectExists
		if needConfirm {
			target := snap.hostName
			if snap.liveUser != "" && snap.hostAddr != "" {
				target = snap.liveUser + "@" + snap.hostAddr
			}
			dec, err := a.requestAgentApproval(ctx, snap.tabID, convID, seq, toolRec, approvalFileWrite, params.Content, params.Reason, target, diffText, p, "", sensitive, snap.production)
			if err != nil {
				return "等待确认已取消", true
			}
			if !dec.approved {
				if toolRec != nil {
					_ = a.runMainSync(ctx, func() { toolRec.Status = toolDenied; toolRec.syncUI() })
				}
				return "用户拒绝写入该文件。", true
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
		}

		if !snap.isLocal && snap.connectionChanged {
			return "当前标签页的 SSH 连接已发生变更（重连），为避免在非预期连接上写入文件，请重新发起确认。", true
		}
		if snap.takeover {
			return "用户已人工接管终端，Agent 已暂停派发文件写入；如需继续请点击「交回 AI」。", true
		}
		if err := afs.WriteAtomic(ctx, p, []byte(params.Content), expectExists, expectSize, expectUnix, fileMode); err != nil {
			a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "sftp_write", ApprovedBy: "user", Summary: p, Outcome: "error"})
			if isUnknownDisconnectErr(err) {
				if toolRec != nil {
					_ = a.runMainSync(ctx, func() { toolRec.Status = toolUnknown; toolRec.syncUI() })
				}
				return fmt.Sprintf("[结果未知] 写入%s文件过程中连接中断或超时（%v），请先检查远端文件状态后再决定是否重做。", afs.Label(), err), true
			}
			return fmt.Sprintf("写入%s文件失败：%v", afs.Label(), err), true
		}
		a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "sftp_write", ApprovedBy: "user", Summary: p, Outcome: "ok"})
		if toolRec != nil && (!expectExists || beforeReadable) {
			rb := &aiFileRollback{
				Path:    p,
				Existed: expectExists,
				Before:  before,
				IsLocal: snap.isLocal,
				TabID:   snap.tabID,
				Mode:    fileMode,
			}
			_ = a.runMainSync(ctx, func() { toolRec.Rollback = rb; toolRec.syncUI() })
		}
		return fmt.Sprintf("已写入文件 %s（%d 字节）", p, len(params.Content)), false

	case "sftp_edit":
		if !snap.hasTab || !snap.connected {
			return "当前没有已连接的终端会话。", true
		}
		if snap.protocol == hosts.ProtocolTelnet || snap.protocol == hosts.ProtocolSerial {
			return fmt.Sprintf("当前会话协议为 %s，不支持 SFTP 文件编辑。", snap.protocol), true
		}
		if mode == aiModeObserver {
			return "当前权限模式为「只读观察」，已阻止编辑文件。", true
		}
		if snap.planMode && !snap.planApproved {
			return "当前处于「规划先行模式（Plan Review）」，已阻止编辑文件。请先调用 `update_plan`（设置 `await_approval: true`）提交方案等待用户批准。", true
		}
		var params struct {
			Path       string `json:"path"`
			OldText    string `json:"old_text"`
			NewText    string `json:"new_text"`
			ReplaceAll bool   `json:"replace_all"`
			Reason     string `json:"reason"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &params); err != nil {
			return "参数解析失败：" + err.Error(), true
		}
		p := strings.TrimSpace(turnState.restoreIPs(params.Path))
		params.OldText = turnState.restoreIPs(params.OldText)
		params.NewText = turnState.restoreIPs(params.NewText)
		if p == "" || params.OldText == "" {
			return "path 与 old_text 不能为空", true
		}
		if strings.ContainsRune(params.NewText, '\x00') {
			return "拒绝写入包含二进制 NUL 字节的内容", true
		}
		afs, err := openAgentFS(snap, turnState)
		if err != nil {
			return err.Error(), true
		}
		p = afs.ResolvePath(p, snap.liveDir)
		_, editBlocked, editSensitive := checkAgentBlockedAndSensitiveWrite(snap, afs, p)
		if editBlocked {
			return "出于安全策略，禁止 AI 修改 Serval 配置与加密保险库目录。", true
		}
		size, mod, fMode, sErr := afs.Stat(p)
		if sErr != nil {
			return fmt.Sprintf("读取%s文件失败：%v", afs.Label(), sErr), true
		}
		if !fMode.IsRegular() {
			return afs.Label() + "路径不是普通文件", true
		}
		if size > 256<<10 {
			return "文件超过 256KB，请改用分段脚本处理", true
		}
		raw, _, _, rErr := afs.ReadHead(ctx, p, 256<<10)
		if rErr != nil {
			return fmt.Sprintf("读取%s文件失败：%v", afs.Label(), rErr), true
		}
		if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
			return "目标文件不是 UTF-8 文本文件，拒绝编辑", true
		}
		before := string(raw)
		expectSize := size
		expectUnix := mod.Unix()

		matches := strings.Count(before, params.OldText)
		if matches == 0 {
			return "未在文件中找到完全匹配的 old_text，请先用 sftp_read 核对上下文。", true
		}
		if matches > 1 && !params.ReplaceAll {
			return fmt.Sprintf("old_text 在文件中出现 %d 次，请提供更具体的上下文或设置 replace_all=true。", matches), true
		}
		var after string
		if params.ReplaceAll {
			after = strings.ReplaceAll(before, params.OldText, params.NewText)
		} else {
			after = strings.Replace(before, params.OldText, params.NewText, 1)
		}
		if after == before {
			return "替换后文件内容无变化。", false
		}

		diffText := ai.UnifiedDiff(p, before, after, 3)
		sensitive := editSensitive
		// 修改已有文件始终展示 Unified Diff 供人工确认，防止静默篡改配置
		target := snap.hostName
		if snap.liveUser != "" && snap.hostAddr != "" {
			target = snap.liveUser + "@" + snap.hostAddr
		}
		dec, err := a.requestAgentApproval(ctx, snap.tabID, convID, seq, toolRec, approvalFileWrite, after, params.Reason, target, diffText, p, "", sensitive, snap.production)
		if err != nil {
			return "等待确认已取消", true
		}
		if !dec.approved {
			if toolRec != nil {
				_ = a.runMainSync(ctx, func() { toolRec.Status = toolDenied; toolRec.syncUI() })
			}
			return "用户拒绝编辑该文件。", true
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

		if !snap.isLocal && snap.connectionChanged {
			return "当前标签页的 SSH 连接已发生变更（重连），为避免在非预期连接上编辑文件，请重新发起确认。", true
		}
		if snap.takeover {
			return "用户已人工接管终端，Agent 已暂停派发文件编辑；如需继续请点击「交回 AI」。", true
		}
		if err := afs.WriteAtomic(ctx, p, []byte(after), true, expectSize, expectUnix, 0); err != nil {
			a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "sftp_edit", ApprovedBy: "user", Summary: p, Outcome: "error"})
			if isUnknownDisconnectErr(err) {
				if toolRec != nil {
					_ = a.runMainSync(ctx, func() { toolRec.Status = toolUnknown; toolRec.syncUI() })
				}
				return fmt.Sprintf("[结果未知] 编辑%s文件过程中连接中断或超时（%v），请先检查远端文件状态后再决定是否重做。", afs.Label(), err), true
			}
			return fmt.Sprintf("保存%s文件失败：%v", afs.Label(), err), true
		}
		a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "sftp_edit", ApprovedBy: "user", Summary: p, Outcome: "ok"})
		if toolRec != nil {
			rb := &aiFileRollback{
				Path:    p,
				Existed: true,
				Before:  before,
				IsLocal: snap.isLocal,
				TabID:   snap.tabID,
			}
			_ = a.runMainSync(ctx, func() { toolRec.Rollback = rb; toolRec.syncUI() })
		}
		return fmt.Sprintf("已更新文件 %s（替换 %d 处）", p, func() int {
			if params.ReplaceAll {
				return matches
			}
			return 1
		}()), false

	case "tool_output_read":
		var params struct {
			HandleID   string `json:"handle_id"`
			OffsetLine int    `json:"offset_line"`
			LimitLines int    `json:"limit_lines"`
			Grep       string `json:"grep"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &params); err != nil {
			return "参数解析失败：" + err.Error(), true
		}
		if turnState.outputStore == nil {
			return "当前会话暂无缓存的完整输出。", true
		}
		if ownerTab, ok := turnState.outputStore.OwnerTab(params.HandleID); ok && ownerTab > 0 {
			if isMCP && turnState.explicitTab && ownerTab != snap.tabID {
				return "无权跨标签读取其他终端标签页的缓存输出。", true
			}
			var denyMsg string
			if err := a.runMainSync(ctx, func() {
				if !a.vaultOpen() {
					denyMsg = "保险库已锁定，无法读取缓存输出。"
					return
				}
				t := a.tabByID(ownerTab)
				if t == nil {
					denyMsg = "来源终端标签页已关闭，缓存输出不可再访问。"
					return
				}
				if !aiHostAllowed(t.host.AIPolicy, turnState.localModel) {
					denyMsg = "来源主机的 AI 策略禁止访问该缓存输出。"
					return
				}
			}); err != nil {
				return "校验输出归属权限失败：" + err.Error(), true
			}
			if denyMsg != "" {
				return denyMsg, true
			}
		}
		out, err := turnState.outputStore.Read(params.HandleID, params.OffsetLine, params.LimitLines, params.Grep)
		if err != nil {
			return err.Error(), true
		}
		return turnState.maybeRedact(out), false

	case "update_plan":
		var params struct {
			Steps         []aiPlanStep `json:"steps"`
			AwaitApproval bool         `json:"await_approval"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &params); err != nil {
			return "参数解析失败：" + err.Error(), true
		}
		clean := make([]aiPlanStep, 0, min(len(params.Steps), 12))
		done := 0
		for _, st := range params.Steps {
			title := strings.TrimSpace(st.Title)
			if title == "" {
				continue
			}
			status := st.Status
			switch status {
			case planPending, planInProgress, planCompleted, planFailed:
			default:
				status = planPending
			}
			if status == planCompleted {
				done++
			}
			clean = append(clean, aiPlanStep{
				Title:  title,
				Status: status,
				Note:   strings.TrimSpace(st.Note),
			})
			if len(clean) >= 12 {
				break
			}
		}
		awaitReview := len(clean) > 0 && (params.AwaitApproval || (snap.planMode && !snap.planApproved))
		if err := a.runMainSync(ctx, func() {
			sess := a.aiSessionForTab(snap.tabID)
			sess.init()
			if conv := sess.convByID(convID); conv != nil {
				wasEmpty := len(conv.Plan) == 0
				conv.Plan = clean
				if len(clean) == 0 {
					conv.PlanExpanded = false
					conv.PlanAwaitingReview = false
					conv.PlanApproved = false
					conv.PlanApprovedAt = time.Time{}
				} else if wasEmpty || awaitReview {
					conv.PlanExpanded = true
				}
				if awaitReview {
					conv.PlanAwaitingReview = true
					conv.PlanApproved = false
					conv.PlanApprovedAt = time.Time{}
				}
				if sess.convID == convID {
					sess.plan = conv.Plan
					sess.planExpanded.Set(conv.PlanExpanded)
					sess.planAwaitingReview = conv.PlanAwaitingReview
					sess.planApproved = conv.PlanApproved
					sess.planApprovedAt = conv.PlanApprovedAt
					sess.touchPlan()
				}
			} else if sess.convID == "" || sess.convID == convID {
				wasEmpty := len(sess.plan) == 0
				sess.plan = clean
				if len(clean) == 0 {
					sess.planExpanded.Set(false)
					sess.planAwaitingReview = false
					sess.planApproved = false
					sess.planApprovedAt = time.Time{}
				} else if wasEmpty || awaitReview {
					sess.planExpanded.Set(true)
				}
				if awaitReview {
					sess.planAwaitingReview = true
					sess.planApproved = false
					sess.planApprovedAt = time.Time{}
				}
				sess.touchPlan()
			}
		}); err != nil {
			return "更新执行计划失败：" + err.Error(), true
		}
		if awaitReview {
			return fmt.Sprintf("已提交执行方案（共 %d 步）等待用户审核。请向用户简明概括关键步骤与风险点，等待点击「批准并实施」。", len(clean)), false
		}
		return fmt.Sprintf("已更新执行计划（共 %d 步，已完成 %d 步）。", len(clean), done), false

	case "terminal_insert":
		var params struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal([]byte(tc.Function.Arguments), &params)
		cmd := strings.TrimSpace(strings.TrimRight(turnState.restoreIPs(params.Command), "\r\n"))
		if cmd == "" {
			return "command 不能为空", true
		}
		if strings.ContainsAny(cmd, "\r\n") || hasDisallowedTerminalControlChar(cmd) {
			return "多行脚本或含控制字符的文本不支持直接填入终端缓冲区。", true
		}
		if snap.takeover {
			return "用户已人工接管终端，已暂停填入命令。", true
		}
		if mode == aiModeObserver {
			return "当前为「只读观察」模式，未修改终端输入区。", true
		}
		if localCmdTargetsServalVault(snap, cmd) {
			a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "terminal_insert", ApprovedBy: "blocked", Summary: cmd, Outcome: "error"})
			return "命令命中 Serval 配置/保险库保护规则，已拦截。", true
		}
		risk := ai.AnalyzeExecCommand(cmd, ai.SafetyOptions{
			IsWindows:  snap.isLocal && runtime.GOOS == "windows",
			Production: snap.production,
			AllowRegex: turnState.allowRegex,
			DenyRegex:  turnState.denyRegex,
		})
		if risk.Level == ai.RiskBlocked {
			a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "terminal_insert", ApprovedBy: "blocked", Summary: cmd, Outcome: "error"})
			return "命令命中安全禁止规则，已拦截：" + strings.Join(risk.Reasons, "；"), true
		}
		if snap.planMode && !snap.planApproved && risk.Level != ai.RiskReadOnly {
			return "当前处于「规划先行模式（Plan Review）」，已阻止填入变更命令。请先提交方案等待用户批准。", true
		}
		dangerous := risk.Level == ai.RiskDangerous || ai.IsDangerousCommand(cmd)
		if mode == aiModeConfirm || dangerous || (snap.production && risk.Level != ai.RiskReadOnly) {
			dec, err := a.requestAgentApproval(ctx, snap.tabID, convID, seq, toolRec, approvalInsert, cmd, locales.AiApprovalInsertReason(), snap.hostName, "", "", "", dangerous, snap.production, risk.Reasons...)
			if err != nil || !dec.approved {
				if toolRec != nil {
					_ = a.runMainSync(ctx, func() { toolRec.Status = toolDenied; toolRec.syncUI() })
				}
				if dec.timedOut {
					return locales.AiApprovalTimeoutErr(), true
				}
				return "已取消填入终端。", true
			}
			if edited := strings.TrimSpace(dec.editedCmd); edited != "" && edited != cmd {
				if strings.ContainsAny(edited, "\r\n") || hasDisallowedTerminalControlChar(edited) {
					return "编辑后的命令包含换行符或控制字符，不支持直接填入终端缓冲区。", true
				}
				if localCmdTargetsServalVault(snap, edited) {
					a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "terminal_insert", ApprovedBy: "blocked", Summary: edited, Outcome: "error"})
					return "编辑后的命令命中 Serval 配置/保险库保护规则，已拦截。", true
				}
				editedRisk := ai.AnalyzeExecCommand(edited, ai.SafetyOptions{
					IsWindows:  snap.isLocal && runtime.GOOS == "windows",
					Production: snap.production,
					AllowRegex: turnState.allowRegex,
					DenyRegex:  turnState.denyRegex,
				})
				if editedRisk.Level == ai.RiskBlocked {
					a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "terminal_insert", ApprovedBy: "blocked", Summary: edited, Outcome: "error"})
					return "编辑后的命令命中安全禁止规则，已拦截：" + strings.Join(editedRisk.Reasons, "；"), true
				}
				if snap.planMode && !snap.planApproved && editedRisk.Level != ai.RiskReadOnly {
					return "当前处于「规划先行模式（Plan Review）」，已阻止填入编辑后的变更命令。", true
				}
				editedDangerous := editedRisk.Level == ai.RiskDangerous || ai.IsDangerousCommand(edited)
				if !dangerous && editedDangerous {
					dec2, err2 := a.requestAgentApproval(ctx, snap.tabID, convID, seq, toolRec, approvalInsert, edited, locales.AiApprovalEditedInsertDanger(), snap.hostName, "", "", "", true, snap.production, editedRisk.Reasons...)
					if err2 != nil || !dec2.approved {
						if toolRec != nil {
							_ = a.runMainSync(ctx, func() { toolRec.Status = toolDenied; toolRec.syncUI() })
						}
						a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "terminal_insert", ApprovedBy: "denied", Summary: edited, Outcome: "error"})
						return "用户取消填入编辑后的高危命令。", true
					}
				}
				cmd = edited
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
		}
		if snap.takeover {
			return "用户已人工接管终端，已暂停填入命令。", true
		}
		var pasted, closed, readOnlyBlocked bool
		if err := a.runMainSync(ctx, func() {
			t := a.targetTabForSnapshot(snap)
			if t == nil {
				return
			}
			var targetPane *pane
			if snap.paneID > 0 && t.root != nil {
				targetPane, _, _ = paneLeafIndexAndFind(t.root, snap.paneID)
				if targetPane == nil {
					closed = true
					return
				}
			} else {
				targetPane = t.focus
			}
			if targetPane == nil || targetPane.term == nil {
				return
			}
			if a.isPaneReadOnly(targetPane) {
				readOnlyBlocked = true
				return
			}
			safe := strings.NewReplacer("\r", "", "\n", "").Replace(cmd)
			targetPane.term.Paste(safe)
			pasted = true
		}); err != nil || !pasted {
			if readOnlyBlocked {
				return "当前终端已处于只读锁定状态，未填入命令。", true
			}
			if closed {
				return "已绑定的终端窗格已关闭，操作已中止。", true
			}
			return "当前没有活动的终端窗格。", true
		}
		return "已将命令安全填入终端输入区（未按回车执行）：" + cmd, false

	case "exec_start":
		var params struct {
			Command    string `json:"command"`
			Reason     string `json:"reason"`
			TimeoutSec int    `json:"timeout_sec"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &params); err != nil {
			return "参数解析失败：" + err.Error(), true
		}
		cmd := strings.TrimSpace(turnState.restoreIPs(params.Command))
		if cmd == "" {
			return "command 不能为空", true
		}
		if !snap.hasTab || !snap.connected || snap.protocol == hosts.ProtocolTelnet || snap.protocol == hosts.ProtocolSerial {
			return "当前会话不支持后台异步任务。", true
		}
		if !snap.isLocal && snap.connectionChanged {
			return "当前标签页的 SSH 连接已发生变更（重连），请重新发起确认。", true
		}
		if snap.takeover {
			return "用户已人工接管终端，Agent 已暂停启动后台任务。", true
		}
		if mode == aiModeObserver {
			return "当前权限模式为「只读观察」，已阻止启动后台任务。", true
		}
		if snap.planMode && !snap.planApproved {
			return "当前处于「规划先行模式（Plan Review）」，已阻止启动后台任务。请先提交方案等待用户批准。", true
		}
		if localCmdTargetsServalVault(snap, cmd) {
			return "出于安全策略，禁止 AI 访问 Serval 配置与加密保险库目录。", true
		}
		risk := ai.AnalyzeExecCommand(cmd, ai.SafetyOptions{
			IsWindows:  snap.isLocal && runtime.GOOS == "windows",
			Production: snap.production,
			AllowRegex: turnState.allowRegex,
			DenyRegex:  turnState.denyRegex,
		})
		if risk.Level == ai.RiskBlocked {
			a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "exec_start", ApprovedBy: "blocked", Summary: cmd, Outcome: "error"})
			return "命令命中安全禁止规则，已拦截：" + strings.Join(risk.Reasons, "；"), true
		}
		// L2 软拦截：对无边界只读扫描默认打回给 AI 改写，连续命中两次升级为人工确认。
		softEscalate := false
		if risk.SoftGuardReason != "" {
			hits := turnState.recordSoftGuardHit(risk.SoftGuardReason)
			if hits <= 1 {
				a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "exec_start", ApprovedBy: "soft_guard", Summary: cmd, Outcome: "error"})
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
		// L3 高负载动态刹车：内存 >= 80% 或磁盘 >= 90% 时对重型扫描/高内存命令强制人工确认。
		memHigh := snap.monitorStats.MemTotalBytes > 0 && float64(snap.monitorStats.MemUsedBytes)/float64(snap.monitorStats.MemTotalBytes) >= 0.80
		diskHigh := snap.monitorStats.DiskTotalBytes > 0 && float64(snap.monitorStats.DiskUsedBytes)/float64(snap.monitorStats.DiskTotalBytes) >= 0.90
		highLoadBrake := false
		var highLoadReasons []string
		if memHigh && (risk.IsHeavyScan || ai.ShouldApplyMemorySandbox(cmd)) {
			highLoadBrake = true
			highLoadReasons = append(highLoadReasons, locales.AiApprovalHighMemReason())
		}
		if diskHigh && risk.IsHeavyScan {
			highLoadBrake = true
			highLoadReasons = append(highLoadReasons, locales.AiApprovalHighDiskReason())
		}
		dangerous := risk.Level == ai.RiskDangerous
		needConfirm := dangerous || softEscalate || highLoadBrake || mode == aiModeConfirm || (snap.production && risk.Level != ai.RiskReadOnly)
		approvedBy := "auto"
		timeout := time.Duration(params.TimeoutSec) * time.Second
		if needConfirm {
			approvedBy = "user"
			confirmReasons := append(slices.Clone(risk.Reasons), highLoadReasons...)
			if softEscalate && risk.SoftGuardReason != "" {
				confirmReasons = append(confirmReasons, risk.SoftGuardReason)
			}
			dec, err := a.requestAgentApprovalCtx(ctx, snap.tabID, convID, seq, toolRec, approvalExec, cmd, params.Reason, snap.hostName, "", "", "", snap.liveDir, snap.hostScope, snap.hostName, int(timeout.Seconds()), dangerous, snap.production, confirmReasons...)
			if err != nil || !dec.approved {
				if toolRec != nil {
					_ = a.runMainSync(ctx, func() { toolRec.Status = toolDenied; toolRec.syncUI() })
				}
				if dec.timedOut {
					return locales.AiApprovalTimeoutErr(), true
				}
				a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "exec_start", ApprovedBy: "denied", Summary: cmd, Outcome: "error"})
				return "已取消启动后台任务。", true
			}
			if edited := strings.TrimSpace(dec.editedCmd); edited != "" && edited != cmd {
				finalCmd, _, errMsg, ok := a.revalidateEditedExecCommand(ctx, convID, seq, snap, mode, turnState, toolRec, "exec_start", params.Reason, snap.hostName, cmd, edited, dangerous, int(timeout.Seconds()))
				if !ok {
					return errMsg, true
				}
				cmd = finalCmd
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
		}
		jobID, err := a.startBackgroundJob(snap, cmd, timeout, isMCP)
		if err != nil {
			a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "exec_start", ApprovedBy: approvedBy, Summary: cmd, Outcome: "error"})
			return "启动后台任务失败：" + err.Error(), true
		}
		a.recordAIAudit(aiAuditEntry{Host: snap.hostName, Mode: mode.label(), Tool: "exec_start", ApprovedBy: approvedBy, Summary: cmd, Outcome: "ok"})
		return fmt.Sprintf("已启动后台任务 job_id=%s，可使用 exec_poll 轮询输出或 exec_stop 中止。", jobID), false

	case "exec_poll":
		var params struct {
			JobID      string `json:"job_id"`
			OffsetLine int    `json:"offset_line"`
			LimitLines int    `json:"limit_lines"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &params); err != nil {
			return "参数解析失败：" + err.Error(), true
		}
		return a.pollBackgroundJob(ctx, snap, mode, turnState, toolRec, isMCP, turnState.explicitTab, params.JobID, params.OffsetLine, params.LimitLines)

	case "exec_stop":
		var params struct {
			JobID string `json:"job_id"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &params); err != nil {
			return "参数解析失败：" + err.Error(), true
		}
		return a.stopBackgroundJob(ctx, snap, mode, turnState, isMCP, turnState.explicitTab, params.JobID)

	case "sftp_grep":
		var params struct {
			Path       string `json:"path"`
			Pattern    string `json:"pattern"`
			MaxResults int    `json:"max_results"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &params); err != nil {
			return "参数解析失败：" + err.Error(), true
		}
		if strings.TrimSpace(params.Pattern) == "" {
			return "pattern 不能为空", true
		}
		if !snap.hasTab || !snap.connected || snap.protocol == hosts.ProtocolTelnet || snap.protocol == hosts.ProtocolSerial {
			return "当前会话不支持文件内容检索。", true
		}
		maxRes := params.MaxResults
		if maxRes <= 0 || maxRes > 200 {
			maxRes = 50
		}
		return a.execAgentSFTPGrep(ctx, convID, seq, snap, mode, turnState, toolRec, params.Path, params.Pattern, maxRes)

	case "sftp_find":
		var params struct {
			Path       string `json:"path"`
			Pattern    string `json:"pattern"`
			MaxResults int    `json:"max_results"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &params); err != nil {
			return "参数解析失败：" + err.Error(), true
		}
		if strings.TrimSpace(params.Pattern) == "" {
			return "pattern 不能为空", true
		}
		if !snap.hasTab || !snap.connected || snap.protocol == hosts.ProtocolTelnet || snap.protocol == hosts.ProtocolSerial {
			return "当前会话不支持文件查找。", true
		}
		maxRes := params.MaxResults
		if maxRes <= 0 || maxRes > 200 {
			maxRes = 50
		}
		return a.execAgentSFTPFind(ctx, snap, turnState, params.Path, params.Pattern, maxRes)

	case "forward_list":
		return a.execAgentForwardList(ctx, snap, turnState)

	case "forward_create":
		return a.execAgentForwardCreate(ctx, convID, seq, snap, mode, turnState, toolRec, tc.Function.Arguments)

	case "sessions_list":
		return a.execAgentSessionsList(ctx, turnState)

	case "session_read":
		var params struct {
			TabID int `json:"tab_id"`
			Lines int `json:"lines"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &params); err != nil {
			return "参数解析失败：" + err.Error(), true
		}
		return a.execAgentSessionRead(ctx, turnState, params.TabID, params.Lines)

	case "multi_host_exec":
		return a.execAgentMultiHostExec(ctx, convID, seq, snap, mode, turnState, toolRec, tc.Function.Arguments)

	default:
		if ext, ok := a.findExternalMCPTool(tc.Function.Name); ok {
			if snap.takeover {
				return "用户已人工接管终端，已暂停调用外部 MCP 工具。", true
			}
			if mode == aiModeObserver {
				return "当前权限模式为「只读观察」，已阻止调用外部 MCP 工具。", true
			}
			var allowed bool
			if err := a.runMainSync(ctx, func() {
				allowed = a.isExternalMCPServerAllowed(ext.Server)
			}); err != nil {
				return "校验外部 MCP 授权失败：" + err.Error(), true
			}
			if !allowed {
				a.recordAIAudit(aiAuditEntry{Source: "mcp", Host: snap.hostName, Mode: mode.label(), Tool: tc.Function.Name, ApprovedBy: "blocked", Summary: "untrusted external mcp server", Outcome: "error"})
				return "该外部 MCP 服务器尚未在本机显式信任或地址不合法，已拒绝执行。", true
			}
			dec, err := a.requestAgentApproval(ctx, snap.tabID, convID, seq, toolRec, approvalExec, tc.Function.Name+" "+tc.Function.Arguments, locales.AiApprovalExternalMCPReason(ext.Server.Name), ext.Server.Name, "", "", "", false, snap.production)
			if err != nil || !dec.approved {
				if toolRec != nil {
					_ = a.runMainSync(ctx, func() { toolRec.Status = toolDenied; toolRec.syncUI() })
				}
				a.recordAIAudit(aiAuditEntry{Source: "mcp", Host: snap.hostName, Mode: mode.label(), Tool: tc.Function.Name, ApprovedBy: "denied", Summary: tc.Function.Arguments, Outcome: "error"})
				return "用户拒绝调用外部 MCP 工具。", true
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
			allowed = false
			if err := a.runMainSync(ctx, func() {
				allowed = a.isExternalMCPServerAllowed(ext.Server)
			}); err != nil || !allowed {
				return "等待确认期间外部 MCP 授权已变更或失效，操作已中止。", true
			}
			out, isErr := aimcp.CallTool(ctx, ext.Server, ext.Spec.Name, json.RawMessage(tc.Function.Arguments))
			outcome := "ok"
			if isErr {
				outcome = "error"
			}
			a.recordAIAudit(aiAuditEntry{Source: "mcp", Host: snap.hostName, Mode: mode.label(), Tool: tc.Function.Name, ApprovedBy: "user", Summary: tc.Function.Arguments, Outcome: outcome})
			redacted, _ := turnState.maybeRedactCount(out)
			return ai.WrapUntrustedOutput("mcp:"+tc.Function.Name, redacted), isErr
		}
		return "未知工具：" + tc.Function.Name, true
	}
}
