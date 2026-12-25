package main

import (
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

func (a *app) notifyReadOnlyBlocked(p *pane) {
	if p == nil {
		return
	}
	now := a.now()
	if !p.lastReadOnlyToast.IsZero() && now.Sub(p.lastReadOnlyToast) < readOnlyToastCooldown {
		return
	}
	p.lastReadOnlyToast = now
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
