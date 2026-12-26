package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"serval/core/ai"
	"serval/core/hosts"
	"serval/core/sshconn"
	"serval/locales"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

// aiPermissionMode 控制 Agent 工具调用的执行权限。
type aiPermissionMode uint8

const (
	aiModeAuto     aiPermissionMode = iota // 自动执行：常规探测与命令自动执行，高危指令与生产变更仍拦截确认
	aiModeConfirm                          // 逐条确认：写/执行类工具需用户逐次点击确认
	aiModeObserver                         // 只读观察：仅允许读终端、读主机信息与 SFTP 只读探测
)

func (m aiPermissionMode) label() string {
	switch m {
	case aiModeObserver:
		return locales.AiModeObserver()
	case aiModeConfirm:
		return locales.AiModeConfirm()
	default:
		return locales.AiModeAuto()
	}
}

func (m aiPermissionMode) description() string {
	switch m {
	case aiModeObserver:
		return locales.AiModeObserverDesc()
	case aiModeConfirm:
		return locales.AiModeConfirmDesc()
	default:
		return locales.AiModeAutoDesc()
	}
}

// aiSessionSnapshot 在主线程启动 Agent 前抓取当前目标终端/主机的只读快照，避免后台协程直接触碰 app 字段。
type aiSessionSnapshot struct {
	tabID              int
	paneID             int
	paneIndex          int
	paneClosed         bool
	hasTab             bool
	isLocal            bool
	protocol           string // "local", "ssh", "telnet", "serial"
	connected          bool
	termAlive          bool
	hostName           string
	hostScope          string
	hostAddr           string
	hostPort           int
	hostUser           string
	distro             string
	production         bool
	jumpCount          int
	jumpChain          []string
	activeForwards     []string
	paneCount          int
	liveUser           string
	liveDir            string
	sftpDir            string
	servalConfigDir    string
	monitorStats       ServerStats
	hostAIPolicy       string
	hostAINote         string
	globalAIRules      string
	minimalTopology    bool
	liveMode           aiPermissionMode
	takeover           bool
	planMode           bool
	planApproved       bool
	isMCP              bool
	vaultLocked        bool
	paneReadOnly       bool
	tabReadOnly        bool
	liveSessionAllowed map[string]bool
	client             *sshconn.Client
	pinnedClient       *sshconn.Client
	connectionChanged  bool
}

func paneLeafIndexAndFind(root *pane, paneID int) (found *pane, index int, total int) {
	var walk func(n *pane)
	walk = func(n *pane) {
		if n == nil {
			return
		}
		if n.first == nil && n.second == nil {
			total++
			if paneID > 0 && n.id == paneID {
				found = n
				index = total
			}
			return
		}
		walk(n.first)
		walk(n.second)
	}
	walk(root)
	return
}

func isUnknownDisconnectErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	low := strings.ToLower(err.Error())
	for _, needle := range []string{"eof", "broken pipe", "connection reset", "use of closed network connection", "session closed", "timeout"} {
		if strings.Contains(low, needle) {
			return true
		}
	}
	return false
}

func (a *app) activeForwardsForTab(tabID int) []string {
	if len(a.tunnels) == 0 || tabID <= 0 {
		return nil
	}
	var out []string
	for id, lt := range a.tunnels {
		if lt == nil || lt.tabID != tabID || lt.tunnel == nil {
			continue
		}
		addr := lt.tunnel.Addr()
		if idx := slices.IndexFunc(a.forwards, func(f hosts.Forward) bool { return f.ID == id }); idx >= 0 {
			r := a.forwards[idx]
			desc := fmt.Sprintf("%s %s", r.Kind, addr)
			if r.TargetHost != "" && r.TargetPort > 0 {
				desc += fmt.Sprintf(" -> %s:%d", r.TargetHost, r.TargetPort)
			}
			out = append(out, desc)
		} else if addr != "" {
			out = append(out, addr)
		}
	}
	return out
}

func (a *app) captureAISessionSnapshot() aiSessionSnapshot {
	cur := a.current()
	snap := snapshotFromTab(cur)
	snap.pinnedClient = snap.client
	if cur != nil {
		snap.activeForwards = a.activeForwardsForTab(cur.id)
		if cur.monitorOpen.Peek() {
			snap.monitorStats = cur.stats
		}
		if sess := a.aiSessionForTab(cur.id); sess != nil {
			sess.init()
			snap.liveMode = sess.mode.Peek()
			snap.takeover = sess.takeover.Peek()
			snap.planMode = sess.planMode.Peek()
			if sess.planApproved && !sess.planApprovedAt.IsZero() && time.Since(sess.planApprovedAt) > aiPlanApprovalTTL {
				sess.planApproved = false
				sess.planApprovedAt = time.Time{}
				if conv := sess.convByID(sess.convID); conv != nil {
					conv.PlanApproved = false
					conv.PlanApprovedAt = time.Time{}
				}
				sess.touchPlan()
			}
			snap.planApproved = sess.planApproved
			if conv := sess.convByID(sess.convID); conv != nil && len(conv.SessionAllowedProgs) > 0 {
				snap.liveSessionAllowed = maps.Clone(conv.SessionAllowedProgs)
			}
		}
	}
	if snap.hostAIPolicy == hosts.AIPolicyReadOnly || snap.tabReadOnly {
		snap.liveMode = aiModeObserver
	}
	snap.minimalTopology = a.local.AIMinimalContext || snap.production
	if a.vault != nil && a.vault.Path() != "" {
		snap.servalConfigDir = filepath.Dir(a.vault.Path())
	}
	snap.globalAIRules = strings.TrimSpace(a.settings.AIRules)
	return snap
}

func snapshotFromTab(t *tab) aiSessionSnapshot {
	if t == nil {
		return aiSessionSnapshot{}
	}
	focusID := 0
	if t.focus != nil {
		focusID = t.focus.id
	}
	return snapshotFromTabPane(t, focusID)
}

func snapshotFromTabPane(t *tab, pinnedPaneID int) aiSessionSnapshot {
	if t == nil {
		return aiSessionSnapshot{}
	}
	targetPane := t.focus
	paneIdx, paneTotal := 0, 0
	paneClosed := false
	if t.root != nil {
		lookupID := pinnedPaneID
		if lookupID <= 0 && t.focus != nil {
			lookupID = t.focus.id
		}
		found, idx, total := paneLeafIndexAndFind(t.root, lookupID)
		paneTotal = total
		if pinnedPaneID > 0 {
			if found != nil {
				targetPane = found
				paneIdx = idx
			} else {
				targetPane = nil
				paneClosed = true
			}
		} else {
			paneIdx = idx
		}
	}
	if paneTotal <= 0 {
		paneTotal = 1
	}
	if paneIdx <= 0 && targetPane != nil {
		paneIdx = 1
	}
	user, dir := paneUserAndDir(t, targetPane)
	proto := strings.ToLower(strings.TrimSpace(t.host.Protocol))
	if t.local {
		proto = "local"
	} else if proto == "" {
		proto = hosts.ProtocolSSH
	}
	termAlive := targetPane != nil && targetPane.term != nil && !targetPane.ended
	connected := t.local || t.client != nil || ((proto == hosts.ProtocolTelnet || proto == hosts.ProtocolSerial) && termAlive)
	jumps := hosts.SplitJumps(t.host.ProxyJump)
	actualPaneID := pinnedPaneID
	if actualPaneID <= 0 && targetPane != nil {
		actualPaneID = targetPane.id
	}
	snap := aiSessionSnapshot{
		tabID:        t.id,
		paneID:       actualPaneID,
		paneIndex:    paneIdx,
		paneClosed:   paneClosed,
		hasTab:       true,
		isLocal:      t.local,
		protocol:     proto,
		connected:    connected,
		termAlive:    termAlive,
		hostName:     tabLabel(t),
		hostScope:    aiScopeKeyForTab(t),
		hostAddr:     t.host.Address,
		hostPort:     t.host.Port,
		hostUser:     t.host.User,
		distro:       t.host.Distro,
		production:   t.host.Production,
		jumpCount:    len(jumps),
		jumpChain:    jumps,
		paneCount:    paneTotal,
		liveUser:     user,
		liveDir:      dir,
		sftpDir:      t.dir,
		hostAIPolicy: t.host.AIPolicy,
		hostAINote:   strings.TrimSpace(t.host.AINote),
		paneReadOnly: targetPane != nil && targetPane.readOnly != nil && targetPane.readOnly.Peek(),
		tabReadOnly:  tabHasReadOnlyPane(t),
		client:       t.client,
	}
	if snap.isLocal {
		snap.distro = localOSName()
		if snap.liveDir == "" {
			if home, err := os.UserHomeDir(); err == nil {
				snap.liveDir = home
			}
		}
	}
	return snap
}

func localOSName() string {
	switch runtime.GOOS {
	case "darwin":
		return "macOS"
	case "windows":
		return "Windows"
	default:
		return "Linux"
	}
}

type aiTurnExecState struct {
	localModel     bool // 固定本轮请求的实际端点，外部 MCP 无法证明模型运行在本地。
	isMCP          bool // 标记外部 MCP 调用，绝不继承内置 AI 的 planApproved/session/host 授权。
	explicitTab    bool // 外部 MCP 是否显式传入 tab_id。
	mu             sync.Mutex
	sftp           *sshconn.Files
	sftpClient     *sshconn.Client
	staleSFTPs     []*sshconn.Files
	outputStore    *ai.ToolOutputStore
	sessionAllowed map[string]bool
	softGuardHits  map[string]int
	redact         bool
	allowRegex     []*regexp.Regexp
	denyRegex      []*regexp.Regexp
	customRedact   []*regexp.Regexp
	redactor       *ai.RedactSession
	hostGrants     []aiPermissionGrant
}

func matchAIPermissionGrant(grants []aiPermissionGrant, hostScope, allowScope string) (aiPermissionGrant, bool) {
	if allowScope == "" || len(grants) == 0 {
		return aiPermissionGrant{}, false
	}
	for _, g := range grants {
		if g.CommandRule != allowScope {
			continue
		}
		if g.HostScope == "" || g.HostScope == hostScope {
			return g, true
		}
	}
	return aiPermissionGrant{}, false
}

func matchAIPermissionGrantAnyHost(grants []aiPermissionGrant, allowScope string) (aiPermissionGrant, bool) {
	if allowScope == "" || len(grants) == 0 {
		return aiPermissionGrant{}, false
	}
	for _, g := range grants {
		if g.CommandRule == allowScope {
			return g, true
		}
	}
	return aiPermissionGrant{}, false
}

func (a *app) saveHostPermissionGrant(hostScope, hostLabel, allowScope string) bool {
	if hostScope == "" || allowScope == "" || a.vault == nil {
		return false
	}
	for _, g := range a.settings.AIPermissionGrants {
		if g.HostScope == hostScope && g.CommandRule == allowScope {
			return false
		}
	}
	next := a.settings
	next.AIPermissionGrants = append(slices.Clone(next.AIPermissionGrants), aiPermissionGrant{
		ID:          fmt.Sprintf("grant-%d", time.Now().UnixNano()),
		HostScope:   hostScope,
		HostLabel:   hostLabel,
		CommandRule: allowScope,
		CreatedAt:   time.Now().Format("2006-01-02 15:04"),
	})
	if err := a.saveSettings(next); err != nil {
		return false
	}
	return true
}

func (st *aiTurnExecState) recordSoftGuardHit(reason string) int {
	if reason == "" || st == nil {
		return 1
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.softGuardHits == nil {
		st.softGuardHits = map[string]int{}
	}
	st.softGuardHits[reason]++
	return st.softGuardHits[reason]
}

func (st *aiTurnExecState) filesFor(client *sshconn.Client) (*sshconn.Files, error) {
	if client == nil {
		return nil, errors.New("当前 SSH 客户端尚未就绪或已断开")
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.sftp != nil && st.sftpClient == client {
		return st.sftp, nil
	}
	// 延后到 turn 结束再关闭旧通道，避免并行只读工具仍在使用旧通道时被中途 Close。
	if st.sftp != nil {
		st.staleSFTPs = append(st.staleSFTPs, st.sftp)
		st.sftp = nil
		st.sftpClient = nil
	}
	f, err := client.OpenFiles()
	if err != nil {
		return nil, err
	}
	st.sftp = f
	st.sftpClient = client
	return f, nil
}

func (st *aiTurnExecState) close() {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.sftp != nil {
		_ = st.sftp.Close()
		st.sftp = nil
		st.sftpClient = nil
	}
	for _, old := range st.staleSFTPs {
		_ = old.Close()
	}
	st.staleSFTPs = nil
}

func (st *aiTurnExecState) isAllowedProg(prog string) bool {
	if prog == "" {
		return false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.sessionAllowed[prog]
}

func (st *aiTurnExecState) allowProg(prog string) {
	if prog == "" {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.sessionAllowed == nil {
		st.sessionAllowed = map[string]bool{}
	}
	st.sessionAllowed[prog] = true
}

func (st *aiTurnExecState) maybeRedactCount(s string) (string, int) {
	if !st.redact || s == "" {
		return s, 0
	}
	if st.redactor != nil {
		return st.redactor.Redact(s)
	}
	return ai.RedactSecretsWithCustom(s, st.customRedact)
}

func (st *aiTurnExecState) restoreIPs(s string) string {
	if st == nil || st.redactor == nil || s == "" {
		return s
	}
	return st.redactor.Restore(s)
}

func (st *aiTurnExecState) maybeRedact(s string) string {
	out, _ := st.maybeRedactCount(s)
	return out
}

func evalLocalPathWithAncestors(p string) string {
	clean := filepath.Clean(p)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}
	var tail []string
	cur := clean
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return resolved
		}
	}
}

func isPathWithinDir(target, dir string) bool {
	if target == "" || dir == "" {
		return false
	}
	cleanDir := evalLocalPathWithAncestors(dir)
	cleanTarget := evalLocalPathWithAncestors(target)
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		if dirInfo, err := os.Stat(cleanDir); err == nil {
			cur := cleanTarget
			for {
				if info, sErr := os.Stat(cur); sErr == nil && os.SameFile(dirInfo, info) {
					return true
				}
				parent := filepath.Dir(cur)
				if parent == cur {
					break
				}
				cur = parent
			}
		}
		rel, err := filepath.Rel(strings.ToLower(cleanDir), strings.ToLower(cleanTarget))
		if err != nil {
			return false
		}
		return rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "..")
	}
	rel, err := filepath.Rel(cleanDir, cleanTarget)
	if err != nil {
		return false
	}
	return rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "..")
}

func isBlockedLocalServalPath(snap aiSessionSnapshot, targetPath string) bool {
	if !snap.isLocal || snap.servalConfigDir == "" {
		return false
	}
	return isPathWithinDir(targetPath, snap.servalConfigDir)
}

func localCmdTargetsServalVault(snap aiSessionSnapshot, cmd string) bool {
	if !snap.isLocal {
		return false
	}
	low := strings.ToLower(cmd)
	lowSlash := strings.ReplaceAll(low, "\\", "/")
	if snap.servalConfigDir != "" {
		for _, candidate := range []string{filepath.Clean(snap.servalConfigDir), evalLocalPathWithAncestors(snap.servalConfigDir)} {
			cLow := strings.ToLower(candidate)
			if cLow != "" && (strings.Contains(low, cLow) || strings.Contains(lowSlash, strings.ReplaceAll(cLow, "\\", "/"))) {
				return true
			}
		}
	}
	for _, name := range []string{"vault.json", "aichat.vault.json", "device.json", "device-id", "ai-audit.jsonl"} {
		if strings.Contains(low, name) {
			return true
		}
	}
	return false
}

func checkAgentBlockedAndSensitiveRead(snap aiSessionSnapshot, afs agentFS, p string) (canon string, blocked bool, sensitive bool) {
	canon = afs.CanonicalPath(p)
	blocked = isBlockedLocalServalPath(snap, p) || (canon != "" && isBlockedLocalServalPath(snap, canon))
	sensitive = ai.IsSensitiveReadPath(p) || (canon != "" && ai.IsSensitiveReadPath(canon))
	return canon, blocked, sensitive
}

func checkAgentBlockedAndSensitiveWrite(snap aiSessionSnapshot, afs agentFS, p string) (canon string, blocked bool, sensitive bool) {
	canon = afs.CanonicalPath(p)
	blocked = isBlockedLocalServalPath(snap, p) || (canon != "" && isBlockedLocalServalPath(snap, canon))
	sensitive = ai.IsSensitiveWritePath(p) || (canon != "" && ai.IsSensitiveWritePath(canon))
	return canon, blocked, sensitive
}

func (a *app) runMainSync(ctx context.Context, fn func()) error {
	done := make(chan struct{})
	if !a.post(func() {
		fn()
		close(done)
	}) {
		return context.Canceled
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *app) targetTabForSnapshot(snap aiSessionSnapshot) *tab {
	if snap.hasTab {
		return a.tabByID(snap.tabID)
	}
	return a.current()
}

const (
	defaultAIApprovalTimeout  = 5 * time.Minute
	defaultMCPApprovalTimeout = 120 * time.Second
)

func (a *app) approvalTimeoutFor(isMCP bool) time.Duration {
	if isMCP {
		if a.mcpApprovalTimeoutOverride > 0 {
			return a.mcpApprovalTimeoutOverride
		}
		return defaultMCPApprovalTimeout
	}
	if a.aiApprovalTimeoutOverride > 0 {
		return a.aiApprovalTimeoutOverride
	}
	return defaultAIApprovalTimeout
}

func (a *app) requestAgentApproval(ctx context.Context, tabID int, convID string, seq uint64, tool *aiToolRecord, kind aiApprovalKind, cmd, reason, target, diff, filePath, baseProg string, dangerous, production bool, riskReasons ...string) (aiApprovalDecision, error) {
	return a.requestAgentApprovalCtx(ctx, tabID, convID, seq, tool, kind, cmd, reason, target, diff, filePath, baseProg, "", "", "", 0, dangerous, production, riskReasons...)
}

func (a *app) requestAgentApprovalCtx(ctx context.Context, tabID int, convID string, seq uint64, tool *aiToolRecord, kind aiApprovalKind, cmd, reason, target, diff, filePath, baseProg, cwd, hostScope, hostLabel string, timeoutSec int, dangerous, production bool, riskReasons ...string) (aiApprovalDecision, error) {
	ch := make(chan aiApprovalDecision, 1)
	isMCP := convID == "" && seq == 0
	timeout := a.approvalTimeoutFor(isMCP)
	var ap *aiApproval
	var queuedImmediatelyRejected bool
	if err := a.runMainSync(ctx, func() {
		sess := a.aiSessionForTab(tabID)
		sess.init()
		if isMCP {
			sess.open.Set(true)
			if reason != "" && !strings.HasPrefix(reason, locales.AiApprovalMCPTag()) {
				reason = locales.AiApprovalMCPTag() + " " + reason
			} else if reason == "" {
				reason = locales.AiApprovalMCPDefaultReason()
			}
		}
		if hostScope == "" && tabID > 0 {
			if t := a.tabByID(tabID); t != nil {
				hostScope = aiScopeKeyForTab(t)
				if hostLabel == "" {
					hostLabel = tabLabel(t)
				}
				if cwd == "" && t.focus != nil {
					_, cwd = paneUserAndDir(t, t.focus)
				}
			}
		}
		if hostLabel == "" {
			hostLabel = target
		}
		_, hasSuspicious := ai.EscapeSuspiciousForDisplay(cmd)
		ap = &aiApproval{
			seq:             seq,
			tool:            tool,
			kind:            kind,
			command:         cmd,
			reason:          reason,
			target:          target,
			cwd:             cwd,
			hostScope:       hostScope,
			hostLabel:       hostLabel,
			diff:            diff,
			filePath:        filePath,
			baseProg:        baseProg,
			timeoutSec:      timeoutSec,
			deadline:        time.Now().Add(timeout),
			isMCP:           isMCP,
			dangerous:       dangerous,
			production:      production,
			riskReasons:     riskReasons,
			suspiciousChars: hasSuspicious,
			answer:          ch,
		}
		ap.init()
		if conv := sess.convByID(convID); conv != nil {
			if seq != conv.ReqSeq {
				queuedImmediatelyRejected = true
				ch <- aiApprovalDecision{}
				return
			}
			if tool != nil {
				tool.Status = toolWaitingApproval
				tool.syncUI()
			}
			conv.enqueueApproval(ap)
			if sess.convID == convID {
				sess.syncApprovalsFromConv(conv)
			}
			a.emitAIActivity()
			a.notifyAIApproval(tabID, cmd)
			return
		}
		if !isMCP && seq != sess.reqSeq {
			queuedImmediatelyRejected = true
			ch <- aiApprovalDecision{}
			return
		}
		if tool != nil {
			tool.Status = toolWaitingApproval
			tool.syncUI()
		}
		sess.enqueueApproval(ap)
		a.emitAIActivity()
		a.notifyAIApproval(tabID, cmd)
	}); err != nil {
		return aiApprovalDecision{}, err
	}

	cleanup := func(approved, timedOut bool) {
		a.post(func() {
			if ap == nil {
				return
			}
			if tool != nil && tool.Status == toolWaitingApproval {
				if approved {
					tool.Status = toolRunning
					if tool.DecisionTag == "" {
						tool.DecisionTag = "user"
					}
				} else {
					tool.Status = toolDenied
					if timedOut {
						tool.DecisionTag = "timeout"
					}
				}
				tool.syncUI()
			}
			sess := a.aiSessionForTab(tabID)
			if conv := sess.convByID(convID); conv != nil {
				if conv.removeApproval(ap) && sess.convID == convID {
					sess.syncApprovalsFromConv(conv)
				}
			} else {
				sess.removeApproval(ap)
			}
			a.emitAIActivity()
		})
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case dec := <-ch:
		if !queuedImmediatelyRejected {
			// 兼容直接向 ap.answer 发送结果而未调用 resolveAgentApproval 的测试或调用方
			cleanup(dec.approved, false)
		}
		return dec, nil
	case <-timer.C:
		cleanup(false, true)
		source := "builtin"
		if isMCP {
			source = "mcp"
		}
		toolName := ""
		if tool != nil {
			toolName = tool.Name
		}
		a.recordAIAudit(aiAuditEntry{
			Source:     source,
			Host:       target,
			TabID:      tabID,
			Tool:       toolName,
			ApprovedBy: "timeout",
			Summary:    cmd,
			Outcome:    "error",
		})
		a.post(func() {
			shortCmd := cmd
			if r := []rune(shortCmd); len(r) > 60 {
				shortCmd = string(r[:60]) + "…"
			}
			a.toast(ui.Toast{Title: locales.AiApprovalTimeoutToast(shortCmd), Type: "error"})
		})
		return aiApprovalDecision{timedOut: true}, errors.New(locales.AiApprovalTimeoutErr())
	case <-ctx.Done():
		cleanup(false, false)
		return aiApprovalDecision{}, ctx.Err()
	}
}

func (a *app) refreshAISnapshot(ctx context.Context, snap aiSessionSnapshot) aiSessionSnapshot {
	var updated aiSessionSnapshot
	var ok, invalidated, vaultLocked bool
	if err := a.runMainSync(ctx, func() {
		if !a.vaultOpen() {
			invalidated = true
			vaultLocked = true
			return
		}
		t := a.targetTabForSnapshot(snap)
		if t == nil {
			if snap.hasTab {
				invalidated = true
			}
			return
		}
		updated = snapshotFromTabPane(t, snap.paneID)
		updated.isMCP = snap.isMCP
		updated.pinnedClient = snap.pinnedClient
		updated.connectionChanged = snap.pinnedClient != nil && updated.client != snap.pinnedClient
		updated.activeForwards = a.activeForwardsForTab(t.id)
		updated.servalConfigDir = snap.servalConfigDir
		updated.globalAIRules = strings.TrimSpace(a.settings.AIRules)
		updated.minimalTopology = a.local.AIMinimalContext || updated.production
		if sess := a.aiSessionForTab(t.id); sess != nil {
			sess.init()
			updated.liveMode = sess.mode.Peek()
			updated.takeover = sess.takeover.Peek()
			updated.planMode = sess.planMode.Peek()
			if !updated.isMCP {
				if sess.planApproved && !sess.planApprovedAt.IsZero() && time.Since(sess.planApprovedAt) > aiPlanApprovalTTL {
					sess.planApproved = false
					sess.planApprovedAt = time.Time{}
					if conv := sess.convByID(sess.convID); conv != nil {
						conv.PlanApproved = false
						conv.PlanApprovedAt = time.Time{}
					}
					sess.touchPlan()
				}
				updated.planApproved = sess.planApproved
				if conv := sess.convByID(sess.convID); conv != nil && len(conv.SessionAllowedProgs) > 0 {
					updated.liveSessionAllowed = maps.Clone(conv.SessionAllowedProgs)
				}
			}
		}
		if updated.hostAIPolicy == hosts.AIPolicyReadOnly || updated.tabReadOnly {
			updated.liveMode = aiModeObserver
		}
		if t.monitorOpen.Peek() {
			updated.monitorStats = t.stats
		}
		ok = true
	}); err != nil || invalidated {
		// 锁库、标签已关闭或上下文取消时严禁回退返回旧快照，必须显式失效。
		out := snap
		out.hasTab = false
		out.connected = false
		out.termAlive = false
		out.client = nil
		out.paneClosed = true
		out.vaultLocked = vaultLocked
		out.planApproved = false
		out.liveSessionAllowed = nil
		return out
	}
	if !ok {
		return snap
	}
	return updated
}

// revalidateAfterApproval 在审批等待结束后强制刷新会话快照并重新核验锁库、连接状态、主机策略、只读锁与接管状态。
func (a *app) revalidateAfterApproval(ctx context.Context, snap aiSessionSnapshot, mode aiPermissionMode, turnState *aiTurnExecState, requireConnected, requireMutable bool) (aiSessionSnapshot, aiPermissionMode, string, bool) {
	fresh := a.refreshAISnapshot(ctx, snap)
	if fresh.vaultLocked {
		return fresh, mode, "保险库已锁定，操作已中止。", false
	}
	if !aiHostAllowed(fresh.hostAIPolicy, turnState != nil && turnState.localModel) {
		return fresh, mode, "等待确认期间主机 AI 策略已收紧，操作已中止。", false
	}
	if fresh.liveMode > mode {
		mode = fresh.liveMode
	}
	if fresh.hostAIPolicy == hosts.AIPolicyReadOnly || fresh.tabReadOnly {
		mode = aiModeObserver
	}
	if requireMutable {
		if fresh.tabReadOnly {
			return fresh, mode, "当前终端已处于只读锁定状态，操作已中止。", false
		}
		if fresh.hostAIPolicy == hosts.AIPolicyReadOnly {
			return fresh, mode, "等待确认期间主机策略已切换为只读，操作已中止。", false
		}
		if mode == aiModeObserver {
			return fresh, mode, "等待确认期间权限模式已切换为「只读观察」，操作已中止。", false
		}
		if fresh.takeover {
			return fresh, mode, "等待确认期间用户已人工接管终端，操作已中止。", false
		}
	}
	if requireConnected {
		if !fresh.hasTab || !fresh.connected || (!fresh.isLocal && fresh.client == nil) {
			return fresh, mode, "等待确认期间会话已断开或关闭，操作已中止。", false
		}
		if !fresh.isLocal && fresh.connectionChanged {
			return fresh, mode, "当前标签页的 SSH 连接已发生变更（重连），请重新发起确认。", false
		}
	}
	return fresh, mode, "", true
}

func resolveRemoteAgentPath(p, liveDir string, files *sshconn.Files) string {
	p = strings.TrimSpace(p)
	if p == "" {
		if strings.HasPrefix(liveDir, "/") {
			return liveDir
		}
		if files != nil {
			if home, err := files.Home(); err == nil && home != "" {
				return home
			}
		}
		return "."
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if files != nil {
			if home, err := files.Home(); err == nil && home != "" {
				if p == "~" {
					return home
				}
				return path.Join(home, strings.TrimPrefix(p, "~/"))
			}
		}
		return p
	}
	if !strings.HasPrefix(p, "/") {
		if strings.HasPrefix(liveDir, "/") {
			return path.Join(liveDir, p)
		}
		if files != nil {
			if home, err := files.Home(); err == nil && home != "" {
				return path.Join(home, p)
			}
		}
	}
	return p
}

func resolveLocalAgentPath(p, liveDir string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		if liveDir != "" {
			return liveDir
		}
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return "."
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if p == "~" {
				return home
			}
			return filepath.Join(home, strings.TrimPrefix(p, "~/"))
		}
	}
	if !filepath.IsAbs(p) && liveDir != "" {
		return filepath.Join(liveDir, p)
	}
	return p
}

func wrapRemoteCommandWithDir(cmd, liveDir string) string {
	dir := strings.TrimSpace(liveDir)
	if !strings.HasPrefix(dir, "/") {
		return cmd
	}
	for _, r := range dir {
		if r < 0x20 || r == 0x7f {
			return cmd
		}
	}
	quoted := "'" + strings.ReplaceAll(dir, "'", `'\''`) + "'"
	return "cd -- " + quoted + " && {\n" + cmd + "\n}"
}

func wrapRemoteCommandWithSandbox(cmd, liveDir string, timeoutSec, memLimitKB int, lowPrio bool) string {
	inner := wrapRemoteCommandWithDir(cmd, liveDir)
	if memLimitKB > 0 {
		inner = fmt.Sprintf("ulimit -v %d 2>/dev/null || true; %s", memLimitKB, inner)
	}
	if !lowPrio && timeoutSec <= 0 && memLimitKB <= 0 {
		return inner
	}
	quotedInner := "'" + strings.ReplaceAll(inner, "'", `'\''`) + "'"
	var b strings.Builder
	b.WriteString("_c=" + quotedInner + "; ")
	b.WriteString("_sh=sh; command -v bash >/dev/null 2>&1 && _sh=bash; ")
	b.WriteString("_pfx=''; ")
	if lowPrio {
		b.WriteString("command -v ionice >/dev/null 2>&1 && ionice -c 3 true >/dev/null 2>&1 && _pfx=\"$_pfx ionice -c 3\"; ")
		b.WriteString("command -v nice >/dev/null 2>&1 && nice -n 19 true >/dev/null 2>&1 && _pfx=\"$_pfx nice -n 19\"; ")
	}
	if timeoutSec > 0 {
		b.WriteString(fmt.Sprintf("command -v timeout >/dev/null 2>&1 && timeout --version >/dev/null 2>&1 && _pfx=\"$_pfx timeout -k 3 %d\"; ", timeoutSec))
	}
	b.WriteString(`exec $_pfx "$_sh" -c "$_c"`)
	return b.String()
}

func captureTermTail(raw string, maxLines int) string {
	lines := strings.Split(raw, "\n")
	var nonEmpty []string
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			nonEmpty = append(nonEmpty, strings.TrimRight(line, "\r"))
		}
	}
	if len(nonEmpty) > maxLines {
		nonEmpty = nonEmpty[len(nonEmpty)-maxLines:]
	}
	return strings.Join(nonEmpty, "\n")
}

func sanitizeToolText(s string, maxBytes int) (string, bool) {
	if s == "" {
		return "", false
	}
	s = strings.ReplaceAll(s, "\x00", "")
	s = strings.ToValidUTF8(s, "\uFFFD")
	s, _ = ai.StripANSIAndBidi(s)
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s, false
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

func formatExecResult(res sshconn.ExecResult) string {
	return formatExecResultWithStore(res, nil)
}

func formatExecResultWithStore(res sshconn.ExecResult, turnState *aiTurnExecState) string {
	return formatExecResultWithStoreForTab(res, turnState, 0)
}

func formatExecResultWithStoreForTab(res sshconn.ExecResult, turnState *aiTurnExecState, tabID int) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("exit_code: %d\n", res.ExitCode))
	const maxForLLM = 16000
	rawOut := res.Stdout
	rawErr := res.Stderr
	if turnState != nil {
		rawOut = turnState.maybeRedact(rawOut)
		rawErr = turnState.maybeRedact(rawErr)
	}

	out, outTrunc := sanitizeToolText(rawOut, maxForLLM)
	errOut, errTrunc := sanitizeToolText(rawErr, 4000)

	handleNotice := ""
	if (outTrunc || errTrunc) && turnState != nil && turnState.outputStore != nil {
		var full strings.Builder
		if rawOut != "" {
			full.WriteString("--- stdout ---\n" + rawOut + "\n")
		}
		if rawErr != "" {
			full.WriteString("--- stderr ---\n" + rawErr + "\n")
		}
		if hid := turnState.outputStore.PutForTab(tabID, "ssh_exec", full.String()); hid != "" {
			handleNotice = fmt.Sprintf("（完整输出已缓存，handle_id: %s，可用 tool_output_read 分页/检索）", hid)
		}
	}

	if out != "" {
		if outTrunc {
			if handleNotice != "" {
				out += "\n...[stdout 已截断 " + handleNotice + "]"
			} else {
				out += "\n...[stdout 输出过长已截断，建议使用 head/grep 精简查询]"
			}
		}
		b.WriteString(ai.WrapUntrustedOutput("ssh_exec:stdout", out))
		b.WriteByte('\n')
	}
	if errOut != "" {
		if errTrunc {
			errOut += "\n...[stderr 已截断]"
		}
		b.WriteString(ai.WrapUntrustedOutput("ssh_exec:stderr", errOut))
		b.WriteByte('\n')
	}
	if out == "" && errOut == "" {
		b.WriteString("(无输出)")
	}
	return strings.TrimSpace(b.String())
}
