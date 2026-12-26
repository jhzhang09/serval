package engine

import (
	"crypto/ed25519"
	"crypto/rand"
	"path/filepath"
	"testing"

	"serval/core/hosts"
	"serval/core/vault"

	"golang.org/x/crypto/ssh"
)

func TestVaultTrustLookupAndTrust(t *testing.T) {
	v, err := vault.Open(filepath.Join(t.TempDir(), "vault.json"), "dev-test")
	if err != nil {
		t.Fatal(err)
	}
	pubRaw, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := ssh.NewPublicKey(pubRaw)
	if err != nil {
		t.Fatal(err)
	}

	addr := TrustedAddress(hosts.Host{Address: "example.com", Port: 2222})
	if addr != "[example.com]:2222" {
		t.Fatalf("unexpected trusted address: %q", addr)
	}
	vt := VaultTrust{Vault: v}
	if err := vt.Trust(addr, pub); err != nil {
		t.Fatal(err)
	}
	got, err := vt.Lookup(addr)
	if err != nil || len(got) != 1 {
		t.Fatalf("Lookup failed: err=%v len=%d", err, len(got))
	}
	if HostKeyFingerprint(got[0]) != HostKeyFingerprint(pub) {
		t.Fatal("fingerprint mismatch")
	}

	// 大小写与尾点应映射到同一信任键。
	upperAddr := TrustedAddress(hosts.Host{Address: "EXAMPLE.COM.", Port: 2222})
	if upperAddr != addr {
		t.Fatalf("expected normalized address %q, got %q", addr, upperAddr)
	}
	if got2, err := vt.Lookup("EXAMPLE.COM.:2222"); err != nil || len(got2) != 1 {
		t.Fatalf("case/trailing-dot Lookup failed: err=%v len=%d", err, len(got2))
	}

	// 损坏的公钥行必须 Fail-Closed 返回错误，不能降级为 TOFU。
	badCh, err := vault.JSONChange(KindKnownHost, KnownHostID(addr), KnownHost{Host: addr, Keys: []string{"corrupted-key-line"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Apply([]vault.Change{badCh}); err != nil {
		t.Fatal(err)
	}
	if _, err := vt.Lookup(addr); err == nil {
		t.Fatal("corrupted knownhost key line must return error")
	}
}
