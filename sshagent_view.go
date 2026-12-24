package main

import (
	"fmt"
	"slices"

	"serval/core/sshagent"
	"serval/design"
	"serval/locales"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *app) settingsSSHAgentSection() {
	c := ui.Current()
	p := &a.settingsPanel

	agentOn := syncedSignal(func() bool { return a.localSig.Get().SSHAgentOn })
	confirmOn := syncedSignal(func() bool { return a.localSig.Get().SSHAgentConfirm })
	passthroughOn := syncedSignal(func() bool { return a.localSig.Get().SSHAgentPassthrough })

	auditRows := ui.NewMemoFunc(func() []sshagent.AuditEntry {
		_ = a.sshAgentRev.Get()
		return a.sshAgentAuditEntries()
	}, slices.Equal)

	configDisclosure(nil, "settingsSSHAgentDisclosure", "key-round", locales.AgentSectionTitle(), p.securityShowAgent, func() {
		ui.Checkbox(agentOn, locales.AgentEnableToggle()).
			Key("settingsSSHAgentEnable").
			OnChange(func() {
				next := a.local
				next.SSHAgentOn = agentOn.Peek()
				if err := a.saveLocal(next); err != nil {
					p.err.Set(err.Error())
					return
				}
				a.syncSSHAgent()
			})
		ui.Text(locales.AgentEnableDesc()).
			Style(s.FontSize(design.TextSmall), s.TextColor(s.Palette.TextMuted))

		ui.Checkbox(confirmOn, locales.AgentConfirmToggle()).
			Key("settingsSSHAgentConfirm").
			OnChange(func() {
				next := a.local
				next.SSHAgentConfirm = confirmOn.Peek()
				if err := a.saveLocal(next); err != nil {
					p.err.Set(err.Error())
					return
				}
				a.syncSSHAgent()
			})
		ui.Text(locales.AgentConfirmDesc()).
			Style(s.FontSize(design.TextSmall), s.TextColor(s.Palette.TextMuted))

		ui.Checkbox(passthroughOn, locales.AgentPassthroughToggle()).
			Key("settingsSSHAgentPassthrough").
			OnChange(func() {
				next := a.local
				next.SSHAgentPassthrough = passthroughOn.Peek()
				if err := a.saveLocal(next); err != nil {
					p.err.Set(err.Error())
					return
				}
				a.syncSSHAgent()
			})
		ui.Text(locales.AgentPassthroughDesc()).
			Style(s.FontSize(design.TextSmall), s.TextColor(s.Palette.TextMuted))

		ui.Show(func() bool {
			_ = a.sshAgentRev.Get()
			return !a.localSig.Get().SSHAgentOn
		}, func() {
			ui.Text(locales.AgentStatusDisabled()).
				Style(s.FontSize(design.TextSmall), s.TextColor(s.Palette.TextMuted))
		})

		ui.Show(func() bool {
			_ = a.sshAgentRev.Get()
			return a.localSig.Get().SSHAgentOn && a.sshAgentAddr() == ""
		}, func() {
			ui.Text(func() string {
				_ = a.sshAgentRev.Get()
				if msg := a.sshAgentLastErr(); msg != "" {
					return locales.AgentStartFailed(msg)
				}
				return locales.AgentStatusLocked()
			}).Key("settingsSSHAgentErr").Style(s.FontSize(design.TextSmall), s.Dynamic(func() s.Attr {
				_ = a.sshAgentRev.Get()
				if a.sshAgentLastErr() != "" {
					return s.TextColor(design.ColorDanger)
				}
				return s.TextColor(s.Palette.TextMuted)
			}))
		})

		ui.Show(func() bool {
			_ = a.sshAgentRev.Get()
			return a.localSig.Get().SSHAgentOn && a.sshAgentAddr() != ""
		}, func() {
			ui.Column().Style(design.RowCardStyle, s.Padding(10, 12), s.Gap(8)).Children(func() {
				ui.Text(func() string {
					_ = a.sshAgentRev.Get()
					st := a.sshAgentStats()
					return locales.AgentStatusRunning(st.LoadedKeys, st.LoadedIdentities)
				}).Key("settingsSSHAgentStatus").Style(s.FontSize(design.TextSmall), s.FontWeight(600), s.TextColor(design.ColorLive))

				ui.Show(func() bool {
					_ = a.sshAgentRev.Get()
					return a.sshAgentStats().SkippedEncrypted > 0
				}, func() {
					ui.Text(func() string {
						_ = a.sshAgentRev.Get()
						return locales.AgentStatusSkippedEncrypted(a.sshAgentStats().SkippedEncrypted)
					}).Style(s.FontSize(design.TextSmall), s.TextColor(s.Palette.TextMuted))
				})

				ui.Show(func() bool {
					_ = a.sshAgentRev.Get()
					return a.sshAgentStats().SkippedInvalid > 0
				}, func() {
					ui.Text(func() string {
						_ = a.sshAgentRev.Get()
						return locales.AgentStatusSkippedInvalid(a.sshAgentStats().SkippedInvalid)
					}).Style(s.FontSize(design.TextSmall), s.TextColor(s.Palette.TextMuted))
				})

				ui.Field(locales.AgentEndpointLabel(), func() {
					ui.Text(func() string {
						_ = a.sshAgentRev.Get()
						return a.sshAgentAddr()
					}).Key("settingsSSHAgentPath").
						Style(s.Font(design.FontTerminal), s.FontSize(design.TextSmall), s.BreakAll(true)).
						Selectable()
				})

				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					design.Button(locales.AgentCopyEnv()).Key("settingsSSHAgentCopyEnv").
						OnClick(func() {
							copySSHAgentEnv(c, a.sshAgentAddr())
							a.toast(ui.Toast{ID: "copy", Title: locales.AgentCopyEnvDone()})
						})
					design.Button(locales.AgentManageKeys()).Key("settingsSSHAgentManageKeys").
						OnClick(func() {
							a.closeSettings()
							a.openKeys()
						})
				})
			})
		})

		ui.Divider()

		ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text(locales.AgentAuditTitle()).
				Style(s.FontSize(design.TextSmall), s.FontWeight(600), s.TextColor(s.Palette.TextMuted), s.Grow(1), s.MinWidth(0))
			ui.Show(func() bool { return len(auditRows.Get()) > 0 }, func() {
				design.Button(locales.AgentAuditClear()).Key("settingsSSHAgentClearAudit").
					Style(s.Height(24), s.Padding(0, 8)).
					OnClick(a.clearSSHAgentAudit)
			})
		})

		ui.Show(func() bool { return len(auditRows.Get()) == 0 }, func() {
			ui.Text(locales.AgentAuditEmpty()).
				Style(s.FontSize(design.TextSmall), s.TextColor(s.Palette.TextMuted))
		}, func() {
			panelScroll().Key("settingsSSHAgentAuditScroll").Style(s.MaxHeight(160)).Children(func() {
				ui.Column().Style(s.Gap(4)).Children(func() {
					ui.For(auditRows, func(e sshagent.AuditEntry) string {
						return fmt.Sprintf("audit:%d", e.Seq)
					}, func(e sshagent.AuditEntry) {
						ui.Row().Style(design.RowCardStyle, s.Padding(6, 8), s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Text(e.Time.Local().Format("15:04:05")).
								Style(s.Font(design.FontTerminal), s.FontSize(design.TextSmall), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
							name := e.KeyName
							if e.IsCert {
								name += " (" + locales.AgentCertSuffix() + ")"
							}
							ui.Text(name).
								Style(s.FontSize(design.TextSmall), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
							chip(a.sshAgentSourceLabel(e.Source), s.Palette.TextMuted, design.ColorChip)
							switch e.Outcome {
							case sshagent.OutcomeAllowed:
								chip(a.sshAgentOutcomeLabel(e.Outcome), design.ColorLive, design.ColorChip)
							case sshagent.OutcomeDenied:
								chip(a.sshAgentOutcomeLabel(e.Outcome), design.ColorDanger, design.ColorDangerSoft)
							default:
								chip(a.sshAgentOutcomeLabel(e.Outcome), design.ColorDanger, design.ColorDangerSoft)
							}
						})
					})
				})
			})
		})
	})
}

// sshAgentApprovalDialog 在开启签名确认时向用户展示待签名密钥信息，默认按钮为“拒绝”。
func (a *app) sshAgentApprovalDialog() {
	if a.sshAgentAsksHead == nil {
		return
	}
	ui.DynamicOn(a.sshAgentAsksHead.Get, func(ask *sshAgentAsk) {
		if ask == nil {
			return
		}
		open := ui.NewSignal(true)
		answered := false
		reply := func(allow bool) {
			if answered {
				return
			}
			answered = true
			a.sshAgentAsks = slices.DeleteFunc(a.sshAgentAsks, func(x *sshAgentAsk) bool { return x == ask })
			a.emitSSHAgentAsks()
			select {
			case ask.answer <- allow:
			default:
			}
		}
		ui.Watch(open.Get, func(cur, prev bool) {
			if prev && !cur {
				reply(false)
			}
		})
		name := ask.req.KeyName
		if ask.req.IsCert {
			name += " (" + locales.AgentCertSuffix() + ")"
		}
		msg := locales.AgentApprovalMessage(
			name,
			a.sshAgentSourceLabel(ask.req.Source),
			ask.req.KeyType,
			ask.req.Fingerprint,
		)
		// 最后一个非危险按钮是默认按钮，放“拒绝”，避免回车误授权外部工具签名。
		ui.AlertDialog(open, locales.AgentApprovalTitle(), msg,
			ui.AlertButton{Label: locales.AgentApprovalAllow(), OnClick: func() { reply(true) }},
			ui.AlertButton{Label: locales.AgentApprovalDeny(), OnClick: func() { reply(false) }},
		)
	})
}
