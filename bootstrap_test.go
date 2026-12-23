package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"serval/core/hosts"
	"serval/core/vault"
)

func TestBootstrapAppAndLifecycle(t *testing.T) {
	// 1. 空白目录、无 ~/.ssh/known_hosts（移动端模式）可正常初始化并关闭。
	dir1 := t.TempDir()
	opts1 := appBootstrapOptions{
		ConfigDir: dir1,
		Device:    &memDevice{m: map[string][]byte{}},
		LocalUser: "mobile",
	}
	a1, err := bootstrapApp(opts1)
	if err != nil {
		t.Fatalf("bootstrapApp(fresh): %v", err)
	}
	if a1.vault.State() != vault.Unprotected {
		t.Fatalf("expected Unprotected vault, got %v", a1.vault.State())
	}
	if len(a1.knownHosts) != 0 {
		t.Fatalf("expected empty knownHosts, got %v", a1.knownHosts)
	}
	if a1.localUser != "mobile" {
		t.Fatalf("expected localUser=mobile, got %q", a1.localUser)
	}
	if _, err := os.Stat(filepath.Join(dir1, "device-id")); err != nil {
		t.Fatalf("expected device-id to exist: %v", err)
	}
	if got, want := a1.vault.Path(), filepath.Join(dir1, "vault.json"); got != want {
		t.Fatalf("expected vault path %q, got %q", want, got)
	}
	a1.local.DisableAutoCheckUpdate = true
	var q1 []func()
	startAppLifecycle(a1, func(fn func()) { q1 = append(q1, fn) }, func() time.Duration { return 0 }, opts1)
	if a1.post == nil || a1.idleTime == nil {
		t.Fatal("startAppLifecycle did not wire post and idleTime")
	}
	shutdownApp(a1)

	// 2. 受保护保险库写入了本机记住的密钥时，bootstrapApp 自动解锁并读出数据。
	dir2 := t.TempDir()
	devID, err := vault.DeviceID(filepath.Join(dir2, "device-id"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := vault.Open(filepath.Join(dir2, "vault.json"), devID)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Protect(masterPassword); err != nil {
		t.Fatal(err)
	}
	if err := v.Apply([]vault.Change{hostChange(hosts.Host{ID: "h1", Name: "prod", Address: "10.0.0.1", Port: 22, User: "ops"})}); err != nil {
		t.Fatal(err)
	}
	mem := &memDevice{m: map[string][]byte{
		rememberedKeyName(v.ID()): v.Key(),
	}}
	opts2 := appBootstrapOptions{
		ConfigDir: dir2,
		Device:    mem,
	}
	a2, err := bootstrapApp(opts2)
	if err != nil {
		t.Fatalf("bootstrapApp(remembered): %v", err)
	}
	if a2.vault.State() != vault.Unlocked {
		t.Fatalf("expected Unlocked vault via remembered key, got %v", a2.vault.State())
	}
	if len(a2.hosts) != 1 || a2.hosts[0].Name != "prod" {
		t.Fatalf("expected host prod loaded, got %+v", a2.hosts)
	}
	a2.local.DisableAutoCheckUpdate = true
	var q2 []func()
	startAppLifecycle(a2, func(fn func()) { q2 = append(q2, fn) }, func() time.Duration { return 0 }, opts2)
	shutdownApp(a2)

	// 3. 无记住密钥时保持锁定且内存中不加载任何主机。
	opts3 := appBootstrapOptions{
		ConfigDir: dir2,
		Device:    &memDevice{m: map[string][]byte{}},
	}
	a3, err := bootstrapApp(opts3)
	if err != nil {
		t.Fatalf("bootstrapApp(locked): %v", err)
	}
	if a3.vault.State() != vault.Locked {
		t.Fatalf("expected Locked vault, got %v", a3.vault.State())
	}
	if len(a3.hosts) != 0 {
		t.Fatalf("locked vault must not load hosts, got %+v", a3.hosts)
	}
	shutdownApp(a3)
}
