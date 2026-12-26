//go:build darwin || freebsd || openbsd || netbsd

package sshagent

import (
	"errors"
	"net"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func verifyPeerCredentials(conn net.Conn) error {
	sc, ok := conn.(syscall.Conn)
	if !ok {
		return errors.New("sshagent: 无法读取连接对端凭据")
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return err
	}
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, gerr := unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
		if gerr != nil {
			credErr = gerr
			return
		}
		if int(cred.Uid) != os.Getuid() {
			credErr = errors.New("sshagent: 拒绝非当前用户的连接")
		}
	}); err != nil {
		return err
	}
	return credErr
}

func verifyDirOwnedByCurrentUser(info os.FileInfo) error {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("sshagent: 无法核验套接字目录属主")
	}
	if int(st.Uid) != os.Getuid() {
		return errors.New("sshagent: 套接字目录不属于当前用户")
	}
	return nil
}
