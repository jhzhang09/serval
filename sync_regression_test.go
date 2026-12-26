package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"serval/core/hosts"
	"serval/core/vault"
)

func TestSyncDirPreservesPendingFolderEdit(t *testing.T) {
	h := newHarness(t)
	dir := t.TempDir()
	h.a.syncDirEvery = time.Hour
	t.Cleanup(h.a.stopSyncDir)
	if err := h.a.setSyncDir(dir); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "vault.json")
	raw := editFolderVault(t, p, h.a.vault.Key(), "other", `{"name":"other","address":"localhost"}`)
	if err := writePrivateFile(p, raw); err != nil {
		t.Fatal(err)
	}
	if !remoteHasHost(t, dir, h.a.vault.Key(), "other") {
		t.Fatal("测试前置失败")
	}
	if err := h.a.apply(hostChange(hosts.Host{ID: "here", Name: "here", Address: "localhost"})); err != nil {
		t.Fatal(err)
	}
	if !remoteHasHost(t, dir, h.a.vault.Key(), "other") {
		t.Error("本机保存后同步目录丢失另一端的新记录")
	}
}

func TestSyncClearRemovesCredential(t *testing.T) {
	h := newHarness(t)
	if err := h.a.configureSync("https://example.invalid/vault.json", "test", testPassword, false); err != nil {
		t.Fatal(err)
	}
	if err := h.a.configureSync("", "", "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := h.device.Get(syncSecretName); err == nil {
		t.Error("未删除存储中的同步凭据")
	}
	if h.a.syncPassword() != "" {
		t.Error("清除配置后仍可读出原同步凭据")
	}
}

func TestBackupIncludesChatShard(t *testing.T) {
	h := newHarness(t)
	h.a.reload()
	if err := h.a.aiVault.Apply([]vault.Change{aiChatChange(aiChatRecord{ID: "review", Title: "demo"})}); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "backup.json")
	h.a.chooseSavePath = func(string) (string, error) { return p, nil }
	h.a.exportVaultBackup()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	v, err := openVaultBytes(b)
	if err != nil {
		t.Fatal(err)
	}
	if err = v.Unlock(masterPassword); err != nil {
		t.Fatal(err)
	}
	r, err := v.List(kindAIChat)
	if err != nil {
		t.Fatal(err)
	}
	if len(r) == 0 {
		t.Fatal("备份解锁后没有独立分片的会话")
	}
	restored := newBareHarness(t)
	target, err := vault.Open(filepath.Join(t.TempDir(), "vault.json"), "restore")
	if err != nil {
		t.Fatal(err)
	}
	restored.a.vault = target
	if err = target.Adopt(b); err != nil {
		t.Fatal(err)
	}
	if err = target.Unlock(masterPassword); err != nil {
		t.Fatal(err)
	}
	restored.a.reload()
	if len(restored.a.aiChats) != 1 || restored.a.aiChats[0].Title != "demo" {
		t.Fatal("恢复后未加载分片会话")
	}
	if records, err := target.List(kindAIChat); err != nil || len(records) != 0 {
		t.Fatal("会话未从主库迁移至分片")
	}
}

func TestSyncDisableCancelsDownload(t *testing.T) {
	h := newHarness(t)
	started, stopped, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
			close(stopped)
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)
	if err := h.a.configureSync(srv.URL, "", "", true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("未启动同步")
	}
	if err := h.a.configureSync(srv.URL, "", "", false); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("停用后下载仍在进行")
	}
	if h.a.syncing {
		t.Fatal("同步状态未清除")
	}
}

func TestSyncTargetCredentialScope(t *testing.T) {
	h := newHarness(t)
	const u = "https://example.invalid/vault.json"
	for _, tc := range []struct {
		url, user, pass string
		keep            bool
	}{
		{u, "one", testPassword, true}, {u, "one", "", true}, {u, "two", "", false}, {u, "two", testPassword, true}, {"https://other.invalid/vault.json", "two", "", false},
	} {
		if err := h.a.configureSync(tc.url, tc.user, tc.pass, false); err != nil {
			t.Fatal(err)
		}
		h.a.syncPassCached = false
		if (h.a.syncPassword() != "") != tc.keep {
			t.Fatal("凭据未按同步目标隔离")
		}
	}
}

func TestSyncDirPreservesChatShardAndInvalidFile(t *testing.T) {
	h := newHarness(t)
	a := h.a
	a.reload()
	a.local.SyncAIChats = true
	dir := t.TempDir()
	a.local.SyncDir = dir
	if err := a.aiVault.Apply([]vault.Change{aiChatChange(aiChatRecord{ID: "first"})}); err != nil {
		t.Fatal(err)
	}
	a.exportSyncDir()
	path := filepath.Join(dir, "aichat.vault.json")
	other, err := vault.Open(path, "other")
	if err != nil {
		t.Fatal(err)
	}
	if err = other.UnlockWithKey(a.vault.Key()); err != nil {
		t.Fatal(err)
	}
	if err = other.Apply([]vault.Change{aiChatChange(aiChatRecord{ID: "remote"})}); err != nil {
		t.Fatal(err)
	}
	if err = a.aiVault.Apply([]vault.Change{aiChatChange(aiChatRecord{ID: "local"})}); err != nil {
		t.Fatal(err)
	}
	a.noteAIVaultChanged()
	if chats, err := a.aiVault.List(kindAIChat); err != nil || len(chats) != 3 {
		t.Fatal("会话分片没有保留两端修改")
	}
	if err = os.WriteFile(path, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	a.noteAIVaultChanged()
	if b, e := os.ReadFile(path); e != nil || string(b) != "invalid" || a.syncErr == "" {
		t.Fatal("未保护无法合并的分片")
	}
}

func TestSyncUnavailableDeviceDoesNotReuseCredential(t *testing.T) {
	h := newHarness(t)
	a := h.a
	if err := a.configureSync("https://first.invalid", "one", testPassword, false); err != nil {
		t.Fatal(err)
	}
	a.deviceSupported = false
	if err := a.configureSync("https://other.invalid", "one", "", false); err != nil {
		t.Fatal(err)
	}
	if a.syncPassword() != "" {
		t.Fatal("安全存储不可用时复用了旧凭据")
	}
	a.probeDeviceSecrets()
	a.loadLocal()
	if _, err := h.device.Get(syncSecretName); err == nil || a.syncPassword() != "" {
		t.Fatal("恢复访问后未清理旧凭据")
	}
}

func TestSyncStaleResultKeepsCurrentTask(t *testing.T) {
	h := newHarness(t)
	a := h.a
	old, generation := a.beginSync()
	a.stopSyncLoop()
	current, currentGeneration := a.beginSync()
	defer a.stopSyncLoop()
	if old.Err() == nil || a.finishSync(generation) || current.Err() != nil || !a.syncing {
		t.Fatal("旧回调影响新任务")
	}
	if !a.finishSync(currentGeneration) || a.syncing || current.Err() == nil {
		t.Fatal("新任务未正常结束")
	}
}

func TestSyncCredentialRollbackOnSaveFailure(t *testing.T) {
	h := newHarness(t)
	a := h.a
	if err := a.configureSync("https://first.invalid", "one", testPassword, false); err != nil {
		t.Fatal(err)
	}
	original := a.local.SyncURL
	a.devicePath = t.TempDir()
	if err := a.configureSync("", "", "", false); err == nil {
		t.Fatal("写入失败却报告已清除")
	}
	a.syncPassCached = false
	if a.local.SyncURL != original || a.syncPassword() != testPassword {
		t.Fatal("写入失败后未保留原配置与凭据")
	}
}

func TestSyncSubmitRestoreLockedWhenConfigureSyncFails(t *testing.T) {
	srcVault, err := vault.Open(filepath.Join(t.TempDir(), "remote-vault.json"), "remote")
	if err != nil {
		t.Fatal(err)
	}
	if err := srcVault.Protect(masterPassword); err != nil {
		t.Fatal(err)
	}
	if err := srcVault.Apply([]vault.Change{hostChange(hosts.Host{ID: "h1", Name: "prod", Address: "127.0.0.1"})}); err != nil {
		t.Fatal(err)
	}
	raw, err := srcVault.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(raw)
	}))
	defer srv.Close()

	h := newBareHarness(t)
	emptyVault, err := vault.Open(filepath.Join(t.TempDir(), "empty.json"), "empty")
	if err != nil {
		t.Fatal(err)
	}
	h.a.vault = emptyVault
	h.a.devicePath = t.TempDir() // 使 configureSyncWithMeta 保存 device.json 失败
	h.a.hosts = []hosts.Host{{ID: "stale", Name: "stale", Address: "127.0.0.1"}}
	h.a.restore.init()
	h.a.restore.url.Set(srv.URL + "/vault.json")
	h.a.restore.open.Set(true)
	h.a.submitRestore()
	h.pump("等待恢复流程结束", func() bool { return !h.a.restore.busy.Peek() })

	if h.a.restore.busy.Peek() {
		t.Fatal("恢复流程未结束")
	}
	if h.a.vault.State() != vault.Locked {
		t.Fatalf("期望保险库进入 Locked 状态，实际 %v (restoreErr=%q)", h.a.vault.State(), h.a.restore.err.Peek())
	}
	if !h.a.vaultLocked.Peek() {
		t.Fatal("configureSyncWithMeta 失败后界面未同步锁定，发生脑裂")
	}
	if h.a.unlock.err.Peek() == "" {
		t.Fatal("应向解锁页报告本地同步配置保存失败")
	}
	if h.a.hosts != nil {
		t.Fatalf("锁库后应清空内存主机列表，实际保留 %d 条", len(h.a.hosts))
	}
}
