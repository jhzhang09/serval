package main

import (
	"context"
	"fmt"
	"slices"
	"time"

	"serval/design"
	"serval/locales"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type fileDiffState struct {
	open        *ui.Signal[bool]
	title       *ui.Signal[string]
	leftLabel   *ui.Signal[string]
	rightLabel  *ui.Signal[string]
	statsText   *ui.Signal[string]
	layoutIdx   *ui.Signal[int]
	ignoreWS    *ui.Signal[bool]
	expandedAll *ui.Signal[bool]
	err         *ui.Signal[string]
	loading     *ui.Signal[bool]
	hunkRev     *ui.Signal[int]
	gen         int
	resetting   bool
	diff        *editor.DiffState
}

func newFileDiffState() *editor.DiffState {
	return &editor.DiffState{
		Old:             editor.NewBuffer(""),
		New:             editor.NewBuffer(""),
		Layout:          editor.DiffSplit,
		ContextLines:    3,
		ExpandUnchanged: false,
		Theme:           editorTheme(),
		Font:            editor.Font{Family: design.FontTerminal, Size: design.TextSmall},
	}
}

func (d *fileDiffState) init() {
	if d.open != nil {
		return
	}
	d.open = ui.NewSignal(false)
	d.title = ui.NewSignal("")
	d.leftLabel = ui.NewSignal("")
	d.rightLabel = ui.NewSignal("")
	d.statsText = ui.NewSignal("")
	d.layoutIdx = ui.NewSignal(0)
	d.ignoreWS = ui.NewSignal(false)
	d.expandedAll = ui.NewSignal(false)
	d.err = ui.NewSignal("")
	d.loading = ui.NewSignal(false)
	d.hunkRev = ui.NewSignal(0)
	d.diff = newFileDiffState()
}

func (d *fileDiffState) reset() {
	d.init()
	if d.resetting {
		return
	}
	d.resetting = true
	defer func() { d.resetting = false }()
	d.gen++
	d.open.Set(false)
	d.title.Set("")
	d.leftLabel.Set("")
	d.rightLabel.Set("")
	d.statsText.Set("")
	d.err.Set("")
	d.loading.Set(false)
	d.expandedAll.Set(false)
	// 替换为新的空 DiffState 而非原地清空旧实例，避免 DialogBase 退场残影层
	// 继续绘制旧 blocks 时访问已清空的 hunks 导致越界 panic。
	d.diff = newFileDiffState()
}

func (d *fileDiffState) updateStats() {
	if d.diff == nil {
		d.statsText.Set("")
		return
	}
	added, deleted := d.diff.Stats()
	d.statsText.Set(fmt.Sprintf("+%d  -%d", added, deleted))
	d.hunkRev.Update(func(n int) int { return n + 1 })
}

func (a *app) openFileDiffLocalVsRemote(t *tab, localPath, remotePath, name string) {
	if t == nil || t.local || t.files == nil {
		return
	}
	d := &a.fileDiff
	d.init()
	d.gen++
	gen := d.gen
	d.title.Set(name)
	d.leftLabel.Set(locales.DiffSideLocal())
	d.rightLabel.Set(tabLabel(t))
	d.err.Set("")
	d.loading.Set(true)
	d.open.Set(true)
	files := t.files
	go func() {
		lData, _, lErr := readLocalLimited(localPath, maxEditorBytes)
		var rData []byte
		var rErr error
		if lErr == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			rData, _, rErr = files.ReadLimited(ctx, remotePath, maxEditorBytes)
			cancel()
		}
		a.post(func() {
			if gen != d.gen || !slices.Contains(a.tabs, t) {
				return
			}
			d.loading.Set(false)
			if lErr != nil {
				d.err.Set(editorReason(lErr, true))
				return
			}
			if rErr != nil {
				d.err.Set(editorReason(rErr, false))
				return
			}
			d.applyTexts(name, string(lData), string(rData))
		})
	}()
}

func (a *app) openFileDiffRemoteVsRemote(leftTab, rightTab *tab, leftPath, rightPath, name string) {
	if leftTab == nil || rightTab == nil || leftTab.files == nil || rightTab.files == nil {
		return
	}
	d := &a.fileDiff
	d.init()
	d.gen++
	gen := d.gen
	d.title.Set(name)
	d.leftLabel.Set(tabLabel(leftTab))
	d.rightLabel.Set(tabLabel(rightTab))
	d.err.Set("")
	d.loading.Set(true)
	d.open.Set(true)
	lf, rf := leftTab.files, rightTab.files
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		lData, _, lErr := lf.ReadLimited(ctx, leftPath, maxEditorBytes)
		var rData []byte
		var rErr error
		if lErr == nil {
			rData, _, rErr = rf.ReadLimited(ctx, rightPath, maxEditorBytes)
		}
		a.post(func() {
			if gen != d.gen || !slices.Contains(a.tabs, leftTab) || !slices.Contains(a.tabs, rightTab) {
				return
			}
			d.loading.Set(false)
			if lErr != nil {
				d.err.Set(editorReason(lErr, false))
				return
			}
			if rErr != nil {
				d.err.Set(editorReason(rErr, false))
				return
			}
			d.applyTexts(name, string(lData), string(rData))
		})
	}()
}

func (d *fileDiffState) applyTexts(name, leftText, rightText string) {
	lang := editor.LanguageForText(name, leftText)
	if lang == nil {
		lang = editor.LanguageForText(name, rightText)
	}
	d.diff.Old.Reset(leftText)
	d.diff.Old.SetLanguage(lang)
	d.diff.New.Reset(rightText)
	d.diff.New.SetLanguage(lang)
	d.diff.Layout = editor.DiffSplit
	if d.layoutIdx.Peek() == 1 {
		d.diff.Layout = editor.DiffUnified
	}
	d.diff.IgnoreWhitespace = d.ignoreWS.Peek()
	d.diff.ExpandUnchanged = d.expandedAll.Peek()
	d.diff.Refresh()
	d.updateStats()
}

func (a *app) fileDiffDialog() {
	d := &a.fileDiff
	d.init()
	winSize := ui.Current().Size()
	a.sheet(d.open, 880, 18, d.reset, func() {
		ui.Column().Style(style.Gap(10), style.Height(func() float32 {
			return max(min(winSize.Get().Height-90, 620), 280)
		})).Children(func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Icon(design.Icon("columns-2")).Style(style.FontSize(16), style.TextColor(style.Palette.Accent))
				ui.Text(d.title).Style(style.FontWeight(600), style.FontSize(design.TextHeading), style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0))
				chip(func() string { return d.leftLabel.Get() + " ↔ " + d.rightLabel.Get() }, style.Palette.TextMuted, design.ColorChip)
				ui.Show(func() bool { return d.statsText.Get() != "" }, func() {
					chip(d.statsText, style.Palette.Accent, design.ColorAccentSoft)
				})
				ui.Spacer()
				iconButton("x", locales.Done(), d.reset)
			})
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				configChoice(d.layoutIdx, locales.DiffLayoutSplit(), locales.DiffLayoutUnified()).Key("diffLayout").OnChange(func() {
					if d.layoutIdx.Peek() == 1 {
						d.diff.Layout = editor.DiffUnified
					} else {
						d.diff.Layout = editor.DiffSplit
					}
					d.diff.Refresh()
				})
				ui.Checkbox(d.ignoreWS, locales.DiffIgnoreWhitespace()).Key("diffIgnoreWS").OnChange(func() {
					d.diff.IgnoreWhitespace = d.ignoreWS.Peek()
					d.diff.Refresh()
					d.updateStats()
				})
				design.Button(func() string {
					if d.expandedAll.Get() {
						return locales.DiffCollapseAll()
					}
					return locales.DiffExpandAll()
				}).Key("diffToggleExpand").Style(style.Height(26), style.Padding(0, 8), style.NoShrink(true)).OnClick(func() {
					next := !d.expandedAll.Peek()
					d.expandedAll.Set(next)
					d.diff.ExpandUnchanged = next
					if next {
						d.diff.ExpandAll()
					} else {
						d.diff.CollapseAll()
					}
					d.diff.Refresh()
				})
				ui.Spacer()
				iconButton("arrow-up", locales.DiffPrevHunk(), func() {
					hunks := d.diff.Hunks()
					if len(hunks) == 0 {
						return
					}
					cur, _ := d.diff.CurrentHunk()
					prev := cur - 1
					if prev < 0 {
						prev = len(hunks) - 1
					}
					d.diff.GoToHunk(prev)
				})
				iconButton("arrow-down", locales.DiffNextHunk(), func() {
					hunks := d.diff.Hunks()
					if len(hunks) == 0 {
						return
					}
					cur, _ := d.diff.CurrentHunk()
					next := (cur + 1) % len(hunks)
					d.diff.GoToHunk(next)
				})
			})
			ui.Show(d.loading, func() {
				ui.Text(locales.DiffLoading()).Style(style.TextColor(style.Palette.TextMuted), style.Padding(12))
			}, func() {
				ui.Show(func() bool { return d.err.Get() != "" }, func() {
					ui.Text(d.err).Key("fileDiffError").Style(style.TextColor(design.ColorDanger), style.Padding(12))
				}, func() {
					editor.DiffView(d.diff).Key("fileDiffView").
						Style(style.Grow(1), style.MinHeight(0), style.Radius(design.RadiusRow), style.BorderWidth(1), style.BorderColor(design.ColorCardBorder), style.Overflow(style.Clip))
				})
			})
		})
	})
}
