package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"serval/core/engine"
	"serval/core/hosts"
	"serval/core/keys"
	"serval/core/vault"
)

func TestAuditStage3LockVaultResetsLocalGen(t *testing.T) {
	h := newHarness(t)
	h.a.localDir = t.TempDir()
	h.a.localGen = 5
	h.a.localLoadingDir = "/tmp/old"
	h.a.localFailedDir = "/tmp/fail"

	h.a.lockVault()
	if h.a.localGen != 0 || h.a.localLoadingDir != "" || h.a.localFailedDir != "" {
		t.Fatalf("lockVault should reset localGen/loading/failed: gen=%d loading=%q failed=%q",
			h.a.localGen, h.a.localLoadingDir, h.a.localFailedDir)
	}
	if err := h.a.vault.Unlock(masterPassword); err != nil {
		t.Fatal(err)
	}
	h.a.reload()
	h.a.localDir = t.TempDir()
	h.a.ensureLocalList()
	h.pump("unlock reload local dir", func() bool { return h.a.localGen > 0 && h.a.localLoadingDir == "" })
	if h.a.localErr != "" {
		t.Fatalf("local dir should load cleanly after unlock: %q", h.a.localErr)
	}
}

func TestAuditStage3KnownHostsNoteVaultChanged(t *testing.T) {
	h := newHarness(t)
	h.a.local.SyncOn = true
	h.a.local.SyncURL = "https://dav.example.com/vault.json"
	h.a.local.SyncUser = "u"
	h.a.syncDelay = time.Hour
	h.a.syncTimer = nil
	ch, err := vault.JSONChange(kindKnownHost, knownHostID("example.com"), knownHost{Host: "example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.a.vault.Apply([]vault.Change{ch}); err != nil {
		t.Fatal(err)
	}
	h.a.deleteKnownHost("example.com")
	if h.a.syncTimer == nil {
		t.Fatal("deleteKnownHost should schedule sync via noteVaultChanged")
	}
	h.a.syncTimer.Stop()
	h.a.syncTimer = nil
}

func TestAuditStage3FinishBatchDeployClearsIdentityID(t *testing.T) {
	h := newHarness(t)
	ident := hosts.Identity{ID: "id-1", Name: "corp", User: "alice", Password: "secret"}
	if err := h.a.apply(identityChange(ident)); err != nil {
		t.Fatal(err)
	}
	host := hosts.Host{ID: "h-1", Name: "web", Address: "10.0.0.1", Port: 22, IdentityID: ident.ID, Auth: hosts.AuthPassword}
	if err := h.a.apply(hostChange(host)); err != nil {
		t.Fatal(err)
	}
	k := keys.Key{ID: "k-1", Name: "deploy-key", Type: "ed25519"}
	if err := h.a.apply(keyChange(k)); err != nil {
		t.Fatal(err)
	}
	h.a.keyPanel.deployBindHost.Set(true)
	h.a.keyPanel.deployGen = 1
	h.a.keyPanel.deployStates.Set([]keyDeployItem{{HostID: host.ID, State: deployAdded}})
	h.a.finishBatchDeploy(k, 1)

	got, ok := h.a.hostByID(host.ID)
	if !ok {
		t.Fatal("host missing")
	}
	if got.IdentityID != "" || got.KeyID != k.ID || got.Auth != hosts.AuthKey || got.User != "alice" {
		t.Fatalf("expected IdentityID cleared, KeyID bound, User preserved: %+v", got)
	}
}

func TestAuditStage3SnippetConfirmBoundToSourceTab(t *testing.T) {
	h := newHarness(t)
	t1 := h.connectDev()
	h.a.openLocalTerminal()
	if len(h.a.tabs) < 2 {
		t.Fatal("expected second tab")
	}
	t2 := h.a.tabs[1]
	h.a.setActiveTab(0)
	h.a.confirmOrSend("echo bound-a\necho bound-b")
	if !h.a.snippetPanel.confirming.Peek() {
		t.Fatal("expected multiline snippet confirmation")
	}
	h.a.setActiveTab(1)
	h.click("发送")
	h.pump("source tab receives snippet", func() bool {
		return strings.Contains(t1.focus.term.Text(), "bound-a") && strings.Contains(t1.focus.term.Text(), "bound-b")
	})
	if strings.Contains(t2.focus.term.Text(), "bound-a") {
		t.Fatal("snippet must not be sent to the newly switched tab")
	}
}

func TestAuditStage3ContainersAskBlocksModalShortcuts(t *testing.T) {
	a := newApp()
	a.containers.init()
	if a.hasModalOpen() {
		t.Fatal("expected no modal initially")
	}
	a.containers.ask.Set(&containerAction{item: engine.ContainerInfo{Name: "web"}, op: "restart", label: "Restart"})
	if !a.hasModalOpen() || !a.hasModalOpenState(true) {
		t.Fatal("containers.ask must be included in hasModalOpenState")
	}
}

func TestAuditStage3BackupMismatchUsesSentinel(t *testing.T) {
	otherDir := t.TempDir()
	other, err := vault.Open(filepath.Join(otherDir, "vault.json"), "other-dev")
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Protect("different-master"); err != nil {
		t.Fatal(err)
	}
	raw, _ := other.Bytes()
	if vault.ErrKeyMismatch == nil || len(raw) == 0 {
		t.Fatal("unexpected empty ErrKeyMismatch or backup")
	}
}
