package sshconn

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"serval/core/keys"
	"serval/internal/devsshd"

	"golang.org/x/crypto/ssh"
)

func makeTestUserCA(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func signTestUserCert(t *testing.T, ca ssh.Signer, userPub ssh.PublicKey, principals []string, validAfter, validBefore uint64) []byte {
	t.Helper()
	cert := &ssh.Certificate{
		Key:             userPub,
		Serial:          1,
		CertType:        ssh.UserCert,
		KeyId:           "test-user-cert",
		ValidPrincipals: principals,
		ValidAfter:      validAfter,
		ValidBefore:     validBefore,
	}
	if err := cert.SignCert(rand.Reader, ca); err != nil {
		t.Fatal(err)
	}
	return ssh.MarshalAuthorizedKey(cert)
}

func TestCertificateAuthIntegration(t *testing.T) {
	ca := makeTestUserCA(t)
	otherCA := makeTestUserCA(t)

	userKey, err := keys.Generate(keys.Ed25519, "cert-user", "tester@laptop", "")
	if err != nil {
		t.Fatal(err)
	}
	userPub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(userKey.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	otherKey, err := keys.Generate(keys.Ed25519, "other", "other@laptop", "")
	if err != nil {
		t.Fatal(err)
	}
	otherPub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(otherKey.PublicKey))
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	validAfter := uint64(now.Add(-time.Minute).Unix())
	validBefore := uint64(now.Add(time.Hour).Unix())
	validCert := signTestUserCert(t, ca, userPub, []string{"tester"}, validAfter, validBefore)

	server := startServer(t, devsshd.Options{UserCA: ca.PublicKey()})
	policy := acceptAll(t)

	// 1. 有效用户证书成功登录并执行命令
	cfg := dialConfig(server, policy)
	cfg.User = "tester"
	cfg.Password = ""
	cfg.KeyPEM = []byte(userKey.PrivateKey)
	cfg.CertText = validCert
	client := mustDial(t, cfg)
	if _, err := client.Ping(context.Background()); err != nil {
		t.Fatalf("有效证书登录后 Ping 失败: %v", err)
	}
	if runtime.GOOS != "windows" {
		out, err := client.Output("echo cert-ok")
		if err != nil || !strings.Contains(string(out), "cert-ok") {
			t.Fatalf("有效证书登录后执行命令失败: out=%q err=%v", string(out), err)
		}
	}

	// 2. 过期证书被拒绝
	expiredCert := signTestUserCert(t, ca, userPub, []string{"tester"}, uint64(now.Add(-2*time.Hour).Unix()), uint64(now.Add(-time.Minute).Unix()))
	cfg.CertText = expiredCert
	if _, err := Dial(context.Background(), cfg); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("过期证书应返回 ErrAuthFailed，得到 %v", err)
	}

	// 3. Principal 不匹配被拒绝
	wrongPrincipal := signTestUserCert(t, ca, userPub, []string{"alice"}, validAfter, validBefore)
	cfg.CertText = wrongPrincipal
	if _, err := Dial(context.Background(), cfg); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("principal 不匹配应返回 ErrAuthFailed，得到 %v", err)
	}

	// 4. 非信任 CA 签发的证书被拒绝
	untrustedCert := signTestUserCert(t, otherCA, userPub, []string{"tester"}, validAfter, validBefore)
	cfg.CertText = untrustedCert
	if _, err := Dial(context.Background(), cfg); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("非信任 CA 证书应返回 ErrAuthFailed，得到 %v", err)
	}

	// 5. 证书与私钥不匹配直接报错
	mismatchCert := signTestUserCert(t, ca, otherPub, []string{"tester"}, validAfter, validBefore)
	cfg.CertText = mismatchCert
	if _, err := Dial(context.Background(), cfg); !errors.Is(err, ErrInvalidCertificate) {
		t.Fatalf("证书与私钥不匹配应返回 ErrInvalidCertificate，得到 %v", err)
	}

	// 6. 经由跳板机使用用户证书完成多跳连接
	jump := startServer(t, devsshd.Options{})
	jumpCfg := hopConfig(jump, testPassword, policy)
	cfg.CertText = validCert
	cfg.Jumps = []Config{jumpCfg}
	viaClient := mustDial(t, cfg)
	if _, err := viaClient.Ping(context.Background()); err != nil {
		t.Fatalf("经跳板机使用证书连接后 Ping 失败: %v", err)
	}
	if runtime.GOOS != "windows" {
		out, err := viaClient.Output("echo cert-jump-ok")
		if err != nil || !strings.Contains(string(out), "cert-jump-ok") {
			t.Fatalf("经跳板机使用证书连接失败: out=%q err=%v", string(out), err)
		}
	}
}
