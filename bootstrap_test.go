package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"serval/core/hosts"
	"serval/core/sshconn"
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
	if !a1.hasPost() || a1.idleTime == nil {
		t.Fatal("startAppLifecycle did not wire post and idleTime")
	}
	shutdownApp(a1)
	if a1.hasPost() {
		t.Fatal("shutdownApp 应清空主线程派发器")
	}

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

func TestPostConcurrentSetNilAndDispatch(t *testing.T) {
	a := newApp()
	a.setPost(func(fn func()) { fn() })
	var called atomic.Int64
	var ready sync.WaitGroup
	var wg sync.WaitGroup
	stop := make(chan struct{})
	first := make(chan struct{})
	var firstOnce sync.Once

	// 并发高频派发回调的同时反复切换 setPost(nil) 与 setPost(fn)，验证零 panic、零数据竞态。
	for range 6 {
		ready.Add(1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			ready.Done()
			for {
				select {
				case <-stop:
					return
				default:
					if a.post(func() { called.Add(1) }) {
						firstOnce.Do(func() { close(first) })
					}
					runtime.Gosched()
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		ready.Wait()
		<-first
		for i := 0; i < 400; i++ {
			if i%2 == 0 {
				a.setPost(nil)
			} else {
				a.setPost(func(fn func()) { fn() })
			}
			runtime.Gosched()
		}
		close(stop)
	}()
	wg.Wait()

	if called.Load() == 0 {
		t.Fatal("期望至少成功派发一次回调")
	}

	// 清空派发器后，post 返回 false，且阻塞等待主线程的辅助方法必须立即返回而非死等。
	a.setPost(nil)
	if a.hasPost() {
		t.Fatal("setPost(nil) 后 hasPost 应为 false")
	}
	if a.post(func() { t.Fatal("派发器为空时不应执行回调") }) {
		t.Fatal("setPost(nil) 后 post 应返回 false")
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := a.runMainSync(context.Background(), func() {}); err != context.Canceled {
			t.Errorf("runMainSync 期望返回 context.Canceled，实际 %v", err)
		}
		if a.confirmHostKey(context.Background(), sshconn.HostKeyInfo{}) {
			t.Error("confirmHostKey 在无派发器时应返回 false")
		}
		if _, err := a.askChallenge(context.Background(), hosts.Host{}, "", "", []sshconn.Question{{Text: "OTP:"}}); err != context.Canceled {
			t.Errorf("askChallenge 期望返回 context.Canceled，实际 %v", err)
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("派发器为空时 runMainSync / confirmHostKey / askChallenge 不应阻塞")
	}
}
