package engine

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"serval/core/ai"
)

const (
	// MaxCommandHistory 是跨主机命令历史最多保留的条数。
	MaxCommandHistory = 300
	// MaxCommandLength 是单条历史命令允许保存的最大字节数。
	MaxCommandLength = 4096
)

// CommandHistoryEntry 描述一条已脱敏的跨主机命令历史记录。
type CommandHistoryEntry struct {
	ID       string    `json:"id"`
	Command  string    `json:"command"`
	HostID   string    `json:"hostId,omitempty"`
	HostName string    `json:"hostName,omitempty"`
	Source   string    `json:"source,omitempty"`
	UsedAt   time.Time `json:"usedAt"`
	Count    int       `json:"count"`
}

// CommandHistoryStore 是加密保险库中保存命令历史的记录结构。
type CommandHistoryStore struct {
	Entries []CommandHistoryEntry `json:"entries"`
}

var passwordPromptSubstrings = []string{
	"password:",
	"password：",
	"passphrase",
	"pass phrase",
	"enter pin",
	"pin:",
	"pin：",
	"verification code",
	"one-time password",
	"one-time code",
	"authenticator code",
	"security code",
	"2fa code",
	"mfa code",
	"totp:",
	"totp：",
	"token:",
	"token：",
	"secret:",
	"secret：",
	"client secret",
	"api secret",
	"secret key:",
	"secret key：",
	"[sudo] password",
	"enter password",
	"confirm password",
	"new password",
	"current password",
	"login password",
	"private key password",
	"passcode",
	"密码",
	"口令",
	"验证码",
	"动态码",
}

var passwordPromptRegexes = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bpass\s*phrase\b`),
	regexp.MustCompile(`(?i)\bpassword\s+for\b.*[:：]\s*$`),
	regexp.MustCompile(`(?i)\bpassword\s*(?:\([^)]*\))?\s*[:：]\s*$`),
	regexp.MustCompile(`(?i)\b(?:enter|confirm|new|current|old|login|sudo|vault|root|master|import|export|encryption|decryption|keystore|private\s+key)\b[^$\n#]*\b(?:pass\s*word|pass\s*phrase|pass\s*code)\b`),
	regexp.MustCompile(`(?i)\b(?:otp|totp|2fa|mfa)\b`),
	regexp.MustCompile(`(?i)\bpin\s*[:：]`),
	regexp.MustCompile(`(?i)\b(?:token|secret(?:\s+key)?)\s*[:：]`),
}

// IsPasswordPromptLine 检测终端当前提示行是否像交互式密码、口令或验证码输入提示。
func IsPasswordPromptLine(line string) bool {
	low := strings.ToLower(strings.TrimSpace(line))
	if low == "" {
		return false
	}
	for _, kw := range passwordPromptSubstrings {
		if strings.Contains(low, kw) {
			return true
		}
	}
	for _, re := range passwordPromptRegexes {
		if re.MatchString(low) {
			return true
		}
	}
	return false
}

// SanitizeCommand 校验并脱敏待保存的命令文本。
// 遵守 shell HISTCONTROL=ignorespace 约定：以空格或制表符开头的输入一律拒绝。
// 空串、纯控制字符、单字符噪声（如 y/n/q）及超长内容也会被拒绝；其余内容强制经 ai.RedactSecretsWithCustom 脱敏。
func SanitizeCommand(raw string, customRedact []*regexp.Regexp) (string, bool) {
	if raw == "" {
		return "", false
	}
	if raw[0] == ' ' || raw[0] == '\t' {
		return "", false
	}
	cleaned := strings.TrimRight(raw, "\r\n")
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" || len([]rune(cleaned)) < 2 || len(cleaned) > MaxCommandLength {
		return "", false
	}
	hasVisible := false
	for _, r := range cleaned {
		if !unicode.IsControl(r) && !unicode.IsSpace(r) {
			hasVisible = true
			break
		}
	}
	if !hasVisible {
		return "", false
	}
	redacted, _ := ai.RedactSecretsWithCustom(cleaned, customRedact)
	return redacted, true
}

// RecordCommand 将一条命令合并进历史列表（按 Command+HostID 去重、递增计数并置顶），超出 maxEntries 时裁剪末尾。
func RecordCommand(entries []CommandHistoryEntry, entry CommandHistoryEntry, maxEntries int) []CommandHistoryEntry {
	if maxEntries <= 0 {
		maxEntries = MaxCommandHistory
	}
	if entry.Count <= 0 {
		entry.Count = 1
	}
	out := make([]CommandHistoryEntry, 0, min(len(entries)+1, maxEntries))
	for _, existing := range entries {
		if existing.Command == entry.Command && existing.HostID == entry.HostID {
			entry.ID = existing.ID
			entry.Count = existing.Count + 1
			if entry.HostName == "" {
				entry.HostName = existing.HostName
			}
			if entry.Source == "" {
				entry.Source = existing.Source
			}
			continue
		}
		out = append(out, existing)
	}
	out = slices.Insert(out, 0, entry)
	if len(out) > maxEntries {
		out = out[:maxEntries]
	}
	return out
}

// FilterCommands 按主机范围与多关键词（AND，大小写不敏感）过滤历史命令。
func FilterCommands(entries []CommandHistoryEntry, query, hostID string) []CommandHistoryEntry {
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	out := make([]CommandHistoryEntry, 0, len(entries))
	for _, e := range entries {
		if hostID != "" && e.HostID != hostID {
			continue
		}
		if len(terms) > 0 {
			hay := strings.ToLower(e.Command + " " + e.HostName)
			match := true
			for _, term := range terms {
				if !strings.Contains(hay, term) {
					match = false
					break
				}
			}
			if !match {
				continue
			}
		}
		out = append(out, e)
	}
	return out
}
