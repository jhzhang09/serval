package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"io"
	"serval/core/hosts"
	"serval/core/sshconn"
	"serval/design"
	"serval/locales"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

func (a *app) addTab(h hosts.Host, client *sshconn.Client, shell *sshconn.Shell) {
	a.nextID++
	ctx, stop := context.WithCancel(a.vaultContext())
	t := &tab{id: a.nextID, host: h, client: client, stop: stop}
	t.initSignals()
	leaf, err := a.newPane(t, shell)
	if err != nil {
		stop()
		go func() {
			shell.Close()
			client.Close()
		}()
		a.notice.Set(locales.AppTerminalStartFailed(friendlyTerminalError(err)))
		return
	}
	t.root = leaf
	t.setFocus(leaf)
	t.emitTree()
	a.setTabs(append(slices.Clone(a.tabs), t), len(a.tabs))
	if _, ok := a.hostByID(h.ID); ok {
		a.recordRecentHost(h.ID)
	}
	t.containerNext = time.Time{}
	t.containerBadge.Set("")
	a.discoverContainers(ctx, t)
	go a.watchLatency(ctx, t, t.client, a.pingInterval, t.pingNudge)
	if a.openFilesOnHostID != "" && a.openFilesOnHostID == h.ID {
		a.openFilesOnHostID = ""
		t.lastDrawer = "files"
		a.lastDrawer.Set("files")
		a.setFilesOpen(t, true)
	}
	if t.filesOpen.Peek() {
		a.ensureFiles(t)
	}
	a.syncTabDrawers()
	a.saveSessionLayout()
	a.syncHostForwards(h.ID)
	if a.shouldAutoMonitor(h.ID) {
		t.monitorOpen.Set(true)
		a.startTabMonitor(t)
	}
}

func (a *app) addTabWithConn(h hosts.Host, conn shellConn, closer io.Closer) {
	a.addTabWithConnAt(h, conn, closer, 0)
}

func (a *app) addTabWithConnAt(h hosts.Host, conn shellConn, closer io.Closer, slot int) {
	a.nextID++
	_, stop := context.WithCancel(context.Background())
	t := &tab{id: a.nextID, host: h, conn: closer, stop: stop, restoreSlot: slot}
	t.initSignals()
	leaf, err := a.newPaneWithConn(t, nil, conn)
	if err != nil {
		stop()
		if closer != nil {
			_ = closer.Close()
		}
		a.notice.Set(locales.AppTerminalStartFailed(friendlyTerminalError(err)))
		return
	}
	t.root = leaf
	t.setFocus(leaf)
	t.emitTree()
	if slot > 0 {
		a.insertRestoredTab(t)
	} else {
		a.setTabs(append(slices.Clone(a.tabs), t), len(a.tabs))
	}
	if _, ok := a.hostByID(h.ID); ok {
		a.recordRecentHost(h.ID)
	}
	a.saveSessionLayout()
}

func (a *app) openSearch(t *tab) {
	if t == nil || t.focus == nil {
		return
	}
	p := t.focus
	p.initSignals()
	p.searchOpen.Set(true)
	if p.searchInput != nil && p.searchInput.Valid() {
		p.searchInput.Focus()
		p.searchInput.SetTextSelection(0, len([]rune(p.searchQuery.Peek())))
	}
	if q := p.searchQuery.Peek(); q != "" {
		p.term.Search(q)
	}
}

func (a *app) closeSearch(p *pane) {
	p.initSignals()
	p.searchOpen.Set(false)
	p.termEl.Focus()
	p.term.EndSearch()
}

func (a *app) terminalBaseFontSize() float32 {
	if a.settings.TerminalFontSize > 0 {
		return a.settings.TerminalFontSize
	}
	return 13
}

func (a *app) terminalFont() terminal.Font {
	size := min(max(a.terminalBaseFontSize()+a.terminalZoomOffset, 9), 28)
	return design.TerminalFontWith(
		a.settings.TerminalFontFamily,
		size,
		a.settings.TerminalLineHeight,
	)
}

func (a *app) terminalMinimumContrast() float32 {
	if a.settings.TerminalMinContrast >= 1 {
		return min(a.settings.TerminalMinContrast, 21)
	}
	return 0
}

// zoomTerminals 同步缩放所有已打开终端字号（不改动保险库里保存的基础字号）。
func (a *app) zoomTerminals(z terminal.Zoom) {
	base := a.terminalBaseFontSize()
	if z.Reset {
		if a.terminalZoomOffset == 0 {
			return
		}
		a.terminalZoomOffset = 0
		a.refreshTerminals()
		a.toast(ui.Toast{
			ID:      "terminal-zoom",
			Title:   locales.TerminalZoomResetToast(fmt.Sprintf("%g", base)),
			Timeout: 1200 * time.Millisecond,
		})
		return
	}
	if z.Steps == 0 {
		return
	}
	cur := base + a.terminalZoomOffset
	next := min(max(cur+float32(z.Steps), 9), 28)
	if next == cur {
		return
	}
	a.terminalZoomOffset = next - base
	a.refreshTerminals()
	a.toast(ui.Toast{
		ID:      "terminal-zoom",
		Title:   locales.TerminalZoomToast(fmt.Sprintf("%g", next)),
		Timeout: 1200 * time.Millisecond,
	})
}

func (a *app) terminalCursor() terminal.CursorStyle {
	switch a.settings.TerminalCursor {
	case "bar":
		return terminal.CursorBar
	case "underline":
		return terminal.CursorUnderline
	default:
		return terminal.CursorBlock
	}
}

// terminalScrollback 返回终端插件的 Scrollback 选项（单位是字节；0 表示插件默认的 10 MB）。
func (a *app) terminalScrollback() int {
	if mb := a.settings.TerminalScrollbackMB; mb > 0 {
		return mb << 20
	}
	return 0
}

func (a *app) terminalCopyOnSelect() terminal.CopyOnSelect {
	if a.settings.TerminalCopyOnSelect {
		return terminal.CopyOnSelectClipboard
	}
	return terminal.CopyOnSelectNone
}

func (a *app) terminalRightClick() terminal.RightClickAction {
	switch a.settings.TerminalRightClick {
	case "paste":
		return terminal.RightClickPaste
	case "copy_or_paste":
		return terminal.RightClickCopyOrPaste
	default:
		return terminal.RightClickContextMenu
	}
}

func (a *app) addTabWithLayout(h hosts.Host, client *sshconn.Client, shells []*sshconn.Shell, layout *savedPane, slot int) {
	a.addTabWithLayoutOptions(h, client, shells, layout, slot, false)
}

func (a *app) addTabWithLayoutOptions(h hosts.Host, client *sshconn.Client, shells []*sshconn.Shell, layout *savedPane, slot int, autoMonitor bool) {
	a.nextID++
	ctx, stop := context.WithCancel(a.vaultContext())
	t := &tab{id: a.nextID, host: h, client: client, stop: stop, restoreSlot: slot}
	t.initSignals()
	idx := 0
	root, err := a.restorePaneNode(t, shells, &idx, layout)
	if err != nil {
		stop()
		go func() {
			for _, s := range shells {
				s.Close()
			}
			client.Close()
		}()
		a.notice.Set(locales.AppTerminalStartFailed(friendlyTerminalError(err)))
		return
	}
	t.root = root
	t.setFocus(firstLeaf(root))
	t.emitTree()
	a.insertRestoredTab(t)
	if _, ok := a.hostByID(h.ID); ok {
		a.recordRecentHost(h.ID)
	}
	t.containerNext = time.Time{}
	t.containerBadge.Set("")
	a.discoverContainers(ctx, t)
	go a.watchLatency(ctx, t, t.client, a.pingInterval, t.pingNudge)
	if a.openFilesOnHostID != "" && a.openFilesOnHostID == h.ID {
		a.openFilesOnHostID = ""
		t.lastDrawer = "files"
		if a.current() == t {
			a.lastDrawer.Set("files")
		}
		a.setFilesOpen(t, true)
	}
	if t.filesOpen.Peek() {
		a.ensureFiles(t)
	}
	a.syncTabDrawers()
	a.saveSessionLayout()
	a.syncHostForwards(h.ID)
	if autoMonitor || a.shouldAutoMonitor(h.ID) {
		t.monitorOpen.Set(true)
		a.startTabMonitor(t)
	}
}

// stampExistingRestoreSlots 在追加打开工作区前，为当前已有标签按现有顺序补齐递增槽位并返回当前最大槽位，
// 保证并行连接完成的新工作区标签严格排在已有标签之后且保留各自内部顺序。
func (a *app) stampExistingRestoreSlots() int {
	maxSlot := 0
	for _, t := range a.tabs {
		if t.restoreSlot > maxSlot {
			maxSlot = t.restoreSlot
		}
	}
	for _, t := range a.tabs {
		if t.restoreSlot == 0 {
			maxSlot++
			t.restoreSlot = maxSlot
		}
	}
	return maxSlot
}

// insertRestoredTab 把标签放进标签栏。恢复会话的连接是并行建立的，先连上的不一定排在前面：
// 按上次会话里的位置插入，只有上次激活的那个标签连上时才切换过去，
// 免得恢复过程中用户刚切换的标签被抢走。普通连接（slot 为 0）照常放到最后并切换过去。
func (a *app) insertRestoredTab(t *tab) {
	t.initSignals()
	if t.restoreSlot == 0 {
		a.setTabs(append(slices.Clone(a.tabs), t), len(a.tabs))
		return
	}
	at := 0
	for _, other := range a.tabs {
		if other.restoreSlot > 0 && other.restoreSlot < t.restoreSlot {
			at++
		}
	}
	current := a.current()
	nextTabs := slices.Insert(slices.Clone(a.tabs), at, t)
	var nextActive int
	switch {
	case t.restoreSlot == a.restoreActive || current == nil:
		nextActive = at
	default:
		nextActive = slices.Index(nextTabs, current)
	}
	a.setTabs(nextTabs, nextActive)
}

func (a *app) restorePaneNode(t *tab, shells []*sshconn.Shell, idx *int, layout *savedPane) (*pane, error) {
	if layout == nil || (layout.First == nil && layout.Second == nil) {
		if *idx >= len(shells) {
			return nil, errors.New(locales.AppNotEnoughShells())
		}
		shell := shells[*idx]
		*idx++
		return a.newPane(t, shell)
	}
	first, err := a.restorePaneNode(t, shells, idx, layout.First)
	if err != nil {
		return nil, err
	}
	second, err := a.restorePaneNode(t, shells, idx, layout.Second)
	if err != nil {
		first.each(func(p *pane) { p.term.Close() })
		return nil, err
	}
	pct := layout.Percent
	if pct <= 0 || pct >= 100 {
		pct = 50
	}
	a.nextID++
	sp := &pane{
		id:       a.nextID,
		first:    first,
		second:   second,
		vertical: layout.Vertical,
	}
	sp.initSignals()
	sp.percent.Set(pct)
	return sp, nil
}

func (a *app) restoreLocalPaneNode(t *tab, layout *savedPane) (*pane, error) {
	if layout == nil || (layout.First == nil && layout.Second == nil) {
		return a.newPane(t, nil)
	}
	first, err := a.restoreLocalPaneNode(t, layout.First)
	if err != nil {
		return nil, err
	}
	second, err := a.restoreLocalPaneNode(t, layout.Second)
	if err != nil {
		first.each(func(p *pane) {
			if p.term != nil {
				p.term.Close()
			}
		})
		return nil, err
	}
	pct := layout.Percent
	if pct <= 0 || pct >= 100 {
		pct = 50
	}
	a.nextID++
	sp := &pane{
		id:       a.nextID,
		first:    first,
		second:   second,
		vertical: layout.Vertical,
	}
	sp.initSignals()
	sp.percent.Set(pct)
	return sp, nil
}

// openLocalTerminal 打开本机终端标签。若设置了默认本机终端 Profile，则自动应用。
func (a *app) openLocalTerminal() {
	a.openLocalTerminalWithProfile(a.defaultLocalProfile())
}

// openLocalTerminalWithProfile 使用指定的本机终端 Profile 打开标签（nil 表示系统默认 Shell）。
func (a *app) openLocalTerminalWithProfile(prof *localProfile) {
	a.openLocalTerminalWithLayoutAndProfile(nil, 0, prof)
}

// openLocalTerminalWithLayout 按分屏布局与槽位打开本机终端标签（slot 为 0 时按普通标签追加）。
func (a *app) openLocalTerminalWithLayout(layout *savedPane, slot int) {
	a.openLocalTerminalWithLayoutAndProfile(layout, slot, a.defaultLocalProfile())
}

func (a *app) openLocalTerminalWithLayoutAndProfile(layout *savedPane, slot int, prof *localProfile) {
	profCopy := cloneLocalProfile(prof)
	hostName := locales.AppLocalHostName()
	if profCopy != nil {
		if name := strings.TrimSpace(profCopy.Name); name != "" && name != locales.LocalTerminal() {
			hostName = name
		}
	}
	a.nextID++
	t := &tab{
		id:           a.nextID,
		local:        true,
		localProfile: profCopy,
		restoreSlot:  slot,
		// 标签名不用“本地终端”：侧栏的按钮已经叫这个名字，同一界面里可点击的文字不能重复。
		host: hosts.Host{
			ID:   "local",
			Name: hostName,
		},
	}
	t.initSignals()
	root, err := a.restoreLocalPaneNode(t, layout)
	if err != nil {
		a.notice.Set(locales.AppLocalTerminalStartFailed(friendlyTerminalError(err)))
		return
	}
	t.root = root
	t.setFocus(firstLeaf(root))
	t.emitTree()
	if slot > 0 {
		a.insertRestoredTab(t)
	} else {
		a.setTabs(append(slices.Clone(a.tabs), t), len(a.tabs))
	}
}

// createTerminal 创建终端控件。conn 为 nil 时是本地终端：插件在伪终端里运行本机 shell。
func (a *app) createTerminal(t *tab, p *pane, conn shellConn, shell *sshconn.Shell) (*terminal.Terminal, error) {
	p.initSignals()
	var term *terminal.Terminal
	var termRef atomic.Pointer[terminal.Terminal]
	opts := terminal.Options{
		Font:             a.terminalFont(),
		Theme:            a.terminalThemeFor(t.host, false),
		DarkTheme:        a.terminalThemeFor(t.host, true),
		Cursor:           a.terminalCursor(),
		Scrollback:       a.terminalScrollback(),
		CopyOnSelect:     a.terminalCopyOnSelect(),
		CopyVisibleOnly:  true, // 复制时省略 SGR 8 隐藏文本，避免把隐藏字符带入剪贴板
		RightClick:       a.terminalRightClick(),
		MinimumContrast:  a.terminalMinimumContrast(),
		Padding:          terminal.Padding{X: 10, Y: 8},
		ShellIntegration: true, // 支持 OSC 133 提示符标记：本地 zsh 自动注入，远端发送标记时在改宽前先清旧提示符避免重影
		NoExitMessage:    true, // Serval 已在顶栏和断开横幅显示会话结束并支持回车重连
		OnTitle: func(string) {
			a.post(func() {
				if p.term != term || !slices.Contains(a.tabs, t) || !a.vaultOpen() {
					return
				}
				a.syncPanePrompt(t, p)
			})
		},
		OnDirChange: func(string) {
			a.post(func() {
				if p.term != term || !slices.Contains(a.tabs, t) || !a.vaultOpen() {
					return
				}
				a.syncPanePrompt(t, p)
			})
		},
		OnZoom: func(z terminal.Zoom) bool {
			a.zoomTerminals(z)
			return true
		},
		OnShellStatus: func(st terminal.ShellStatus) {
			a.post(func() {
				if p.term != term || !slices.Contains(a.tabs, t) || !a.vaultOpen() {
					return
				}
				a.onPaneShellStatus(t, p, st)
			})
		},
		OnBell: func() {
			a.post(func() {
				if p.term != term || !slices.Contains(a.tabs, t) || !a.vaultOpen() {
					return
				}
				a.onPaneBell(t, p)
			})
		},
		OnNotify: func(title, body string) {
			a.post(func() {
				if p.term != term || !slices.Contains(a.tabs, t) || !a.vaultOpen() {
					return
				}
				a.onPaneOSCNotify(t, p, title, body)
			})
		},
		OnResize: func(cols, rows int) {
			if rec := p.castRec.Load(); rec != nil {
				_ = rec.WriteResize(cols, rows)
			}
		},
		OnExit: func(int) {
			a.post(func() {
				if p.term != term || !slices.Contains(a.tabs, t) || !a.vaultOpen() {
					return
				}
				a.paneEnded(t, p, shell)
			})
		},
		OnCopy: func(text string, by terminal.CopySource) {
			a.post(func() {
				if p.term != term || !slices.Contains(a.tabs, t) || !a.vaultOpen() {
					return
				}
				if strings.TrimSpace(text) != "" {
					a.lastCopiedText = text
					a.lastCopiedAt = time.Now()
					a.lastCopiedTabID = t.id
					a.lastCopiedPaneID = p.id
				}
				a.copied(by)
			})
		},
		OnSearch: func(s terminal.SearchStatus) {
			a.post(func() {
				if p.term != term || !slices.Contains(a.tabs, t) || !a.vaultOpen() {
					return
				}
				p.initSignals()
				p.searchStatus.Set(s)
			})
		},
		OnDrop: func(paths []string) bool {
			if a.isPaneReadOnly(p) {
				p.fileDrag.Set(false)
				a.notifyReadOnlyBlocked(p)
				return true
			}
			if len(paths) == 0 || t.local || t.client == nil || p.ended {
				return false
			}
			a.uploadDropped(t, p, paths)
			p.fileDrag.Set(false)
			return true
		},
	}
	opts.OnKey = func(mods ui.Modifiers, key ui.Key) bool {
		// MyGo 先处理终端键位，macOS 的 ⌘K 默认清屏。工作区快捷键优先，复制粘贴及普通终端按键仍交给插件。
		if mods != 0 && a.handleChromeShortcut(mods, key) {
			return true
		}
		// 会话已结束且不在自动重连中时，在终端按 Enter 直接触发重连。
		if mods == 0 && key == ui.KeyEnter && p.ended && !t.reconnecting && slices.Contains(a.tabs, t) {
			a.reconnect(t)
			return true
		}
		if a.isPaneReadOnly(p) {
			if readOnlyAllowedKey(mods, key) {
				return false
			}
			a.notifyReadOnlyBlocked(p)
			return true
		}
		if mods == 0 && a.consumeMobileModifiersForKey(p, key) {
			return true
		}
		// 远程字符流会经 Conn 的 onInput 镜像，只有本地终端需要在这里捕获键盘按键。
		if conn != nil || a.broadcastSource.Load() != int64(p.id) {
			return false
		}
		if b := localBroadcastBytes(mods, key); len(b) > 0 {
			a.mirrorBroadcast(p.id, b)
		}
		return false
	}
	opts.OnText = func(text string) bool {
		if text == "" {
			return false
		}
		if a.isPaneReadOnly(p) {
			a.notifyReadOnlyBlocked(p)
			return true
		}
		if a.consumeMobileModifiersForText(p, text) {
			return true
		}
		// 远程字符流会经 Conn 的 onInput 镜像，只有本地终端需要在这里转发输入法提交或纯文本按键。
		if conn == nil && a.broadcastSource.Load() == int64(p.id) {
			a.mirrorBroadcast(p.id, []byte(text))
		}
		return false
	}
	opts.OnPaste = func(d transfer.Data) bool {
		if a.isPaneReadOnly(p) {
			a.notifyReadOnlyBlocked(p)
			return true
		}
		return false
	}
	// 避免 typed nil (*sshconn.Shell)(nil) 赋给 interface 导致 conn != nil 误判
	if s, ok := conn.(*sshconn.Shell); ok && s == nil {
		conn = nil
	}
	// 只在有远程字符流时设置 Conn：值为 nil 的接口并不是 nil，
	// 终端插件会以为有连接，本地终端就打不开了。远程字符流外面套一层 zmodemConn 处理 rz/sz。
	var z *zmodemConn
	if conn != nil {
		z = newZmodemConnPaused(conn, func(s *zmodemSession) {
			a.post(func() { a.startZmodem(t, p, z, s) })
		})
		prompt := newPromptTracker()
		p.prompt = prompt
		log := p.log
		var sendLogon func()
		if shell != nil && strings.TrimSpace(t.host.LogonScript) != "" {
			script := strings.ReplaceAll(strings.TrimRight(t.host.LogonScript, "\r\n"), "\r\n", "\n") + "\n"
			var logonOnce sync.Once
			sendLogon = func() {
				logonOnce.Do(func() {
					time.AfterFunc(120*time.Millisecond, func() {
						a.post(func() {
							if p.term != term || term == nil || p.ended || !slices.Contains(a.tabs, t) || !a.vaultOpen() || a.isPaneReadOnly(p) {
								return
							}
							term.Send([]byte(script))
						})
					})
				})
			}
			time.AfterFunc(400*time.Millisecond, sendLogon)
		}
		z.readOnly.Store(a.isPaneReadOnly(p))
		z.onOutput = func(b []byte) {
			if sendLogon != nil && len(b) > 0 {
				sendLogon()
			}
			if rec := p.castRec.Load(); rec != nil {
				_ = rec.WriteOutput(b)
			}
			if u, d, changed := prompt.feed(b); changed {
				a.post(func() {
					if p.term != term || p.zconn != z || !slices.Contains(a.tabs, t) || !a.vaultOpen() {
						return
					}
					p.setPrompt(u, d)
					if t.filesOpen != nil && t.filesOpen.Peek() && t.focus == p {
						a.followCwd(t)
					}
				})
			}
			if log == nil {
				return
			}
			if err := log.write(b); err != nil {
				a.post(a.noteSessionLogError)
			}
		}
		// 回调在终端的输入 goroutine 上：回车发往远端前先捕获当前提示符快照，
		// 避免远端密码提示被回显或清屏覆盖后漏判。
		z.beforeInput = func(b []byte) func(ok bool) {
			var snap cmdPromptSnapshot
			hasNewline := bytes.IndexAny(b, "\r\n") >= 0
			if hasNewline {
				snap = captureCmdPromptSnapshot(termRef.Load())
			}
			cp := append([]byte(nil), b...)
			return func(ok bool) {
				if !ok {
					return
				}
				lines := p.feedCmdInput(cp)
				if len(lines) == 0 {
					return
				}
				a.post(func() {
					if p.term != term || p.zconn != z || !slices.Contains(a.tabs, t) || !a.vaultOpen() {
						return
					}
					for _, line := range lines {
						a.recordTerminalCommandLineWithSnapshot(t, p, line, snap)
					}
				})
			}
		}
		z.onInput = func(b []byte) {
			isBroadcast := a.broadcastSource.Load() == int64(p.id)
			if !isBroadcast {
				return
			}
			cp := append([]byte(nil), b...)
			a.post(func() {
				if p.term != term || p.zconn != z || !slices.Contains(a.tabs, t) || !a.vaultOpen() {
					return
				}
				a.mirrorBroadcast(p.id, cp)
			})
		}
		opts.Conn = z
		p.zconn = z
	} else if t.localProfile != nil {
		if err := applyLocalProfileOptions(&opts, t.localProfile); err != nil {
			return nil, err
		}
	}
	var err error
	term, err = terminal.New(opts)
	if err != nil {
		if z != nil {
			_ = z.pr.Close()
			_ = z.pw.Close()
			if p.zconn == z {
				p.zconn = nil
			}
		}
		return nil, err
	}
	termRef.Store(term)
	if z != nil {
		// 所有回调与 termRef 就绪后再启动读取 goroutine，避免回调竞态与建终端失败泄漏 goroutine。
		z.start()
	}
	return term, nil
}

func (a *app) newPane(t *tab, shell *sshconn.Shell) (*pane, error) {
	var conn shellConn
	if shell != nil {
		conn = shell
	}
	return a.newPaneWithConn(t, shell, conn)
}

func (a *app) newPaneWithConn(t *tab, shell *sshconn.Shell, conn shellConn) (*pane, error) {
	a.nextID++
	p := &pane{id: a.nextID, log: &sessionLog{}, shell: shell, conn: conn}
	p.initSignals()
	term, err := a.createTerminal(t, p, conn, shell)
	if err != nil {
		return nil, err
	}
	p.setTerm(term)
	if !t.local && (t.host.ReadOnlyOnConnect || (t.host.Production && a.settings.ProdReadOnlyOnConnect)) {
		p.setReadOnly(true)
	}
	a.ensureSessionLog(t, p)
	return p, nil
}

// terminalTheme 返回 windowDark 外观的窗口里终端应使用的配色。
// 用户手动指定外观时，无论窗口实际是明是暗都用同一套。
func (a *app) terminalTheme(windowDark bool) *terminal.Theme {
	dark := windowDark
	switch a.settings.Appearance {
	case appearanceLight:
		dark = false
	case appearanceDark:
		dark = true
	}
	themeName := a.settings.TerminalThemeLight
	if dark {
		themeName = a.settings.TerminalThemeDark
	}
	if themeName != "" {
		if th, err := terminal.GhosttyTheme(themeName); err == nil && th != nil {
			return th
		}
	}
	return design.Terminal(dark)
}

// terminalThemeFor 返回单台主机在 windowDark 外观下应使用的终端配色。
// 仅当主机显式手动配置了有效 TerminalTheme 时覆盖全局配色；生产主机不强制变红。
func (a *app) terminalThemeFor(h hosts.Host, windowDark bool) *terminal.Theme {
	if name := strings.TrimSpace(h.TerminalTheme); name != "" {
		if th, err := terminal.GhosttyTheme(name); err == nil && th != nil {
			return th
		}
	}
	return a.terminalTheme(windowDark)
}

// refreshTerminals 让所有运行中的终端应用最新的字体、配色、最低对比度、选中复制与右键行为设置。
func (a *app) refreshTerminals() {
	font := a.terminalFont()
	copyOnSelect := a.terminalCopyOnSelect()
	rightClick := a.terminalRightClick()
	minContrast := a.terminalMinimumContrast()
	for _, t := range a.tabs {
		light := a.terminalThemeFor(t.host, false)
		dark := a.terminalThemeFor(t.host, true)
		t.root.each(func(p *pane) {
			if p.term == nil {
				return
			}
			p.term.SetTheme(light, dark)
			p.term.SetFont(font)
			p.term.SetCopyOnSelect(copyOnSelect)
			p.term.SetRightClick(rightClick)
			p.term.SetMinimumContrast(minContrast)
		})
	}
}

// watchLatency 定期保活并记录延迟，直到会话关闭。
//
// 每次通知界面都会重建并重绘整个窗口，所以只在显示出来的内容真正变化时才通知：
// 实测 2 个会话每 5 秒各通知一次，空闲 CPU 从 0.15% 涨到 1.15%，而延迟显示其实一直没变。
//
// client 与 nudge 均由调用方在主线程上传入：t.client 会在重连时被主线程替换，后台不能读 t。
func (a *app) watchLatency(ctx context.Context, t *tab, client *sshconn.Client, pingInterval time.Duration, nudge <-chan struct{}) {
	interval := 5 * time.Second
	if pingInterval > 0 {
		interval = pingInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	shown, wasStalled, first := "", false, true
	for {
		pingCtx, cancel := context.WithTimeout(ctx, 2*interval)
		rtt, err := client.Ping(pingCtx)
		cancel()
		if ctx.Err() != nil {
			return
		}
		stalled := err != nil
		text := shown
		if !stalled {
			text = formatLatency(rtt)
		}
		if first || stalled != wasStalled || text != shown {
			first, shown, wasStalled = false, text, stalled
			a.post(func() {
				if ctx.Err() != nil {
					return // 这路保活已被取消（会话关闭或重连换了新连接），结果作废
				}
				t.initSignals()
				t.stalled = stalled
				t.stalledSig.Set(stalled)
				if !stalled {
					t.latency = rtt
					t.latencySig.Set(rtt)
				}
				if stalled && !t.reconnecting {
					a.startAutoReconnect(t)
				}
			})
		}
		if stalled {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-nudge:
		case <-ticker.C:
		}
	}
}

// each 遍历所有叶子窗格。
func (p *pane) each(fn func(*pane)) {
	if p == nil {
		return
	}
	if p.term != nil {
		fn(p)
		return
	}
	p.first.each(fn)
	p.second.each(fn)
}

// leaves 返回所有叶子窗格的数量。
func (p *pane) leaves() int {
	n := 0
	p.each(func(*pane) { n++ })
	return n
}

// leafList 按中序返回所有叶子窗格（保留渲染稳定挂载，不因拆分/关闭重挂兄弟终端）。
func (p *pane) leafList() []*pane {
	if p == nil {
		return nil
	}
	var out []*pane
	p.each(func(leaf *pane) {
		out = append(out, leaf)
	})
	return out
}

// splitList 按先序返回所有拆分内部节点。
func (p *pane) splitList() []*pane {
	if p == nil {
		return nil
	}
	var out []*pane
	var walk func(*pane)
	walk = func(cur *pane) {
		if cur == nil || cur.term != nil {
			return
		}
		out = append(out, cur)
		walk(cur.first)
		walk(cur.second)
	}
	walk(p)
	return out
}

// split 在当前窗格旁边打开一个新终端，复用同一条 SSH 连接。
//
// 同一个标签同时只处理一个拆分请求：连点按钮不应一下子多出好几个窗格，
// 而且上一个新窗格还没出现时，“当前窗格”也还没确定。
func (a *app) split(t *tab, vertical bool) {
	if t == nil || (!t.local && (t.client == nil || t.reconnecting)) || t.splitting {
		return
	}
	target := t.focus
	if target == nil {
		target = firstLeaf(t.root)
	}
	if target == nil {
		return
	}
	t.initSignals()
	client := t.client
	isLocal := t.local
	shellTimeout := a.shellTimeout()
	t.splitting = true
	t.splittingSig.Set(true)
	vctx := a.vaultContext()
	go func() {
		var shell *sshconn.Shell
		var err error
		if !isLocal && client != nil {
			shellCtx, cancelShell := context.WithTimeout(vctx, shellTimeout)
			shell, err = client.OpenShellContext(shellCtx, 80, 24)
			cancelShell()
		}
		if !a.post(func() {
			t.splitting = false
			t.splittingSig.Set(false)
			if vctx.Err() != nil || !a.vaultOpen() || !slices.Contains(a.tabs, t) || (!isLocal && (t.client != client || t.reconnecting)) {
				if shell != nil {
					go shell.Close()
				}
				return
			}
			if err != nil {
				a.notice.Set(locales.AppSplitPaneFailed(friendlySSHConnectReason(err)))
				return
			}
			// 异步打开 shell 期间原目标窗格可能已被关闭，按发起目标 → 当前焦点 → 首叶子的顺序回退。
			dst := target
			if dst == nil || !t.root.contains(dst) {
				dst = t.focus
			}
			if dst == nil || !t.root.contains(dst) {
				dst = firstLeaf(t.root)
			}
			if dst == nil {
				if shell != nil {
					go shell.Close()
				}
				return
			}
			leaf, err := a.newPane(t, shell)
			if err != nil {
				if shell != nil {
					go shell.Close()
				}
				a.notice.Set(locales.AppTerminalStartFailed(friendlyTerminalError(err)))
				return
			}
			// 叶子节点的指针必须保持不变：它的退出回调捕获了这个指针。
			prevFocus := t.focus
			a.nextID++
			sp := &pane{id: a.nextID, first: dst, second: leaf, vertical: vertical}
			sp.initSignals()
			sp.percent.Set(50)
			t.setFocus(leaf)
			if !t.replace(dst, sp) {
				t.setFocus(prevFocus)
				term := leaf.term
				go term.Close()
				return
			}
			// 新窗格还没加入广播。焦点已经移走，不能再把原来那个窗格的写入镜像出去。
			a.syncBroadcastSource()
			a.saveSessionLayout()
		}) && shell != nil {
			_ = shell.Close()
		}
	}()
}

// replace 把树里的 old 换成 replacement，返回是否找到并完成替换。
func (t *tab) replace(old, replacement *pane) bool {
	if old == nil || t.root == nil {
		return false
	}
	if t.root == old {
		t.root = replacement
		t.emitTree()
		return true
	}
	var walk func(*pane) bool
	walk = func(p *pane) bool {
		if p == nil || p.term != nil {
			return false
		}
		switch old {
		case p.first:
			p.first = replacement
			return true
		case p.second:
			p.second = replacement
			return true
		default:
			return walk(p.first) || walk(p.second)
		}
	}
	if !walk(t.root) {
		return false
	}
	t.emitTree()
	return true
}

// closeFocused 关闭当前窗格；最后一个窗格关闭时关闭整个标签。
func (a *app) closeFocused(t *tab) {
	if t == nil {
		return
	}
	a.closePane(t, t.focus)
}

// closePane 关闭指定窗格；若为标签内唯一窗格则关闭整个标签页。
func (a *app) closePane(t *tab, closing *pane) {
	if t == nil || closing == nil {
		return
	}
	if t.root == closing {
		a.closeTab(t)
		return
	}
	a.removeBroadcast(closing.id)
	var parent *pane
	var walk func(*pane)
	walk = func(p *pane) {
		if p.term != nil {
			return
		}
		if p.first == closing || p.second == closing {
			parent = p
			return
		}
		walk(p.first)
		walk(p.second)
	}
	walk(t.root)
	if parent == nil {
		return
	}
	sibling := parent.first
	if sibling == closing {
		sibling = parent.second
	}
	var nextFocus *pane
	if t.focus == closing || t.focus == nil {
		// 焦点若在已关闭窗格上，落到兄弟分支的第一个叶子。
		sibling.each(func(p *pane) {
			if nextFocus == nil {
				nextFocus = p
			}
		})
	}
	if nextFocus != nil {
		t.setFocus(nextFocus)
	}
	t.replace(parent, sibling)
	if nextFocus != nil {
		nextFocus.termEl.Focus()
	}
	// removeBroadcast 时焦点可能还在要关掉的窗格上，这里按新焦点再算一次镜像源。
	a.syncBroadcastSource()
	a.saveSessionLayout()
	if closing.log != nil {
		closing.log.close()
	}
	a.stopPaneRecording(closing, false)
	term := closing.term
	go term.Close()
}

// focusPaneStep 在当前标签页的分屏叶子窗格之间按前后顺序切换焦点。
func (a *app) focusPaneStep(t *tab, delta int) {
	if t == nil || t.root == nil {
		return
	}
	var leaves []*pane
	t.root.each(func(p *pane) { leaves = append(leaves, p) })
	if len(leaves) < 2 {
		return
	}
	cur := slices.Index(leaves, t.focus)
	if cur < 0 {
		cur = 0
	}
	next := leaves[(cur+delta%len(leaves)+len(leaves))%len(leaves)]
	t.setFocus(next)
	next.termEl.Focus()
	a.syncBroadcastSource()
	a.saveSessionLayout()
}

// reconnect 用同样的主机信息重新连接，替换已断开的标签。
func (a *app) reconnect(t *tab) {
	if t.local {
		prof := cloneLocalProfile(t.localProfile)
		a.closeTab(t)
		if slices.Contains(a.tabs, t) {
			return
		}
		a.openLocalTerminalWithProfile(prof)
		return
	}
	if t.containerExec != "" {
		cmd := t.containerExec
		cname := t.containerName
		client := t.client
		hostCopy := t.host
		if cname == "" {
			cname = hostCopy.Name
		}
		a.closeTab(t)
		if slices.Contains(a.tabs, t) {
			return
		}
		if client == nil || !slices.ContainsFunc(a.tabs, func(other *tab) bool { return other.client == client }) {
			a.notice.Set(locales.ContainerParentClosed())
			return
		}
		var parent *tab
		for _, other := range a.tabs {
			if other.client == client && other.containerExec == "" {
				parent = other
				break
			}
			if other.client == client && parent == nil {
				parent = other
			}
		}
		a.spawnContainerTab(parent, cname, cmd)
		return
	}
	h := t.host
	a.closeTab(t)
	if slices.Contains(a.tabs, t) {
		return
	}
	a.connect(h, nil)
}

func (a *app) reconnectDelay(attempt int) time.Duration {
	if a.reconnectBaseDelay > 0 {
		return a.reconnectBaseDelay
	}
	sec := 1
	if attempt > 1 {
		sec = 1 << (attempt - 1)
	}
	if sec > 30 {
		sec = 30
	}
	return time.Duration(sec) * time.Second
}

func (a *app) cancelReconnect(t *tab) {
	if t.reconnectTimer != nil {
		t.reconnectTimer.Stop()
		t.reconnectTimer = nil
	}
	if t.reconnectCancel != nil {
		t.reconnectCancel()
		t.reconnectCancel = nil
	}
	t.reconnectCtx = nil
	t.reconnecting = false
	t.reconnectAttempt = 0
	t.emitReconnect()
	t.root.each(func(p *pane) {
		p.setEnded(true)
	})
	if t.focus != nil {
		t.focus.termEl.Focus()
	}
}

func (a *app) startAutoReconnect(t *tab) {
	if t.reconnecting || !slices.Contains(a.tabs, t) {
		return
	}
	// 容器标签共享宿主机连接，不能进入宿主机自动重连（否则重连后会误连宿主机并空指针崩溃）。
	if t.containerExec != "" {
		a.showSessionEnded(t)
		return
	}
	t.reconnecting = true
	t.reconnectAttempt = 1
	t.emitReconnect()
	ctx, cancel := context.WithCancel(a.vaultContext())
	t.reconnectCtx = ctx
	t.reconnectCancel = cancel
	a.retryReconnect(ctx, t, 1)
}

// reconnectRetryable 报告这个错误值不值得自动重试。只有网络类错误会自己好起来；
// 认证失败、主机密钥变化（可能有人冒充服务器）、用户拒绝信任，重试只会重复失败，
// 主机密钥变化时一直重试还会掩盖安全问题。
func reconnectRetryable(err error) bool {
	var changed *sshconn.HostKeyChangedError
	switch {
	case errors.As(err, &changed),
		errors.Is(err, sshconn.ErrHostKeyRejected),
		errors.Is(err, sshconn.ErrAuthFailed),
		errors.Is(err, sshconn.ErrNoAuthMethod),
		errors.Is(err, sshconn.ErrKeyEncrypted),
		errors.Is(err, sshconn.ErrBadPassphrase):
		return false
	}
	return true
}

// stopReconnect 停止自动重连，把原因告诉用户。会话保持“已结束”，用户可以点“重新连接”，
// 走完整的连接流程（重新输入密码、核对指纹）。
func (a *app) stopReconnect(t *tab, err error) {
	a.cancelReconnect(t)
	var changed *sshconn.HostKeyChangedError
	if errors.As(err, &changed) {
		a.notice.Set(locales.AppHostKeyMismatchReconnect(t.host.Name))
		return
	}
	a.notice.Set(locales.AppReconnectStopped(t.host.Name, friendlySSHConnectReason(err)))
}

func (a *app) shellTimeout() time.Duration {
	if a.openShellTimeout > 0 {
		return a.openShellTimeout
	}
	return 15 * time.Second
}

type reconnectPaneSpec struct {
	pane *pane
	cols int
	rows int
}

func (a *app) retryReconnect(ctx context.Context, t *tab, attempt int) {
	if ctx.Err() != nil || !t.reconnecting || !slices.Contains(a.tabs, t) {
		return
	}
	t.reconnectAttempt = attempt
	t.emitReconnect()
	cfg, _, _, _, err := a.prepareDialConfig(ctx, t.host, nil)
	if err != nil {
		// 主机配置本身有问题（私钥被删、跳板机写错），重试不会好转。
		a.stopReconnect(t, err)
		return
	}
	var specs []reconnectPaneSpec
	if t.root != nil {
		t.root.each(func(p *pane) {
			cols, rows := 80, 24
			if p.term != nil {
				if c, r := p.term.Size(); c > 0 && r > 0 {
					cols, rows = c, r
				}
			}
			specs = append(specs, reconnectPaneSpec{pane: p, cols: cols, rows: rows})
		})
	}
	shellTimeout := a.shellTimeout()
	go func() {
		client, err := sshconn.Dial(ctx, cfg)
		var shells map[*pane]*sshconn.Shell
		if err == nil {
			shells = make(map[*pane]*sshconn.Shell, len(specs))
			for _, spec := range specs {
				shellCtx, cancelShell := context.WithTimeout(ctx, shellTimeout)
				sh, sErr := client.OpenShellContext(shellCtx, spec.cols, spec.rows)
				cancelShell()
				if sErr != nil {
					for _, opened := range shells {
						opened.Close()
					}
					client.Close()
					client = nil
					shells = nil
					err = sErr
					break
				}
				shells[spec.pane] = sh
			}
		}
		closeResources := func() {
			if client != nil || len(shells) > 0 {
				go func() {
					for _, sh := range shells {
						sh.Close()
					}
					if client != nil {
						client.Close()
					}
				}()
			}
		}
		if !a.post(func() {
			if ctx.Err() != nil || !t.reconnecting || !slices.Contains(a.tabs, t) || !a.vaultOpen() {
				closeResources()
				return
			}
			if err != nil {
				if !reconnectRetryable(err) {
					a.stopReconnect(t, err)
					return
				}
				delay := a.reconnectDelay(attempt)
				if t.reconnectTimer != nil {
					t.reconnectTimer.Stop()
				}
				t.reconnectTimer = time.AfterFunc(delay, func() {
					a.post(func() { a.retryReconnect(ctx, t, attempt+1) })
				})
				return
			}
			a.finishReconnect(t, client, shells)
		}) {
			closeResources()
		}
	}()
}

func (a *app) finishReconnect(t *tab, client *sshconn.Client, shells map[*pane]*sshconn.Shell) {
	t.initSignals()
	if t.reconnectTimer != nil {
		t.reconnectTimer.Stop()
		t.reconnectTimer = nil
	}
	t.reconnecting = false
	t.reconnectAttempt = 0
	t.stalled = false
	t.stalledSig.Set(false)
	t.emitReconnect()
	if t.reconnectCancel != nil {
		t.reconnectCancel()
		t.reconnectCancel = nil
	}
	t.reconnectCtx = nil
	a.closeInspectionPanels(t)
	oldClient := t.client
	t.client = client
	// 取消远程监听要走旧连接，所以先关转发再关旧连接，端口释放后再在新连接上打开。
	a.stopTunnelsForTab(t.id, func() {
		oldShared := oldClient != nil && slices.ContainsFunc(a.tabs, func(other *tab) bool {
			return other != t && other.client == oldClient
		})
		if oldClient != nil && !oldShared {
			go oldClient.Close()
		}
		if a.vaultOpen() && slices.Contains(a.tabs, t) && t.client == client && !t.reconnecting {
			a.syncHostForwards(t.host.ID)
		}
	})
	if t.files != nil {
		oldFiles := t.files
		t.files = nil
		t.listGen++
		t.loadingDir = ""
		go oldFiles.Close()
	}
	t.remoteHome = ""
	t.userInfos = nil
	if t.filesOpen.Peek() && a.current() == t {
		a.ensureFiles(t)
	}
	if t.stop != nil {
		t.stop()
	}
	ctx, stop := context.WithCancel(a.vaultContext())
	t.stop = stop
	t.containerNext = time.Time{}
	t.containerBadge.Set("")
	a.discoverContainers(ctx, t)
	go a.watchLatency(ctx, t, t.client, a.pingInterval, t.pingNudge)
	if t.monitorOpen.Peek() {
		a.stopTabMonitor(t)
		a.startTabMonitor(t)
	}

	t.root.each(func(p *pane) {
		shell := shells[p]
		delete(shells, p)
		if shell == nil {
			p.setEnded(true)
			return
		}
		oldTerm := p.term
		term, err := a.createTerminal(t, p, shell, shell)
		if err != nil {
			go shell.Close()
			p.setEnded(true)
			return
		}
		p.setTerm(term)
		if oldTerm != nil {
			go oldTerm.Close()
		}
		p.shell = shell
		p.conn = shell
		p.setZmodem(nil)
		if p.zconn != nil {
			p.zconn.readOnly.Store(a.isPaneReadOnly(p))
		}
		p.setEnded(false)
		p.lastTermDir, p.lastTermTitle = "", ""
		p.setPrompt("", "")
		a.ensureSessionLog(t, p)
	})
	t.emitTree()
	if len(shells) > 0 {
		go func() {
			for _, sh := range shells {
				sh.Close()
			}
		}()
	}
	a.saveSessionLayout()
}

func savePane(p *pane) *savedPane {
	if p == nil {
		return nil
	}
	if p.term != nil {
		return &savedPane{}
	}
	pct := float32(50)
	if p.percent != nil {
		pct = p.percent.Peek()
	}
	return &savedPane{
		Vertical: p.vertical,
		Percent:  pct,
		First:    savePane(p.first),
		Second:   savePane(p.second),
	}
}

func (a *app) saveSessionLayout() {
	if a.local.DisableRestoreSession {
		return
	}
	if len(a.tabs) == 0 {
		if a.local.SavedSession != nil {
			next := a.local
			next.SavedSession = nil
			_ = a.saveLocal(next)
		}
		return
	}
	tabs := make([]savedTab, 0, len(a.tabs))
	for _, t := range a.tabs {
		if t.containerExec != "" {
			continue
		}
		tabs = append(tabs, savedTab{
			HostID: t.host.ID,
			Root:   savePane(t.root),
		})
	}
	next := a.local
	next.SavedSession = &savedSession{
		Tabs:   tabs,
		Active: a.active,
	}
	_ = a.saveLocal(next)
}

func (a *app) restoreSession() {
	if !a.hasPost() || a.local.DisableRestoreSession || a.local.SavedSession == nil || len(a.local.SavedSession.Tabs) == 0 {
		return
	}
	// 各台主机并行连接。需要密码或核对指纹的主机会各自弹出询问。
	session := a.local.SavedSession
	a.restoreActive = session.Active + 1
	for i, st := range session.Tabs {
		h, ok := a.hostByID(st.HostID)
		if !ok {
			continue
		}
		a.connectWithLayout(h, nil, st.Root, i+1)
	}
}

func firstLeaf(p *pane) *pane {
	if p == nil || p.term != nil {
		return p
	}
	return firstLeaf(p.first)
}

// copied 在终端复制内容后给出提示。远端程序写剪贴板（OSC 52）要单独说明：
// 用户没有动手，剪贴板却变了，这件事应该让用户知道。
func (a *app) copied(by terminal.CopySource) {
	if by == terminal.CopyProgram {
		a.toast(ui.Toast{ID: "copy", Title: locales.AppRemoteClipboard()})
		return
	}
	a.toast(ui.Toast{ID: "copy", Title: locales.AppCopied()})
}

// paneEnded 处理窗格里的 shell 退出。
//
// 用户主动关闭窗格或标签时，终端也会退出，但这时窗格已经从树里移除，不应再弹提示；
// 只有“自己结束”的会话才提示。整个标签的窗格都结束时，提示里给出“重新连接”。
//
// shell 是退出的那个终端所连的 shell。重连成功后旧终端才被关闭，它的退出事件会迟到，
// 这时窗格里已经换成了新 shell，必须忽略，否则会把正常工作的新会话当成断线再重连一次。
func (a *app) paneEnded(t *tab, p *pane, shell *sshconn.Shell) {
	if !slices.Contains(a.tabs, t) || !t.root.contains(p) || p.shell != shell {
		return
	}
	p.setEnded(true)
	a.stopPaneRecording(p, true)
	// 会话已经结束，再往里送命令没有意义。重连成功后不会自动加回广播。
	a.removeBroadcast(p.id)
	if t.reconnecting {
		return
	}
	allEnded := true
	t.root.each(func(q *pane) { allEnded = allEnded && q.ended })
	if !allEnded {
		a.toast(ui.Toast{Title: locales.AppPaneEnded(t.host.Name)})
		return
	}
	// 保活已经失败，肯定是断线。否则看远端有没有发来退出状态：用户输入 exit 时有，断线时没有
	// （见 sshconn.Shell.Exited）。在后台等，不阻塞界面；不靠 ping，高延迟链路上 ping 慢不代表断线。
	if t.containerExec != "" {
		a.showSessionEnded(t)
		return
	}
	if t.stalled {
		a.startAutoReconnect(t)
		return
	}
	if shell == nil {
		a.showSessionEnded(t)
		return
	}
	go func() {
		exited := shell.Exited(3 * time.Second)
		a.post(func() {
			if !slices.Contains(a.tabs, t) || t.reconnecting || p.shell != shell {
				return
			}
			if !exited && t.containerExec == "" {
				a.startAutoReconnect(t)
				return
			}
			a.showSessionEnded(t)
		})
	}()
}

// showSessionEnded 提示远端会话已经结束，提供重新连接。
func (a *app) showSessionEnded(t *tab) {
	a.toast(ui.Toast{
		ID:       fmt.Sprintf("ended:%d", t.id),
		Title:    locales.AppSessionEnded(t.host.Name),
		Action:   locales.Reconnect(),
		OnAction: func() { a.reconnect(t) },
		Timeout:  8 * time.Second,
	})
}

// contains 报告 target 是否在这棵窗格树里。
func (p *pane) contains(target *pane) bool {
	found := false
	p.each(func(q *pane) { found = found || q == target })
	return found
}

// syncPaneTermMeta 从终端同步工作目录和提示符标题到窗格信号（仅在非绑定上下文调用）。
func syncPaneTermMeta(t *tab, p *pane) bool {
	if p == nil || p.term == nil {
		return false
	}
	p.initSignals()
	changed := false
	user, dir := p.promptUser, p.promptDir
	if termDir := p.term.Dir(); termDir != p.lastTermDir {
		p.lastTermDir = termDir
		if termDir != "" && dir != termDir {
			dir = termDir
			changed = true
		}
	}
	if termTitle := p.term.Title(); termTitle != p.lastTermTitle {
		p.lastTermTitle = termTitle
		if u, d, ok := parsePromptTitle(termTitle); ok {
			userChanged := u != user
			if userChanged {
				user = u
				changed = true
			}
			if d != "" && (p.lastTermDir == "" || userChanged) && d != dir {
				dir = d
				changed = true
			}
		}
	}
	if changed || p.promptUserSig.Peek() != user || p.promptDirSig.Peek() != dir {
		p.setPrompt(user, dir)
	}
	return changed
}

// syncPanePrompt 在主线程同步终端提示符状态，并在文件抽屉已展开时跟随最新目录。
func (a *app) syncPanePrompt(t *tab, p *pane) {
	if syncPaneTermMeta(t, p) && t != nil && t.filesOpen != nil && t.filesOpen.Peek() && t.focus == p {
		a.followCwd(t)
	}
}

// panePromptDisplay 为界面绑定只读返回窗格用户与目录（不写任何信号）。
func panePromptDisplay(t *tab, p *pane) (user, dir string) {
	if p != nil {
		p.initSignals()
		user = p.promptUserSig.Get()
		dir = p.promptDirSig.Get()
		if p.term != nil {
			if termDir := p.term.Dir(); termDir != "" && termDir != p.lastTermDir {
				dir = termDir
			}
			if termTitle := p.term.Title(); termTitle != "" && termTitle != p.lastTermTitle {
				if u, d, ok := parsePromptTitle(termTitle); ok {
					if u != "" {
						user = u
					}
					if d != "" && dir == "" {
						dir = d
					}
				}
			}
		}
	}
	if user == "" && t != nil {
		t.initSignals()
		h := t.hostSig.Get()
		if t.local {
			user = localUsername()
		} else {
			user = h.User
		}
	}
	return user, dir
}

// paneUserAndDir 返回窗格当前登录用户和工作目录。
// 优先采用终端上报或提示符解析的实时状态，未识别到用户时回退到会话初始登录用户。
func paneUserAndDir(t *tab, p *pane) (user, dir string) {
	if p != nil {
		syncPaneTermMeta(t, p)
		user, dir = p.promptUser, p.promptDir
	}
	if user == "" && t != nil {
		if t.local {
			user = localUsername()
		} else {
			user = t.host.User
		}
	}
	return user, dir
}
