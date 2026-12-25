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
	targetTab *tab
	gen       int
}

func (m *monitorDetailState) init() {
	if m.open != nil {
		return
	}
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
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		res, err := client.ExecContext(ctx, cmd, 128<<10)
		cancel()
		a.post(func() {
			if gen != m.gen || !m.open.Peek() || !slices.Contains(a.tabs, t) {
				return
			}
			m.loading.Set(false)
			if err != nil {
				if curTab == monitorTabServices && strings.TrimSpace(res.Stdout) == "" {
					m.services.Set(nil)
					m.err.Set(locales.MonitorDetailNoSystemd())
					return
				}
				m.err.Set(friendlySSHConnectReason(err))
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
	if t == nil || t.client == nil || req.pid <= 1 {
		return
	}
	sig := "TERM"
	if req.signal == "KILL" {
		sig = "KILL"
	}
	cmd := fmt.Sprintf("kill -%s -- %d", sig, req.pid)
	client := t.client
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		res, err := client.ExecContext(ctx, cmd, 8<<10)
		cancel()
		a.post(func() {
			if !slices.Contains(a.tabs, t) {
				return
			}
			if err != nil {
				desc := strings.TrimSpace(res.Stderr)
				if desc == "" {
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
	m.loading.Set(true)
	m.err.Set("")
	client := t.client
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		res, err := client.ExecContext(ctx, cmd, 128<<10)
		cancel()
		a.post(func() {
			if gen != m.gen || !m.open.Peek() || !slices.Contains(a.tabs, t) {
				return
			}
			m.loading.Set(false)
			if err != nil && strings.TrimSpace(res.Stdout) == "" {
				m.err.Set(friendlySSHConnectReason(err))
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
	// 已有相同主机与目标端口的本地转发则直接启动或提示打开浏览器。
	for _, f := range a.forwards {
		if f.Kind == hosts.ForwardLocal && f.TargetPort == lp.Port && (f.HostID == t.host.ID || f.HostID == "") {
			if _, running := a.tunnels[f.ID]; !running {
				a.startOn(f, t)
				if errMsg := a.forwardErr[f.ID]; errMsg != "" {
					a.toast(ui.Toast{Title: locales.ForwardStartFailed(), Description: errMsg, Type: "error"})
					return
				}
			}
			a.toast(ui.Toast{Title: locales.MonitorDetailForwardReady(f.BindPort)})
			return
		}
	}
	targetAddr := lp.LocalAddr
	if targetAddr == "" || targetAddr == "0.0.0.0" || targetAddr == "::" || targetAddr == "*" {
		targetAddr = "127.0.0.1"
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

func (a *app) findActiveLocalForward(t *tab, port int) (hosts.Forward, *liveTunnel, bool) {
	for _, f := range a.forwards {
		if f.Kind == hosts.ForwardLocal && f.TargetPort == port && (f.HostID == "" || (t != nil && f.HostID == t.host.ID)) {
			if live := a.tunnels[f.ID]; live != nil {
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
	a.sheet(m.open, 740, 20, m.reset, func() {
		ui.Column().Style(style.Gap(12), style.MaxHeight(func() float32 {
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
			ui.ScrollView().Key("monitorDetailScroll").Style(style.Grow(1), style.MinHeight(160)).Children(func() {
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
	filtered := ui.NewMemoFunc(func() []engine.ProcessInfo {
		q := strings.ToLower(strings.TrimSpace(m.filter.Get()))
		var out []engine.ProcessInfo
		for _, pr := range m.procs.Get() {
			if q != "" && !strings.Contains(strings.ToLower(pr.Command), q) &&
				!strings.Contains(strings.ToLower(pr.User), q) &&
				!strings.Contains(strconv.Itoa(pr.PID), q) {
				continue
			}
			out = append(out, pr)
		}
		return out
	}, nil)
	ui.For(filtered, func(p engine.ProcessInfo) int { return p.PID }, func(proc engine.ProcessInfo) {
		ui.Row().Key(fmt.Sprintf("proc:%d", proc.PID)).
			Style(style.Padding(6, 8), style.Gap(8), style.Align(style.Center), style.Radius(design.RadiusRow-2), design.Hover, hoverBgAttr).
			Children(func() {
				ui.Textf("%d", proc.PID).Style(style.Width(54), style.NoShrink(true), style.FontFeatures("tnum"), style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
				ui.Text(proc.User).Style(style.Width(72), style.NoShrink(true), style.SingleLine(true), style.Ellipsis("…"), style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
				ui.Textf("%.1f%%", proc.CPUPct).Style(style.Width(50), style.NoShrink(true), style.FontFeatures("tnum"), style.FontSize(design.TextSmall))
				ui.Textf("%.1f%%", proc.MemPct).Style(style.Width(50), style.NoShrink(true), style.FontFeatures("tnum"), style.FontSize(design.TextSmall))
				ui.Text(proc.Command).Tooltip(proc.Command).Style(style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"), style.Font(design.FontTerminal), style.FontSize(design.TextSmall-0.5))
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
}

func (a *app) monitorPortsList() {
	m := &a.monitorDetail
	filtered := ui.NewMemoFunc(func() []engine.ListenPort {
		q := strings.ToLower(strings.TrimSpace(m.filter.Get()))
		var out []engine.ListenPort
		for _, lp := range m.ports.Get() {
			if q != "" && !strings.Contains(strconv.Itoa(lp.Port), q) &&
				!strings.Contains(strings.ToLower(lp.Process), q) &&
				!strings.Contains(strings.ToLower(lp.LocalAddr), q) {
				continue
			}
			out = append(out, lp)
		}
		return out
	}, nil)
	ui.For(filtered, func(lp engine.ListenPort) string { return fmt.Sprintf("%s:%d", lp.LocalAddr, lp.Port) }, func(lp engine.ListenPort) {
		ui.Row().Key(fmt.Sprintf("port:%s:%d", lp.LocalAddr, lp.Port)).
			Style(style.Padding(6, 8), style.Gap(10), style.Align(style.Center), style.Radius(design.RadiusRow-2), design.Hover, hoverBgAttr).
			Children(func() {
				chip(fmt.Sprintf(":%d", lp.Port), style.Palette.Accent, design.ColorAccentSoft)
				ui.Text(lp.LocalAddr).Style(style.Width(110), style.NoShrink(true), style.Font(design.FontTerminal), style.FontSize(design.TextSmall))
				procLabel := lp.Process
				if procLabel == "" {
					procLabel = "—"
				} else if lp.PID > 0 {
					procLabel = fmt.Sprintf("%s (PID %d)", lp.Process, lp.PID)
				}
				ui.Text(procLabel).Style(style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"), style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
				ui.Show(func() bool {
					_ = a.forwardRev.Get()
					_, _, ok := a.findActiveLocalForward(m.targetTab, lp.Port)
					return ok
				}, func() {
					design.Button(locales.ForwardOpenBrowser()).Key(fmt.Sprintf("portOpen:%s:%d", lp.LocalAddr, lp.Port)).Style(style.Height(22), style.Padding(0, 8), style.NoShrink(true)).OnClick(func() {
						if f, _, ok := a.findActiveLocalForward(m.targetTab, lp.Port); ok {
							a.openForwardInBrowser(f)
						}
					})
				}, func() {
					design.Button(locales.MonitorDetailForwardBtn()).Key(fmt.Sprintf("portForward:%s:%d", lp.LocalAddr, lp.Port)).Style(style.Height(22), style.Padding(0, 8), style.NoShrink(true)).OnClick(func() {
						a.createQuickLocalForward(m.targetTab, lp)
					})
				})
			})
	})
}

func (a *app) monitorServicesList(c *ui.Context) {
	m := &a.monitorDetail
	ui.Show(func() bool { return m.logUnit.Get() != "" }, func() {
		ui.Column().Style(style.Gap(8)).Children(func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				design.Button(locales.Back()).Key("svcLogBack").Style(style.Height(24), style.Padding(0, 8)).OnClick(func() {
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
	}, func() {
		filtered := ui.NewMemoFunc(func() []engine.ServiceUnit {
			q := strings.ToLower(strings.TrimSpace(m.filter.Get()))
			var out []engine.ServiceUnit
			for _, u := range m.services.Get() {
				if q != "" && !strings.Contains(strings.ToLower(u.Name), q) && !strings.Contains(strings.ToLower(u.Description), q) {
					continue
				}
				out = append(out, u)
			}
			return out
		}, nil)
		ui.For(filtered, func(u engine.ServiceUnit) string { return u.Name }, func(u engine.ServiceUnit) {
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
					ui.Text(u.Name).Style(style.Width(190), style.NoShrink(true), style.SingleLine(true), style.Ellipsis("…"), style.FontWeight(500), style.FontSize(design.TextSmall))
					ui.Text(u.Sub).Style(style.Width(64), style.NoShrink(true), style.FontSize(design.TextSmall-0.5), style.TextColor(style.Palette.TextMuted))
					ui.Text(u.Description).Style(style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"), style.FontSize(design.TextSmall-0.5), style.TextColor(style.Palette.TextMuted))
					design.Button(locales.MonitorDetailLogsBtn()).Key("svcLog:"+u.Name).Style(style.Height(22), style.Padding(0, 8), style.NoShrink(true)).OnClick(func() {
						a.openServiceJournal(u.Name)
					})
				})
		})
	})
}
