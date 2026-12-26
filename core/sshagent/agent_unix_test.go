//go:build !windows

package sshagent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"serval/core/keys"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

func testEndpoint(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "serval-sa-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "a.sock")
}

func TestServerUpstreamPassthroughAndLoopGuard(t *testing.T) {
	edPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	edSSHPub, _ := ssh.NewPublicKey(edPub)
	mock := &mockSKAgent{
		key: &agent.Key{
			Format:  ssh.KeyAlgoSKED25519,
			Blob:    edSSHPub.Marshal(),
			Comment: "yubikey-fido2",
		},
	}

	sock := testEndpoint(t)
	srv, err := Start(Config{
		Endpoint:     sock,
		Passthrough:  true,
		UpstreamAddr: "/mock/system-agent.sock",
		UpstreamDialer: func(_ context.Context, _ string) (net.Conn, error) {
			a, b := net.Pipe()
			go func() {
				defer b.Close()
				_ = agent.ServeAgent(mock, b)
			}()
			return a, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	vaultKey := mustGenKey(t, keys.Ed25519, "vault-ed", "", true)
	srv.SetKeys([]keys.Key{vaultKey})

	cli, _ := dialClient(t, srv.Addr())
	list, err := cli.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[1].Comment != "yubikey-fido2" {
		t.Fatalf("期望 1 把保险库密钥 + 1 把透传 FIDO2 密钥，实际 %+v", list)
	}

	signers, err := srv.Signers()
	if err != nil || len(signers) != 2 {
		t.Fatalf("Signers 返回异常: len=%d err=%v", len(signers), err)
	}
	sig, err := signers[1].Sign(rand.Reader, []byte("challenge"))
	if err != nil {
		t.Fatalf("透传签名失败: %v", err)
	}
	if !strings.HasPrefix(string(sig.Blob), "sk-sig:") {
		t.Fatalf("签名结果异常: %+v", sig)
	}
	if audit := srv.Audit(); len(audit) == 0 || audit[0].Source != SourceUpstream || audit[0].Outcome != OutcomeAllowed {
		t.Fatalf("期望记录 SourceUpstream 审计，实际 %+v", audit)
	}

	// 自循环检测：符号链接指向自身套接字时不得递归拨号。
	linkDir, err := os.MkdirTemp("/tmp", "serval-sal-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(linkDir) })
	link := filepath.Join(linkDir, "self.sock")
	if err := os.Symlink(sock, link); err != nil {
		t.Fatal(err)
	}
	if !sameEndpoint(sock, link) {
		t.Fatalf("sameEndpoint 应识别符号链接自循环: %s vs %s", sock, link)
	}
	var dialCalled atomic.Bool
	selfSrv, err := Start(Config{
		Endpoint:    testEndpoint(t),
		Passthrough: true,
		UpstreamDialer: func(_ context.Context, _ string) (net.Conn, error) {
			dialCalled.Store(true)
			return nil, errors.New("should never be called")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	selfSrv.upstreamAddr = selfSrv.endpoint
	selfSrv.SetKeys([]keys.Key{vaultKey})
	if _, ok := selfSrv.usableUpstream(); ok {
		t.Fatal("upstream 指向自身时 usableUpstream 必须返回 false")
	}
	if _, err := selfSrv.List(); err != nil {
		t.Fatal(err)
	}
	if dialCalled.Load() {
		t.Fatal("upstream 指向自身时不应拨号")
	}
	_ = selfSrv.Close()
}

func TestServerStaleSocketCleanupAndInUseProtection(t *testing.T) {
	sock := testEndpoint(t)
	srv1, err := Start(Config{Endpoint: sock})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Start(Config{Endpoint: sock}); !errors.Is(err, ErrAddressInUse) {
		t.Fatalf("运行中套接字应返回 ErrAddressInUse，得到 %v", err)
	}
	if err := srv1.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(sock); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Close 后应删除套接字文件，实际 err=%v", err)
	}

	// 制造无进程监听的残留套接字文件：新实例应自动清理并启动成功。
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	uln := ln.(*net.UnixListener)
	uln.SetUnlinkOnClose(false)
	_ = uln.Close()

	srv2, err := Start(Config{Endpoint: sock})
	if err != nil {
		t.Fatalf("应自动清理残留套接字并启动，实际失败: %v", err)
	}
	_ = srv2.Close()

	// 普通文件绝不能被当成残留套接字删掉。
	regular := filepath.Join(filepath.Dir(sock), "regular.txt")
	if err := os.WriteFile(regular, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Start(Config{Endpoint: regular}); err == nil {
		t.Fatal("普通文件路径应被拒绝监听")
	}
	if _, err := os.Stat(regular); err != nil {
		t.Fatalf("普通文件不应被删除: %v", err)
	}
}

func TestDefaultEndpointShortensLongPath(t *testing.T) {
	longDir := filepath.Join("/tmp", strings.Repeat("a", 120))
	ep := DefaultEndpoint(longDir)
	if len(ep) > maxUnixSocketLen {
		t.Fatalf("长目录应回退到短路径，实际长度 %d: %s", len(ep), ep)
	}
	shortDir := "/tmp/sv"
	if got := DefaultEndpoint(shortDir); got != filepath.Join(shortDir, "agent.sock") {
		t.Fatalf("短目录应保留配置目录下 agent.sock，实际 %s", got)
	}
}

func TestUnixSocketAndPrivateDirPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), strings.Repeat("d", 110))
	ep := DefaultEndpoint(dir)
	srv, err := Start(Config{Endpoint: ep})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer srv.Close()

	pinfo, err := os.Stat(filepath.Dir(ep))
	if err != nil {
		t.Fatalf("stat private dir failed: %v", err)
	}
	if mode := pinfo.Mode().Perm(); mode != 0o700 {
		t.Fatalf("private temp dir perm = %o, want 700", mode)
	}
	sinfo, err := os.Stat(ep)
	if err != nil {
		t.Fatalf("stat socket failed: %v", err)
	}
	if mode := sinfo.Mode().Perm(); mode != 0o600 {
		t.Fatalf("socket perm = %o, want 600", mode)
	}
}
