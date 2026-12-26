//go:build windows

package sshagent

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
)

var winPipeSeq atomic.Int64

func testEndpoint(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf(`\\.\pipe\serval-ssh-agent-test-%d`, winPipeSeq.Add(1))
}

func TestDefaultEndpointWindowsPipe(t *testing.T) {
	ep := DefaultEndpoint(`C:\Users\tester\AppData\Roaming\Serval`)
	if !strings.HasPrefix(ep, `\\.\pipe\serval-ssh-agent`) {
		t.Fatalf("unexpected windows default endpoint: %q", ep)
	}
	if !sameEndpoint(ep, strings.ToUpper(ep)) {
		t.Fatalf("sameEndpoint should compare Windows pipe names case-insensitively: %q", ep)
	}
}

func TestStartRejectsDuplicatePipe(t *testing.T) {
	ep := testEndpoint(t)
	s1, err := Start(Config{Endpoint: ep})
	if err != nil {
		t.Fatalf("first Start failed: %v", err)
	}
	defer s1.Close()
	if _, err := Start(Config{Endpoint: ep}); err == nil {
		t.Fatal("second Start on the same pipe should fail")
	}
}
