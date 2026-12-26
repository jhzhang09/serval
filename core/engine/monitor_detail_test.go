package engine

import (
	"errors"
	"os/exec"
	"testing"
)

func TestProcessProbeCommandFallback(t *testing.T) {
	// 首选命令失败时，回退路径也必须保留第 60 行之后的低 CPU 进程。
	stub := `ps() {
 if [ "$1" = "-eo" ]; then return 1; fi
 i=1
 while [ "$i" -le 80 ]; do
 printf '%s test 0.0 %s.0 worker\n' "$i" "$i"
 i=$((i+1))
 done
 }
 `
	out, err := exec.Command("sh", "-c", stub+ProcessProbeCommand).Output()
	if err != nil || len(ParseProcessList(string(out))) != 80 {
		t.Fatalf("回退采集丢失记录: %v", err)
	}
}

func TestParseProcessList(t *testing.T) {
	raw := `PID USER %CPU %MEM COMMAND
  101 root      0.2  0.5 /sbin/init
  202 www-data 42.5  3.1 nginx: worker process
  303 postgres  5.0 12.4 postgres: main
`
	procs := ParseProcessList(raw)
	if len(procs) != 3 {
		t.Fatalf("len(procs) = %d, want 3", len(procs))
	}
	if procs[0].PID != 202 || procs[0].User != "www-data" || procs[0].Command != "nginx: worker process" {
		t.Fatalf("unexpected top process: %+v", procs[0])
	}
}

func TestParseListenPorts(t *testing.T) {
	ssOut := `State  Recv-Q Send-Q Local Address:Port Peer Address:Port Process
LISTEN 0      128          0.0.0.0:8080      0.0.0.0:*    users:(("node",pid=1234,fd=20))
LISTEN 0      128             [::]:22           [::]:*    users:(("sshd",pid=100,fd=3))
LISTEN 0      128        127.0.0.1:5432      0.0.0.0:*    users:(("postgres",pid=555,fd=6))
`
	ports := ParseListenPorts(ssOut)
	if len(ports) != 3 {
		t.Fatalf("len(ports) = %d, want 3", len(ports))
	}
	if ports[0].Port != 22 || ports[0].LocalAddr != "127.0.0.1" || ports[0].Process != "sshd" || ports[0].PID != 100 {
		t.Fatalf("unexpected port[0]: %+v", ports[0])
	}
	if ports[2].Port != 8080 || ports[2].Process != "node" || ports[2].PID != 1234 {
		t.Fatalf("unexpected port[2]: %+v", ports[2])
	}

	netstatOut := `Active Internet connections (only servers)
Proto Recv-Q Send-Q Local Address           Foreign Address         State       PID/Program name
tcp        0      0 127.0.0.1:6379          0.0.0.0:*               LISTEN      777/redis-server
`
	np := ParseListenPorts(netstatOut)
	if len(np) != 1 || np[0].Port != 6379 || np[0].PID != 777 || np[0].Process != "redis-server" {
		t.Fatalf("unexpected netstat result: %+v", np)
	}
}

func TestParseSystemdUnitsAndJournalCmd(t *testing.T) {
	raw := `nginx.service   loaded active running A high performance web server
cron.service    loaded inactive dead Regular background program
bad.service     loaded failed failed Broken unit
`
	units := ParseSystemdUnits(raw)
	if len(units) != 3 {
		t.Fatalf("len(units) = %d, want 3", len(units))
	}
	if units[0].Name != "bad.service" || units[1].Name != "nginx.service" || units[2].Name != "cron.service" {
		t.Fatalf("unexpected order: %+v", units)
	}
	cmd, err := BuildJournalCommand("nginx.service", 80)
	if err != nil || cmd != "journalctl -u 'nginx.service' -n 80 --no-pager 2>&1" {
		t.Fatalf("unexpected journal cmd: %q err=%v", cmd, err)
	}
	if _, err := BuildJournalCommand("nginx; rm -rf /", 50); !errors.Is(err, ErrInvalidSystemdUnit) {
		t.Fatalf("expected ErrInvalidSystemdUnit, got %v", err)
	}
	if _, err := BuildJournalCommand("-evil.service", 50); !errors.Is(err, ErrInvalidSystemdUnit) {
		t.Fatalf("expected ErrInvalidSystemdUnit for leading dash, got %v", err)
	}
}

func TestListenAddressDisplayPreservesBindings(t *testing.T) {
	ports := ParseListenPorts("LISTEN 0 128 0.0.0.0:80 *:*\nLISTEN 0 128 [::]:80 *:*\nLISTEN 0 128 127.0.0.1:80 *:*")
	if len(ports) != 3 || ports[0].DisplayAddress() != "0.0.0.0" || ports[2].DisplayAddress() != "[::]" {
		t.Fatalf("不同绑定被合并: %+v", ports)
	}
	for _, p := range ports {
		if p.LocalAddr != "127.0.0.1" {
			t.Fatal("转发目标兼容性回归")
		}
	}
}
