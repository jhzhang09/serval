package sshagent

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"serval/core/keys"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

func mustGenKey(t *testing.T, kind, name, passphrase string, enabled bool) keys.Key {
	t.Helper()
	k, err := keys.Generate(kind, name, name+"@test", passphrase)
	if err != nil {
		t.Fatal(err)
	}
	k.ID = name
	k.AgentEnabled = enabled
	return k
}

func dialClient(t *testing.T, addr string) (agent.ExtendedAgent, net.Conn) {
	t.Helper()
	conn, err := Dial(context.Background(), addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return agent.NewClient(conn), conn
}

func TestServerListAndSignEd25519AndRSAFlags(t *testing.T) {
	edOn := mustGenKey(t, keys.Ed25519, "ed-on", "", true)
	edOff := mustGenKey(t, keys.Ed25519, "ed-off", "", false)
	rsaOn := mustGenKey(t, keys.RSA4096, "rsa-on", "", true)

	srv, err := Start(Config{Endpoint: testEndpoint(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	stats := srv.SetKeys([]keys.Key{edOn, edOff, rsaOn})
	if stats.LoadedKeys != 2 || stats.LoadedIdentities != 2 {
		t.Fatalf("加载统计异常: %+v", stats)
	}

	cli, _ := dialClient(t, srv.Addr())
	list, err := cli.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("应仅暴露 2 把已启用密钥，实际 %d", len(list))
	}

	payload := []byte("serval-agent-sign-test")
	for _, k := range list {
		pub, err := ssh.ParsePublicKey(k.Blob)
		if err != nil {
			t.Fatal(err)
		}
		if k.Comment == "ed-on" {
			sig, err := cli.Sign(pub, payload)
			if err != nil {
				t.Fatalf("Ed25519 签名失败: %v", err)
			}
			if err := pub.Verify(payload, sig); err != nil {
				t.Fatalf("Ed25519 验签失败: %v", err)
			}
		} else if k.Comment == "rsa-on" {
			sig256, err := cli.SignWithFlags(pub, payload, agent.SignatureFlagRsaSha256)
			if err != nil {
				t.Fatalf("RSA SHA256 签名失败: %v", err)
			}
			if sig256.Format != ssh.KeyAlgoRSASHA256 {
				t.Fatalf("期望 %s，得到 %s", ssh.KeyAlgoRSASHA256, sig256.Format)
			}
			if err := pub.Verify(payload, sig256); err != nil {
				t.Fatalf("RSA SHA256 验签失败: %v", err)
			}

			sig512, err := cli.SignWithFlags(pub, payload, agent.SignatureFlagRsaSha512)
			if err != nil {
				t.Fatalf("RSA SHA512 签名失败: %v", err)
			}
			if sig512.Format != ssh.KeyAlgoRSASHA512 {
				t.Fatalf("期望 %s，得到 %s", ssh.KeyAlgoRSASHA512, sig512.Format)
			}
			if err := pub.Verify(payload, sig512); err != nil {
				t.Fatalf("RSA SHA512 验签失败: %v", err)
			}
		}
	}
	if len(srv.Audit()) != 3 {
		t.Fatalf("期望 3 条审计记录，实际 %d", len(srv.Audit()))
	}
}

func TestServerCertificateAndBaseKey(t *testing.T) {
	userKey := mustGenKey(t, keys.Ed25519, "cert-user", "", true)
	_, caPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caSigner, err := ssh.NewSignerFromKey(caPriv)
	if err != nil {
		t.Fatal(err)
	}
	userPub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(userKey.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	cert := &ssh.Certificate{
		Key:             userPub,
		CertType:        ssh.UserCert,
		KeyId:           "alice@serval",
		ValidPrincipals: []string{"alice"},
		ValidAfter:      uint64(now.Add(-time.Minute).Unix()),
		ValidBefore:     uint64(now.Add(time.Hour).Unix()),
	}
	if err := cert.SignCert(rand.Reader, caSigner); err != nil {
		t.Fatal(err)
	}
	userKey.Certificate = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(cert)))

	srv, err := Start(Config{Endpoint: testEndpoint(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	stats := srv.SetKeys([]keys.Key{userKey})
	if stats.LoadedKeys != 1 || stats.LoadedIdentities != 2 {
		t.Fatalf("证书密钥应加载 1 把钥匙 / 2 条身份，实际 %+v", stats)
	}

	cli, _ := dialClient(t, srv.Addr())
	list, err := cli.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || !strings.Contains(list[0].Format, "-cert-") || list[0].Comment != "cert-user (cert)" {
		t.Fatalf("期望先暴露证书再暴露基础公钥，实际 %+v", list)
	}
	certPub, err := ssh.ParsePublicKey(list[0].Blob)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("cert-payload")
	sig, err := cli.Sign(certPub, data)
	if err != nil {
		t.Fatal(err)
	}
	if err := certPub.Verify(data, sig); err != nil {
		t.Fatal(err)
	}
	audit := srv.Audit()
	if len(audit) != 1 || !audit[0].IsCert {
		t.Fatalf("审计记录应标记 IsCert=true，实际 %+v", audit)
	}
}

func TestServerSkipsUnsavedEncryptedKey(t *testing.T) {
	encSaved := mustGenKey(t, keys.Ed25519, "enc-saved", "pass-123", true)
	encUnsaved := mustGenKey(t, keys.Ed25519, "enc-unsaved", "pass-456", true)
	encUnsaved.Passphrase = ""

	srv, err := Start(Config{Endpoint: testEndpoint(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	stats := srv.SetKeys([]keys.Key{encSaved, encUnsaved})
	if stats.LoadedKeys != 1 || stats.SkippedEncrypted != 1 {
		t.Fatalf("统计异常: %+v", stats)
	}
	cli, _ := dialClient(t, srv.Addr())
	list, err := cli.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Comment != "enc-saved" {
		t.Fatalf("仅应暴露已保存口令的私钥，实际 %+v", list)
	}
}

func TestServerClearKeysOnLock(t *testing.T) {
	k := mustGenKey(t, keys.Ed25519, "lock-key", "", true)
	srv, err := Start(Config{Endpoint: testEndpoint(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	srv.SetKeys([]keys.Key{k})
	cli, _ := dialClient(t, srv.Addr())
	list, err := cli.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("锁定前应有 1 把密钥: len=%d err=%v", len(list), err)
	}
	pub, err := ssh.ParsePublicKey(list[0].Blob)
	if err != nil {
		t.Fatal(err)
	}

	srv.ClearKeys()
	list, err = cli.List()
	if err != nil || len(list) != 0 {
		t.Fatalf("锁定后应返回空列表: len=%d err=%v", len(list), err)
	}
	if _, err := cli.Sign(pub, []byte("after-lock")); err == nil {
		t.Fatal("锁定后签名应失败")
	}
}

func TestServerApprovalPolicyAllowAndDeny(t *testing.T) {
	k := mustGenKey(t, keys.Ed25519, "approval-key", "", true)
	var allow atomic.Bool
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var blockOnce atomic.Bool

	srv, err := Start(Config{
		Endpoint:          testEndpoint(t),
		ConfirmBeforeSign: true,
		Approve: func(ctx context.Context, req SignRequest) (bool, error) {
			if blockOnce.Swap(false) {
				entered <- struct{}{}
				select {
				case <-release:
				case <-ctx.Done():
					return false, ctx.Err()
				}
			}
			return allow.Load(), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	srv.SetKeys([]keys.Key{k})

	cli, _ := dialClient(t, srv.Addr())
	list, err := cli.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("list 失败: len=%d err=%v", len(list), err)
	}
	pub, _ := ssh.ParsePublicKey(list[0].Blob)

	allow.Store(false)
	if _, err := cli.Sign(pub, []byte("deny-me")); err == nil {
		t.Fatal("拒绝策略下签名应失败")
	}
	if audit := srv.Audit(); len(audit) == 0 || audit[0].Outcome != OutcomeDenied {
		t.Fatalf("拒绝后应记录 OutcomeDenied，实际 %+v", audit)
	}

	allow.Store(true)
	if _, err := cli.Sign(pub, []byte("allow-me")); err != nil {
		t.Fatalf("允许策略下签名失败: %v", err)
	}

	// 审批阻塞期间锁库：放行后应二次校验失败，不能签出数据。
	blockOnce.Store(true)
	errCh := make(chan error, 1)
	go func() {
		_, serr := cli.Sign(pub, []byte("lock-during-approve"))
		errCh <- serr
	}()
	<-entered
	srv.ClearKeys()
	close(release)
	if serr := <-errCh; serr == nil {
		t.Fatal("审批期间锁库后必须拒绝签名")
	}

	// 关闭服务时必须立即取消阻塞中的审批。
	srv.SetKeys([]keys.Key{k})
	done := make(chan error, 1)
	blockOnce.Store(true)
	release = make(chan struct{})
	go func() {
		_, serr := srv.Sign(pub, []byte("close-during-approve"))
		done <- serr
	}()
	<-entered
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case serr := <-done:
		if serr == nil {
			t.Fatal("关闭服务时阻塞中的签名应报错退出")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close 未能唤醒阻塞中的 Approve")
	}
}

func TestServerReadOnlyRejectsMutatingRequests(t *testing.T) {
	srv, err := Start(Config{Endpoint: testEndpoint(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)

	cli, _ := dialClient(t, srv.Addr())
	if err := cli.Add(agent.AddedKey{PrivateKey: priv}); err == nil {
		t.Fatal("Add 应被拒绝")
	}
	if err := cli.Remove(signer.PublicKey()); err == nil {
		t.Fatal("Remove 应被拒绝")
	}
	if err := cli.RemoveAll(); err == nil {
		t.Fatal("RemoveAll 应被拒绝")
	}
	if err := cli.Lock([]byte("pw")); err == nil {
		t.Fatal("Lock 应被拒绝")
	}
	if err := cli.Unlock([]byte("pw")); err == nil {
		t.Fatal("Unlock 应被拒绝")
	}
	if _, err := cli.Extension("custom@example.com", nil); !errors.Is(err, agent.ErrExtensionUnsupported) {
		t.Fatalf("Extension 应返回 ErrExtensionUnsupported，得到 %v", err)
	}
}

// mockSKAgent 模拟包含 FIDO2 sk-ssh-ed25519@openssh.com 硬件密钥的系统 ssh-agent。
type mockSKAgent struct {
	mu      sync.Mutex
	key     *agent.Key
	signErr error
	signed  int
}

func (m *mockSKAgent) List() ([]*agent.Key, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return []*agent.Key{m.key}, nil
}

func (m *mockSKAgent) Sign(key ssh.PublicKey, data []byte) (*ssh.Signature, error) {
	return m.SignWithFlags(key, data, 0)
}

func (m *mockSKAgent) SignWithFlags(key ssh.PublicKey, data []byte, _ agent.SignatureFlags) (*ssh.Signature, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !bytes.Equal(key.Marshal(), m.key.Blob) {
		return nil, errors.New("unknown key")
	}
	if m.signErr != nil {
		return nil, m.signErr
	}
	m.signed++
	return &ssh.Signature{Format: m.key.Format, Blob: append([]byte("sk-sig:"), data...)}, nil
}

func (m *mockSKAgent) Add(agent.AddedKey) error       { return ErrReadOnly }
func (m *mockSKAgent) Remove(ssh.PublicKey) error     { return ErrReadOnly }
func (m *mockSKAgent) RemoveAll() error               { return ErrReadOnly }
func (m *mockSKAgent) Lock([]byte) error              { return ErrReadOnly }
func (m *mockSKAgent) Unlock([]byte) error            { return ErrReadOnly }
func (m *mockSKAgent) Signers() ([]ssh.Signer, error) { return nil, nil }
func (m *mockSKAgent) Extension(string, []byte) ([]byte, error) {
	return nil, agent.ErrExtensionUnsupported
}

func TestServerSignersIntegration(t *testing.T) {
	k := mustGenKey(t, keys.Ed25519, "signer-key", "", true)
	srv, err := Start(Config{Endpoint: testEndpoint(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	srv.SetKeys([]keys.Key{k})

	signers, err := srv.Signers()
	if err != nil || len(signers) != 1 {
		t.Fatalf("Signers 异常: len=%d err=%v", len(signers), err)
	}
	data := []byte("direct-signer-data")
	sig, err := signers[0].Sign(rand.Reader, data)
	if err != nil {
		t.Fatal(err)
	}
	if err := signers[0].PublicKey().Verify(data, sig); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultEndpointPrivateTempDirAndCloseCancelsUpstream(t *testing.T) {
	// 1. 超过长度阈值的配置目录在 Unix 下应回退到带用户 UID 的独立子目录；Windows 使用命名管道。
	longDir := "/" + strings.Repeat("deep-config-dir/", 8)
	ep := DefaultEndpoint(longDir)
	if runtime.GOOS == "windows" {
		if !strings.HasPrefix(ep, `\\.\pipe\serval-ssh-agent`) {
			t.Fatalf("unexpected windows endpoint: %q", ep)
		}
	} else if !strings.Contains(ep, "sa-") || !strings.HasSuffix(ep, "/a.sock") {
		t.Fatalf("unexpected fallback endpoint: %q", ep)
	}

	// 2. 上游 agent 挂起时，Server.Close() 应在 1s 内返回而不阻塞 60s。
	upSock := testEndpoint(t)
	ln, cleanup, err := listenEndpoint(upSock)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	defer ln.Close()
	release := make(chan struct{})
	defer close(release)
	go func() {
		conn, aerr := ln.Accept()
		if aerr != nil {
			return
		}
		defer conn.Close()
		<-release
	}()

	srv, err := Start(Config{
		Endpoint:     testEndpoint(t),
		Passthrough:  true,
		UpstreamAddr: upSock,
	})
	if err != nil {
		t.Fatal(err)
	}
	cli, conn := dialClient(t, srv.Addr())
	defer conn.Close()
	doneList := make(chan struct{})
	go func() {
		_, _ = cli.List()
		close(doneList)
	}()
	time.Sleep(80 * time.Millisecond)

	start := time.Now()
	_ = srv.Close()
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Server.Close() 被挂起上游阻塞过久: %v", elapsed)
	}
	select {
	case <-doneList:
	case <-time.After(time.Second):
		t.Fatal("List 请求未随 Server.Close() 退出")
	}
}
