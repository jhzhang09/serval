package main

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"serval/core/keys"
	"serval/core/sshagent"
	"serval/locales"

	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh/agent"
)

const (
	sshAgentApprovalTimeout = 60 * time.Second
	maxSSHAgentAuditUI      = 100
)

type sshAgentAsk struct {
	req    sshagent.SignRequest
	answer chan bool
}

type sshAgentState struct {
	mu       sync.Mutex
	server   *sshagent.Server
	lastErr  string
	auditSeq uint64
	audit    []sshagent.AuditEntry
}

func (a *app) ensureSSHAgentState() *sshAgentState {
	if a.sshAgent == nil {
		a.sshAgent = &sshAgentState{}
	}
	return a.sshAgent
}

func (a *app) bumpSSHAgentRev() {
	if a.sshAgentRev != nil {
		a.sshAgentRev.Update(func(n int) int { return n + 1 })
	}
}

func (a *app) emitSSHAgentAsks() {
	if a.sshAgentAsksHead == nil {
		return
	}
	if len(a.sshAgentAsks) > 0 {
		a.sshAgentAsksHead.Set(a.sshAgentAsks[0])
	} else {
		a.sshAgentAsksHead.Set(nil)
	}
}

func (a *app) sshAgentConfigDir() string {
	if a.devicePath != "" {
		return filepath.Dir(a.devicePath)
	}
	return ""
}

func (a *app) sshAgentAddr() string {
	if a.sshAgent == nil {
		return ""
	}
	a.sshAgent.mu.Lock()
	srv := a.sshAgent.server
	a.sshAgent.mu.Unlock()
	if srv == nil {
		return ""
	}
	return srv.Addr()
}

func (a *app) sshAgentStats() sshagent.LoadStats {
	if a.sshAgent == nil {
		return sshagent.LoadStats{}
	}
	a.sshAgent.mu.Lock()
	srv := a.sshAgent.server
	a.sshAgent.mu.Unlock()
	if srv == nil {
		return sshagent.LoadStats{}
	}
	return srv.Stats()
}

func (a *app) sshAgentLastErr() string {
	if a.sshAgent == nil {
		return ""
	}
	a.sshAgent.mu.Lock()
	defer a.sshAgent.mu.Unlock()
	return a.sshAgent.lastErr
}

func (a *app) sshAgentAuditEntries() []sshagent.AuditEntry {
	if a.sshAgent == nil {
		return nil
	}
	a.sshAgent.mu.Lock()
	defer a.sshAgent.mu.Unlock()
	return slices.Clone(a.sshAgent.audit)
}

func (a *app) clearSSHAgentAudit() {
	st := a.ensureSSHAgentState()
	st.mu.Lock()
	st.audit = nil
	srv := st.server
	st.mu.Unlock()
	if srv != nil {
		srv.ClearAudit()
	}
	a.bumpSSHAgentRev()
}

func (a *app) activeSSHAgent() agent.Agent {
	if !a.vaultOpen() || a.sshAgent == nil {
		return nil
	}
	a.sshAgent.mu.Lock()
	srv := a.sshAgent.server
	a.sshAgent.mu.Unlock()
	if srv == nil {
		return nil
	}
	return srv
}

func (a *app) recordSSHAgentAudit(entry sshagent.AuditEntry) {
	st := a.ensureSSHAgentState()
	st.mu.Lock()
	st.auditSeq++
	entry.Seq = st.auditSeq
	st.audit = append([]sshagent.AuditEntry{entry}, st.audit...)
	if len(st.audit) > maxSSHAgentAuditUI {
		st.audit = st.audit[:maxSSHAgentAuditUI]
	}
	st.mu.Unlock()
	a.post(func() {
		a.bumpSSHAgentRev()
	})
}

func (a *app) askSSHAgentApproval(ctx context.Context, req sshagent.SignRequest) (bool, error) {
	ask := &sshAgentAsk{
		req:    req,
		answer: make(chan bool, 1),
	}
	if !a.post(func() {
		if !a.vaultOpen() {
			ask.answer <- false
			return
		}
		a.sshAgentAsks = append(a.sshAgentAsks, ask)
		a.emitSSHAgentAsks()
	}) {
		return false, errors.New(locales.AgentApprovalCanceled())
	}

	timer := time.NewTimer(sshAgentApprovalTimeout)
	defer timer.Stop()

	remove := func() {
		a.post(func() {
			before := len(a.sshAgentAsks)
			a.sshAgentAsks = slices.DeleteFunc(a.sshAgentAsks, func(x *sshAgentAsk) bool { return x == ask })
			if len(a.sshAgentAsks) != before {
				a.emitSSHAgentAsks()
			}
		})
	}

	select {
	case allowed := <-ask.answer:
		return allowed, nil
	case <-ctx.Done():
		remove()
		return false, errors.New(locales.AgentApprovalCanceled())
	case <-timer.C:
		remove()
		return false, errors.New(locales.AgentApprovalTimeout())
	}
}

func (a *app) rejectAllSSHAgentAsks() {
	if len(a.sshAgentAsks) == 0 {
		return
	}
	asks := a.sshAgentAsks
	a.sshAgentAsks = nil
	a.emitSSHAgentAsks()
	for _, ask := range asks {
		select {
		case ask.answer <- false:
		default:
		}
	}
}

// syncSSHAgent 根据本机设置与保险库状态启停内置 SSH Agent 或热更新密钥与策略。
func (a *app) syncSSHAgent() {
	st := a.ensureSSHAgentState()
	if !a.local.SSHAgentOn || !a.vaultOpen() {
		a.stopSSHAgent()
		return
	}

	st.mu.Lock()
	srv := st.server
	st.mu.Unlock()

	if srv != nil {
		srv.UpdatePolicy(a.local.SSHAgentConfirm, a.local.SSHAgentPassthrough)
		srv.SetKeys(a.keys)
		st.mu.Lock()
		st.lastErr = ""
		st.mu.Unlock()
		a.bumpSSHAgentRev()
		return
	}

	cfg := sshagent.Config{
		Endpoint:          strings.TrimSpace(a.sshAgentEndpoint),
		ConfigDir:         a.sshAgentConfigDir(),
		ConfirmBeforeSign: a.local.SSHAgentConfirm,
		Approve:           a.askSSHAgentApproval,
		Passthrough:       a.local.SSHAgentPassthrough,
		UpstreamAddr:      strings.TrimSpace(a.sshAgentUpstream),
		OnAudit:           a.recordSSHAgentAudit,
	}
	started, err := sshagent.Start(cfg)
	if err != nil {
		msg := err.Error()
		if errors.Is(err, sshagent.ErrAddressInUse) {
			msg = locales.AgentAddrInUse()
		}
		st.mu.Lock()
		st.lastErr = msg
		st.mu.Unlock()
		a.bumpSSHAgentRev()
		return
	}
	started.SetKeys(a.keys)
	st.mu.Lock()
	st.server = started
	st.lastErr = ""
	st.mu.Unlock()
	a.bumpSSHAgentRev()
}

// stopSSHAgent 立即清空内存签名器、关闭监听并拒绝所有待处理签名确认。
func (a *app) stopSSHAgent() {
	a.rejectAllSSHAgentAsks()
	if a.sshAgent == nil {
		return
	}
	a.sshAgent.mu.Lock()
	srv := a.sshAgent.server
	a.sshAgent.server = nil
	a.sshAgent.lastErr = ""
	a.sshAgent.mu.Unlock()
	if srv != nil {
		srv.ClearKeys()
		_ = srv.Close()
	}
	a.bumpSSHAgentRev()
}

func (a *app) toggleKeyAgentEnabled(id string, enabled bool) {
	k, ok := a.keyByID(id)
	if !ok {
		return
	}
	if enabled && k.HasUnsavedPassphrase() {
		a.keyPanel.err.Set(locales.KeyAgentUnsavedPassphrase())
		return
	}
	if k.AgentEnabled == enabled {
		return
	}
	k.AgentEnabled = enabled
	if err := a.apply(keyChange(k)); err != nil {
		a.keyPanel.err.Set(locales.KeyAgentToggleFailed(err.Error()))
		return
	}
	a.keyPanel.err.Set("")
}

func (a *app) openSSHAgentSettings() {
	a.openSettingsAt(settingsTabSecurity, false)
	if a.settingsPanel.securityShowAgent != nil {
		a.settingsPanel.securityShowAgent.Set(true)
	}
}

func (a *app) sshAgentSourceLabel(src sshagent.KeySource) string {
	if src == sshagent.SourceUpstream {
		return locales.AgentSourceUpstream()
	}
	return locales.AgentSourceVault()
}

func (a *app) sshAgentOutcomeLabel(out sshagent.SignOutcome) string {
	switch out {
	case sshagent.OutcomeAllowed:
		return locales.AgentOutcomeAllowed()
	case sshagent.OutcomeDenied:
		return locales.AgentOutcomeDenied()
	default:
		return locales.AgentOutcomeError()
	}
}

func copySSHAgentEnv(c *ui.Context, endpoint string) {
	if endpoint == "" {
		return
	}
	c.WriteClipboard(sshagent.ShellEnvSnippet(endpoint))
}

func keyAgentEligible(k keys.Key) bool {
	return !k.HasUnsavedPassphrase()
}
