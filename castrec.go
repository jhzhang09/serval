package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"serval/core/cast"
	"serval/locales"

	"github.com/egoist/mygo/ui"
)

func (a *app) defaultCastFileName(t *tab) string {
	base := "session"
	if t != nil {
		base = sanitizeFileStem(tabLabel(t))
	}
	if base == "" {
		base = "session"
	}
	return fmt.Sprintf("%s-%s.cast", base, a.now().Format("20060102-150405"))
}

func sanitizeFileStem(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

func (a *app) togglePaneRecording(t *tab, p *pane) {
	if t == nil || p == nil {
		return
	}
	if p.castRec.Load() != nil {
		a.stopPaneRecording(p, true)
		return
	}
	if t.local || p.zconn == nil {
		a.toast(ui.Toast{Title: locales.CastRemoteOnly()})
		return
	}
	if a.chooseCastSavePath == nil {
		return
	}
	defaultName := a.defaultCastFileName(t)
	go func() {
		chosen, err := a.chooseCastSavePath(defaultName)
		a.post(func() {
			if err != nil || strings.TrimSpace(chosen) == "" || !slices.Contains(a.tabs, t) || !t.root.contains(p) || p.ended {
				return
			}
			a.startPaneRecordingAt(t, p, chosen)
		})
	}()
}

func (a *app) startPaneRecordingAt(t *tab, p *pane, path string) error {
	if p == nil || p.term == nil || p.zconn == nil {
		return nil
	}
	a.stopPaneRecording(p, false)
	cols, rows := p.term.Size()
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	title := tabLabel(t)
	rec, err := cast.NewRecorder(path, cols, rows, title, a.nowFn)
	if err != nil {
		a.toast(ui.Toast{Title: locales.CastStartFailed(), Description: err.Error(), Type: "error"})
		return err
	}
	p.initSignals()
	p.recordPath = path
	p.castRec.Store(rec)
	p.recording.Set(true)
	a.toast(ui.Toast{Title: locales.CastStarted(filepath.Base(path))})
	return nil
}

func (a *app) stopPaneRecording(p *pane, notify bool) {
	if p == nil {
		return
	}
	rec := p.castRec.Swap(nil)
	path := p.recordPath
	p.recordPath = ""
	if p.recording != nil {
		p.recording.Set(false)
	}
	if rec == nil {
		return
	}
	_ = rec.Close()
	if notify {
		a.toast(ui.Toast{Title: locales.CastStopped(filepath.Base(path))})
	}
}

func (a *app) stopAllRecordings() {
	for _, t := range a.tabs {
		if t.root != nil {
			t.root.each(func(p *pane) {
				a.stopPaneRecording(p, false)
			})
		}
	}
}

func formatCastDuration(sec float64) string {
	if sec < 0 {
		sec = 0
	}
	d := time.Duration(sec * float64(time.Second)).Round(time.Second)
	total := int(d / time.Second)
	m := total / 60
	s := total % 60
	return fmt.Sprintf("%02d:%02d", m, s)
}
