package main

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"serval/core/engine"
	"serval/core/hosts"
	"serval/core/vault"
	"serval/design"
	"serval/locales"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	monitorTabProcs = iota
	monitorTabPorts
	monitorTabServices
)

type killProcRequest struct {
	pid    int
	cmd    string
	signal string // "TERM" or "KILL"
}

type monitorDetailState struct {
	open      *ui.Signal[bool]
	tab       *ui.Signal[int]
	filter    *ui.Signal[string]
	loading   *ui.Signal[bool]
	err       *ui.Signal[string]
	procs     *ui.Signal[[]engine.ProcessInfo]
	ports     *ui.Signal[[]engine.ListenPort]
	services  *ui.Signal[[]engine.ServiceUnit]
	logUnit   *ui.Signal[string]
	logText   *ui.Signal[string]
	killAsk   *ui.Signal[*killProcRequest]
	orders    [3]*ui.Signal[tableSort]
	limited   *ui.Signal[bool]
	targetTab *tab
	gen       int
}

func (m *monitorDetailState) init() {
	if m.open != nil {
		return
	}
	m.limited = ui.NewSignal(false)
	m.orders = [3]*ui.Signal[tableSort]{ui.NewSignal(tableSort{2, true}), ui.NewSignal(tableSort{0, false}), ui.NewSignal(tableSort{column: -1})}
	m.open = ui.NewSignal(false)
	m.tab = ui.NewSignal(monitorTabProcs)
	m.filter = ui.NewSignal("")
	m.loading = ui.NewSignal(false)
	m.err = ui.NewSignal("")
	m.procs = ui.NewSignalFunc[[]engine.ProcessInfo](nil, nil)
	m.ports = ui.NewSignalFunc[[]engine.ListenPort](nil, nil)
	m.services = ui.NewSignalFunc[[]engine.ServiceUnit](nil, nil)
	m.logUnit = ui.NewSignal("")
	m.logText = ui.NewSignal("")
	m.killAsk = ui.NewSignalFunc[*killProcRequest](nil, func(a, b *killProcRequest) bool { return a == b })
}

func (m *monitorDetailState) reset() {
	m.init()
	m.gen++
	m.open.Set(false)
	m.filter.Set("")
	m.loading.Set(false)
	m.err.Set("")
	m.procs.Set(nil)
	m.ports.Set(nil)
	m.services.Set(nil)
	m.logUnit.Set("")
	m.logText.Set("")
	m.killAsk.Set(nil)
	m.targetTab = nil
}

func (a *app) openMonitorDetail(t *tab) {
	if t == nil || t.local || t.client == nil {
		return
	}
	m := &a.monitorDetail
	m.init()
	m.reset()
	m.targetTab = t
	m.tab.Set(monitorTabProcs)
	m.filter.Set("")
	m.logUnit.Set("")
	m.logText.Set("")
	m.err.Set("")
	m.killAsk.Set(nil)
	m.open.Set(true)
	a.refreshMonitorDetail()
}

func (a *app) refreshMonitorDetail() {
	m := &a.monitorDetail
	t := m.targetTab
	if t == nil || t.local || t.client == nil || !slices.Contains(a.tabs, t) {
		return
	}
	m.gen++
	gen := m.gen
	curTab := m.tab.Peek()
	m.limited.Set(false)
	m.loading.Set(true)
	m.err.Set("")
	client := t.client
	var cmd string
	switch curTab {
	case monitorTabPorts:
		cmd = engine.ListenPortsProbeCommand
	case monitorTabServices:
		cmd = engine.SystemdUnitsProbeCommand
	default:
		cmd = engine.ProcessProbeCommand
	}
	vctx := a.vaultContext()
	go func() {
		ctx, cancel := context.WithTimeout(vctx, 10*time.Second)
		res, err := client.ExecContext(ctx, cmd, 512<<10)
		cancel()
		a.post(func() {
			if gen != m.gen || vctx.Err() != nil || !a.vaultOpen() || t.client != client || !m.open.Peek() || !slices.Contains(a.tabs, t) {
				return
			}
			m.loading.Set(false)
			m.limited.Set(res.Truncated)
			if res.Truncated {
				res.Stdout = res.Stdout[:strings.LastIndexByte(res.Stdout, '\n')+1]
			}
			if err != nil || res.ExitCode != 0 {
				if curTab == monitorTabServices && strings.TrimSpace(res.Stdout) == "" {
					m.services.Set(nil)
					m.err.Set(locales.MonitorDetailNoSystemd())
					return
				}
				if err != nil {
					m.err.Set(friendlySSHConnectReason(err))
				} else {
					m.err.Set(locales.MonitorProbeFailed())
				}
				return
			}
			switch curTab {
			case monitorTabPorts:
				m.ports.Set(engine.ParseListenPorts(res.Stdout))
			case monitorTabServices:
				units := engine.ParseSystemdUnits(res.Stdout)
				m.services.Set(units)
				if len(units) == 0 {
					m.err.Set(locales.MonitorDetailNoSystemd())
				}
			default:
				m.procs.Set(engine.ParseProcessList(res.Stdout))
			}
		})
	}()
}

func (a *app) killRemoteProcess(req killProcRequest) {
	m := &a.monitorDetail
	t := m.targetTab
	if t == nil || t.client == nil || req.pid <= 1 || !slices.Contains(a.tabs, t) {
		return
	}
	if a.isPaneReadOnly(t.focus) {
		a.notifyReadOnlyBlocked(t.focus)
		return
	}
	sig := "TERM"
	if req.signal == "KILL" {
		sig = "KILL"
	}
	cmd := fmt.Sprintf("kill -%s -- %d", sig, req.pid)
	client := t.client
	vctx := a.vaultContext()
	go func() {
		ctx, cancel := context.WithTimeout(vctx, 8*time.Second)
		res, err := client.ExecContext(ctx, cmd, 8<<10)
		cancel()
		a.post(func() {
			if vctx.Err() != nil || !a.vaultOpen() || !slices.Contains(a.tabs, t) || t.client != client {
				return
			}
			if err != nil || res.ExitCode != 0 {
				desc := strings.TrimSpace(res.Stderr)
				if desc == "" && err != nil {
					desc = friendlySSHConnectReason(err)
				}
				a.toast(ui.Toast{Title: locales.MonitorDetailKillFailed(), Description: desc, Type: "error"})
				return
			}
			a.toast(ui.Toast{Title: locales.MonitorDetailKilled(req.pid)})
			if m.open.Peek() && m.tab.Peek() == monitorTabProcs {
				a.refreshMonitorDetail()
			}
		})
	}()
}

func (a *app) openServiceJournal(unit string) {
	m := &a.monitorDetail
	t := m.targetTab
	if t == nil || t.client == nil {
		return
	}
	cmd, err := engine.BuildJournalCommand(unit, 80)
	if err != nil {
		m.err.Set(err.Error())
		return
	}
	m.gen++
	gen := m.gen
	m.logUnit.Set(unit)
	m.logText.Set("")
	m.limited.Set(false)
	m.loading.Set(true)
	m.err.Set("")
	client := t.client
	vctx := a.vaultContext()
	go func() {
		ctx, cancel := context.WithTimeout(vctx, 10*time.Second)
		res, err := client.ExecContext(ctx, cmd, 128<<10)
		cancel()
		a.post(func() {
			if gen != m.gen || vctx.Err() != nil || !a.vaultOpen() || t.client != client || !m.open.Peek() || !slices.Contains(a.tabs, t) {
				return
			}
			m.loading.Set(false)
			m.limited.Set(res.Truncated)
			if err != nil || res.ExitCode != 0 {
				if err != nil {
					m.err.Set(friendlySSHConnectReason(err))
				} else {
					m.err.Set(locales.MonitorProbeFailed())
				}
				return
			}
			text := strings.TrimSpace(res.Stdout)
			if text == "" {
				text = locales.MonitorDetailNoLogs()
			}
			m.logText.Set(text)
		})
	}()
}

func (a *app) createQuickLocalForward(t *tab, lp engine.ListenPort) {
	if t == nil || t.local || t.client == nil || lp.Port < 1 || lp.Port > 65535 {
		return
	}
	targetAddr := forwardTarget(lp)
	// 同一主机的不同地址可能监听同一端口，不能复用其他地址或其他会话的转发。
	if _, _, active := a.findActiveLocalForward(t, lp); active {
		return
	}
	for _, f := range a.forwards {
		if f.Kind == hosts.ForwardLocal && f.TargetPort == lp.Port && f.TargetHost == targetAddr && (f.HostID == t.host.ID || f.HostID == "") && a.tunnels[f.ID] == nil {
			a.startOn(f, t)
			if errMsg := a.forwardErr[f.ID]; errMsg != "" {
				a.toast(ui.Toast{Title: locales.ForwardStartFailed(), Description: errMsg, Type: "error"})
				return
			}
			a.toast(ui.Toast{Title: locales.MonitorDetailForwardReady(f.BindPort)})
			return
		}
	}
	name := fmt.Sprintf("%s:%d", tabLabel(t), lp.Port)
	if lp.Process != "" {
		name = fmt.Sprintf("%s (%d)", lp.Process, lp.Port)
	}
	bindPort := pickQuickBindPort(lp.Port, a.forwards)
	f := hosts.Forward{
		ID:         vault.NewID(),
		Name:       name,
		Kind:       hosts.ForwardLocal,
		HostID:     t.host.ID,
		BindHost:   "127.0.0.1",
		BindPort:   bindPort,
		TargetHost: targetAddr,
		TargetPort: lp.Port,
	}
	if err := a.apply(forwardChange(f)); err != nil {
		a.toast(ui.Toast{Title: locales.ForwardSaveFailed(), Type: "error"})
		return
	}
	a.startOn(f, t)
	if errMsg := a.forwardErr[f.ID]; errMsg != "" {
		a.toast(ui.Toast{Title: locales.ForwardStartFailed(), Description: errMsg, Type: "error"})
		return
	}
	a.toast(ui.Toast{Title: locales.MonitorDetailForwardReady(f.BindPort)})
}

func pickQuickBindPort(remotePort int, existing []hosts.Forward) int {
	candidate := remotePort
	if candidate < 1024 {
		candidate = 10000 + remotePort
	}
	used := false
	for _, f := range existing {
		if f.Kind == hosts.ForwardLocal && f.BindPort == candidate {
			used = true
			break
		}
	}
	if !used {
		if ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", candidate)); err == nil {
			_ = ln.Close()
			return candidate
		}
	}
	if ln, err := net.Listen("tcp", "127.0.0.1:0"); err == nil {
		port := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		return port
	}
	return candidate
}

func forwardTarget(lp engine.ListenPort) string {
	switch lp.LocalAddr {
	case "", "0.0.0.0", "::", "*":
		return "127.0.0.1"
	}
	return lp.LocalAddr
}

func (a *app) findActiveLocalForward(t *tab, lp engine.ListenPort) (hosts.Forward, *liveTunnel, bool) {
	for _, f := range a.forwards {
		if f.Kind == hosts.ForwardLocal && t != nil && f.TargetPort == lp.Port && f.TargetHost == forwardTarget(lp) && (f.HostID == "" || f.HostID == t.host.ID) {
			if live := a.tunnels[f.ID]; live != nil && live.tabID == t.id {
				return f, live, true
			}
		}
	}
	return hosts.Forward{}, nil, false
}

func (a *app) monitorDetailDialog() {
	c := ui.Current()
	m := &a.monitorDetail
	m.init()
	winSize := c.Size()
	a.sheet(m.open, 820, 20, m.reset, func() {
		ui.Column().Style(style.Gap(12), style.Height(func() float32 {
			return max(min(winSize.Get().Height-100, 560), 260)
		})).Children(func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Icon(design.Icon("activity")).Style(style.FontSize(16), style.TextColor(style.Palette.Accent))
				ui.Text(func() string {
					if m.targetTab != nil {
						return locales.MonitorDetailTitleNamed(tabLabel(m.targetTab))
					}
					return locales.MonitorDetailTitle()
				}).Style(style.FontWeight(600), style.FontSize(design.TextHeading), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
				if t := m.targetTab; t != nil {
					ui.Show(func() bool { return t.containerBadge.Get() != "" }, func() {
						design.Button(t.containerBadge).Key("monitorDetailContainers").Tooltip(locales.ContainerCountHint()).Style(style.Height(24), style.Padding(0, 9), style.NoShrink(true)).OnClick(func() { m.reset(); a.openContainers(t) })
					})
				}
				iconButton("refresh-cw", locales.ViewRefresh(), func() {
					if u := m.logUnit.Peek(); u != "" && m.tab.Peek() == monitorTabServices {
						a.openServiceJournal(u)
						return
					}
					a.refreshMonitorDetail()
				})
				iconButton("x", locales.Done(), m.reset)
			})
			configChoice(m.tab, locales.MonitorTabProcesses(), locales.MonitorTabPorts(), locales.MonitorTabServices()).
				Key("monitorDetailTab").
				OnChange(func() {
					m.logUnit.Set("")
					m.logText.Set("")
					m.filter.Set("")
					a.refreshMonitorDetail()
				})
			ui.Show(func() bool { return m.logUnit.Get() == "" }, func() {
				ui.TextInput(m.filter).Search().Placeholder(locales.MonitorDetailFilterPlaceholder()).Key("monitorDetailFilter")
			})
			ui.Show(m.loading, func() {
				ui.Text(locales.PropsLoading()).Style(style.TextColor(style.Palette.TextMuted), style.FontSize(design.TextSmall))
			})
			ui.Show(func() bool { return m.err.Get() != "" }, func() {
				ui.Text(m.err).Style(style.TextColor(design.ColorDanger), style.FontSize(design.TextSmall))
			})
			ui.Show(m.limited, func() {
				ui.Text(locales.TableLimit()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
			})
			ui.DynamicOn(m.tab.Get, func(tabIdx int) {
				switch tabIdx {
				case monitorTabPorts:
					a.monitorPortsList()
				case monitorTabServices:
					a.monitorServicesList(c)
				default:
					a.monitorProcsList()
				}
			})
		})
	})

	// 终止进程二次确认弹窗（默认按钮放“取消”）。
	ui.DynamicOn(m.killAsk.Get, func(req *killProcRequest) {
		if req == nil {
			return
		}
		item := *req
		open := ui.NewSignal(true)
		handled := false
		ui.Watch(open.Get, func(cur, prev bool) {
			if prev && !cur && !handled && m.killAsk.Peek() == req {
				m.killAsk.Set(nil)
			}
		})
		body := locales.MonitorDetailKillBody(item.signal, item.cmd)
		if m.targetTab != nil && m.targetTab.host.Production {
			body = locales.MonitorDetailKillProdWarn() + "\n" + body
		}
		ui.AlertDialog(open, locales.MonitorDetailKillTitle(item.pid), body,
			ui.AlertButton{
				Label:       locales.MonitorDetailKillConfirm(item.signal),
				Destructive: true,
				OnClick: func() {
					handled = true
					m.killAsk.Set(nil)
					a.killRemoteProcess(item)
				},
			},
			ui.AlertButton{
				Label: locales.Cancel(),
				OnClick: func() {
					handled = true
					m.killAsk.Set(nil)
				},
			},
		)
	})
}

func (a *app) monitorProcsList() {
	m := &a.monitorDetail
	snapshotTable("monitorDetail", m.orders[monitorTabProcs], []snapshotColumn[engine.ProcessInfo]{
		{"PID", 66, byValue(func(v engine.ProcessInfo) int { return v.PID })},
		{locales.TableUser(), 86, byText(func(v engine.ProcessInfo) string { return v.User })},
		{"CPU", 62, byValue(func(v engine.ProcessInfo) float32 { return v.CPUPct })},
		{locales.TableMemory(), 62, byValue(func(v engine.ProcessInfo) float32 { return v.MemPct })},
		{locales.TableCommand(), 0, byText(func(v engine.ProcessInfo) string { return v.Command })},
	}, 112, 36, m.procs, m.filter, func(q string, v engine.ProcessInfo) bool {
		return snapshotMatches(q, v.User, v.Command, strconv.Itoa(v.PID))
	}, m.loading, m.err, func(proc engine.ProcessInfo) {
		ui.Row().Key(fmt.Sprintf("proc:%d", proc.PID)).
			Style(style.Padding(6, 8), style.Gap(8), style.Align(style.Center), style.Radius(design.RadiusRow-2), design.Hover, hoverBgAttr).
			Children(func() {
				ui.Textf("%d", proc.PID).Style(cellWidth(66), style.NoShrink(true), style.FontFeatures("tnum"), style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
				ui.Text(proc.User).Tooltip(proc.User).Style(cellWidth(86), style.NoShrink(true), style.SingleLine(true), style.Ellipsis("…"), style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
				ui.Textf("%.1f%%", proc.CPUPct).Style(cellWidth(62), style.NoShrink(true), style.FontFeatures("tnum"), style.FontSize(design.TextSmall))
				ui.Textf("%.1f%%", proc.MemPct).Style(cellWidth(62), style.NoShrink(true), style.FontFeatures("tnum"), style.FontSize(design.TextSmall))
				ui.Text(proc.Command).Tooltip(proc.Command).Style(cellWidth(0), style.SingleLine(true), style.Ellipsis("…"), style.Font(design.FontTerminal), style.FontSize(design.TextSmall-0.5))
				ui.Row().Style(cellWidth(112), style.Gap(6), style.Justify(style.End)).Children(func() {
					if proc.PID > 1 {
						design.Button(locales.MonitorDetailTermBtn()).Key(fmt.Sprintf("procTerm:%d", proc.PID)).Style(style.Height(22), style.Padding(0, 6), style.NoShrink(true)).OnClick(func() {
							req := killProcRequest{pid: proc.PID, cmd: proc.Command, signal: "TERM"}
							m.killAsk.Set(&req)
						})
						design.Button(locales.MonitorDetailKillBtn()).Key(fmt.Sprintf("procKill:%d", proc.PID)).Style(style.Height(22), style.Padding(0, 6), style.NoShrink(true)).OnClick(func() {
							req := killProcRequest{pid: proc.PID, cmd: proc.Command, signal: "KILL"}
							m.killAsk.Set(&req)
						})
					}
				})
			})
	})
}

func (a *app) monitorPortsList() {
	m := &a.monitorDetail
	snapshotTable("monitorDetail", m.orders[monitorTabPorts], []snapshotColumn[engine.ListenPort]{
		{locales.TablePort(), 76, byValue(func(v engine.ListenPort) int { return v.Port })},
		{locales.TableAddress(), 174, byText(func(v engine.ListenPort) string { return v.DisplayAddress() })},
		{locales.TableProcess(), 0, byText(func(v engine.ListenPort) string { return v.Process })},
		{"PID", 82, byValue(func(v engine.ListenPort) int { return v.PID })},
	}, 138, 36, m.ports, m.filter, func(q string, v engine.ListenPort) bool {
		return snapshotMatches(q, v.Process, v.DisplayAddress(), strconv.Itoa(v.Port), strconv.Itoa(v.PID))
	}, m.loading, m.err, func(lp engine.ListenPort) {
		ui.Row().Key(fmt.Sprintf("port:%s:%d", lp.DisplayAddress(), lp.Port)).
			Style(style.Padding(6, 8), style.Gap(8), style.Align(style.Center), style.Radius(design.RadiusRow-2), design.Hover, hoverBgAttr).
			Children(func() {
				ui.Row().Style(cellWidth(76)).Children(func() { chip(fmt.Sprintf(":%d", lp.Port), style.Palette.Accent, design.ColorAccentSoft) })
				ui.Text(lp.DisplayAddress()).Tooltip(lp.DisplayAddress()).Style(cellWidth(174), style.SingleLine(true), style.Ellipsis("…"), style.NoShrink(true), style.Font(design.FontTerminal), style.FontSize(design.TextSmall))
				procLabel := lp.Process
				if procLabel == "" {
					procLabel = "—"

				}
				ui.Text(procLabel).Tooltip(procLabel).Style(cellWidth(0), style.SingleLine(true), style.Ellipsis("…"), style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
				pid := "—"
				if lp.PID > 0 {
					pid = strconv.Itoa(lp.PID)
				}
				ui.Text(pid).Style(cellWidth(82), style.FontSize(design.TextSmall), style.FontFeatures("tnum"))
				ui.Row().Style(cellWidth(138), style.Justify(style.End)).Children(func() {
					ui.Show(func() bool {
						_ = a.forwardRev.Get()
						_, _, ok := a.findActiveLocalForward(m.targetTab, lp)
						return ok
					}, func() {
						design.Button(locales.ForwardOpenBrowser()).Key(fmt.Sprintf("portOpen:%s:%d", lp.DisplayAddress(), lp.Port)).Style(style.Height(22), style.Padding(0, 8), style.NoShrink(true)).OnClick(func() {
							if f, _, ok := a.findActiveLocalForward(m.targetTab, lp); ok {
								a.openForwardInBrowser(f)
							}
						})
					}, func() {
						design.Button(locales.MonitorDetailForwardBtn()).Key(fmt.Sprintf("portForward:%s:%d", lp.DisplayAddress(), lp.Port)).Style(style.Height(22), style.Padding(0, 8), style.NoShrink(true)).OnClick(func() {
							a.createQuickLocalForward(m.targetTab, lp)
						})
					})
				})
			})
	})
}

func (a *app) monitorServicesList(c *ui.Context) {
	m := &a.monitorDetail
	ui.Show(func() bool { return m.logUnit.Get() != "" }, func() {
		ui.ScrollView().Key("monitorDetailScroll").Style(style.Grow(1), style.MinHeight(120)).Children(func() {
			ui.Column().Style(style.Gap(8)).Children(func() {
				ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
					design.Button(locales.Back()).Key("svcLogBack").Style(style.Height(24), style.Padding(0, 8)).OnClick(func() {
						m.gen++
						m.limited.Set(false)
						m.loading.Set(false)
						m.err.Set("")
						m.logUnit.Set("")
						m.logText.Set("")
					})
					ui.Text(m.logUnit).Style(style.FontWeight(600), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
					design.Button(locales.AiCopyShort()).Key("svcLogCopy").Style(style.Height(24), style.Padding(0, 8)).OnClick(func() {
						c.WriteClipboard(m.logText.Peek())
						a.toast(ui.Toast{Title: locales.AppCopied()})
					})
				})
				ui.Text(m.logText).Key("svcLogBody").Style(style.Font(design.FontTerminal), style.FontSize(design.TextSmall-0.5), style.Padding(10), style.Radius(design.RadiusRow), style.Background(design.ColorChip)).Selectable()
			})
		})
	}, func() {
		snapshotTable("monitorDetail", m.orders[monitorTabServices], []snapshotColumn[engine.ServiceUnit]{
			{locales.TableService(), 215, byText(func(v engine.ServiceUnit) string { return v.Name })},
			{locales.TableStatus(), 108, byText(func(v engine.ServiceUnit) string { return v.Sub })},
			{locales.TableDescription(), 0, byText(func(v engine.ServiceUnit) string { return v.Description })},
		}, 110, 36, m.services, m.filter, func(q string, v engine.ServiceUnit) bool {
			return snapshotMatches(q, v.Name, v.Description, v.Active, v.Sub, v.Load)
		}, m.loading, m.err, func(u engine.ServiceUnit) {
			dotColor := design.ColorTextFaint
			switch u.Active {
			case "active":
				dotColor = design.ColorLive
			case "failed":
				dotColor = design.ColorDanger
			}
			ui.Row().Key("svc:"+u.Name).
				Style(style.Padding(6, 8), style.Gap(8), style.Align(style.Center), style.Radius(design.RadiusRow-2), design.Hover, hoverBgAttr).
				Children(func() {
					ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(dotColor), style.NoShrink(true))
					ui.Text(u.Name).Tooltip(u.Name).Style(cellWidth(201), style.NoShrink(true), style.SingleLine(true), style.Ellipsis("…"), style.FontWeight(500), style.FontSize(design.TextSmall))
					ui.Text(u.Sub).Tooltip(u.Active+" · "+u.Sub).Style(cellWidth(108), style.SingleLine(true), style.Ellipsis("…"), style.NoShrink(true), style.FontSize(design.TextSmall-0.5), style.TextColor(style.Palette.TextMuted))
					ui.Text(u.Description).Tooltip(u.Description).Style(cellWidth(0), style.SingleLine(true), style.Ellipsis("…"), style.FontSize(design.TextSmall-0.5), style.TextColor(style.Palette.TextMuted))
					ui.Row().Style(cellWidth(110), style.Justify(style.End)).Children(func() {
						design.Button(locales.MonitorDetailLogsBtn()).Key("svcLog:"+u.Name).Style(style.Height(22), style.Padding(0, 8), style.NoShrink(true)).OnClick(func() {
							a.openServiceJournal(u.Name)
						})
					})
				})
		})
	})
}

// 断开或替换连接时，不让旧快照上的操作落到新会话。
func (a *app) closeInspectionPanels(t *tab) {
	if a.monitorDetail.targetTab == t {
		a.monitorDetail.reset()
	}
	if a.containers.targetTab == t {
		a.containers.reset()
	}
}
