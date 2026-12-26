package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"serval/core/ai"
	"serval/core/sshconn"
	"serval/design"
	"serval/locales"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// maxEditorBytes 是内置编辑器愿意读进内存的上限。
// 编辑器要在内存中保留全文才能编辑，再大的文件就请用户下载后用别的程序打开。
const maxEditorBytes = 1 << 20

var errLocalFileChanged = errors.New("本地文件已变化")

func editorTheme() *editor.Theme {
	return &editor.Theme{
		Background:   design.ColorCard,
		GutterBorder: design.ColorHairline,
		Cursor:       s.Palette.Accent,
		Match:        s.Palette.Accent.Alpha(0.22),
		CurrentMatch: s.Palette.Accent.Alpha(0.45),
	}
}

// editorState 是正在编辑的远程或本地文本文件。字段只在主线程读写。
type editorState struct {
	open        *ui.Signal[bool]
	loading     bool
	loadingName string
	gen         int
	local       bool
	tab         *tab
	path, name  *ui.Signal[string]
	buf         *editor.Buffer
	edState     *editor.State
	langName    *ui.Signal[string]
	editOff     func()
	// size 和 modUnix/modNano 是打开时（或上次成功保存时）文件的大小和修改时间。
	size       int64
	modUnix    int64
	modNano    int64
	statusText *ui.Signal[string]
	dirty      *ui.Signal[bool]
	busy       *ui.Signal[bool]
	err        *ui.Signal[string]

	askDiscard        *ui.Signal[bool]
	askOverwrite      *ui.Signal[bool]
	closeAfterSave    bool
	closeTabAfterSave *tab
	// closeAfterDiscard 是“放弃修改”确认后要一并关闭的标签页。
	// 从标签页触发确认时记录；取消或从编辑器自己的关闭按钮触发时保持为空。
	closeAfterDiscard *tab
	skipDiscardAsk    bool
}

func (e *editorState) init() {
	if e.open != nil {
		return
	}
	e.open = ui.NewSignal(false)
	e.path = ui.NewSignal("")
	e.name = ui.NewSignal("")
	e.langName = ui.NewSignal("")
	e.statusText = ui.NewSignal("")
	e.dirty = ui.NewSignal(false)
	e.busy = ui.NewSignal(false)
	e.err = ui.NewSignal("")
	e.askDiscard = ui.NewSignal(false)
	e.askOverwrite = ui.NewSignal(false)
	e.buf = editor.NewBuffer("")
	e.edState = &editor.State{
		Buffer:        e.buf,
		Font:          editor.Font{Family: design.FontTerminal, Size: design.TextBody},
		SoftWrap:      true,
		BracketColors: true,
		SmoothCaret:   true,
		Label:         locales.EditorContentLabel(),
		Theme:         editorTheme(),
	}
	e.editOff = e.buf.OnEdit(func(_, _ editor.Snapshot, _ []editor.Change) {
		e.syncFromBuffer()
	})
}

func (e *editorState) syncFromBuffer() {
	if e.buf == nil {
		return
	}
	e.dirty.Set(e.buf.Modified())
	e.statusText.Set(editorStatusSummary(e.buf.String()))
}

func (e *editorState) applyContent(name, text string, noWrap bool) {
	e.buf.Reset(text)
	lang := editor.LanguageForText(name, text)
	e.buf.SetLanguage(lang)
	if lang != nil {
		e.langName.Set(lang.Name)
	} else {
		e.langName.Set(locales.EditorPlainText())
	}
	if e.edState != nil {
		e.edState.SoftWrap = !noWrap
		e.edState.ReadOnly = false
		e.edState.Label = locales.EditorContentLabel()
		e.edState.Refresh()
	}
	e.syncFromBuffer()
}

func (e *editorState) reset() {
	e.init()
	e.loading = false
	e.loadingName = ""
	e.local = false
	e.tab = nil
	e.path.Set("")
	e.name.Set("")
	e.langName.Set("")
	e.size = 0
	e.modUnix = 0
	e.modNano = 0
	if e.buf != nil {
		e.buf.Reset("")
		e.buf.SetLanguage(nil)
	}
	if e.edState != nil {
		e.edState.ReadOnly = false
		e.edState.Refresh()
	}
	e.statusText.Set("")
	e.dirty.Set(false)
	e.busy.Set(false)
	e.err.Set("")
	e.askDiscard.Set(false)
	e.askOverwrite.Set(false)
	e.closeAfterSave = false
	e.closeTabAfterSave = nil
	e.closeAfterDiscard = nil
	e.skipDiscardAsk = false
	e.open.Set(false)
}

func (a *app) openEditor(t *tab, remotePath, name string) {
	if t == nil || t.local || t.files == nil {
		return
	}
	ed := &a.editor
	ed.init()
	if ed.loading {
		if ed.loadingName != "" {
			a.toast(ui.Toast{Title: locales.EditorOpenBusy(ed.loadingName)})
		}
		return
	}
	if ed.open.Peek() && ed.dirty.Peek() {
		a.toast(ui.Toast{Title: locales.EditorFinishCurrent(ed.name.Peek())})
		return
	}
	if err := validateFileName(name); err != nil {
		a.toast(ui.Toast{Title: locales.EditorCannotEdit(), Description: err.Error(), Type: "error"})
		return
	}
	ed.gen++
	gen := ed.gen
	vctx := a.vaultContext()
	ed.loading = true
	ed.loadingName = name
	files := t.files
	go func() {
		ctx, cancel := context.WithTimeout(vctx, 15*time.Second)
		defer cancel()
		data, mod, err := files.ReadLimited(ctx, remotePath, maxEditorBytes)
		a.post(func() {
			if ed.gen != gen {
				return
			}
			ed.loading = false
			ed.loadingName = ""
			if !a.vaultOpen() || vctx.Err() != nil || !slices.Contains(a.tabs, t) {
				return
			}
			if err != nil {
				a.toast(ui.Toast{Title: locales.EditorCannotEditNamed(name), Description: editorReason(err, false), Type: "error"})
				return
			}
			ed.reset()
			ed.tab = t
			ed.path.Set(remotePath)
			ed.name.Set(name)
			ed.size = int64(len(data))
			ed.modUnix = mod.Unix()
			ed.applyContent(name, string(data), a.local.EditorNoWrap)
			ed.open.Set(true)
		})
	}()
}

// openLocalEditor 在后台检查并读取本地文本文件，打开内置编辑器。
func (a *app) openLocalEditor(localPath, name string) {
	if localPath == "" {
		return
	}
	ed := &a.editor
	ed.init()
	if ed.loading {
		if ed.loadingName != "" {
			a.toast(ui.Toast{Title: locales.EditorOpenBusy(ed.loadingName)})
		}
		return
	}
	if ed.open.Peek() && ed.dirty.Peek() {
		a.toast(ui.Toast{Title: locales.EditorFinishCurrent(ed.name.Peek())})
		return
	}
	if err := validateFileName(name); err != nil {
		a.toast(ui.Toast{Title: locales.EditorCannotEdit(), Description: err.Error(), Type: "error"})
		return
	}
	ed.loading = true
	ed.loadingName = name
	go func() {
		data, mod, err := readLocalLimited(localPath, maxEditorBytes)
		a.post(func() {
			ed.loading = false
			ed.loadingName = ""
			if !a.vaultOpen() {
				return
			}
			if err != nil {
				a.toast(ui.Toast{Title: locales.EditorCannotEditNamed(name), Description: editorReason(err, true), Type: "error"})
				return
			}
			ed.reset()
			ed.local = true
			ed.path.Set(localPath)
			ed.name.Set(name)
			ed.size = int64(len(data))
			ed.modUnix = mod.unix
			ed.modNano = mod.nano
			ed.applyContent(name, string(data), a.local.EditorNoWrap)
			ed.open.Set(true)
		})
	}()
}

func readLocalLimited(localPath string, limit int64) ([]byte, editorMod, error) {
	f, err := os.Open(localPath)
	if err != nil {
		return nil, editorMod{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, editorMod{}, err
	}
	if !info.Mode().IsRegular() {
		return nil, editorMod{}, errors.New(locales.EditorRegularFileOnly())
	}
	if info.Size() > limit {
		return nil, editorMod{}, sshconn.ErrFileTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, editorMod{}, err
	}
	if int64(len(data)) > limit {
		return nil, editorMod{}, sshconn.ErrFileTooLarge
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return nil, editorMod{}, sshconn.ErrNotText
	}
	return data, editorMod{size: int64(len(data)), unix: info.ModTime().Unix(), nano: info.ModTime().UnixNano()}, nil
}

func writeLocalFile(localPath string, data []byte, expectSize, expectNano int64, force bool) (editorMod, error) {
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return editorMod{}, sshconn.ErrNotText
	}
	info, err := os.Lstat(localPath)
	if err != nil {
		return editorMod{}, err
	}
	if !info.Mode().IsRegular() {
		return editorMod{}, errors.New(locales.EditorLocalNotRegular())
	}
	if !force && (info.Size() != expectSize || info.ModTime().UnixNano() != expectNano) {
		return editorMod{}, errLocalFileChanged
	}
	dir := filepath.Dir(localPath)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(localPath)+".*.tmp")
	if err != nil {
		return editorMod{}, fmt.Errorf("%s%w", locales.EditorTempFileCreateFailed(), err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			tmp.Close()
			os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return editorMod{}, fmt.Errorf("%s%w", locales.EditorTempFileWriteFailed(), err)
	}
	_ = tmp.Chmod(info.Mode().Perm())
	if err := tmp.Sync(); err != nil {
		return editorMod{}, fmt.Errorf("%s%w", locales.EditorTempFileWriteFailed(), err)
	}
	if err := tmp.Close(); err != nil {
		return editorMod{}, fmt.Errorf("%s%w", locales.EditorTempFileWriteFailed(), err)
	}
	if err := os.Rename(tmpName, localPath); err != nil {
		return editorMod{}, fmt.Errorf("%s%w", locales.EditorLocalSaveFailed(), err)
	}
	cleanup = false
	after, err := os.Lstat(localPath)
	if err != nil {
		return editorMod{}, err
	}
	return editorMod{size: after.Size(), unix: after.ModTime().Unix(), nano: after.ModTime().UnixNano()}, nil
}

func editorReason(err error, isLocal bool) string {
	switch {
	case errors.Is(err, sshconn.ErrFileTooLarge):
		if isLocal {
			return locales.EditorTooLargeLocal(maxEditorBytes >> 20)
		}
		return locales.EditorTooLargeRemote(maxEditorBytes >> 20)
	case errors.Is(err, sshconn.ErrNotText):
		return locales.EditorNotText()
	case errors.Is(err, context.DeadlineExceeded):
		return locales.EditorReadTimeout()
	default:
		return transferReason(err)
	}
}

func (a *app) requestCloseEditor() {
	ed := &a.editor
	ed.init()
	if ed.dirty.Peek() {
		ed.askDiscard.Set(true)
		ed.closeAfterDiscard = nil
		return
	}
	ed.reset()
}

func (a *app) reloadEditor() {
	ed := &a.editor
	ed.init()
	if !ed.open.Peek() || ed.busy.Peek() || ed.buf == nil {
		return
	}
	if !ed.local && (ed.tab == nil || ed.tab.files == nil || !slices.Contains(a.tabs, ed.tab)) {
		return
	}
	ed.busy.Set(true)
	ed.err.Set("")
	ed.closeAfterSave = false
	ed.closeTabAfterSave = nil
	isLocal, targetPath, name := ed.local, ed.path.Peek(), ed.name.Peek()
	var files *sshconn.Files
	if !isLocal {
		files = ed.tab.files
	}
	ed.gen++
	gen := ed.gen
	vctx := a.vaultContext()
	go func() {
		var data []byte
		var mod interface{ Unix() int64 }
		var err error
		if isLocal {
			data, mod, err = readLocalLimited(targetPath, maxEditorBytes)
		} else {
			ctx, cancel := context.WithTimeout(vctx, 15*time.Second)
			defer cancel()
			data, mod, err = files.ReadLimited(ctx, targetPath, maxEditorBytes)
		}
		a.post(func() {
			if ed.gen != gen || !a.vaultOpen() || vctx.Err() != nil || ed.path.Peek() != targetPath || ed.local != isLocal || ed.buf == nil {
				return
			}
			ed.busy.Set(false)
			if err != nil {
				msg := editorReason(err, isLocal)
				ed.err.Set(msg)
				a.toast(ui.Toast{Title: locales.EditorReloadFailed(), Description: msg, Type: "error"})
				return
			}
			ed.size = int64(len(data))
			ed.modUnix = mod.Unix()
			if lm, ok := mod.(editorMod); ok {
				ed.modNano = lm.nano
			}
			ed.applyContent(name, string(data), a.local.EditorNoWrap)
			a.toast(ui.Toast{Title: locales.EditorReloaded(name)})
		})
	}()
}

func (a *app) saveEditor(force bool) {
	ed := &a.editor
	ed.init()
	if !ed.open.Peek() || ed.busy.Peek() || ed.buf == nil {
		return
	}
	if !ed.local {
		if ed.tab == nil || ed.tab.files == nil {
			return
		}
		if !slices.Contains(a.tabs, ed.tab) {
			ed.reset()
			return
		}
		if a.isTabReadOnly(ed.tab) {
			ed.closeAfterSave = false
			ed.closeTabAfterSave = nil
			ed.err.Set(locales.ReadOnlyBlockedToast(shortcutText("L")))
			a.notifyReadOnlyBlocked(readOnlyPaneInTab(ed.tab))
			return
		}
	}
	snap := ed.buf.Snapshot()
	text := snap.String()
	if strings.ContainsRune(text, 0) || !utf8.ValidString(text) {
		ed.err.Set(locales.EditorContentNotText())
		ed.closeAfterSave = false
		ed.closeTabAfterSave = nil
		return
	}
	data := []byte(text)
	savedVersion := snap.Version()
	ed.busy.Set(true)
	ed.err.Set("")
	isLocal, targetPath, name := ed.local, ed.path.Peek(), ed.name.Peek()
	expectSize, expectUnix, expectNano := ed.size, ed.modUnix, ed.modNano
	t := ed.tab
	var files *sshconn.Files
	if !isLocal {
		files = t.files
	}
	ed.gen++
	gen := ed.gen
	vctx := a.vaultContext()
	go func() {
		var err error
		var stamp editorMod
		if isLocal {
			stamp, err = writeLocalFile(targetPath, data, expectSize, expectNano, force)
		} else {
			writeCtx, cancel := context.WithTimeout(vctx, 30*time.Second)
			defer cancel()
			err = files.WriteFile(writeCtx, targetPath, data, expectSize, expectUnix, force)
			if err == nil {
				stamp = edMod(files, targetPath)
				err = stamp.err
			}
		}
		a.post(func() {
			if ed.gen != gen || !a.vaultOpen() || vctx.Err() != nil || ed.path.Peek() != targetPath || ed.local != isLocal || ed.buf == nil {
				return
			}
			ed.busy.Set(false)
			if errors.Is(err, sshconn.ErrRemoteChanged) || errors.Is(err, errLocalFileChanged) {
				ed.askOverwrite.Set(true)
				return
			}
			if err != nil {
				ed.closeAfterSave = false
				ed.closeTabAfterSave = nil
				msg := editorReason(err, isLocal)
				ed.err.Set(msg)
				a.toast(ui.Toast{Title: locales.EditorNotSavedNamed(name), Description: msg, Type: "error"})
				return
			}
			ed.size = stamp.size
			ed.modUnix = stamp.unix
			ed.modNano = stamp.nano
			ed.buf.MarkSavedAt(snap)
			ed.syncFromBuffer()
			closeEd := ed.closeAfterSave
			closeTab := ed.closeTabAfterSave
			ed.closeAfterSave = false
			ed.closeTabAfterSave = nil
			a.toast(ui.Toast{Title: locales.EditorSavedNamed(name)})
			if isLocal {
				a.refreshLocalDir()
			} else if slices.Contains(a.tabs, t) {
				a.refreshRemoteDir(t)
			}
			if closeEd && ed.buf != nil && ed.buf.Version() == savedVersion {
				ed.reset()
				if closeTab != nil && slices.Contains(a.tabs, closeTab) {
					a.closeTab(closeTab)
				}
			}
		})
	}()
}

type editorMod struct {
	size int64
	unix int64
	nano int64
	err  error
}

func (m editorMod) Unix() int64 { return m.unix }

func edMod(files *sshconn.Files, path string) editorMod {
	size, mod, _, err := files.Stat(path)
	if err != nil {
		return editorMod{err: err}
	}
	return editorMod{size: size, unix: mod.Unix()}
}

func editorStatusSummary(text string) string {
	lines := strings.Count(text, "\n") + 1
	eol := "LF"
	crlf := strings.Count(text, "\r\n")
	if crlf > 0 {
		if strings.Count(text, "\n") > crlf {
			eol = locales.EditorEolMixed()
		} else {
			eol = "CRLF"
		}
	}
	return locales.EditorStatusSummary(lines, formatSize(int64(len(text))), eol)
}

func (a *app) editorDialog() {
	c := ui.Current()
	ed := &a.editor
	ed.init()
	a.editorConfirm()

	noWrapSig := ui.NewSignal(a.local.EditorNoWrap)
	wrapSig := ui.NewSignal(!a.local.EditorNoWrap)
	ui.Watch(func() bool { return a.localSig.Get().EditorNoWrap }, func(nw, _ bool) {
		noWrapSig.Set(nw)
		wrapSig.Set(!nw)
		if ed.edState != nil {
			ed.edState.SoftWrap = !nw
			ed.edState.Refresh()
		}
	})
	ui.Watch(ed.busy.Get, func(busy, _ bool) {
		if ed.edState != nil {
			ed.edState.ReadOnly = busy
			ed.edState.Refresh()
		}
	})

	ui.Watch(func() bool {
		return ed.open.Get() && !ed.local && ed.tab != nil && !slices.Contains(a.tabsSig.Get(), ed.tab)
	}, func(stale, _ bool) {
		if stale {
			ed.reset()
		}
	})

	ui.Watch(ed.open.Get, func(cur, prev bool) {
		if prev && !cur {
			if ed.skipDiscardAsk {
				ed.skipDiscardAsk = false
				return
			}
			if ed.busy.Peek() {
				ed.open.Set(true)
				return
			}
			if ed.dirty.Peek() && !ed.askDiscard.Peek() {
				ed.open.Set(true)
				ed.askDiscard.Set(true)
				ed.closeAfterDiscard = nil
				return
			}
			if !ed.askDiscard.Peek() && !ed.askOverwrite.Peek() {
				ed.reset()
			}
		}
	})

	winSize := c.Size()
	ui.Show(func() bool {
		return !a.setup.open.Get() && !ed.askDiscard.Get() && !ed.askOverwrite.Get()
	}, func() {
		showSheetBase(ed.open, []s.Attr{
			s.Width(func() float32 {
				windowW := winSize.Get().Width
				if windowW > 0 {
					panelW := min(max(windowW-120, 520), 840)
					if windowW < 560 {
						panelW = max(windowW-32, 320)
					}
					return panelW
				}
				return 680
			}),
			s.Padding(22),
		}, func() {
			triggerManualSave := func() {
				if ed.busy.Peek() {
					return
				}
				ed.closeAfterSave = false
				ed.closeTabAfterSave = nil
				a.saveEditor(false)
			}
			saveText := func() string {
				if ed.busy.Get() {
					return locales.EditorSaving()
				}
				return locales.Save()
			}
			if ed.edState != nil {
				ed.edState.Label = locales.EditorContentLabel()
				ed.edState.SoftWrap = !noWrapSig.Peek()
				ed.edState.ReadOnly = ed.busy.Peek()
				ed.edState.Refresh()
			}
			ui.Column().Style(s.Gap(10)).OnShortcut(chromeShortcut(), ui.KeyS, triggerManualSave).Children(func() {
				ui.Column().Style(s.Gap(3)).Children(func() {
					ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Text(func() string { return locales.EditorTitle(ed.name.Get()) }).
							Style(s.FontSize(design.TextHeading), s.FontWeight(600), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Grow(1)).
							TooltipTruncated()
						ui.Show(func() bool { return ed.langName.Get() != "" }, func() {
							chip(ed.langName, s.Palette.TextMuted, design.ColorChip)
						})
						ui.Show(ed.dirty, func() {
							chip(locales.EditorUnsaved(), s.Palette.Accent, s.Palette.Accent.Alpha(0.14))
						})
						design.Button(locales.EditorFind()).Key("editorFindBtn").
							Tooltip(locales.EditorFindTooltip(shortcutText("F"))).
							Style(s.Height(24), s.Padding(0, 8), s.NoShrink(true)).
							OnClick(func() {
								if ed.edState != nil {
									ed.edState.Run(editor.Find)
								}
							})
						design.Button(locales.EditorAIReview()).Key("editorAIReviewBtn").Style(s.Height(24), s.Padding(0, 8), s.NoShrink(true)).OnClick(func() {
							path := ed.path.Peek()
							content := ""
							if ed.buf != nil {
								content = ed.buf.String()
							}
							ed.skipDiscardAsk = true
							ed.open.Set(false)
							a.openAI()
							if !a.local.DisableAIRedact {
								content, _ = ai.RedactSecrets(content)
							}
							if len(content) > 6000 {
								content = content[:6000] + "\n...[已截断]"
							}
							a.ai.query.Set(fmt.Sprintf("请审查以下配置文件并指出潜在风险或改进建议（路径：%s）：\n\n```\n%s\n```", path, content))
						})
					})
					ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Text(ed.path).
							Style(s.FontSize(design.TextSmall), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Grow(1)).
							TruncateStart().TooltipTruncated()
						ui.Text(locales.EditorSaveShortcutHint(shortcutText("S"))).Style(s.FontSize(design.TextSmall), s.TextColor(design.ColorTextFaint), s.NoWrap(true), s.NoShrink(true))
					})
				})
				ui.Show(func() bool { return ed.err.Get() != "" }, func() {
					ui.Text(ed.err).Style(s.FontSize(design.TextSmall), s.TextColor(design.ColorDanger)).Selectable()
				})
				editor.View(ed.edState).
					Key("editorText").
					Style(
						s.Width(s.Fill),
						s.Height(func() float32 {
							h := winSize.Get().Height
							if h <= 0 {
								return 360
							}
							if h < 460 {
								return max(h-180, 160)
							}
							return min(max(h-240, 260), 620)
						}),
						s.BorderWidth(1),
						s.BorderColor(design.ColorHairline),
						s.Radius(design.RadiusRow),
						s.Overflow(s.Clip),
					).
					AutoFocus()
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(ed.statusText).Key("editorStatus").
						Style(s.FontSize(design.TextSmall), s.TextColor(design.ColorTextFaint), s.FontFeatures("tnum"), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Grow(1))
					ui.Checkbox(wrapSig, locales.EditorAutoWrap()).Key("editorWrap").OnChange(func() {
						noWrap := !wrapSig.Peek()
						noWrapSig.Set(noWrap)
						a.local.EditorNoWrap = noWrap
						if ed.edState != nil {
							ed.edState.SoftWrap = !noWrap
							ed.edState.Refresh()
						}
						if a.devicePath != "" {
							_ = a.saveLocal(a.local)
						}
					})
					design.Button(locales.EditorClose()).Key("editorClose").Disabled(ed.busy).OnClick(a.requestCloseEditor)
					design.PrimaryButton(saveText).Key("editorSave").Disabled(ed.busy).OnClick(triggerManualSave)
				})
			})
		})
	})
}

func (a *app) editorConfirm() {
	ed := &a.editor
	ui.DynamicOn(ed.askDiscard.Get, func(show bool) {
		if !show {
			return
		}
		open := ui.NewSignal(true)
		handled := false
		dismiss := func() {
			if handled {
				return
			}
			handled = true
			ed.askDiscard.Set(false)
			ed.closeAfterDiscard = nil
		}
		ui.Watch(open.Get, func(cur, prev bool) {
			if prev && !cur {
				dismiss()
			}
		})
		ui.AlertDialog(open, locales.EditorDiscardTitle(), locales.EditorDiscardBody(ed.name.Peek()),
			ui.AlertButton{Label: locales.EditorDiscardAction(), Destructive: true, OnClick: func() {
				if handled {
					return
				}
				handled = true
				t := ed.closeAfterDiscard
				ed.reset()
				if t != nil && slices.Contains(a.tabs, t) {
					a.closeTab(t)
				}
			}},
			ui.AlertButton{Label: locales.EditorSaveAndClose(), OnClick: func() {
				if handled {
					return
				}
				handled = true
				ed.askDiscard.Set(false)
				ed.closeAfterSave = true
				ed.closeTabAfterSave = ed.closeAfterDiscard
				ed.closeAfterDiscard = nil
				a.saveEditor(false)
			}},
			ui.AlertButton{Label: locales.Cancel(), OnClick: dismiss},
		)
	})

	ui.DynamicOn(ed.askOverwrite.Get, func(show bool) {
		if !show {
			return
		}
		title := locales.EditorRemoteChanged()
		body := locales.EditorRemoteChangedBody()
		if ed.local {
			title = locales.EditorLocalChanged()
			body = locales.EditorLocalChangedBody()
		}
		open := ui.NewSignal(true)
		handled := false
		dismiss := func() {
			if handled {
				return
			}
			handled = true
			ed.askOverwrite.Set(false)
			ed.closeAfterSave = false
			ed.closeTabAfterSave = nil
		}
		ui.Watch(open.Get, func(cur, prev bool) {
			if prev && !cur {
				dismiss()
			}
		})
		ui.AlertDialog(open, title, body,
			ui.AlertButton{Label: locales.EditorSaveAnyway(), Destructive: true, OnClick: func() {
				if handled {
					return
				}
				handled = true
				ed.askOverwrite.Set(false)
				if ed.local || slices.Contains(a.tabs, ed.tab) {
					a.saveEditor(true)
				}
			}},
			ui.AlertButton{Label: locales.EditorReload(), OnClick: func() {
				if handled {
					return
				}
				handled = true
				ed.askOverwrite.Set(false)
				a.reloadEditor()
			}},
			ui.AlertButton{Label: locales.Cancel(), OnClick: dismiss},
		)
	})
}
