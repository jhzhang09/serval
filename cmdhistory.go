package main

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"serval/core/engine"
	"serval/core/vault"
	"serval/design"
	"serval/locales"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	kindCmdHistory     = "cmdhistory"
	cmdHistoryRecordID = "cmdhistory"
	cmdHistoryDebounce = 2 * time.Second
)

type cmdHistoryPanelState struct {
	open       *ui.Signal[bool]
	query      *ui.Signal[string]
	selected   *ui.Signal[int]
	scopeIdx   *ui.Signal[int] // 0: 全部主机, 1: 当前主机
	askClear   *ui.Signal[bool]
	searchRef  *ui.TextInputElement
	entriesSig *ui.Signal[[]engine.CommandHistoryEntry]
}

func (s *cmdHistoryPanelState) init() {
	if s.open != nil {
		return
	}
	s.open = ui.NewSignal(false)
	s.query = ui.NewSignal("")
	s.selected = ui.NewSignal(0)
	s.scopeIdx = ui.NewSignal(0)
	s.askClear = ui.NewSignal(false)
	s.entriesSig = ui.NewSignalFunc[[]engine.CommandHistoryEntry](nil, nil)
}

func (s *cmdHistoryPanelState) reset() {
	s.init()
	s.open.Set(false)
	s.query.Set("")
	s.selected.Set(0)
	s.askClear.Set(false)
}

func (p *pane) feedCmdInput(b []byte) (completed []string) {
	p.cmdLineMu.Lock()
	defer p.cmdLineMu.Unlock()
	for i := 0; i < len(b); i++ {
		ch := b[i]
		if p.cmdInEsc {
			if p.cmdEscMode == 0 {
				if ch == '[' {
					p.cmdEscMode = 1
					continue
				}
				if ch == 'O' {
					p.cmdEscMode = 2
					continue
				}
				p.cmdInEsc = false
				continue
			}
			if p.cmdEscMode == 2 {
				p.cmdInEsc = false
				p.cmdEscMode = 0
				continue
			}
			// CSI 序列以 0x40..0x7E 结束。
			if ch >= 0x40 && ch <= 0x7e {
				p.cmdInEsc = false
				p.cmdEscMode = 0
			}
			continue
		}
		switch ch {
		case 0x1b:
			p.cmdInEsc = true
			p.cmdEscMode = 0
		case 0x03, 0x15, 0x04: // Ctrl+C, Ctrl+U, Ctrl+D
			p.cmdLineBuf = p.cmdLineBuf[:0]
		case 0x7f, 0x08: // Backspace
			if len(p.cmdLineBuf) > 0 {
				_, size := utf8.DecodeLastRune(p.cmdLineBuf)
				if size > 0 && size <= len(p.cmdLineBuf) {
					p.cmdLineBuf = p.cmdLineBuf[:len(p.cmdLineBuf)-size]
				}
			}
		case '\r', '\n':
			if len(p.cmdLineBuf) > 0 {
				completed = append(completed, string(p.cmdLineBuf))
				p.cmdLineBuf = p.cmdLineBuf[:0]
			}
		default:
			if ch >= 0x20 {
				if len(p.cmdLineBuf) < engine.MaxCommandLength+64 {
					p.cmdLineBuf = append(p.cmdLineBuf, ch)
				}
			}
		}
	}
	return completed
}

// cmdPromptSnapshot 记录回车发送前从终端读取的提示符上下文，用于防密码回显守卫。
type cmdPromptSnapshot struct {
	captured     bool
	alt          bool
	outOfView    bool
	lineText     string
	prevLineText string
	phase        terminal.ShellPhase
}

func captureCmdPromptSnapshot(term *terminal.Terminal) cmdPromptSnapshot {
	if term == nil {
		return cmdPromptSnapshot{}
	}
	row, alt := term.CursorRow()
	st := term.ShellStatus()
	snap := cmdPromptSnapshot{
		captured: true,
		alt:      alt,
		phase:    st.Phase,
	}
	if alt {
		return snap
	}
	vp := term.Viewport()
	visRow := row - vp.Top
	if visRow >= 0 && visRow < vp.Rows {
		snap.lineText = term.RowText(visRow)
		if visRow > 0 {
			snap.prevLineText = term.RowText(visRow - 1)
		}
		return snap
	}
	// 光标滚出当前可视区时退回读取终端文本末尾两行非空内容，并标记 outOfView 让第 3 层守卫走 fail-closed。
	snap.outOfView = true
	lines := strings.Split(term.Text(), "\n")
	var nonEmpty []string
	for i := len(lines) - 1; i >= 0 && len(nonEmpty) < 2; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			nonEmpty = append(nonEmpty, lines[i])
		}
	}
	if len(nonEmpty) >= 1 {
		snap.lineText = nonEmpty[0]
	}
	if len(nonEmpty) >= 2 {
		snap.prevLineText = nonEmpty[1]
	}
	return snap
}

func (a *app) recordTerminalCommandLine(t *tab, p *pane, raw string) {
	if p == nil {
		return
	}
	a.recordTerminalCommandLineWithSnapshot(t, p, raw, captureCmdPromptSnapshot(p.term))
}

func (a *app) recordTerminalCommandLineWithSnapshot(t *tab, p *pane, raw string, snap cmdPromptSnapshot) {
	if a.local.DisableCmdHistory || t == nil || p == nil || p.term == nil {
		return
	}
	if !snap.captured {
		snap = captureCmdPromptSnapshot(p.term)
	}
	// 三重防密码回显守卫：
	// 1) 备用屏幕（vim/less/htop/TUI）直接跳过。
	if snap.alt {
		return
	}
	// 2) 当前行或上一行（折行）命中密码/口令/验证码提示时无条件跳过。
	if engine.IsPasswordPromptLine(snap.lineText) {
		return
	}
	if snap.prevLineText != "" && engine.IsPasswordPromptLine(snap.prevLineText) {
		return
	}
	// 3) 非空闲（命令运行中，如 sudo/ssh/mysql 隐藏输入）时走 fail-closed：
	// 只有当前/上一行明确包含候选命令前缀才放行，软折行同时检查带换行与无换行拼接。
	trimmed := strings.TrimSpace(raw)
	if snap.phase != terminal.ShellIdle && trimmed != "" {
		if snap.outOfView {
			return
		}
		combinedNL := snap.prevLineText + "\n" + snap.lineText
		combinedJoin := snap.prevLineText + snap.lineText
		if strings.TrimSpace(combinedNL) == "" {
			return
		}
		rs := []rune(trimmed)
		if len(rs) > 24 {
			rs = rs[:24]
		}
		prefix := string(rs)
		if !strings.Contains(combinedNL, prefix) && !strings.Contains(combinedJoin, prefix) {
			return
		}
	}
	a.recordCommandHistory(raw, t.host.ID, tabLabel(t), "terminal")
}

func (a *app) recordCommandHistory(raw, hostID, hostName, source string) {
	if a.local.DisableCmdHistory || a.vault == nil || a.vault.State() == vault.Locked {
		return
	}
	_, _, redactRx := a.compiledAIRegexes()
	cleaned, ok := engine.SanitizeCommand(raw, redactRx)
	if !ok {
		return
	}
	entry := engine.CommandHistoryEntry{
		ID:       vault.NewID(),
		Command:  cleaned,
		HostID:   hostID,
		HostName: hostName,
		Source:   source,
		UsedAt:   a.now(),
		Count:    1,
	}
	a.cmdHistory = engine.RecordCommand(a.cmdHistory, entry, engine.MaxCommandHistory)
	a.cmdHistoryPanel.init()
	a.cmdHistoryPanel.entriesSig.Set(append([]engine.CommandHistoryEntry(nil), a.cmdHistory...))
	a.scheduleCmdHistorySave()
}

func (a *app) scheduleCmdHistorySave() {
	a.cmdHistoryDirty = true
	if a.cmdHistoryTimer != nil {
		a.cmdHistoryTimer.Stop()
	}
	a.cmdHistoryTimer = time.AfterFunc(cmdHistoryDebounce, func() {
		a.post(a.flushCmdHistoryNow)
	})
}

func (a *app) flushCmdHistoryNow() {
	a.flushCmdHistory(true)
}

func (a *app) flushCmdHistory(notifySync bool) {
	if a.cmdHistoryTimer != nil {
		a.cmdHistoryTimer.Stop()
		a.cmdHistoryTimer = nil
	}
	// 仅在保险库已加密解锁（Unlocked）时落盘，避免向未加密保险库写入命令历史。
	if !a.cmdHistoryDirty || a.vault == nil || a.vault.State() != vault.Unlocked {
		return
	}
	store := engine.CommandHistoryStore{Entries: a.cmdHistory}
	if err := a.vault.Apply([]vault.Change{mustJSONChange(kindCmdHistory, cmdHistoryRecordID, store)}); err == nil {
		a.cmdHistoryDirty = false
		if notifySync {
			a.noteVaultChanged()
		}
	}
}

func (a *app) clearCmdHistoryMemory() {
	if a.cmdHistoryTimer != nil {
		a.cmdHistoryTimer.Stop()
		a.cmdHistoryTimer = nil
	}
	a.cmdHistoryDirty = false
	a.cmdHistory = nil
	a.cmdHistoryPanel.reset()
	a.cmdHistoryPanel.entriesSig.Set(nil)
}

func (a *app) openCmdHistory() {
	s := &a.cmdHistoryPanel
	s.init()
	s.query.Set("")
	s.selected.Set(0)
	s.askClear.Set(false)
	s.entriesSig.Set(append([]engine.CommandHistoryEntry(nil), a.cmdHistory...))
	s.open.Set(true)
}

func (a *app) filteredCmdHistory(track bool) []engine.CommandHistoryEntry {
	s := &a.cmdHistoryPanel
	var entries []engine.CommandHistoryEntry
	var q string
	var scope int
	if track {
		entries = s.entriesSig.Get()
		q = s.query.Get()
		scope = s.scopeIdx.Get()
	} else {
		entries = a.cmdHistory
		q = s.query.Peek()
		scope = s.scopeIdx.Peek()
	}
	hostID := ""
	if scope == 1 {
		t := a.current()
		if t == nil {
			return nil
		}
		hostID = t.host.ID
		// 本机终端 HostID 为空：只筛选 HostID == "" 的命令，避免混入远程记录。
		if hostID == "" {
			var localOnly []engine.CommandHistoryEntry
			for _, e := range entries {
				if e.HostID == "" {
					localOnly = append(localOnly, e)
				}
			}
			return engine.FilterCommands(localOnly, q, "")
		}
	}
	return engine.FilterCommands(entries, q, hostID)
}

func (a *app) insertCmdHistoryEntry(entry engine.CommandHistoryEntry) {
	t := a.current()
	if t == nil || t.focus == nil || t.focus.term == nil || t.focus.ended {
		a.toast(ui.Toast{Title: locales.SnippetNeedTerminal()})
		return
	}
	if a.isPaneReadOnly(t.focus) {
		a.notifyReadOnlyBlocked(t.focus)
		return
	}
	safeCmd := strings.NewReplacer("\r", "", "\n", "").Replace(entry.Command)
	a.cmdHistoryPanel.reset()
	t.focus.term.Paste(safeCmd)
	t.focus.termEl.Focus()
}

func (a *app) deleteCmdHistoryEntry(id string) {
	next := make([]engine.CommandHistoryEntry, 0, len(a.cmdHistory))
	for _, e := range a.cmdHistory {
		if e.ID != id {
			next = append(next, e)
		}
	}
	a.cmdHistory = next
	a.cmdHistoryPanel.entriesSig.Set(append([]engine.CommandHistoryEntry(nil), a.cmdHistory...))
	a.scheduleCmdHistorySave()
}

func (a *app) clearAllCmdHistory() {
	a.cmdHistory = nil
	a.cmdHistoryPanel.entriesSig.Set(nil)
	a.cmdHistoryDirty = true
	a.flushCmdHistoryNow()
	a.toast(ui.Toast{Title: locales.CmdHistoryCleared()})
}

func (a *app) cmdHistoryDialog() {
	c := ui.Current()
	s := &a.cmdHistoryPanel
	s.init()
	winSize := c.Size()
	a.sheet(s.open, 600, 20, s.reset, func() {
		filteredMemo := ui.NewMemoFunc(func() []engine.CommandHistoryEntry {
			return a.filteredCmdHistory(true)
		}, nil)
		moveSel := func(delta int) {
			list := filteredMemo.Peek()
			if len(list) == 0 {
				return
			}
			cur := s.selected.Peek() + delta
			if cur < 0 {
				cur = 0
			}
			if cur >= len(list) {
				cur = len(list) - 1
			}
			s.selected.Set(cur)
		}
		submitSel := func() {
			list := filteredMemo.Peek()
			if len(list) == 0 {
				return
			}
			idx := s.selected.Peek()
			if idx < 0 || idx >= len(list) {
				idx = 0
			}
			a.insertCmdHistoryEntry(list[idx])
		}
		ui.Column().Style(style.Gap(12), style.MaxHeight(func() float32 {
			return max(min(winSize.Get().Height-100, 560), 280)
		})).Children(func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Icon(design.Icon("history")).Style(style.FontSize(16), style.TextColor(style.Palette.Accent))
				ui.Text(locales.CmdHistoryTitle()).Style(style.FontWeight(600), style.FontSize(design.TextHeading), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
				configChoice(s.scopeIdx, locales.CmdHistoryScopeAll(), locales.CmdHistoryScopeCurrent()).Key("cmdHistoryScope").OnChange(func() {
					s.selected.Set(0)
				})
				iconButton("x", locales.Done(), s.reset)
			})
			input := ui.TextInput(s.query).Search().Placeholder(locales.CmdHistorySearchPlaceholder()).
				OnChange(func() { s.selected.Set(0) }).
				OnSubmit(submitSel)
			input.Key("cmdHistorySearch").
				AutoFocus().
				OnShortcut(0, ui.KeyUp, func() { moveSel(-1) }).
				OnShortcut(0, ui.KeyDown, func() { moveSel(1) })
			s.searchRef = input
			ui.Show(func() bool { return len(filteredMemo.Get()) == 0 }, func() {
				ui.Text(locales.CmdHistoryEmpty()).Key("cmdHistoryEmpty").Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.Padding(12, 4))
			})
			list := ui.List(filteredMemo, func(e engine.CommandHistoryEntry) string { return e.ID }, func(entry engine.CommandHistoryEntry, _ ui.ListRow) {
				isSel := func() bool {
					items := filteredMemo.Get()
					idx := s.selected.Get()
					return idx >= 0 && idx < len(items) && items[idx].ID == entry.ID
				}
				ui.Row().Key("cmdHist:"+entry.ID).
					Style(
						style.Padding(7, 8), style.Margin(0, 0, 4, 0), style.Gap(6), style.Align(style.Center), style.Radius(design.RadiusRow), design.Hover, hoverBgAttr,
						style.When(isSel, accentSoftAttr),
					).
					Children(func() {
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
							ui.Text(entry.Command).Tooltip(entry.Command).Style(style.Font(design.FontTerminal), style.FontSize(design.TextSmall-0.5), style.SingleLine(true), style.Ellipsis("…"))
							ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
								if entry.HostName != "" {
									chip(entry.HostName, style.Palette.TextMuted, design.ColorChip)
								}
								if entry.Count > 1 {
									chip(fmt.Sprintf("×%d", entry.Count), style.Palette.Accent, design.ColorAccentSoft)
								}
							})
						})
						design.Button(locales.CmdHistoryInsertBtn()).Key("cmdHistInsert:"+entry.ID).Style(style.Height(22), style.Padding(0, 7), style.NoShrink(true)).OnClick(func() {
							a.insertCmdHistoryEntry(entry)
						})
						iconButton("copy", locales.AiCopyShort(), func() {
							c.WriteClipboard(entry.Command)
							a.toast(ui.Toast{Title: locales.AppCopied()})
						}).Key("cmdHistCopy:" + entry.ID)
						iconButton("code", locales.CmdHistorySaveSnippet(), func() {
							cmd := entry.Command
							s.reset()
							a.openSnippetAddWithBody(cmd)
						}).Key("cmdHistSnippet:" + entry.ID)
						iconButton("trash-2", locales.Delete(), func() {
							a.deleteCmdHistoryEntry(entry.ID)
						}).Key("cmdHistDel:" + entry.ID)
					})
			}).EstimatedRowHeight(56)
			list.Key("cmdHistoryScroll").
				Hidden(func() bool { return len(filteredMemo.Get()) == 0 }).
				Style(
					style.Grow(1), style.MinHeight(140),
					style.PaddingRight(design.ScrollGutter), style.MarginRight(-design.ScrollGutter),
				)
			ui.Watch(s.selected.Get, func(idx, _ int) {
				if idx >= 0 && idx < len(filteredMemo.Peek()) {
					list.ScrollTo(idx, 0)
				}
			})
			ui.Watch(s.query.Get, func(_, _ string) {
				list.ScrollTo(0, style.Start)
			})
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Text(locales.CmdHistoryHint()).Style(style.FontSize(design.TextSmall-1), style.TextColor(style.Palette.TextMuted), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
				design.Button(locales.CmdHistoryClearBtn()).Key("cmdHistoryClear").
					Disabled(func() bool { return len(s.entriesSig.Get()) == 0 }).
					OnClick(func() { s.askClear.Set(true) })
			})
		})
	})

	ui.AlertDialog(s.askClear, locales.CmdHistoryClearTitle(), locales.CmdHistoryClearBody(),
		ui.AlertButton{
			Label:       locales.CmdHistoryClearConfirm(),
			Destructive: true,
			OnClick: func() {
				s.askClear.Set(false)
				a.clearAllCmdHistory()
			},
		},
		ui.AlertButton{
			Label:   locales.Cancel(),
			OnClick: func() { s.askClear.Set(false) },
		},
	)
}
