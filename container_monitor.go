package main

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"serval/core/engine"
	"serval/design"
	"serval/locales"
)

func containerSummary(rt string, items []engine.ContainerInfo) string {
	if len(items) == 0 {
		return ""
	}
	running := 0
	for _, v := range items {
		if v.State == "running" {
			running++
		}
	}
	name := "Docker"
	if rt == "podman" {
		name = "Podman"
	}
	return fmt.Sprintf("%s %d/%d", name, running, len(items))
}

// 建立连接时探测一次。监控开启后复用采样节奏，最多每分钟再探测一次。
func (a *app) discoverContainers(ctx context.Context, t *tab) {
	if t.client == nil || t.local || t.containerExec != "" || a.now().Before(t.containerNext) {
		return
	}
	t.containerNext = a.now().Add(time.Minute)
	t.containerSeq++
	seq, client := t.containerSeq, t.client
	go func() {
		probe, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		res, err := client.ExecContext(probe, engine.ContainerProbeCommand, 128<<10)
		if ctx.Err() != nil {
			return
		}
		label := ""
		if err == nil && res.ExitCode == 0 && !res.Truncated {
			if rt, items, e := engine.ParseContainerList(res.Stdout); e == nil {
				label = containerSummary(rt, items)
			}
		}
		a.post(func() {
			if ctx.Err() == nil && t.containerSeq == seq && t.client == client && slices.Contains(a.tabs, t) {
				t.containerBadge.Set(label)
			}
		})
	}()
}

func (a *app) containerShortcut(t *tab, p *pane, tiny func() bool) {
	ui.Show(func() bool {
		return t.containerBadge.Get() != "" && !p.endedSig.Get() && !t.reconnectingSig.Get() && !tiny()
	}, func() {
		ui.ButtonBase().Key(fmt.Sprintf("paneContainers:%d", p.id)).Label(t.containerBadge).Tooltip(locales.ContainerCountHint()).
			Style(style.Height(21), style.Padding(0, 7), style.Radius(design.RadiusChip), style.Background(design.ColorAccentSoft), style.NoShrink(true), style.Align(style.Center), design.Hover, hoverBgAttr).
			OnClick(func() { t.setFocus(p); a.openContainers(t) }).
			Children(func() {
				ui.Text(t.containerBadge).Style(style.TextColor(style.Palette.Accent), style.FontWeight(600), style.FontSize(design.TextSmall), style.FontFeatures("tnum"))
			})
	})
}

type containerAction struct {
	item      engine.ContainerInfo
	op, label string
}

func (a *app) containerMenu(c *ui.Context, item engine.ContainerInfo) {
	s := &a.containers
	ui.ButtonBase().Key("containerMore:"+item.ID).Label(locales.MoreActions()+" "+item.Name).Tooltip(locales.MoreActions()).
		Style(style.Width(24), style.Height(24), style.Radius(6), style.Align(style.Center), style.Justify(style.Center), design.Hover, hoverBgAttr).
		PopoverMenuButton(func(m *ui.Menu) {
			m.Item(locales.ContainerCopyID()).OnClick(func() { c.WriteClipboard(item.ID); a.toast(ui.Toast{Title: locales.AppCopied()}) })
			add := func(op, label string) {
				m.Item(label).Disabled(s.loading.Peek()).OnClick(func() {
					if t := s.targetTab; t != nil && a.isPaneReadOnly(t.focus) {
						a.notifyReadOnlyBlocked(t.focus)
						return
					}
					s.ask.Set(&containerAction{item, op, label})
				})
			}
			switch item.State {
			case "running":
				m.Separator()
				add("restart", locales.ContainerRestart())
				add("stop", locales.ContainerStop())
			case "created", "exited", "stopped", "configured":
				m.Separator()
				add("start", locales.ContainerStart())
			}
		}, menuButtonOptions()).Children(func() {
		ui.Icon(design.Icon("ellipsis")).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted))
	})
}

func (a *app) containerConfirm() {
	s := &a.containers
	ui.DynamicOn(s.ask.Get, func(req *containerAction) {
		t := s.targetTab
		if req == nil || t == nil {
			return
		}
		client := t.client
		open := ui.NewSignal(true)
		ui.Watch(open.Get, func(cur, prev bool) {
			if !cur && s.ask.Peek() == req {
				s.ask.Set(nil)
			}
		})
		msg := tabLabel(t) + " · " + req.item.Name + " (" + req.item.ID + ")\n" + locales.ContainerActionWarn()
		if t.host.Production {
			msg = locales.MonitorDetailKillProdWarn() + "\n" + msg
		}
		ui.AlertDialog(open, req.label+" "+req.item.Name, msg, ui.AlertButton{Label: req.label, Destructive: true, OnClick: func() {
			s.ask.Set(nil)
			if s.targetTab == t && t.client == client {
				a.runContainerAction(*req)
			}
		}}, ui.AlertButton{Label: locales.Cancel(), OnClick: func() { s.ask.Set(nil) }})
	})
}

func (a *app) runContainerAction(req containerAction) {
	s := &a.containers
	t := s.targetTab
	if !s.open.Peek() || s.loading.Peek() || t == nil || t.client == nil || t.client != s.client || !slices.Contains(a.tabs, t) || !slices.Contains(s.items.Peek(), req.item) {
		return
	}
	if a.isPaneReadOnly(t.focus) {
		a.notifyReadOnlyBlocked(t.focus)
		return
	}
	cmd, err := engine.BuildContainerActionCommand(req.item.Runtime, req.item.ID, req.op)
	if err != nil {
		s.err.Set(locales.ContainerActionFail())
		return
	}
	s.gen++
	gen, client := s.gen, t.client
	s.loading.Set(true)
	s.err.Set("")
	ctx, cancel := context.WithTimeout(a.vaultContext(), 30*time.Second)
	go func() {
		defer cancel()
		res, err := client.ExecContext(ctx, cmd, 4096)
		a.post(func() {
			if t.client != client || !slices.Contains(a.tabs, t) {
				return
			}
			if s.gen != gen || !s.open.Peek() {
				t.containerNext = time.Time{}
				a.discoverContainers(a.vaultContext(), t)
				return
			}
			s.loading.Set(false)
			if err != nil || res.ExitCode != 0 {
				s.err.Set(locales.ContainerActionFail())
				return
			}
			a.refreshContainers()
		})
	}()
}
