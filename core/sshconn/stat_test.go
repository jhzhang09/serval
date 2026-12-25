package sshconn

import (
	"io/fs"
	"testing"
)

func TestStatParsersAndFormats(t *testing.T) {
	if got := FormatOctalMode(fs.FileMode(0o755)); got != "0755" {
		t.Fatalf("FormatOctalMode = %q, want 0755", got)
	}
	if got := ParseDuOutput("14M\t/var/log\n"); got != "14M" {
		t.Fatalf("ParseDuOutput = %q, want 14M", got)
	}
	if got := ParseDuOutput("   \n"); got != "" {
		t.Fatalf("ParseDuOutput empty = %q", got)
	}
	u, g, ok := ParseStatOwnerOutput("www-data:www-data\n")
	if !ok || u != "www-data" || g != "www-data" {
		t.Fatalf("ParseStatOwnerOutput = (%q, %q, %v)", u, g, ok)
	}
	if _, _, ok := ParseStatOwnerOutput("invalid"); ok {
		t.Fatal("expected ParseStatOwnerOutput to reject invalid input")
	}
	if got := ParseUIDGID(1000, 100); got != "1000:100" {
		t.Fatalf("ParseUIDGID = %q", got)
	}
}
