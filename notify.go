package main

import (
	"fmt"
	"serval/core/ai"
	"serval/core/vault"
	"serval/locales"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

const (
	defaultNotifyMinSeconds = 10
	maxPromptRows           = 256
	maxLastCmdOutputBytes   = 256 << 10
	bellNotifyCooldown      = 3 * time.Second
)

var notifyMinChoices = []int{5, 10, 30, 60}

func notifyMinLabels() []string {
	return []string{
		locales.SetNotifySeconds(5),
		locales.SetNotifySeconds(10),
		locales.SetNotifySeconds(30),
		locales.SetNotifySeconds(60),
	}
}

type desktopNotificationAction struct {
	ID         string
	Title      string
	Foreground bool
}

type desktopNotification struct {
	ID       string
	Title    string
	Subtitle string
	Body     string
	Group    string
	Actions  []desktopNotificationAction
}

func (a *app) notifyThreshold() time.Duration {
	sec := a.local.NotifyMinSeconds
	if sec <= 0 {
		sec = defaultNotifyMinSeconds
	}
	return time.Duration(sec) * time.Second
}

func (a *app) isWindowFocused() bool {
	if a.windowActive != nil {
		return a.windowActive()
	}
	if a.uiCtx != nil {
		return a.uiCtx.WindowActive().Peek()
	}
	return true
}

func (a *app) shouldNotifyTab(t *tab) bool {
	if a.local.DisableNotifications {
		return false
	}
	if !a.isWindowFocused() {
		return true
	}
	return t != nil && a.current() != t
}

func (a *app) emitDesktopNotification(n desktopNotification) {
	if a.local.DisableNotifications || a.sendNotification == nil {
		return
	}
	_ = a.sendNotification(n)
}

func (a *app) clearUnreadForTab(t *tab) {
	if t == nil {
		return
	}
	t.initSignals()
	if t.unreadBadge.Peek() != "" {
		t.unreadBadge.Set("")
	}
}

func (a *app) onPaneShellStatus(t *tab, p *pane, st terminal.ShellStatus) {
	if p == nil || p.term == nil || !slices.Contains(a.tabs, t) {
		return
	}
	switch st.Phase {
	case terminal.ShellRunning:
		lines := splitTerminalLines(p.term.Text())
		p.cmdRunning = true
		p.cmdStartedAt = a.now()
		p.cmdStartLineCount = len(lines)
		if len(lines) > 0 {
			p.cmdStartAnchor = lines[len(lines)-1]
		} else {
			p.cmdStartAnchor = ""
		}
	case terminal.ShellIdle:
		row, alt := p.term.CursorRow()
		if !alt && row >= 0 {
			p.recordPromptRow(row)
		}
		if !p.cmdRunning {
			return
		}
		elapsed := a.now().Sub(p.cmdStartedAt)
		p.cmdRunning = false
		text := p.term.Text()
		if out := extractLastCommandOutput(p.cmdStartLineCount, p.cmdStartAnchor, text); out != "" {
			p.lastCmdOutput = out
			p.hasLastCmdOutput = true
		} else if st.HasExitCode {
			p.lastCmdOutput = ""
			p.hasLastCmdOutput = false
		}
		p.lastCmdExitCode = st.ExitCode
		if !st.HasExitCode {
			return
		}
		if elapsed < a.notifyThreshold() || !a.shouldNotifyTab(t) {
			return
		}
		t.initSignals()
		badge := "ok"
		if st.ExitCode != 0 {
			badge = "err"
		}
		if a.current() != t || !a.isWindowFocused() {
			t.unreadBadge.Set(badge)
		}
		name := tabLabel(t)
		durStr := formatCommandDuration(elapsed)
		title := locales.NotifyCmdDoneTitle(name)
		body := locales.NotifyCmdDoneOK(durStr)
		if st.ExitCode != 0 {
			title = locales.NotifyCmdFailedTitle(name)
			body = locales.NotifyCmdDoneFail(st.ExitCode, durStr)
		}
		a.emitDesktopNotification(desktopNotification{
			ID:    fmt.Sprintf("tab:%d:pane:%d:cmd", t.id, p.id),
			Title: title,
			Body:  body,
			Group: "serval-cmd",
			Actions: []desktopNotificationAction{
				{ID: "view", Title: locales.NotifyActionView(), Foreground: true},
			},
		})
	}
}

func (a *app) onPaneBell(t *tab, p *pane) {
	if p == nil || !slices.Contains(a.tabs, t) {
		return
	}
	if !a.shouldNotifyTab(t) {
		return
	}
	now := a.now()
	if !p.lastBellNotifyAt.IsZero() && now.Sub(p.lastBellNotifyAt) < bellNotifyCooldown {
		return
	}
	p.lastBellNotifyAt = now
	t.initSignals()
	if a.current() != t || !a.isWindowFocused() {
		if t.unreadBadge.Peek() == "" {
			t.unreadBadge.Set("bell")
		}
	}
	a.emitDesktopNotification(desktopNotification{
		ID:    fmt.Sprintf("tab:%d:pane:%d:bell", t.id, p.id),
		Title: locales.NotifyBellTitle(tabLabel(t)),
		Body:  locales.NotifyBellBody(),
		Group: "serval-bell",
		Actions: []desktopNotificationAction{
			{ID: "view", Title: locales.NotifyActionView(), Foreground: true},
		},
	})
}

func (a *app) onPaneOSCNotify(t *tab, p *pane, title, body string) {
	if p == nil || !slices.Contains(a.tabs, t) {
		return
	}
	if !a.shouldNotifyTab(t) {
		return
	}
	title = truncateNotifyText(title, 80)
	body = truncateNotifyText(body, 200)
	if title == "" {
		title = tabLabel(t)
	}
	if body == "" {
		body = locales.NotifyOSCDefaultBody()
	}
	t.initSignals()
	if a.current() != t || !a.isWindowFocused() {
		if t.unreadBadge.Peek() == "" {
			t.unreadBadge.Set("bell")
		}
	}
	a.emitDesktopNotification(desktopNotification{
		ID:    fmt.Sprintf("tab:%d:pane:%d:cmd", t.id, p.id),
		Title: title,
		Body:  body,
		Group: "serval-osc",
		Actions: []desktopNotificationAction{
			{ID: "view", Title: locales.NotifyActionView(), Foreground: true},
		},
	})
}

func (a *app) notifyAIApproval(tabID int, command string) {
	t := a.tabByID(tabID)
	needNotify := !a.isWindowFocused() || !a.ai.open.Peek() || (t != nil && a.current() != t)
	if !needNotify || a.local.DisableNotifications {
		return
	}
	hostName := locales.AppLocalHostName()
	if t != nil {
		hostName = tabLabel(t)
	}
	_, _, redactRx := a.compiledAIRegexes()
	redacted, _ := ai.RedactSecretsWithCustom(strings.TrimSpace(command), redactRx)
	body := truncateNotifyText(redacted, 120)
	if body == "" {
		body = locales.NotifyAIApprovalBody()
	}
	a.emitDesktopNotification(desktopNotification{
		ID:       fmt.Sprintf("tab:%d:ai", tabID),
		Title:    locales.NotifyAIApprovalTitle(hostName),
		Body:     body,
		Group:    "serval-ai",
		Actions:  []desktopNotificationAction{{ID: "review", Title: locales.NotifyActionReview(), Foreground: true}},
		Subtitle: hostName,
	})
}

func (a *app) handleNotificationClick(id string) {
	a.handleNotificationAction(id, "view")
}

func (a *app) handleNotificationAction(id, _ string) {
	if a.focusWindow != nil {
		a.focusWindow()
	}
	if a.vault == nil || a.vault.State() == vault.Locked || a.vaultLocked.Peek() {
		return
	}
	tabID, paneID, kind, ok := parseNotificationID(id)
	if !ok {
		return
	}
	t := a.tabByID(tabID)
	if t == nil {
		return
	}
	a.activateTab(t)
	if paneID > 0 && t.root != nil {
		var target *pane
		t.root.each(func(p *pane) {
			if p.id == paneID {
				target = p
			}
		})
		if target != nil {
			t.setFocus(target)
			target.termEl.Focus()
			a.syncBroadcastSource()
		}
	}
	if kind == "ai" {
		if !a.ai.open.Peek() {
			a.openAI()
		}
	}
}

func parseNotificationID(id string) (tabID, paneID int, kind string, ok bool) {
	parts := strings.Split(id, ":")
	if len(parts) == 3 && parts[0] == "tab" && parts[2] == "ai" {
		tid, err := strconv.Atoi(parts[1])
		if err != nil || tid <= 0 {
			return 0, 0, "", false
		}
		return tid, 0, "ai", true
	}
	if len(parts) == 5 && parts[0] == "tab" && parts[2] == "pane" {
		tid, err1 := strconv.Atoi(parts[1])
		pid, err2 := strconv.Atoi(parts[3])
		if err1 != nil || err2 != nil || tid <= 0 || pid <= 0 {
			return 0, 0, "", false
		}
		return tid, pid, parts[4], true
	}
	return 0, 0, "", false
}

func (p *pane) recordPromptRow(row int) {
	if n := len(p.promptRows); n > 0 {
		if p.promptRows[n-1] == row {
			return
		}
		if row < p.promptRows[n-1] {
			// 清屏或缓冲区重置后行号回退，丢弃失效的旧标记。
			p.promptRows = p.promptRows[:0]
		}
	}
	p.promptRows = append(p.promptRows, row)
	if len(p.promptRows) > maxPromptRows {
		p.promptRows = append([]int(nil), p.promptRows[len(p.promptRows)-maxPromptRows:]...)
	}
}

func nextPromptTarget(rows []int, currentTop, dir int) (int, bool) {
	if len(rows) == 0 {
		return 0, false
	}
	if dir < 0 {
		for i := len(rows) - 1; i >= 0; i-- {
			if rows[i] < currentTop {
				return rows[i], true
			}
		}
		return 0, false
	}
	for _, r := range rows {
		if r > currentTop {
			return r, true
		}
	}
	return 0, false
}

func (a *app) jumpPrompt(t *tab, dir int) {
	if t == nil || t.focus == nil || t.focus.term == nil {
		return
	}
	p := t.focus
	vp := p.term.Viewport()
	if vp.Alt {
		return
	}
	if len(p.promptRows) == 0 {
		a.toast(ui.Toast{Title: locales.NotifyNoPromptMarkers()})
		return
	}
	target, ok := nextPromptTarget(p.promptRows, vp.Top, dir)
	if !ok {
		return
	}
	p.term.ScrollToRow(target)
}

func (a *app) copyLastCommandOutput(t *tab) {
	if t == nil || t.focus == nil {
		return
	}
	p := t.focus
	if !p.hasLastCmdOutput || p.lastCmdOutput == "" {
		a.toast(ui.Toast{Title: locales.NotifyNoLastCmdOutput()})
		return
	}
	if a.uiCtx != nil {
		a.uiCtx.WriteClipboard(p.lastCmdOutput)
	}
	a.lastCopiedText = p.lastCmdOutput
	a.lastCopiedAt = a.now()
	a.lastCopiedTabID = t.id
	a.lastCopiedPaneID = p.id
	a.toast(ui.Toast{Title: locales.NotifyLastCmdOutputCopied()})
}

func splitTerminalLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// extractLastCommandOutput 根据命令启动时的行数与锚点，从当前终端全文中提取上一条命令的输出。
// 跳过首行（命令本身）与末行（结束后的新提示符），并对结果做上限截断。
func extractLastCommandOutput(startLines int, startAnchor, currentText string) string {
	lines := splitTerminalLines(currentText)
	if len(lines) == 0 {
		return ""
	}
	startIdx := startLines
	if startIdx < 0 {
		startIdx = 0
	}
	if startAnchor != "" {
		if startIdx > 0 && startIdx <= len(lines) {
			// 若提示符行已追加用户输入命令（如 "$ " -> "$ ls"），仍视为命中；否则回溯锚点。
			if lines[startIdx-1] != startAnchor && !strings.HasPrefix(lines[startIdx-1], startAnchor) {
				found := -1
				for i := len(lines) - 1; i >= 0; i-- {
					if lines[i] == startAnchor {
						found = i
						break
					}
				}
				if found >= 0 {
					startIdx = found + 1
				} else {
					startIdx = 0
				}
			}
		} else if startIdx > len(lines) {
			found := -1
			for i := len(lines) - 1; i >= 0; i-- {
				if lines[i] == startAnchor {
					found = i
					break
				}
			}
			if found >= 0 {
				startIdx = found + 1
			} else {
				startIdx = 0
			}
		}
	} else if startIdx > len(lines) {
		startIdx = 0
	}
	if startIdx >= len(lines) {
		return ""
	}
	segment := lines[startIdx:]
	// 末尾行通常是刚打印完的新提示符，移除后避免复制多余的 prompt。
	if len(segment) > 0 {
		segment = segment[:len(segment)-1]
	}
	for len(segment) > 0 && strings.TrimSpace(segment[len(segment)-1]) == "" {
		segment = segment[:len(segment)-1]
	}
	for len(segment) > 0 && strings.TrimSpace(segment[0]) == "" {
		segment = segment[1:]
	}
	if len(segment) == 0 {
		return ""
	}
	out := strings.Join(segment, "\n")
	if len(out) > maxLastCmdOutputBytes {
		out = out[len(out)-maxLastCmdOutputBytes:]
	}
	return out
}

func formatCommandDuration(d time.Duration) string {
	if d < time.Second {
		return "0s"
	}
	sec := int(d.Round(time.Second) / time.Second)
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	m, s := sec/60, sec%60
	if m < 60 {
		if s == 0 {
			return fmt.Sprintf("%dm", m)
		}
		return fmt.Sprintf("%dm%ds", m, s)
	}
	h, rm := m/60, m%60
	if rm == 0 {
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dh%dm", h, rm)
}

func truncateNotifyText(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " "))
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes-1]) + "…"
}

func (a *app) installNotifications(win *mygo.Window) func() {
	a.sendNotification = func(n desktopNotification) error {
		if !mygo.NotificationsSupported() {
			return nil
		}
		actions := make([]mygo.NotificationAction, 0, len(n.Actions))
		for _, act := range n.Actions {
			actions = append(actions, mygo.NotificationAction{
				ID:         act.ID,
				Title:      act.Title,
				Foreground: act.Foreground,
			})
		}
		note := mygo.NewNotification(mygo.NotificationOptions{
			ID:       n.ID,
			Title:    n.Title,
			Subtitle: n.Subtitle,
			Body:     n.Body,
			Group:    n.Group,
			Actions:  actions,
		})
		return note.Show()
	}
	a.clearNotifications = func() {
		if mygo.NotificationsSupported() {
			mygo.ClearNotifications()
		}
	}
	a.focusWindow = func() {
		if win != nil {
			win.Show()
			win.Restore()
			win.Focus()
		}
	}
	a.windowActive = func() bool {
		if win != nil {
			return win.IsVisible() && win.IsFocused()
		}
		return false
	}
	offClick := mygo.App.OnNotificationClick(func(id string) {
		a.post(func() { a.handleNotificationClick(id) })
	})
	offAction := mygo.App.OnNotificationAction(func(id, action string) {
		a.post(func() { a.handleNotificationAction(id, action) })
	})
	var offFocus func()
	if win != nil {
		offFocus = win.OnFocus(func() {
			a.post(func() {
				if cur := a.current(); cur != nil {
					a.clearUnreadForTab(cur)
				}
			})
		})
	}
	return func() {
		offClick()
		offAction()
		if offFocus != nil {
			offFocus()
		}
	}
}
