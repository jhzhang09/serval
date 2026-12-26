//go:build windows

package sshagent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	defaultWindowsPipe     = `\\.\pipe\serval-ssh-agent`
	defaultOpenSSHWinPipe  = `\\.\pipe\openssh-ssh-agent`
	pipeBufSize            = 64 << 10
	pipeRejectRemoteClient = 0x00000008 // PIPE_REJECT_REMOTE_CLIENTS
	securitySQOSPresent    = 0x00100000 // SECURITY_SQOS_PRESENT
	securityAnonymous      = 0x00000000 // SECURITY_ANONYMOUS
	waitTimeoutCode        = 258        // WAIT_TIMEOUT
	waitObject0            = 0          // WAIT_OBJECT_0
)

// DefaultEndpoint 返回 Windows 上按当前用户 SID 隔离的默认 Named Pipe 路径，
// 防止多用户机器上的固定管道名抢注。
func DefaultEndpoint(_ string) string {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return defaultWindowsPipe
	}
	sum := sha256.Sum256([]byte(tu.User.Sid.String()))
	return defaultWindowsPipe + "-" + hex.EncodeToString(sum[:4])
}

func defaultUpstreamAddr() string {
	if env := strings.TrimSpace(os.Getenv("SSH_AUTH_SOCK")); env != "" {
		return env
	}
	return defaultOpenSSHWinPipe
}

func sameEndpoint(a, b string) bool {
	na := strings.ToLower(strings.TrimSpace(a))
	nb := strings.ToLower(strings.TrimSpace(b))
	return na != "" && na == nb
}

func currentUserSecurityAttrs() (*windows.SecurityAttributes, error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("sshagent: 获取当前用户 SID 失败: %w", err)
	}
	sddl := "D:P(A;;GA;;;" + tu.User.Sid.String() + ")"
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, fmt.Errorf("sshagent: 构造管道安全描述符失败: %w", err)
	}
	return &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}, nil
}

func createPipeInstance(name *uint16, sa *windows.SecurityAttributes, first bool) (windows.Handle, error) {
	flags := uint32(windows.PIPE_ACCESS_DUPLEX | windows.FILE_FLAG_OVERLAPPED)
	if first {
		flags |= windows.FILE_FLAG_FIRST_PIPE_INSTANCE
	}
	mode := uint32(windows.PIPE_TYPE_BYTE | windows.PIPE_READMODE_BYTE | windows.PIPE_WAIT | pipeRejectRemoteClient)
	h, err := windows.CreateNamedPipe(name, flags, mode, windows.PIPE_UNLIMITED_INSTANCES, pipeBufSize, pipeBufSize, 0, sa)
	if err != nil {
		if first && errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return windows.InvalidHandle, ErrAddressInUse
		}
		return windows.InvalidHandle, fmt.Errorf("sshagent: 创建命名管道失败: %w", err)
	}
	return h, nil
}

type pipeAddr string

func (pipeAddr) Network() string  { return "pipe" }
func (a pipeAddr) String() string { return string(a) }

type pipeListener struct {
	name    string
	namePtr *uint16
	sa      *windows.SecurityAttributes
	closeEv windows.Handle

	mu        sync.Mutex
	next      windows.Handle
	accepting int
	closed    bool
}

func listenEndpoint(endpoint string) (net.Listener, func(), error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return nil, nil, errors.New("sshagent: 命名管道名称不能为空")
	}
	namePtr, err := windows.UTF16PtrFromString(endpoint)
	if err != nil {
		return nil, nil, fmt.Errorf("sshagent: 无效的命名管道名称: %w", err)
	}
	sa, err := currentUserSecurityAttrs()
	if err != nil {
		return nil, nil, err
	}
	first, err := createPipeInstance(namePtr, sa, true)
	if err != nil {
		return nil, nil, err
	}
	closeEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(first)
		return nil, nil, fmt.Errorf("sshagent: 创建管道停止事件失败: %w", err)
	}
	ln := &pipeListener{
		name:    endpoint,
		namePtr: namePtr,
		sa:      sa,
		closeEv: closeEv,
		next:    first,
	}
	return ln, func() {}, nil
}

func (l *pipeListener) Accept() (net.Conn, error) {
	for {
		l.mu.Lock()
		if l.closed {
			l.mu.Unlock()
			return nil, net.ErrClosed
		}
		h := l.next
		l.next = windows.InvalidHandle
		l.accepting++
		closeEv := l.closeEv
		l.mu.Unlock()
		releaseAccept := func() {
			l.mu.Lock()
			l.accepting--
			var toClose windows.Handle
			if l.closed && l.accepting == 0 && l.closeEv != 0 {
				toClose = l.closeEv
				l.closeEv = 0
			}
			l.mu.Unlock()
			if toClose != 0 {
				_ = windows.CloseHandle(toClose)
			}
		}

		if h == windows.InvalidHandle {
			var err error
			h, err = createPipeInstance(l.namePtr, l.sa, false)
			if err != nil {
				releaseAccept()
				return nil, err
			}
		}

		ev, err := windows.CreateEvent(nil, 1, 0, nil)
		if err != nil {
			_ = windows.CloseHandle(h)
			releaseAccept()
			return nil, err
		}
		var ol windows.Overlapped
		ol.HEvent = ev
		err = windows.ConnectNamedPipe(h, &ol)
		if err == windows.ERROR_IO_PENDING {
			event, werr := windows.WaitForMultipleObjects([]windows.Handle{ev, closeEv}, false, windows.INFINITE)
			if werr != nil || event != waitObject0 {
				_ = windows.CancelIoEx(h, &ol)
				var done uint32
				_ = windows.GetOverlappedResult(h, &ol, &done, true)
				_ = windows.CloseHandle(ev)
				_ = windows.CloseHandle(h)
				releaseAccept()
				return nil, net.ErrClosed
			}
			var done uint32
			err = windows.GetOverlappedResult(h, &ol, &done, false)
		}
		_ = windows.CloseHandle(ev)
		releaseAccept()

		if err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
			_ = windows.CloseHandle(h)
			l.mu.Lock()
			closed := l.closed
			l.mu.Unlock()
			if closed {
				return nil, net.ErrClosed
			}
			continue
		}

		// 接入当前连接后立即预建下一个实例，避免高并发客户端撞上 ERROR_PIPE_BUSY。
		l.mu.Lock()
		if l.closed {
			l.mu.Unlock()
			_ = windows.DisconnectNamedPipe(h)
			_ = windows.CloseHandle(h)
			return nil, net.ErrClosed
		}
		if next, nerr := createPipeInstance(l.namePtr, l.sa, false); nerr == nil {
			l.next = next
		}
		l.mu.Unlock()

		return &pipeConn{h: h, addr: pipeAddr(l.name), server: true}, nil
	}
}

func (l *pipeListener) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	next := l.next
	l.next = windows.InvalidHandle
	closeEv := l.closeEv
	closeNow := l.accepting == 0
	if closeNow {
		l.closeEv = 0
	}
	l.mu.Unlock()

	if closeEv != 0 {
		_ = windows.SetEvent(closeEv)
	}
	if next != windows.InvalidHandle {
		_ = windows.CancelIoEx(next, nil)
		_ = windows.CloseHandle(next)
	}
	if closeNow && closeEv != 0 {
		_ = windows.CloseHandle(closeEv)
	}
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr(l.name) }

type pipeConn struct {
	h      windows.Handle
	addr   pipeAddr
	server bool

	rmu sync.Mutex
	wmu sync.Mutex

	closed    atomic.Bool
	rDeadline atomic.Int64
	wDeadline atomic.Int64
}

func deadlineWaitMS(dlNs int64) (uint32, bool) {
	if dlNs == 0 {
		return windows.INFINITE, false
	}
	rem := time.Until(time.Unix(0, dlNs))
	if rem <= 0 {
		return 0, true
	}
	ms := rem.Milliseconds()
	if ms == 0 {
		ms = 1
	}
	if ms > int64(windows.INFINITE-1) {
		return windows.INFINITE, false
	}
	return uint32(ms), false
}

func (c *pipeConn) waitOverlapped(ol *windows.Overlapped, dlNs int64) (int, error) {
	waitMS, expired := deadlineWaitMS(dlNs)
	if expired {
		_ = windows.CancelIoEx(c.h, ol)
		var done uint32
		_ = windows.GetOverlappedResult(c.h, ol, &done, true)
		return 0, os.ErrDeadlineExceeded
	}
	event, err := windows.WaitForSingleObject(ol.HEvent, waitMS)
	if err != nil {
		_ = windows.CancelIoEx(c.h, ol)
		var done uint32
		_ = windows.GetOverlappedResult(c.h, ol, &done, true)
		return 0, err
	}
	if event == waitTimeoutCode {
		_ = windows.CancelIoEx(c.h, ol)
		var done uint32
		_ = windows.GetOverlappedResult(c.h, ol, &done, true)
		return int(done), os.ErrDeadlineExceeded
	}
	var done uint32
	if err := windows.GetOverlappedResult(c.h, ol, &done, false); err != nil {
		return int(done), err
	}
	return int(done), nil
}

func (c *pipeConn) Read(p []byte) (int, error) {
	if c.closed.Load() {
		return 0, net.ErrClosed
	}
	c.rmu.Lock()
	defer c.rmu.Unlock()

	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(ev)

	var ol windows.Overlapped
	ol.HEvent = ev
	var done uint32
	err = windows.ReadFile(c.h, p, &done, &ol)
	if err == nil {
		return int(done), nil
	}
	if errors.Is(err, windows.ERROR_IO_PENDING) {
		return c.waitOverlapped(&ol, c.rDeadline.Load())
	}
	return int(done), err
}

func (c *pipeConn) Write(p []byte) (int, error) {
	if c.closed.Load() {
		return 0, net.ErrClosed
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()

	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(ev)

	var ol windows.Overlapped
	ol.HEvent = ev
	var done uint32
	err = windows.WriteFile(c.h, p, &done, &ol)
	if err == nil {
		return int(done), nil
	}
	if errors.Is(err, windows.ERROR_IO_PENDING) {
		return c.waitOverlapped(&ol, c.wDeadline.Load())
	}
	return int(done), err
}

func (c *pipeConn) Close() error {
	if !c.closed.CompareAndSwap(false, true) {
		return nil
	}
	_ = windows.CancelIoEx(c.h, nil)
	if c.server {
		_ = windows.DisconnectNamedPipe(c.h)
	}
	return windows.CloseHandle(c.h)
}

func (c *pipeConn) LocalAddr() net.Addr  { return c.addr }
func (c *pipeConn) RemoteAddr() net.Addr { return c.addr }

func (c *pipeConn) SetDeadline(t time.Time) error {
	var ns int64
	if !t.IsZero() {
		ns = t.UnixNano()
	}
	c.rDeadline.Store(ns)
	c.wDeadline.Store(ns)
	return nil
}

func (c *pipeConn) SetReadDeadline(t time.Time) error {
	var ns int64
	if !t.IsZero() {
		ns = t.UnixNano()
	}
	c.rDeadline.Store(ns)
	return nil
}

func (c *pipeConn) SetWriteDeadline(t time.Time) error {
	var ns int64
	if !t.IsZero() {
		ns = t.UnixNano()
	}
	c.wDeadline.Store(ns)
	return nil
}

// Dial 连接指定的 Windows Named Pipe。
func Dial(ctx context.Context, addr string) (net.Conn, error) {
	namePtr, err := windows.UTF16PtrFromString(addr)
	if err != nil {
		return nil, err
	}
	for {
		h, err := windows.CreateFile(
			namePtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED|securitySQOSPresent|securityAnonymous,
			0,
		)
		if err == nil {
			return &pipeConn{h: h, addr: pipeAddr(addr)}, nil
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(15 * time.Millisecond):
		}
	}
}

// ShellEnvSnippet 返回在 PowerShell 中设置 SSH_AUTH_SOCK 的命令片段。
func ShellEnvSnippet(endpoint string) string {
	escaped := strings.ReplaceAll(endpoint, `"`, "`\"")
	return `$env:SSH_AUTH_SOCK = "` + escaped + `"`
}
