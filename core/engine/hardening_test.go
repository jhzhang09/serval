package engine

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestMonitorDiskAndNetAndListenZone(t *testing.T) {
	raw := strings.Join([]string{
		"cpu  100 0 100 800 0 0 0 0 0 0",
		"MemTotal:       1024000 kB",
		"MemAvailable:    512000 kB",
		"0.12 0.34 0.56 1/100 1234",
		"veth-root0: 1000 1 0 0 0 0 0 0 2000 1 0 0 0 0 0 0",
		"Filesystem 1024-blocks Used Available Capacity Mounted on",
		"/dev/mapper/vg-root 10000 4000 6000 40% /",
	}, "\n")
	stats, _ := ParseMonitorOutput(raw, MonitorSample{}, time.Now())
	if stats.DiskTotalBytes != 10000*1024 || stats.DiskUsedBytes != 4000*1024 {
		t.Fatalf("unexpected disk bytes: total=%d used=%d", stats.DiskTotalBytes, stats.DiskUsedBytes)
	}
	if stats.Load1 < 0.11 || stats.Load1 > 0.13 {
		t.Fatalf("unexpected Load1: %v", stats.Load1)
	}

	addr, port, ok := splitListenAddrPort("127.0.0.53%lo:53")
	if !ok || addr != "127.0.0.53" || port != 53 {
		t.Fatalf("unexpected zone strip: %q %d %v", addr, port, ok)
	}
	addr2, port2, ok2 := splitListenAddrPort("[fe80::1%eth0]:22")
	if !ok2 || addr2 != "fe80::1" || port2 != 22 {
		t.Fatalf("unexpected ipv6 zone strip: %q %d %v", addr2, port2, ok2)
	}
}

func TestSessionStripperLineLimit(t *testing.T) {
	var s SessionStripper
	long := bytes.Repeat([]byte("a"), maxStripperLineRunes+100)
	out := s.Apply(long)
	if !strings.Contains(out, "\n") {
		t.Fatal("SessionStripper should auto-commit lines exceeding maxStripperLineRunes")
	}
}
