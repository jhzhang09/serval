package engine

import (
	"errors"
	"strings"
	"testing"
)

func TestParseContainerListAndErrors(t *testing.T) {
	raw := "RUNTIME:docker\n" +
		"c2\tz-old\tnginx:1.25\tExited (0) 2 days ago\texited\n" +
		"c1\tweb-api\tnode:22\tUp 3 hours\trunning\n" +
		"c3\talpha-db\tpostgres:16\tUp 5 hours\trunning\n"
	rt, list, err := ParseContainerList(raw)
	if err != nil {
		t.Fatal(err)
	}
	if rt != "docker" {
		t.Fatalf("runtime = %q, want docker", rt)
	}
	if len(list) != 3 {
		t.Fatalf("len = %d, want 3", len(list))
	}
	if list[0].Name != "alpha-db" || list[1].Name != "web-api" || list[2].Name != "z-old" {
		t.Fatalf("unexpected sort order: %+v", list)
	}

	if _, _, err := ParseContainerList("RUNTIME:none\n"); !errors.Is(err, ErrNoContainerRuntime) {
		t.Fatalf("expected ErrNoContainerRuntime, got %v", err)
	}
	if _, _, err := ParseContainerList(""); !errors.Is(err, ErrNoContainerRuntime) {
		t.Fatalf("expected ErrNoContainerRuntime on empty, got %v", err)
	}
}

func TestContainerCommandsAndValidation(t *testing.T) {
	cmd, err := BuildContainerExecCommand("podman", "app_web-1.0")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(cmd, "podman exec -it app_web-1.0 sh -c '") {
		t.Fatalf("unexpected exec cmd: %q", cmd)
	}
	logs, err := BuildContainerLogsCommand("docker", "abc123def", 5000)
	if err != nil {
		t.Fatal(err)
	}
	if logs != "docker logs --tail 1000 abc123def 2>&1" {
		t.Fatalf("unexpected logs cmd: %q", logs)
	}
	logsDefault, err := BuildContainerLogsCommand("docker", "abc123def", 0)
	if err != nil || logsDefault != "docker logs --tail 100 abc123def 2>&1" {
		t.Fatalf("unexpected default logs cmd: %q err=%v", logsDefault, err)
	}

	for _, bad := range []string{"", "id;rm -rf /", "$(id)", "a b", "../x", "-bad"} {
		if err := ValidateContainerID(bad); err == nil {
			t.Fatalf("expected rejection for %q", bad)
		}
		if _, err := BuildContainerExecCommand("docker", bad); err == nil {
			t.Fatalf("exec cmd should reject %q", bad)
		}
	}
	if _, err := BuildContainerExecCommand("nerdctl", "valid"); err == nil {
		t.Fatal("unsupported runtime should fail")
	}
}

func TestContainerActionCommand(t *testing.T) {
	for _, rt := range []string{"docker", "podman"} {
		for _, op := range []string{"start", "stop", "restart"} {
			if got, err := BuildContainerActionCommand(rt, "abc123", op); err != nil || got != rt+" "+op+" abc123" {
				t.Fatal("命令构造错误", got, err)
			}
		}
	}
	for _, args := range [][3]string{{"other", "abc", "start"}, {"docker", "-a", "start"}, {"podman", "bad id", "stop"}, {"docker", "ok", "remove"}} {
		if _, err := BuildContainerActionCommand(args[0], args[1], args[2]); err == nil {
			t.Fatal("未拒绝无效操作")
		}
	}
}
