//go:build windows

package sshagent

import (
	"fmt"
	"sync/atomic"
	"testing"
)

var winPipeSeq atomic.Int64

func testEndpoint(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf(`\\.\pipe\serval-ssh-agent-test-%d`, winPipeSeq.Add(1))
}
