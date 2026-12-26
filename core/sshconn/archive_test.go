package sshconn

import (
	"errors"
	"strings"
	"testing"
)

func TestArchiveCommands(t *testing.T) {
	if !IsSupportedArchive("backup.tar.gz") || !IsSupportedArchive("app.ZIP") || IsSupportedArchive("notes.txt") {
		t.Fatal("IsSupportedArchive classification mismatch")
	}

	cmd, err := BuildPackCommand("/var/log", []string{"app.log", "nginx's"}, "/tmp/out.tar.gz", ArchiveTarGz)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cmd, "tar -czf '/tmp/out.tar.gz' -- 'app.log' 'nginx'\"'\"'s'") {
		t.Fatalf("unexpected tar pack command: %s", cmd)
	}

	zipCmd, err := BuildPackCommand("/tmp", []string{"dir"}, "/tmp/dir.zip", ArchiveZip)
	if err != nil || !strings.Contains(zipCmd, "zip -r '/tmp/dir.zip' -- 'dir'") {
		t.Fatalf("unexpected zip pack command: %q err=%v", zipCmd, err)
	}

	if _, err := BuildPackCommand("/tmp", []string{"../evil"}, "/tmp/a.tar.gz", ArchiveTarGz); !errors.Is(err, ErrInvalidArchiveName) {
		t.Fatalf("expected invalid archive name for traversal, got %v", err)
	}
	if _, err := BuildPackCommand("/tmp", []string{"a/b"}, "/tmp/a.tar.gz", ArchiveTarGz); !errors.Is(err, ErrInvalidArchiveName) {
		t.Fatalf("expected invalid archive name for slash, got %v", err)
	}

	ext, err := BuildExtractCommand("/tmp", "release.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ext, "grep -qE") || !strings.Contains(ext, "tar -xzf './release.tar.gz'") {
		t.Fatalf("expected traversal guard in extract command, got %s", ext)
	}
	zext, err := BuildExtractCommand("/tmp", "pkg.zip")
	if err != nil || !strings.Contains(zext, "unzip -Z1") || !strings.Contains(zext, "unzip -o -- 'pkg.zip'") {
		t.Fatalf("unexpected zip extract command: %q err=%v", zext, err)
	}
	if _, err := BuildExtractCommand("/tmp", "bad.rar"); !errors.Is(err, ErrUnsupportedArchive) {
		t.Fatalf("expected unsupported archive error, got %v", err)
	}
	if _, err := BuildPackCommand("/tmp", []string{"a\\b"}, "/tmp/a.tar.gz", ArchiveTarGz); !errors.Is(err, ErrInvalidArchiveName) {
		t.Fatalf("expected invalid archive name for backslash, got %v", err)
	}
	relPack, err := BuildPackCommand("/tmp", []string{"a.txt"}, "colon:file.tar.gz", ArchiveTarGz)
	if err != nil || !strings.Contains(relPack, "'./colon:file.tar.gz'") {
		t.Fatalf("expected ./ prefix for relative tar archive, got %q err=%v", relPack, err)
	}
	if !strings.Contains(ext, "link to") || !strings.Contains(zext, "unzip -Z --") {
		t.Fatalf("expected symlink/hardlink checks in extract commands: tar=%s zip=%s", ext, zext)
	}
}
