package main

import (
	"fmt"
	"path"
	"path/filepath"
	"serval/core/sshconn"
	"serval/design"
	"serval/locales"
	"slices"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type dirDiffSummary struct {
	byName      map[string]sshconn.DiffStatus
	onlyLeft    int
	onlyRight   int
	different   int
	mismatch    int
	entries     []sshconn.DirDiffEntry
	leftIsLocal bool
	peerTab     *tab
}

func (a *app) computeDirDiff(t *tab, track bool) dirDiffSummary {
	if t == nil || t.local {
		return dirDiffSummary{}
	}
	var peer *tab
	if track {
		peer = a.sftpPeerTabTracked(t)
	} else {
		peer = a.sftpPeerTab(t)
	}
	var leftItems []sshconn.DiffItem
	if peer != nil {
		var ents []sshconn.Entry
		if track {
			ents = peer.entriesSig.Get()
		} else {
			ents = peer.entries
		}
		leftItems = make([]sshconn.DiffItem, 0, len(ents))
		for _, e := range ents {
			leftItems = append(leftItems, sshconn.DiffItem{Name: e.Name, IsDir: e.IsDir, Size: e.Size, ModTime: e.ModTime})
		}
	} else {
		var ents []localEntry
		if track {
			ents = a.localEntriesSig.Get()
		} else {
			ents = a.localEntries
		}
		leftItems = make([]sshconn.DiffItem, 0, len(ents))
		for _, e := range ents {
			leftItems = append(leftItems, sshconn.DiffItem{Name: e.Name, IsDir: e.IsDir, Size: e.Size, ModTime: e.ModTime})
		}
	}
	var rightEnts []sshconn.Entry
	if track {
		rightEnts = t.entriesSig.Get()
	} else {
		rightEnts = t.entries
	}
	rightItems := make([]sshconn.DiffItem, 0, len(rightEnts))
	for _, e := range rightEnts {
		rightItems = append(rightItems, sshconn.DiffItem{Name: e.Name, IsDir: e.IsDir, Size: e.Size, ModTime: e.ModTime})
	}
	entries := sshconn.CompareDirs(leftItems, rightItems)
	sum := dirDiffSummary{
		byName:      make(map[string]sshconn.DiffStatus, len(entries)),
		entries:     entries,
		leftIsLocal: peer == nil,
		peerTab:     peer,
	}
	for _, d := range entries {
		sum.byName[d.Name] = d.Status
		switch d.Status {
		case sshconn.DiffOnlyLeft:
			sum.onlyLeft++
		case sshconn.DiffOnlyRight:
			sum.onlyRight++
		case sshconn.DiffDifferent:
			sum.different++
		case sshconn.DiffTypeMismatch:
			sum.mismatch++
		}
	}
	return sum
}

func (a *app) toggleDirCompare(t *tab) {
	if t == nil || t.local {
		return
	}
	t.initSignals()
	next := !t.compareMode.Peek()
	t.compareMode.Set(next)
	if !next {
		t.compareOnlyDiff.Set(false)
	}
}

func (a *app) dirCompareBar(t *tab) {
	sumMemo := ui.NewMemoFunc(func() dirDiffSummary {
		return a.computeDirDiff(t, true)
	}, nil)
	ui.Row().Key("dirCompareBar").
		Style(
			style.Height(30), style.NoShrink(true),
			style.Padding(0, 10), style.Gap(6), style.Align(style.Center),
			style.Background(design.ColorHover),
			style.BorderColor(design.ColorHairline), style.BorderWidth(0, 0, 1, 0),
		).
		Children(func() {
			ui.Text(func() string {
				s := sumMemo.Get()
				return locales.CompareSummary(s.onlyLeft, s.onlyRight, s.different+s.mismatch)
			}).Key("dirCompareSummary").Style(style.FontSize(design.TextSmall-1), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
			ui.Checkbox(t.compareOnlyDiff, locales.CompareOnlyDiff()).Key("compareOnlyDiff")
			design.Button(locales.CompareSyncLeftToRight()).Key("compareSyncL2R").
				Style(style.Height(22), style.Padding(0, 8), style.NoShrink(true)).
				OnClick(func() { a.syncCompareLeftToRight(t) })
			design.Button(locales.CompareSyncRightToLeft()).Key("compareSyncR2L").
				Style(style.Height(22), style.Padding(0, 8), style.NoShrink(true)).
				OnClick(func() { a.syncCompareRightToLeft(t) })
		})
}

func (a *app) syncCompareLeftToRight(t *tab) {
	if t == nil || t.local || t.files == nil || t.dir == "" {
		return
	}
	if a.isTabReadOnly(t) {
		a.notifyReadOnlyBlocked(readOnlyPaneInTab(t))
		return
	}
	sum := a.computeDirDiff(t, false)
	count := 0
	for _, d := range sum.entries {
		if d.Status != sshconn.DiffOnlyLeft && d.Status != sshconn.DiffDifferent {
			continue
		}
		if d.Left == nil {
			continue
		}
		if sum.peerTab != nil {
			if sum.peerTab.files == nil || sum.peerTab.dir == "" {
				continue
			}
			a.startRemoteToRemote(t, sum.peerTab, t, path.Join(sum.peerTab.dir, d.Name), t.dir, d.Name, d.Left.IsDir)
		} else {
			if a.localDir == "" {
				continue
			}
			lp := filepath.Join(a.localDir, d.Name)
			if d.Left.IsDir {
				a.planFolderUpload(t, lp, t.dir)
			} else {
				a.uploadTo(t, lp, path.Join(t.dir, d.Name))
			}
		}
		count++
	}
	if count == 0 {
		a.toast(ui.Toast{Title: locales.CompareNoDiffToSync()})
		return
	}
	a.toast(ui.Toast{Title: locales.CompareSyncQueued(count)})
}

func (a *app) syncCompareRightToLeft(t *tab) {
	if t == nil || t.local || t.files == nil || t.dir == "" {
		return
	}
	sum := a.computeDirDiff(t, false)
	if sum.peerTab != nil && a.isTabReadOnly(sum.peerTab) {
		a.notifyReadOnlyBlocked(readOnlyPaneInTab(sum.peerTab))
		return
	}
	count := 0
	for _, d := range sum.entries {
		if d.Status != sshconn.DiffOnlyRight && d.Status != sshconn.DiffDifferent {
			continue
		}
		if d.Right == nil {
			continue
		}
		rp := path.Join(t.dir, d.Name)
		if sum.peerTab != nil {
			if sum.peerTab.files == nil || sum.peerTab.dir == "" {
				continue
			}
			a.startRemoteToRemote(t, t, sum.peerTab, rp, sum.peerTab.dir, d.Name, d.Right.IsDir)
		} else {
			if a.localDir == "" {
				continue
			}
			a.downloadToLocal(t, a.localDir, rp, d.Name, d.Right.IsDir)
		}
		count++
	}
	if count == 0 {
		a.toast(ui.Toast{Title: locales.CompareNoDiffToSync()})
		return
	}
	a.toast(ui.Toast{Title: locales.CompareSyncQueued(count)})
}

func (a *app) newDirDiffMemo(t *tab) *ui.Memo[dirDiffSummary] {
	return ui.NewMemoFunc(func() dirDiffSummary {
		if t == nil || t.local || t.compareMode == nil || !t.compareMode.Get() {
			return dirDiffSummary{}
		}
		return a.computeDirDiff(t, true)
	}, nil)
}

func diffBadgeFromSummary(sum dirDiffSummary, name string, isLeft bool) (text string, fg, bg style.Color, ok bool) {
	if sum.byName == nil {
		return "", style.Transparent, style.Transparent, false
	}
	st, exists := sum.byName[name]
	if !exists || st == sshconn.DiffSame {
		return "", style.Transparent, style.Transparent, false
	}
	switch st {
	case sshconn.DiffOnlyLeft:
		if !isLeft {
			return "", style.Transparent, style.Transparent, false
		}
		return "+", style.Palette.Accent, design.ColorAccentSoft, true
	case sshconn.DiffOnlyRight:
		if isLeft {
			return "", style.Transparent, style.Transparent, false
		}
		return "+", style.Palette.Accent, design.ColorAccentSoft, true
	case sshconn.DiffDifferent:
		return "≠", style.Palette.Accent, design.ColorAccentSoft, true
	case sshconn.DiffTypeMismatch:
		return "!", design.ColorDanger, design.ColorDangerSoft, true
	default:
		return "", style.Transparent, style.Transparent, false
	}
}

func (a *app) diffBadgeForEntry(t *tab, name string, isLeft bool) (text string, fg, bg style.Color, ok bool) {
	if t == nil || t.local || t.compareMode == nil || !t.compareMode.Get() {
		return "", style.Transparent, style.Transparent, false
	}
	return diffBadgeFromSummary(a.computeDirDiff(t, true), name, isLeft)
}

func filterLocalByDiff(entries []localEntry, sum dirDiffSummary) []localEntry {
	if sum.byName == nil {
		return entries
	}
	return slices.DeleteFunc(slices.Clone(entries), func(e localEntry) bool {
		return sum.byName[e.Name] == sshconn.DiffSame
	})
}

func filterRemoteByDiff(entries []sshconn.Entry, sum dirDiffSummary) []sshconn.Entry {
	if sum.byName == nil {
		return entries
	}
	return slices.DeleteFunc(slices.Clone(entries), func(e sshconn.Entry) bool {
		return sum.byName[e.Name] == sshconn.DiffSame
	})
}

func (a *app) filterLocalEntriesForCompare(t *tab, entries []localEntry) []localEntry {
	if t == nil || t.local || t.compareMode == nil || !t.compareMode.Get() || !t.compareOnlyDiff.Get() {
		return entries
	}
	return filterLocalByDiff(entries, a.computeDirDiff(t, true))
}

func (a *app) filterRemoteEntriesForCompare(t *tab, hostTab *tab, entries []sshconn.Entry) []sshconn.Entry {
	if t == nil || t.local || t.compareMode == nil || !t.compareMode.Get() || !t.compareOnlyDiff.Get() {
		return entries
	}
	_ = hostTab
	return filterRemoteByDiff(entries, a.computeDirDiff(t, true))
}

func (a *app) hasMatchingRemoteFile(t *tab, name string) (sshconn.Entry, bool) {
	if t == nil || t.local {
		return sshconn.Entry{}, false
	}
	for _, e := range t.entries {
		if e.Name == name && !e.IsDir {
			return e, true
		}
	}
	return sshconn.Entry{}, false
}

func (a *app) hasMatchingLocalFile(name string) (localEntry, bool) {
	for _, e := range a.localEntries {
		if e.Name == name && !e.IsDir {
			return e, true
		}
	}
	return localEntry{}, false
}

func renderDiffBadge(diffMemo *ui.Memo[dirDiffSummary], name string, isLeft bool) {
	if diffMemo == nil {
		return
	}
	ui.Show(func() bool {
		_, _, _, ok := diffBadgeFromSummary(diffMemo.Get(), name, isLeft)
		return ok
	}, func() {
		txt := func() string {
			s, _, _, _ := diffBadgeFromSummary(diffMemo.Get(), name, isLeft)
			return s
		}
		fg := func() style.Color {
			_, f, _, _ := diffBadgeFromSummary(diffMemo.Get(), name, isLeft)
			return f
		}
		bg := func() style.Color {
			_, _, b, _ := diffBadgeFromSummary(diffMemo.Get(), name, isLeft)
			return b
		}
		ui.Row().Key(fmt.Sprintf("diffBadge:%v:%s", isLeft, name)).
			Style(style.Height(16), style.Padding(0, 5), style.Radius(design.RadiusChip), style.Align(style.Center), style.NoShrink(true), style.Background(bg)).
			Children(func() {
				ui.Text(txt).Style(style.FontSize(design.TextSmall-2), style.FontWeight(700), style.TextColor(fg), style.NoWrap(true))
			})
	})
}
