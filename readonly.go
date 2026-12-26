package main

import (
	"serval/core/hosts"
	"serval/locales"
	"time"

	"github.com/egoist/mygo/ui"
)

const readOnlyToastCooldown = 1500 * time.Millisecond

func (p *pane) setReadOnly(on bool) {
	p.initSignals()
	p.readOnly.Set(on)
	if p.zconn != nil {
		p.zconn.readOnly.Store(on)
	}
}

func (a *app) isPaneReadOnly(p *pane) bool {
	return p != nil && p.readOnly != nil && p.readOnly.Peek()
}

func tabHasReadOnlyPane(t *tab) bool {
	if t == nil || t.root == nil {
		return false
	}
	locked := false
	t.root.each(func(p *pane) {
		if p != nil && p.readOnly != nil && p.readOnly.Peek() {
			locked = true
		}
	})
	return locked
}

func (a *app) isTabReadOnly(t *tab) bool {
	return tabHasReadOnlyPane(t)
}

func readOnlyPaneInTab(t *tab) *pane {
	if t == nil || t.root == nil {
		return nil
	}
	if t.focus != nil && t.focus.readOnly != nil && t.focus.readOnly.Peek() {
		return t.focus
	}
	var found *pane
	t.root.each(func(p *pane) {
		if found == nil && p != nil && p.readOnly != nil && p.readOnly.Peek() {
			found = p
		}
	})
	return found
}

// isHostReadOnly 报告该主机当前是否受只读锁约束：存在任意已打开的只读标签，
// 或尚无打开标签但主机/全局配置要求连接时默认只读锁定。
func (a *app) isHostReadOnly(h hosts.Host) bool {
	hasOpenTab := false
	for _, t := range a.tabs {
		if t != nil && !t.local && t.host.ID != "" && t.host.ID == h.ID {
			hasOpenTab = true
			if a.isTabReadOnly(t) {
				return true
			}
		}
	}
	if hasOpenTab {
		return false
	}
	return h.ReadOnlyOnConnect || (h.Production && a.settings.ProdReadOnlyOnConnect)
}

func (a *app) notifyReadOnlyBlocked(p *pane) {
	now := a.now()
	if p != nil {
		if !p.lastReadOnlyToast.IsZero() && now.Sub(p.lastReadOnlyToast) < readOnlyToastCooldown {
			return
		}
		p.lastReadOnlyToast = now
	} else {
		if !a.lastReadOnlyToast.IsZero() && now.Sub(a.lastReadOnlyToast) < readOnlyToastCooldown {
			return
		}
		a.lastReadOnlyToast = now
	}
	a.toast(ui.Toast{Title: locales.ReadOnlyBlockedToast(shortcutText("L"))})
}

func (a *app) togglePaneReadOnly(t *tab, p *pane) {
	if t == nil || p == nil {
		return
	}
	next := !a.isPaneReadOnly(p)
	p.setReadOnly(next)
	if next {
		a.removeBroadcast(p.id)
		a.toast(ui.Toast{Title: locales.ReadOnlyEnabledToast(shortcutText("L"))})
	} else {
		a.toast(ui.Toast{Title: locales.ReadOnlyDisabledToast()})
	}
}

// readOnlyAllowedKey 放行不会修改远端状态的安全只读按键（复制、全选、缩放、滚动）。
func readOnlyAllowedKey(mods ui.Modifiers, key ui.Key) bool {
	base := chromeShortcut()
	if mods == base {
		switch key {
		case ui.KeyC, ui.KeyA, ui.KeyEqual, ui.KeyMinus, ui.Key0, ui.KeyHome, ui.KeyEnd, ui.KeyPageUp, ui.KeyPageDown:
			return true
		}
	}
	if mods == ui.Ctrl && key == ui.KeyInsert {
		return true
	}
	if mods == ui.Shift && (key == ui.KeyPageUp || key == ui.KeyPageDown || key == ui.KeyHome || key == ui.KeyEnd) {
		return true
	}
	return false
}

func (a *app) saveProdReadOnlyOnConnect(on bool) {
	next := a.settings
	next.ProdReadOnlyOnConnect = on
	if err := a.saveSettings(next); err != nil {
		a.settingsPanel.err.Set(err.Error())
	}
}
