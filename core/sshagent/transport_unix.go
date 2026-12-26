//go:build !windows

package sshagent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// macOS sockaddr_un.sun_path 上限约 104 字节（含结尾 NUL），留足安全余量。
	maxUnixSocketLen = 103
	preferredSockLen = 96
)

// DefaultEndpoint 根据配置目录推导本机 Unix domain socket 路径；
// 路径过长时退回每用户独立 0700 子目录下的短路径，避免共享 /tmp 下的可预测路径竞态。
func DefaultEndpoint(configDir string) string {
	dir := strings.TrimSpace(configDir)
	if dir != "" {
		candidate := filepath.Join(dir, "agent.sock")
		if len(candidate) <= preferredSockLen {
			return candidate
		}
	}
	sum := sha256.Sum256([]byte(dir))
	uid := os.Getuid()
	subDir := fmt.Sprintf("sa-%d-%s", uid, hex.EncodeToString(sum[:4]))
	candidate := filepath.Join(os.TempDir(), subDir, "a.sock")
	if len(candidate) <= preferredSockLen {
		return candidate
	}
	return filepath.Join("/tmp", subDir, "a.sock")
}

func defaultUpstreamAddr() string {
	return strings.TrimSpace(os.Getenv("SSH_AUTH_SOCK"))
}

func canonicalUnixPath(p string) string {
	p = filepath.Clean(strings.TrimSpace(p))
	if p == "" || p == "." {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	} else {
		// 目标套接字尚未创建时，解析其父目录以消除 /var -> /private/var 等符号链接差异。
		parent := filepath.Dir(p)
		if rParent, perr := filepath.EvalSymlinks(parent); perr == nil {
			p = filepath.Join(rParent, filepath.Base(p))
		}
	}
	return filepath.Clean(p)
}

func sameEndpoint(a, b string) bool {
	ca := canonicalUnixPath(a)
	cb := canonicalUnixPath(b)
	return ca != "" && ca == cb
}

func listenEndpoint(endpoint string) (net.Listener, func(), error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return nil, nil, errors.New("sshagent: 监听路径不能为空")
	}
	if len(endpoint) > maxUnixSocketLen {
		return nil, nil, fmt.Errorf("sshagent: Unix 套接字路径过长（%d 字节，上限 %d）", len(endpoint), maxUnixSocketLen)
	}
	parent := filepath.Dir(endpoint)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, nil, fmt.Errorf("sshagent: 创建套接字目录失败: %w", err)
	}
	// 当套接字位于临时目录子目录时，确保目录仅对当前用户可访问，消除 Listen->Chmod TOCTOU。
	if err := ensurePrivateParentDir(parent); err != nil {
		return nil, nil, err
	}

	if fi, err := os.Lstat(endpoint); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, nil, errors.New("sshagent: 目标路径已存在且不是 Unix 套接字")
		}
		if conn, derr := net.DialTimeout("unix", endpoint, 150*time.Millisecond); derr == nil {
			_ = conn.Close()
			return nil, nil, ErrAddressInUse
		}
		if rerr := os.Remove(endpoint); rerr != nil {
			return nil, nil, fmt.Errorf("sshagent: 清理残留套接字失败: %w", rerr)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, fmt.Errorf("sshagent: 检查套接字路径失败: %w", err)
	}

	ln, err := net.Listen("unix", endpoint)
	if err != nil {
		return nil, nil, fmt.Errorf("sshagent: 监听 Unix 套接字失败: %w", err)
	}
	if err := os.Chmod(endpoint, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(endpoint)
		return nil, nil, fmt.Errorf("sshagent: 设置套接字权限失败: %w", err)
	}
	createdInfo, _ := os.Lstat(endpoint)
	cleanup := func() {
		if createdInfo == nil {
			return
		}
		if curInfo, err := os.Lstat(endpoint); err == nil && os.SameFile(createdInfo, curInfo) {
			_ = os.Remove(endpoint)
		}
	}
	return ln, cleanup, nil
}

func isSharedTempRoot(dir string) bool {
	c := canonicalUnixPath(dir)
	for _, root := range []string{"/tmp", os.TempDir()} {
		if rc := canonicalUnixPath(root); rc != "" && c == rc {
			return true
		}
	}
	return false
}

func isInsideTempDir(dir string) bool {
	c := canonicalUnixPath(dir)
	for _, root := range []string{"/tmp", os.TempDir()} {
		rc := canonicalUnixPath(root)
		if rc == "" || c == rc {
			continue
		}
		if rel, err := filepath.Rel(rc, c); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func ensurePrivateParentDir(dir string) error {
	if isSharedTempRoot(dir) || !isInsideTempDir(dir) {
		return nil
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("sshagent: 检查套接字目录失败: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("sshagent: 套接字父目录必须是普通目录")
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return fmt.Errorf("sshagent: 收紧套接字目录权限失败: %w", err)
		}
	}
	return verifyDirOwnedByCurrentUser(info)
}

// Dial 连接指定的 Unix domain socket。
func Dial(ctx context.Context, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", addr)
}

// ShellEnvSnippet 返回在 POSIX shell 中导出 SSH_AUTH_SOCK 的命令片段。
func ShellEnvSnippet(endpoint string) string {
	escaped := strings.ReplaceAll(endpoint, "'", `'\''`)
	return "export SSH_AUTH_SOCK='" + escaped + "'"
}
