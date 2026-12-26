//go:build !darwin && !freebsd && !openbsd && !netbsd && !linux

package sshagent

import (
	"net"
	"os"
)

func verifyPeerCredentials(net.Conn) error { return nil }

func verifyDirOwnedByCurrentUser(os.FileInfo) error { return nil }
