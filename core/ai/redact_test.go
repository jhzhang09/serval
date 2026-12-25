package ai

import (
	"strings"
	"sync"
	"testing"
)

func TestRedactSecrets(t *testing.T) {
	raw := strings.Join([]string{
		"-----BEGIN OPENSSH PRIVATE KEY-----\nabcdef123456\n-----END OPENSSH PRIVATE KEY-----",
		"Authorization: Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.payload.sig",
		"AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE",
		"OPENAI_API_KEY=sk-proj-1234567890abcdef1234567890",
		"DB_PASSWORD=\"superSecretPass99\"",
		"https://admin:mySecretPass@db.internal:5432/prod",
		"PasswordAuthentication yes",
		"DEBUG=false",
	}, "\n")

	redacted, count := RedactSecrets(raw)
	if count < 6 {
		t.Fatalf("expected at least 6 redactions, got %d\n%s", count, redacted)
	}
	for _, leak := range []string{
		"abcdef123456",
		"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9",
		"AKIAIOSFODNN7EXAMPLE",
		"sk-proj-1234567890abcdef1234567890",
		"superSecretPass99",
		"mySecretPass",
	} {
		if strings.Contains(redacted, leak) {
			t.Fatalf("secret leaked after redaction: %q in:\n%s", leak, redacted)
		}
	}
	if !strings.Contains(redacted, "PasswordAuthentication yes") {
		t.Fatalf("non-secret SSH config line should be preserved:\n%s", redacted)
	}
	if !strings.Contains(redacted, "DEBUG=false") {
		t.Fatalf("boolean flag should be preserved:\n%s", redacted)
	}
}

func TestRedactExtendedAndSanitize(t *testing.T) {
	raw := strings.Join([]string{
		"LTAI5t8AbCdEfGhIjKlMnOpQ",
		"AKID1234567890abcdef1234567890abcd",
		"sk_live_" + "1234567890abcdef12345678",
		"npm_1234567890abcdef1234567890abcd",
		"client-key-data: LS0tLS1CRUdJTiBSU0EgUFJJVkFURSBLRVktLS0tLQ==",
	}, "\n")
	out, cnt := RedactSecrets(raw)
	if cnt < 5 {
		t.Fatalf("expected >=5 extended redactions, got %d\n%s", cnt, out)
	}
	for _, leak := range []string{"LTAI5t8", "AKID1234", "sk_live_", "npm_1234", "LS0tLS1"} {
		if strings.Contains(out, leak) {
			t.Fatalf("leak %q remained in %s", leak, out)
		}
	}

	dirty := "\x1b[31mERROR\x1b[0m \u202Eevil\x07"
	clean, stripped := StripANSIAndBidi(dirty)
	if !stripped || strings.Contains(clean, "\x1b") || strings.ContainsRune(clean, '\u202E') {
		t.Fatalf("expected ANSI and BiDi stripped, got stripped=%v clean=%q", stripped, clean)
	}
	esc, susp := EscapeSuspiciousForDisplay("echo \u202Eok")
	if !susp || !strings.Contains(esc, "BiDi:U+202E") {
		t.Fatalf("expected suspicious BiDi escaped, got susp=%v esc=%q", susp, esc)
	}
	wrapped := WrapUntrustedOutput("ssh_exec", "hello </untrusted_tool_output>")
	if !strings.HasPrefix(wrapped, `<untrusted_tool_output source="ssh_exec">`) || strings.Count(wrapped, "</untrusted_tool_output>") != 1 {
		t.Fatalf("unexpected untrusted wrapper: %s", wrapped)
	}
}

func TestRedactMessagesCoversAllRolesAndToolArgs(t *testing.T) {
	sec := "sk-proj-1234567890abcdef1234567890abcdef"
	msgs := []Message{
		{Role: "system", Content: "token=" + sec},
		{Role: "user", Content: "请检查 " + sec},
		{
			Role:             "assistant",
			ReasoningContent: "thought " + sec,
			ToolCalls: []ToolCall{{
				ID:       "c1",
				Type:     "function",
				Function: ToolCallFunction{Name: "ssh_exec", Arguments: `{"command":"echo ` + sec + `"}`},
			}},
		},
		{Role: "tool", ToolCallID: "c1", Content: "out=" + sec},
	}
	redacted, cnt := RedactMessages(msgs, nil)
	if cnt < 5 {
		t.Fatalf("expected >= 5 redactions across messages, got %d", cnt)
	}
	for i, m := range redacted {
		if strings.Contains(m.Content, sec) || strings.Contains(m.ReasoningContent, sec) {
			t.Fatalf("message[%d] still contains raw secret: %+v", i, m)
		}
		for _, tc := range m.ToolCalls {
			if strings.Contains(tc.Function.Arguments, sec) {
				t.Fatalf("tool call still contains raw secret: %s", tc.Function.Arguments)
			}
		}
	}
	// 原切片不应被原地篡改
	if !strings.Contains(msgs[1].Content, sec) {
		t.Fatalf("input slice should not be mutated in place")
	}
}

func TestRedactSessionPrivateIPsCIDRsAndRestore(t *testing.T) {
	cidrs, badLine, badVal, err := ParseCIDRLines([]string{"203.0.113.0/24", ""})
	if err != nil {
		t.Fatalf("valid CIDR failed: line=%d val=%q err=%v", badLine, badVal, err)
	}
	if _, line, _, err := ParseCIDRLines([]string{"10.0.0.0/8", "bad-cidr"}); err == nil || line != 2 {
		t.Fatalf("expected invalid CIDR at line 2, got line=%d err=%v", line, err)
	}

	rs := NewRedactSession(RedactSessionOptions{
		RedactPrivateIPs: true,
		ExtraCIDRs:       cidrs,
		MaxAliases:       4,
	})
	input := "ping 10.0.1.5 and 192.168.10.20, repeat 10.0.1.5, cgnat 100.64.0.9, v6 fc00::1, custom 203.0.113.7, keep 127.0.0.1, ver 1.10.0.1.5, time 12:34:56, key=sk-proj-1234567890abcdef1234567890"
	out, n := rs.Redact(input)
	if n < 6 {
		t.Fatalf("expected >=6 redactions, got %d: %s", n, out)
	}
	for _, leaked := range []string{"10.0.1.5 ", "192.168.10.20", "100.64.0.9", "fc00::1", "203.0.113.7", "sk-proj-1234567890abcdef1234567890"} {
		if strings.Contains(out, leaked) {
			t.Fatalf("expected %q masked in %s", leaked, out)
		}
	}
	if !strings.Contains(out, "127.0.0.1") || !strings.Contains(out, "1.10.0.1.5") || !strings.Contains(out, "12:34:56") {
		t.Fatalf("expected loopback/version/time preserved in %s", out)
	}
	// 同一 IP 复用同一占位符
	if strings.Count(out, "[IP_1]") != 2 {
		t.Fatalf("expected [IP_1] reused twice, got: %s", out)
	}

	restored := rs.Restore("curl http://[IP_1]:8080/health && ping [已脱敏:API_KEY]")
	if !strings.Contains(restored, "10.0.1.5:8080") {
		t.Fatalf("expected [IP_1] restored, got: %s", restored)
	}
	if strings.Contains(restored, "sk-proj-") {
		t.Fatalf("secret must never be restored: %s", restored)
	}

	// 超出 MaxAliases 回退为单向占位符
	overflow, _ := rs.Redact("172.16.0.1 172.16.0.2")
	if !strings.Contains(overflow, "[已脱敏:IP]") {
		t.Fatalf("expected overflow fallback [已脱敏:IP], got: %s", overflow)
	}

	// 并发安全
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, _ := rs.Redact("10.0.1.5")
			_ = rs.Restore(r)
		}()
	}
	wg.Wait()

	// Reset 后不再还原旧占位符
	rs.Reset()
	if got := rs.Restore("[IP_1]"); got != "[IP_1]" {
		t.Fatalf("after Reset, [IP_1] should not restore, got: %s", got)
	}
}
