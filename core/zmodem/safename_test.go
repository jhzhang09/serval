package zmodem

import (
	"strings"
	"testing"
)

func TestSafeNameHardening(t *testing.T) {
	if got := SafeName("CON.txt"); got != "_CON.txt" {
		t.Fatalf("Windows reserved name: got %q, want _CON.txt", got)
	}
	if got := SafeName("evil\u202etxt.exe"); strings.ContainsRune(got, '\u202e') {
		t.Fatalf("BiDi char should be stripped: got %q", got)
	}
	long := strings.Repeat("a", 300) + ".tar.gz"
	got := SafeName(long)
	if len(got) > 255 || !strings.HasSuffix(got, ".gz") {
		t.Fatalf("long filename not capped properly: len=%d got=%q", len(got), got)
	}
	if got := SafeName("foo.txt. "); got != "foo.txt" {
		t.Fatalf("trailing dot/space not trimmed: got %q", got)
	}
}
