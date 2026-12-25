package engine

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestIsPasswordPromptLine(t *testing.T) {
	yes := []string{
		"[sudo] password for root:",
		"Enter passphrase for key '/home/u/.ssh/id_ed25519':",
		"Verification code:",
		"Enter OTP: ",
		"API Token:",
		"Current Password:",
		"请输入密码：",
		"动态验证码:",
		"请输入口令:",
	}
	for _, line := range yes {
		if !IsPasswordPromptLine(line) {
			t.Fatalf("expected password prompt match for %q", line)
		}
	}
	no := []string{
		"user@host:~$ ",
		"ls -la",
		"total 42",
	}
	for _, line := range no {
		if IsPasswordPromptLine(line) {
			t.Fatalf("did not expect password prompt match for %q", line)
		}
	}
}

func TestSanitizeCommandAndRedaction(t *testing.T) {
	for _, bad := range []string{"", " secret-cmd", "\tprivate", "y", "\x03\x04", strings.Repeat("a", MaxCommandLength+1)} {
		if got, ok := SanitizeCommand(bad, nil); ok {
			t.Fatalf("expected rejection for %q, got %q", bad, got)
		}
	}
	custom := []*regexp.Regexp{regexp.MustCompile(`CORP-[0-9]{6}`)}
	got, ok := SanitizeCommand("curl -H 'Authorization: Bearer supersecretvalue' https://u:pass123@example.com?k=CORP-123456\r\n", custom)
	if !ok {
		t.Fatal("expected valid command")
	}
	if strings.Contains(got, "supersecretvalue") || strings.Contains(got, "pass123") || strings.Contains(got, "CORP-123456") {
		t.Fatalf("secret leaked in sanitized command: %q", got)
	}
	if !strings.Contains(got, "[已脱敏]") {
		t.Fatalf("expected redaction marker, got %q", got)
	}
}

func TestRecordAndFilterCommands(t *testing.T) {
	now := time.Unix(1700000000, 0)
	var list []CommandHistoryEntry
	list = RecordCommand(list, CommandHistoryEntry{ID: "1", Command: "git status", HostID: "h1", HostName: "web", UsedAt: now}, 3)
	list = RecordCommand(list, CommandHistoryEntry{ID: "2", Command: "docker ps", HostID: "h2", HostName: "api", UsedAt: now.Add(time.Second)}, 3)
	list = RecordCommand(list, CommandHistoryEntry{ID: "3", Command: "git status", HostID: "h1", HostName: "web", UsedAt: now.Add(2 * time.Second)}, 3)
	if len(list) != 2 {
		t.Fatalf("len = %d, want 2 after dedupe", len(list))
	}
	if list[0].Command != "git status" || list[0].ID != "1" || list[0].Count != 2 {
		t.Fatalf("unexpected top entry: %+v", list[0])
	}
	for i := range 5 {
		list = RecordCommand(list, CommandHistoryEntry{
			ID: fmt.Sprintf("n%d", i), Command: fmt.Sprintf("echo %d", i), HostID: "h1", HostName: "web", UsedAt: now,
		}, 3)
	}
	if len(list) != 3 {
		t.Fatalf("expected cap at 3, got %d", len(list))
	}
	filtered := FilterCommands(list, "echo 4", "h1")
	if len(filtered) != 1 || filtered[0].Command != "echo 4" {
		t.Fatalf("unexpected filter result: %+v", filtered)
	}
	if got := FilterCommands(list, "", "h9"); len(got) != 0 {
		t.Fatalf("expected empty for unmatched host, got %+v", got)
	}
}
