package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"serval/core/vault"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"serval/locales"
)

const (
	defaultSyncDirEvery         = 5 * time.Second
	defaultSyncDirWatchFallback = 30 * time.Second
)

// mygoWatchSyncDir 使用 MyGo 原生文件监听关注同步目录里的保险库与冲突副本文件变更。
// 内部包含防抖和不可监听文件系统时的 PollInterval 自动回退。
func mygoWatchSyncDir(ctx context.Context, dir string, onChange func()) error {
	w, err := mygo.WatchFiles(ctx, dir, mygo.FileWatchOptions{
		Recursive: false,
		Ignore: func(rel string, isDir bool) bool {
			if rel == "." {
				return false
			}
			if isDir {
				return true
			}
			lower := strings.ToLower(rel)
			return !strings.Contains(lower, "vault") && !strings.Contains(lower, "conflict")
		},
		Debounce:     250 * time.Millisecond,
		MaxDelay:     time.Second,
		PollInterval: defaultSyncDirEvery,
	})
	if err != nil {
		return err
	}
	go func() {
		defer w.Close()
		for {
			events, err := w.Next(ctx)
			if err != nil {
				return
			}
			if len(events) > 0 && onChange != nil {
				onChange()
			}
		}
	}()
	return nil
}

// syncConflict 是同步软件留下的冲突副本。body 在后台读好，合并发生在主线程。
type syncConflict struct {
	name string
	path string
	body []byte
	// sum 是 body 的内容指纹。“不再问”按它记忆：大小相同但内容变了要重新问。
	sum string
}

// conflictFingerprint 用内容而不是大小识别冲突副本：同步软件更新后
// 大小可能不变，只看大小会漏掉新内容，用户就再也没机会合并它了。
func conflictFingerprint(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

type syncDirSnap struct {
	vault     []byte
	missing   bool
	aiVault   []byte
	aiMissing bool
	err       error
	files     []syncConflict
}

// conflictCopyName 识别 Dropbox / Nextcloud 的 “conflicted copy” 和 Syncthing 的 .sync-conflict-。
// 不把普通的 vault.json、点文件或无关 json 当成冲突副本。
func conflictCopyName(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") {
		return false
	}
	lower := strings.ToLower(name)
	if !strings.HasSuffix(lower, ".json") {
		return false
	}
	return strings.Contains(lower, ".sync-conflict-") || strings.Contains(lower, "conflicted copy")
}

func (a *app) startSyncDir() {
	if strings.TrimSpace(a.local.SyncDir) == "" || !a.vaultOpen() || !a.hasPost() || a.syncDirStop != nil {
		return
	}
	// 启用前另一台设备可能已经把更新的保险库放进文件夹了。
	// 必须先读进来合并，再导出本机状态；顺序反了会用本机旧状态覆盖掉远端的新数据。
	// consumeSyncDir 对读不到、读失败和“是另一个保险库”的情况都不会写文件。
	a.consumeSyncDir(readSyncDir(a.local.SyncDir))
	every := a.syncDirEvery
	if every <= 0 {
		every = defaultSyncDirEvery
	}
	dir := a.local.SyncDir
	ctx, cancel := context.WithCancel(context.Background())
	a.syncDirStop = cancel
	trigger := make(chan struct{}, 1)
	pollEvery := every
	if watcher := a.watchSyncDir; watcher != nil {
		if err := watcher(ctx, dir, func() {
			select {
			case trigger <- struct{}{}:
			default:
			}
		}); err == nil && a.syncDirEvery <= 0 {
			pollEvery = defaultSyncDirWatchFallback
		}
	}
	go func() {
		ticker := time.NewTicker(pollEvery)
		defer ticker.Stop()
		lastFP := syncDirFingerprint(dir)
		check := func() {
			fp := syncDirFingerprint(dir)
			if fp == lastFP {
				return
			}
			lastFP = fp
			snap := readSyncDir(dir)
			a.post(func() {
				if a.local.SyncDir != dir || !a.vaultOpen() {
					return
				}
				a.consumeSyncDir(snap)
			})
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-trigger:
				check()
			case <-ticker.C:
				check()
			}
		}
	}()
}

func syncDirFingerprint(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "err:" + err.Error()
	}
	var b strings.Builder
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.Contains(name, "vault") && !strings.Contains(name, "conflict") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		fmt.Fprintf(&b, "%s:%d:%d;", name, info.Size(), info.ModTime().UnixNano())
	}
	return b.String()
}

func (a *app) stopSyncDir() {
	if a.syncDirStop != nil {
		a.syncDirStop()
		a.syncDirStop = nil
	}
	a.askConflicts = false
	a.pendingConflicts = nil
	a.emitSync()
}

// setSyncDir 记住用户选的同步文件夹。空字符串表示停用。路径只留在本机。
func (a *app) setSyncDir(dir string) error {
	dir = strings.TrimSpace(dir)
	if dir != "" {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			return errors.New(locales.SyncDirInvalid())
		}
	}
	next := a.local
	next.SyncDir = dir
	if err := a.saveLocal(next); err != nil {
		return err
	}
	a.ignoredConflicts = nil
	a.stopSyncDir()
	if dir != "" {
		a.startSyncDir()
	}
	return nil
}

// chooseSyncDir 弹出系统的文件夹选择框。选择框会阻塞，放在后台，结果回到主线程。
func (a *app) chooseSyncDir() {
	if a.chooseFolder == nil {
		a.settingsPanel.err.Set(locales.SyncDirUnsupported())
		return
	}
	choose := a.chooseFolder
	vctx := a.vaultContext()
	go func() {
		dir, err := choose()
		a.post(func() {
			if vctx.Err() != nil || !a.vaultOpen() || !a.settingsPanel.open.Peek() {
				return
			}
			if err != nil {
				a.settingsPanel.err.Set(locales.SyncDirOpenFailed())
				return
			}
			if dir == "" {
				return // 用户取消
			}
			if err := a.setSyncDir(dir); err != nil {
				a.settingsPanel.err.Set(err.Error())
				return
			}
			a.settingsPanel.err.Set("")
			a.toast(ui.Toast{Title: locales.SyncDirEnabled()})
		})
	}()
}

// exportSyncDir 把当前保险库写进同步文件夹。文件夹里若是另一个保险库，不覆盖。
func (a *app) exportSyncDir() {
	dir := strings.TrimSpace(a.local.SyncDir)
	if dir == "" || !a.vaultOpen() {
		return
	}
	if !a.mergeAndExportFile(filepath.Join(dir, "vault.json"), a.vault) {
		return
	}
	a.exportAISyncDir(dir)
}

func (a *app) exportAISyncDir(dir string) {
	if !a.local.SyncAIChats || a.aiVault == nil || a.aiVault.State() != vault.Unlocked || !a.aiVault.HasRecords() {
		return
	}
	a.mergeAndExportFile(filepath.Join(dir, "aichat.vault.json"), a.aiVault)
}

// 主动保存也必须合并轮询间隔内到达的修改。临时文件写好后再次核对磁盘版本。
func (a *app) mergeAndExportFile(path string, v *vault.Vault) bool {
	fail := func(msg string) bool { a.syncErr = msg; a.emitSync(); return false }
	for range 3 {
		existing, err := os.ReadFile(path)
		missing := errors.Is(err, os.ErrNotExist)
		if err != nil && !missing {
			return fail(locales.SyncDirReadVaultFailed())
		}
		if !missing {
			if len(existing) > 32<<20 {
				return fail(locales.SyncDirFileTooLarge())
			}
			if id := fileVaultID(existing); id != "" && id != v.ID() {
				return fail(locales.SyncDirDiffVaultNoOverwrite())
			}
			changed, err := v.Merge(existing)
			if err != nil {
				return fail(locales.SyncDirMergeFailed())
			}
			if changed {
				a.reload()
				a.lastSync = time.Now()
				a.emitSync()
			}
		}
		body, err := v.Bytes()
		if err != nil {
			return fail(locales.SyncDirReadVaultFailed())
		}
		if bytes.Equal(body, existing) {
			return true
		}
		err = writePrivateFileChecked(path, body, func() error {
			now, err := os.ReadFile(path)
			if missing && errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if errors.Is(err, os.ErrNotExist) || err == nil && (missing || !bytes.Equal(existing, now)) {
				return errSyncFileChanged
			}
			return err
		})
		if errors.Is(err, errSyncFileChanged) {
			continue
		}
		if err != nil {
			return fail(locales.SyncDirWriteVaultFailed())
		}
		return true
	}
	return fail(locales.SyncDirMergeFailed())
}

var errSyncFileChanged = errors.New("同步文件已变化")

func (a *app) consumeSyncDir(snap syncDirSnap) {
	if snap.err != nil {
		a.syncErr = locales.SyncDirReadFailed()
		a.emitSync()
		return
	}
	syncChanged := false
	if snap.missing {
		a.exportSyncDir()
	} else if len(snap.vault) > 0 {
		local, err := a.vault.Bytes()
		if err == nil && !bytes.Equal(local, snap.vault) {
			changed, err := a.vault.Merge(snap.vault)
			if err != nil {
				if errors.Is(err, vault.ErrDifferentVault) {
					a.syncErr = locales.SyncDirDiffVaultNoMerge()
				} else {
					a.syncErr = locales.SyncDirMergeFailed()
				}
				syncChanged = true
			} else if changed {
				a.syncErr = ""
				a.lastSync = time.Now()
				syncChanged = true
				a.reload()
			}
			// 读盘到合并之间，同步软件可能又写了一版。这时不能把旧快照的结果写回去。
			if err == nil && a.syncErr == "" {
				now, readErr := os.ReadFile(filepath.Join(a.local.SyncDir, "vault.json"))
				if readErr == nil && bytes.Equal(now, snap.vault) {
					a.exportSyncDir()
				}
			}
		}
	}
	if a.askConflicts {
		if syncChanged {
			a.emitSync()
		}
		return
	}
	var fresh []syncConflict
	for _, f := range snap.files {
		if a.ignoredConflicts[f.path] == f.sum {
			continue
		}
		fresh = append(fresh, f)
	}
	if len(fresh) > 0 {
		a.pendingConflicts = fresh
		a.askConflicts = true
		syncChanged = true
	}

	if a.local.SyncAIChats && a.aiVault != nil && a.aiVault.State() == vault.Unlocked {
		if snap.aiMissing {
			a.exportAISyncDir(a.local.SyncDir)
		} else if len(snap.aiVault) > 0 {
			localAI, err := a.aiVault.Bytes()
			if err == nil && !bytes.Equal(localAI, snap.aiVault) {
				changed, err := a.aiVault.Merge(snap.aiVault)
				if err == nil && changed {
					a.syncErr = ""
					a.lastSync = time.Now()
					syncChanged = true
					a.reload()
				}
				if err == nil {
					nowAI, readErr := os.ReadFile(filepath.Join(a.local.SyncDir, "aichat.vault.json"))
					if readErr == nil && bytes.Equal(nowAI, snap.aiVault) {
						a.exportAISyncDir(a.local.SyncDir)
					}
				}
			}
		}
	}
	if syncChanged {
		a.emitSync()
	}
}

// syncConflictDialog 在删除冲突副本前请用户确认。默认按钮是取消。
func (a *app) syncConflictDialog() {
	ui.DynamicOn(a.askConflictsSig.Get, func(show bool) {
		if !show {
			return
		}
		names := make([]string, 0, len(a.pendingConflicts))
		for i, f := range a.pendingConflicts {
			if i == 5 {
				names = append(names, locales.SyncDirEtc())
				break
			}
			names = append(names, f.name)
		}
		message := locales.SyncDirConflictBody() + strings.Join(names, "\n")
		open := ui.NewSignal(true)
		handled := false
		ignore := func() {
			if handled {
				return
			}
			handled = true
			a.askConflicts = false
			pending := a.pendingConflicts
			a.pendingConflicts = nil
			a.emitSync()
			if a.ignoredConflicts == nil {
				a.ignoredConflicts = map[string]string{}
			}
			for _, f := range pending {
				a.ignoredConflicts[f.path] = f.sum
			}
		}
		ui.Watch(open.Get, func(cur, prev bool) {
			if prev && !cur {
				ignore()
			}
		})
		ui.AlertDialog(open, locales.SyncDirConflictTitle(), message,
			ui.AlertButton{Label: locales.SyncDirMergeAndDelete(), OnClick: func() {
				if handled {
					return
				}
				handled = true
				a.askConflicts = false
				pending := a.pendingConflicts
				a.pendingConflicts = nil
				a.emitSync()
				a.mergeConflictCopies(pending)
			}},
			ui.AlertButton{Label: locales.Cancel(), OnClick: ignore},
		)
	})
}

func (a *app) mergeConflictCopies(files []syncConflict) {
	if !a.vaultOpen() {
		return
	}
	merged := false
	lastErr := ""
	for _, f := range files {
		// 从读盘到用户确认之间，同步软件可能又写了一版。这时不能按当初读到的
		// 旧内容合并删除，否则最新一版会丢：跳过它，等下一轮重新读、重新询问。
		if now, err := os.ReadFile(f.path); err != nil || !bytes.Equal(now, f.body) {
			lastErr = locales.SyncDirConflictChanged()
			continue
		}
		target := a.vault
		if a.aiVault != nil && a.aiVault.State() == vault.Unlocked && fileVaultID(f.body) == a.aiVault.ID() {
			target = a.aiVault
		}
		if _, err := target.Merge(f.body); err != nil {
			lastErr = locales.SyncDirConflictMergeFailed()
			continue
		}
		if err := os.Remove(f.path); err != nil {
			lastErr = locales.SyncDirConflictDeleteFailed()
			continue
		}
		merged = true
	}
	a.syncErr = lastErr
	if merged {
		a.lastSync = time.Now()
		a.reload()
		a.exportSyncDir()
	}
	a.emitSync()
}

func readSyncDir(dir string) syncDirSnap {
	var snap syncDirSnap
	body, err := os.ReadFile(filepath.Join(dir, "vault.json"))
	switch {
	case errors.Is(err, os.ErrNotExist):
		snap.missing = true
	case err != nil:
		snap.err = err
		return snap
	case len(body) > 32<<20:
		snap.err = errors.New(locales.SyncDirFileTooLarge())
		return snap
	default:
		snap.vault = body
	}
	aiBody, aiErr := os.ReadFile(filepath.Join(dir, "aichat.vault.json"))
	switch {
	case errors.Is(aiErr, os.ErrNotExist):
		snap.aiMissing = true
	case aiErr == nil && len(aiBody) <= 32<<20:
		snap.aiVault = aiBody
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		snap.err = err
		return snap
	}
	for _, e := range entries {
		if e.IsDir() || !conflictCopyName(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil || info.Size() > 32<<20 {
			continue
		}
		path := filepath.Join(dir, e.Name())
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		snap.files = append(snap.files, syncConflict{name: e.Name(), path: path, body: b, sum: conflictFingerprint(b)})
	}
	return snap
}

func fileVaultID(raw []byte) string {
	var head struct {
		VaultID string `json:"vaultId"`
	}
	if json.Unmarshal(raw, &head) != nil {
		return ""
	}
	return head.VaultID
}

func writePrivateFile(path string, data []byte) error {
	return writePrivateFileChecked(path, data, nil)
}

func writePrivateFileChecked(path string, data []byte, check func() error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".vault-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if check != nil {
		if err := check(); err != nil {
			return err
		}
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	ok = true
	return nil
}
