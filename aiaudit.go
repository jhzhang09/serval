package main

import (
	"encoding/json"

	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"serval/core/ai"
	"serval/design"
	"serval/locales"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type aiAuditEntry struct {
	Time       time.Time `json:"time"`
	Source     string    `json:"source"` // "builtin" | "mcp"
	Host       string    `json:"host"`
	TabID      int       `json:"tabId,omitempty"`
	HostID     string    `json:"hostId,omitempty"`
	Mode       string    `json:"mode"`
	Tool       string    `json:"tool"`
	ApprovedBy string    `json:"approvedBy"` // "auto" | "user" | "denied" | "blocked"
	Summary    string    `json:"summary"`
	Outcome    string    `json:"outcome"` // "ok" | "error"
}

type aiAuditLog struct {
	mu           sync.Mutex
	fileMu       sync.Mutex
	entries      []aiAuditEntry
	logPath      string
	customRedact atomic.Pointer[[]*regexp.Regexp]
}

func (a *app) ensureAIAudit() *aiAuditLog {
	a.aiAuditOnce.Do(func() {
		if a.aiAudit == nil {
			a.aiAudit = &aiAuditLog{}
		}
	})
	return a.aiAudit
}

// syncAIAuditLogPath 仅在主线程调用，同步保险库目录下的 ai-audit.jsonl 路径。
func (a *app) syncAIAuditLogPath() {
	p := ""
	if a.vault != nil && a.vault.Path() != "" {
		p = filepath.Join(filepath.Dir(a.vault.Path()), "ai-audit.jsonl")
	}
	al := a.ensureAIAudit()
	al.mu.Lock()
	al.logPath = p
	al.mu.Unlock()
}

// syncAIAuditRedactRegexes 仅在主线程调用，更新审计日志使用的自定义脱敏正则快照。
func (a *app) syncAIAuditRedactRegexes() {
	_, _, redactRx := a.compiledAIRegexes()
	al := a.ensureAIAudit()
	if len(redactRx) == 0 {
		al.customRedact.Store(nil)
		return
	}
	cp := append([]*regexp.Regexp(nil), redactRx...)
	al.customRedact.Store(&cp)
}

func (a *app) emitAIAudit() {
	if a.ai.auditRev != nil {
		a.ai.auditRev.Update(func(n int) int { return n + 1 })
	}
}

func (a *app) recordAIAudit(entry aiAuditEntry) {
	if entry.Time.IsZero() {
		entry.Time = time.Now()
	}
	if strings.TrimSpace(entry.Source) == "" {
		entry.Source = "builtin"
	}
	al := a.ensureAIAudit()
	var customRx []*regexp.Regexp
	if p := al.customRedact.Load(); p != nil {
		customRx = *p
	}
	// 审计日志可能落盘为明文 JSONL 且可供复制，无论 DisableAIRedact 是否开启都必须强制脱敏。
	entry.Summary, _ = ai.RedactSecretsWithCustom(entry.Summary, customRx)
	entry.Summary, _ = ai.StripANSIAndBidi(entry.Summary)
	if len([]rune(entry.Summary)) > 240 {
		r := []rune(entry.Summary)
		entry.Summary = string(r[:240]) + "…"
	}
	al.mu.Lock()
	al.entries = append(al.entries, entry)
	if len(al.entries) > 200 {
		al.entries = al.entries[len(al.entries)-200:]
	}
	logPath := al.logPath
	persist := a.aiAuditFile.Load()
	al.mu.Unlock()

	if persist && logPath != "" {
		if b, err := json.Marshal(entry); err == nil {
			al.fileMu.Lock()
			if f, oErr := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600); oErr == nil {
				_, _ = f.Write(append(b, '\n'))
				_ = f.Close()
			}
			al.fileMu.Unlock()
		}
	}
	a.post(func() { a.emitAIAudit() })
}

func (a *app) snapshotAIAudit() []aiAuditEntry {
	al := a.ensureAIAudit()
	al.mu.Lock()
	defer al.mu.Unlock()
	out := make([]aiAuditEntry, len(al.entries))
	copy(out, al.entries)
	return out
}

func (a *app) clearAIAudit() {
	al := a.ensureAIAudit()
	al.mu.Lock()
	al.entries = nil
	al.mu.Unlock()
	a.emitAIAudit()
}

func auditSourceLabel(src string) string {
	if src == "mcp" {
		return locales.AiAuditSourceMCP()
	}
	return locales.AiAuditSourceBuiltin()
}

func auditApprovedByLabel(v string) string {
	switch v {
	case "timeout":
		return locales.AiAuditApprovedTimeout()
	case "soft_guard":
		return locales.AiAuditApprovedSoftGuard()
	case "rule_grant":
		return locales.AiAuditApprovedGrant()
	case "plan_approved":
		return locales.AiAuditApprovedPlan()
	case "rule_readonly":
		return locales.AiAuditApprovedReadOnly()
	case "blocked":
		return locales.AiAuditApprovedBlocked()
	case "denied":
		return locales.AiAuditApprovedDenied()
	case "user":
		return locales.AiAuditApprovedUser()
	case "auto":
		return locales.AiAuditApprovedAuto()
	default:
		return v
	}
}

func (a *app) aiAuditModal() {
	c := ui.Current()
	size := c.Size()
	a.sheet(a.ai.auditOpen, 720, 16, nil, func() {
		type auditViewKey struct {
			rev    int
			filter string
		}
		ui.DynamicOn(func() auditViewKey {
			return auditViewKey{
				rev:    a.ai.auditRev.Get(),
				filter: a.ai.auditFilter.Get(),
			}
		}, func(ak auditViewKey) {
			allEntries := a.snapshotAIAudit()
			entries := make([]aiAuditEntry, 0, len(allEntries))
			for _, e := range allEntries {
				switch ak.filter {
				case "builtin":
					if e.Source != "" && e.Source != "builtin" {
						continue
					}
				case "mcp":
					if e.Source != "mcp" {
						continue
					}
				case "blocked":
					if e.Outcome == "ok" && e.ApprovedBy != "blocked" && e.ApprovedBy != "denied" && e.ApprovedBy != "timeout" && e.ApprovedBy != "soft_guard" {
						continue
					}
				}
				entries = append(entries, e)
			}
			ui.Column().Style(s.Gap(10)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text(locales.AiAuditTitle(len(entries))).Style(s.FontSize(design.TextHeading), s.FontWeight(600), s.Grow(1))
					design.Button(locales.AiAuditCopyJSONL()).Key("aiAuditCopyBtn").Style(s.Height(26), s.Padding(0, 10)).OnClick(func() {
						var sb strings.Builder
						for _, e := range entries {
							if b, err := json.Marshal(e); err == nil {
								sb.Write(b)
								sb.WriteByte('\n')
							}
						}
						c.WriteClipboard(sb.String())
						a.toast(ui.Toast{Title: locales.AiAuditCopiedToast()})
					})
					iconButton("x", locales.AiAuditClose(), func() {
						a.ai.auditOpen.Set(false)
					})
				})
				ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
					filters := []struct {
						id    string
						key   string
						label string
					}{
						{"all", "aiAuditFilterAll", locales.AiAuditFilterAll()},
						{"builtin", "aiAuditFilterBuiltin", locales.AiAuditSourceBuiltin()},
						{"mcp", "aiAuditFilterMCP", locales.AiAuditSourceMCP()},
						{"blocked", "aiAuditFilterBlocked", locales.AiAuditFilterBlocked()},
					}
					for _, f := range filters {
						item := f
						active := ak.filter == item.id
						btn := design.Button(item.label).Key(item.key).Style(s.Height(24), s.Padding(0, 10))
						if active {
							btn.Style(s.Background(s.Palette.Accent.Alpha(0.14)), s.BorderColor(s.Palette.Accent.Alpha(0.45)))
						}
						btn.OnClick(func() {
							a.ai.auditFilter.Set(item.id)
						})
					}
				})
				ui.Box().Style(s.Height(func() float32 {
					if h := size.Get().Height; h > 0 {
						return min(max(h-200, 160), 360)
					}
					return 360
				}), s.Radius(8), s.Background(design.ColorCard), s.BorderWidth(1), s.BorderColor(design.ColorCardBorder), s.Overflow(s.Clip)).Children(func() {
					ui.ScrollView().Key("aiAuditScroll").Style(s.Width(s.Fill), s.Height(s.Fill)).TrackScroll(a.ai.auditScroll).Children(func() {
						ui.Column().Style(s.Padding(10, design.ScrollGutter, 10, 10), s.Gap(6)).Children(func() {
							if len(entries) == 0 {
								ui.Text(locales.AiAuditEmpty()).Style(s.FontSize(design.TextSmall), s.TextColor(s.Palette.TextMuted))
								return
							}
							for i := len(entries) - 1; i >= 0; i-- {
								e := entries[i]
								ui.Column().Style(s.Padding(7, 9), s.Gap(3), s.Radius(6), s.Background(design.ColorHover), s.BorderWidth(1), s.BorderColor(design.ColorHairline)).Children(func() {
									ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
										ui.Text(e.Time.Format("15:04:05")).Style(s.FontSize(design.TextSmall-1), s.Font(design.FontTerminal), s.TextColor(design.ColorTextFaint))
										chip(auditSourceLabel(e.Source), s.Palette.Accent, s.Palette.Accent.Alpha(0.12))
										ui.Text(e.Tool).Style(s.FontSize(design.TextSmall), s.FontWeight(600))
										ui.Text("· "+e.Host).Style(s.FontSize(design.TextSmall-0.5), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
										outCol := design.ColorLive
										if e.ApprovedBy == "soft_guard" {
											outCol = s.Palette.Accent
										} else if e.Outcome != "ok" {
											outCol = design.ColorDanger
										}
										ui.Text(auditApprovedByLabel(e.ApprovedBy)+"/"+e.Outcome).Style(s.FontSize(design.TextSmall-1), s.TextColor(outCol))
									})
									if e.Summary != "" {
										ui.Text(e.Summary).Style(s.FontSize(design.TextSmall-0.5), s.Font(design.FontTerminal), s.TextColor(s.Palette.TextMuted), s.BreakAll(true)).Selectable()
									}
								})
							}
						})
					})
				})
			})
		})
	})
}
