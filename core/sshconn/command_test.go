package sshconn

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"serval/internal/devsshd"
)

func TestOpenCommandContext(t *testing.T) {
	requireDevShell(t)
	server := startServer(t, devsshd.Options{})
	client := mustDial(t, dialConfig(server, acceptAll(t)))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sh, err := client.OpenCommandContext(ctx, "printf 'cmd-pty-ok\\n'", 80, 24)
	if err != nil {
		t.Fatalf("OpenCommandContext 失败: %v", err)
	}
	defer sh.Close()
	out, _ := io.ReadAll(sh)
	if !strings.Contains(string(out), "cmd-pty-ok") {
		t.Fatalf("未收到命令 PTY 输出: %q", string(out))
	}
	if !sh.Exited(2 * time.Second) {
		t.Fatal("命令完成后 Exited 应返回 true")
	}
}
