package main

import (
	"errors"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"serval/core/cast"
	"serval/core/hosts"
	"serval/design"
	"serval/locales"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type playbackConn struct {
	once   sync.Once
	closed chan struct{}
}

func newPlaybackConn() *playbackConn {
	return &playbackConn{closed: make(chan struct{})}
}

func (c *playbackConn) Read([]byte) (int, error) {
	<-c.closed
	return 0, io.EOF
}

func (c *playbackConn) Write(p []byte) (int, error) { return len(p), nil }
func (c *playbackConn) Resize(int, int) error       { return nil }

func (c *playbackConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

type castPlayState struct {
	open     *ui.Signal[bool]
	title    *ui.Signal[string]
	playing  *ui.Signal[bool]
	speedIdx *ui.Signal[int] // 0->1x, 1->2x, 2->4x
	posSec   *ui.Signal[float64]
	durSec   *ui.Signal[float64]
	err      *ui.Signal[string]
	termGen  *ui.Signal[int]

	rec     *cast.Recording
	nextIdx int
	conn    *playbackConn
	term    *terminal.Terminal
	timer   *time.Timer
	gen     int
	lastAt  time.Time
}

func (s *castPlayState) init() {
	if s.open != nil {
		return
	}
	s.open = ui.NewSignal(false)
	s.title = ui.NewSignal("")
	s.playing = ui.NewSignal(false)
	s.speedIdx = ui.NewSignal(0)
	s.posSec = ui.NewSignal(0.0)
	s.durSec = ui.NewSignal(0.0)
	s.err = ui.NewSignal("")
	s.termGen = ui.NewSignal(0)
}

func (s *castPlayState) speed() float64 {
	switch s.speedIdx.Peek() {
	case 1:
		return 2
	case 2:
		return 4
	default:
		return 1
	}
}

func (s *castPlayState) stopTimer() {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
}

func (s *castPlayState) reset() {
	s.init()
	s.gen++
	s.stopTimer()
	s.open.Set(false)
	s.playing.Set(false)
	s.title.Set("")
	s.posSec.Set(0)
	s.durSec.Set(0)
	s.err.Set("")
	s.rec = nil
	s.nextIdx = 0
	oldTerm, oldConn := s.term, s.conn
	s.term = nil
	s.conn = nil
	s.termGen.Update(func(n int) int { return n + 1 })
	if oldConn != nil {
		_ = oldConn.Close()
	}
	if oldTerm != nil {
		go oldTerm.Close()
	}
}

func (a *app) openCastPlaybackPicker() {
	if a.chooseCastOpenFile == nil {
		return
	}
	vctx := a.vaultContext()
	go func() {
		chosen, err := a.chooseCastOpenFile()
		if err != nil || strings.TrimSpace(chosen) == "" {
			return
		}
		rec, loadErr := cast.LoadFile(chosen, cast.DefaultMaxRecordingBytes)
		a.post(func() {
			if vctx.Err() != nil || !a.vaultOpen() {
				return
			}
			a.openLoadedCast(chosen, rec, loadErr)
		})
	}()
}

func (a *app) openCastFile(path string) {
	rec, err := cast.LoadFile(path, cast.DefaultMaxRecordingBytes)
	a.openLoadedCast(path, rec, err)
}

func (a *app) openLoadedCast(path string, rec *cast.Recording, err error) {
	s := &a.castPlay
	s.reset()
	if err != nil {
		if errors.Is(err, cast.ErrRecordingTooLarge) {
			s.err.Set(locales.CastFileTooLarge())
		} else {
			s.err.Set(locales.CastLoadFailed(err.Error()))
		}
		s.title.Set(filepath.Base(path))
		s.open.Set(true)
		return
	}
	if err := a.startCastPlayback(rec, filepath.Base(path)); err != nil {
		s.err.Set(locales.CastLoadFailed(err.Error()))
		s.title.Set(filepath.Base(path))
		s.open.Set(true)
	}
}

func (a *app) startCastPlayback(rec *cast.Recording, fallbackTitle string) error {
	s := &a.castPlay
	s.init()
	pc := newPlaybackConn()
	term, err := terminal.New(terminal.Options{
		Conn:          pc,
		Font:          a.terminalFont(),
		Theme:         a.terminalThemeFor(hosts.Host{}, false),
		DarkTheme:     a.terminalThemeFor(hosts.Host{}, true),
		Cursor:        a.terminalCursor(),
		Scrollback:    a.terminalScrollback(),
		NoExitMessage: true,
	})
	if err != nil {
		_ = pc.Close()
		return err
	}
	cols, rows := rec.Header.Width, rec.Header.Height
	if cols > 0 && rows > 0 {
		cols, rows := clampCastDim(cols, rows)
		term.Resize(cols, rows)
	}
	title := strings.TrimSpace(rec.Header.Title)
	if title == "" {
		title = fallbackTitle
	}
	s.rec = rec
	s.conn = pc
	s.term = term
	s.nextIdx = 0
	s.title.Set(title)
	s.posSec.Set(0)
	s.durSec.Set(rec.Duration)
	s.err.Set("")
	s.playing.Set(false)
	s.termGen.Update(func(n int) int { return n + 1 })
	s.open.Set(true)
	a.setCastPlaying(true)
	return nil
}

func (a *app) setCastPlaying(play bool) {
	s := &a.castPlay
	s.stopTimer()
	if !play || s.rec == nil || s.term == nil {
		s.playing.Set(false)
		return
	}
	if s.nextIdx >= len(s.rec.Events) && len(s.rec.Events) > 0 {
		a.seekCast(0)
	}
	s.playing.Set(true)
	s.lastAt = a.now()
	gen := s.gen
	s.timer = time.AfterFunc(40*time.Millisecond, func() {
		a.post(func() { a.tickCastPlayback(gen) })
	})
}

func (a *app) tickCastPlayback(gen int) {
	s := &a.castPlay
	if gen != s.gen || !s.playing.Peek() || s.rec == nil || s.term == nil {
		return
	}
	now := a.now()
	dt := now.Sub(s.lastAt).Seconds()
	s.lastAt = now
	if dt < 0 {
		dt = 0
	}
	if dt > 0.25 {
		dt = 0.25
	}
	pos := s.posSec.Peek() + dt*s.speed()
	if pos >= s.rec.Duration {
		pos = s.rec.Duration
	}
	target := cast.EventIndexAt(s.rec, pos)
	if target > s.nextIdx {
		feedCastBatch(s.term, s.rec.Events[s.nextIdx:target])
		s.nextIdx = target
	}
	s.posSec.Set(pos)
	if pos >= s.rec.Duration && s.nextIdx >= len(s.rec.Events) {
		s.playing.Set(false)
		s.stopTimer()
		return
	}
	s.timer = time.AfterFunc(40*time.Millisecond, func() {
		a.post(func() { a.tickCastPlayback(gen) })
	})
}

func clampCastDim(cols, rows int) (int, int) {
	if cols < 1 {
		cols = 1
	} else if cols > cast.MaxCols {
		cols = cast.MaxCols
	}
	if rows < 1 {
		rows = 1
	} else if rows > cast.MaxRows {
		rows = cast.MaxRows
	}
	return cols, rows
}

func (a *app) seekCast(sec float64) {
	s := &a.castPlay
	if s.rec == nil || s.term == nil {
		return
	}
	if sec < 0 {
		sec = 0
	}
	if sec > s.rec.Duration {
		sec = s.rec.Duration
	}
	// 使用 RIS (\x1bc) 重置屏幕并清空滚动历史，再批量重放到目标时间点。
	s.term.Feed([]byte("\x1bc"))
	s.term.ClearScrollback()
	if s.rec.Header.Width > 0 && s.rec.Header.Height > 0 {
		c, r := clampCastDim(s.rec.Header.Width, s.rec.Header.Height)
		s.term.Resize(c, r)
	}
	target := cast.EventIndexAt(s.rec, sec)
	if target > 0 {
		feedCastBatch(s.term, s.rec.Events[:target])
	}
	s.nextIdx = target
	s.posSec.Set(sec)
	s.lastAt = a.now()
}

func feedCastBatch(term *terminal.Terminal, events []cast.Event) {
	if term == nil || len(events) == 0 {
		return
	}
	var chunk strings.Builder
	flush := func() {
		if chunk.Len() > 0 {
			term.Feed([]byte(chunk.String()))
			chunk.Reset()
		}
	}
	for _, ev := range events {
		switch ev.Type {
		case "o":
			chunk.WriteString(ev.Data)
		case "r":
			flush()
			if cols, rows, ok := cast.ParseResizeData(ev.Data); ok {
				c, r := clampCastDim(cols, rows)
				term.Resize(c, r)
			}
		}
	}
	flush()
}

func (a *app) castPlayDialog() {
	s := &a.castPlay
	s.init()
	winSize := ui.Current().Size()
	a.sheet(s.open, 840, 20, s.reset, func() {
		ui.Column().Style(style.Gap(12), style.Height(func() float32 {
			return max(min(winSize.Get().Height-90, 580), 320)
		})).Children(func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Icon(design.Icon("radio")).Style(style.FontSize(16), style.TextColor(style.Palette.Accent))
				ui.Text(func() string {
					if t := s.title.Get(); t != "" {
						return t
					}
					return locales.CastPlayerTitle()
				}).Style(style.FontWeight(600), style.FontSize(design.TextHeading), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
				iconButton("x", locales.Done(), s.reset)
			})
			ui.Show(func() bool { return s.err.Get() != "" }, func() {
				ui.Box().Key("castPlayError").Style(style.Padding(12), style.Radius(design.RadiusRow), style.Background(design.ColorDangerSoft)).Children(func() {
					ui.Text(s.err).Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorDanger))
				})
			}, func() {
				ui.Box().Style(
					style.Grow(1), style.MinHeight(180),
					style.Radius(design.RadiusRow), style.BorderWidth(1), style.BorderColor(design.ColorCardBorder),
					style.Overflow(style.Clip),
				).Children(func() {
					ui.DynamicOn(s.termGen.Get, func(_ int) {
						if s.term == nil {
							return
						}
						terminal.View(s.term).Style(style.Width(style.Fill), style.Height(style.Fill))
					})
				})
				// 进度条。
				ui.Box().Key("castProgress").Style(style.Height(6), style.Radius(3), style.Background(design.ColorChip), style.Overflow(style.Clip)).Children(func() {
					ui.Box().Style(style.Height(6), style.Radius(3), style.Background(style.Palette.Accent), style.Width(func() style.Length {
						dur := s.durSec.Get()
						if dur <= 0 {
							return style.Percent(0)
						}
						pct := float32(s.posSec.Get() / dur * 100)
						if pct < 0 {
							return style.Percent(0)
						}
						if pct > 100 {
							return style.Percent(100)
						}
						return style.Percent(pct)
					}))
				})
				ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
					design.PrimaryButton(func() string {
						if s.playing.Get() {
							return locales.CastPause()
						}
						return locales.CastPlay()
					}).Key("castPlayToggle").Style(style.Height(28), style.Padding(0, 12)).OnClick(func() {
						a.setCastPlaying(!s.playing.Peek())
					})
					design.Button(locales.CastRestart()).Key("castRestart").Style(style.Height(28), style.Padding(0, 10)).OnClick(func() {
						a.seekCast(0)
					})
					design.Button("-5s").Key("castBack5").Style(style.Height(28), style.Padding(0, 10)).OnClick(func() {
						a.seekCast(s.posSec.Peek() - 5)
					})
					design.Button("+5s").Key("castFwd5").Style(style.Height(28), style.Padding(0, 10)).OnClick(func() {
						a.seekCast(s.posSec.Peek() + 5)
					})
					configChoice(s.speedIdx, "1x", "2x", "4x").Key("castSpeed")
					ui.Spacer()
					ui.Text(func() string {
						return formatCastDuration(s.posSec.Get()) + " / " + formatCastDuration(s.durSec.Get())
					}).Key("castTimeLabel").Style(style.Font(design.FontTerminal), style.FontSize(design.TextSmall), style.FontFeatures("tnum"), style.TextColor(style.Palette.TextMuted))
				})
			})
		})
	})
}
