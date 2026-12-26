package main

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"serval/core/sshconn"
	"serval/locales"

	"github.com/egoist/mygo/ui"
)

// pendingRemoteCopy 是跨主机直传时目标主机已存在同名普通文件、等用户确认替换的记录。
type pendingRemoteCopy struct {
	queueTab *tab
	srcTab   *tab
	dstTab   *tab
	srcPath  string
	dstPath  string
	name     string
}

// applyPaneSelection 按文件管理器常见交互更新单栏多选状态：
// - Cmd/Ctrl 点击切换单项选中状态并更新锚点；
// - Shift 点击按当前可见顺序从锚点到目标做连续区间选择；
// - 普通点击仅选中当前项并重置锚点。
func applyPaneSelection(orderedPaths []string, clickedPath string, mods ui.Modifiers, selected *ui.Set[string], anchor *string) {
	if selected == nil || clickedPath == "" {
		return
	}
	if mods&(ui.Cmd|ui.Ctrl) != 0 {
		selected.Toggle(clickedPath)
		if anchor != nil {
			*anchor = clickedPath
		}
		return
	}
	if mods&ui.Shift != 0 && anchor != nil && *anchor != "" {
		from := slices.Index(orderedPaths, *anchor)
		to := slices.Index(orderedPaths, clickedPath)
		if from >= 0 && to >= 0 {
			lo, hi := min(from, to), max(from, to)
			selected.Replace(orderedPaths[lo : hi+1]...)
			return
		}
	}
	selected.Replace(clickedPath)
	if anchor != nil {
		*anchor = clickedPath
	}
}

func toggleSelectAll(orderedPaths []string, selected *ui.Set[string], anchor *string) {
	if selected == nil || len(orderedPaths) == 0 {
		return
	}
	allSelected := true
	for _, p := range orderedPaths {
		if !selected.PeekHas(p) {
			allSelected = false
			break
		}
	}
	if allSelected {
		selected.Clear()
		if anchor != nil {
			*anchor = ""
		}
		return
	}
	selected.Replace(orderedPaths...)
	if anchor != nil && *anchor == "" {
		*anchor = orderedPaths[0]
	}
}

func isAllLocalSelected(entries []localEntry, selected *ui.Set[string]) bool {
	if selected == nil || len(entries) == 0 || selected.Len() < len(entries) {
		return false
	}
	for _, e := range entries {
		if !selected.Has(e.Path) {
			return false
		}
	}
	return true
}

func isAllRemoteSelected(entries []sshconn.Entry, selected *ui.Set[string]) bool {
	if selected == nil || len(entries) == 0 || selected.Len() < len(entries) {
		return false
	}
	for _, e := range entries {
		if !selected.Has(e.Path) {
			return false
		}
	}
	return true
}

func pruneLocalSelection(selected *ui.Set[string], entries []localEntry, anchor *string) {
	if selected == nil || selected.PeekLen() == 0 {
		return
	}
	valid := make(map[string]struct{}, len(entries))
	for _, e := range entries {
		valid[e.Path] = struct{}{}
	}
	for _, k := range selected.PeekKeys() {
		if _, ok := valid[k]; !ok {
			selected.Delete(k)
		}
	}
	if anchor != nil && *anchor != "" {
		if _, ok := valid[*anchor]; !ok {
			*anchor = ""
		}
	}
}

func pruneRemoteSelection(selected *ui.Set[string], entries []sshconn.Entry, anchor *string) {
	if selected == nil || selected.PeekLen() == 0 {
		return
	}
	valid := make(map[string]struct{}, len(entries))
	for _, e := range entries {
		valid[e.Path] = struct{}{}
	}
	for _, k := range selected.PeekKeys() {
		if _, ok := valid[k]; !ok {
			selected.Delete(k)
		}
	}
	if anchor != nil && *anchor != "" {
		if _, ok := valid[*anchor]; !ok {
			*anchor = ""
		}
	}
}

func (a *app) orderedLocalPaths() []string {
	entries := filterLocalEntries(a.localEntries, a.localFilter.Peek(), a.localSortBy.Peek(), a.localSortDesc.Peek(), a.localHideHidden.Peek())
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Path
	}
	return out
}

func orderedRemotePaths(t *tab) []string {
	if t == nil {
		return nil
	}
	entries := filterRemoteEntries(t.entries, t.filesFilter.Peek(), t.filesSortBy.Peek(), t.filesSortDesc.Peek(), t.filesHideHidden.Peek())
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Path
	}
	return out
}

func (a *app) selectedLocalEntries() []localEntry {
	if a.localSelected == nil || a.localSelected.PeekLen() == 0 {
		return nil
	}
	var out []localEntry
	for _, e := range a.localEntries {
		if a.localSelected.PeekHas(e.Path) {
			out = append(out, e)
		}
	}
	return out
}

func selectedRemoteEntries(t *tab) []sshconn.Entry {
	if t == nil || t.remoteSelected == nil || t.remoteSelected.PeekLen() == 0 {
		return nil
	}
	var out []sshconn.Entry
	for _, e := range t.entries {
		if t.remoteSelected.PeekHas(e.Path) {
			out = append(out, e)
		}
	}
	return out
}

func (a *app) downloadToLocal(srcTab *tab, destDir, rPath, rName string, isDir bool) {
	if srcTab == nil || srcTab.local || srcTab.files == nil || destDir == "" {
		return
	}
	if err := validateFileName(rName); err != nil {
		a.toast(ui.Toast{Title: locales.DualDownloadFileFailed(), Description: err.Error(), Type: "error"})
		return
	}
	local := filepath.Join(destDir, rName)
	if info, err := os.Lstat(local); err == nil {
		if isDir || info.IsDir() {
			a.toast(ui.Toast{Title: locales.DualNotDownloaded(rName), Description: locales.DualLocalNameExists(), Type: "error"})
			return
		}
		a.pendingDownloads = append(a.pendingDownloads, &pendingDownload{
			tab: srcTab, remotePath: rPath, localPath: local, fileName: rName,
		})
		a.emitPendingDownloads()
		return
	}
	if isDir {
		a.runFolderDownload(srcTab, rPath, local, rName)
		return
	}
	// 拖放时先查一次是为了即时反馈；下载完成、改名落盘前 DownloadIfAbsent
	// 会再查一次，兜住“检查之后、落盘之前”本地出现同名文件的窗口。
	a.runTransfer(srcTab, transferDownload, rPath, local, rName, true)
}

func (a *app) batchUploadLocal(t *tab) {
	if t == nil || t.local || t.files == nil || t.dir == "" {
		return
	}
	if a.isTabReadOnly(t) {
		a.notifyReadOnlyBlocked(readOnlyPaneInTab(t))
		return
	}
	for _, e := range a.selectedLocalEntries() {
		if e.IsDir {
			a.planFolderUpload(t, e.Path, t.dir)
		} else {
			a.uploadTo(t, e.Path, path.Join(t.dir, e.Name))
		}
	}
}

func (a *app) batchDownloadRemote(t *tab) {
	if t == nil || t.local || t.files == nil || a.localDir == "" {
		return
	}
	for _, e := range selectedRemoteEntries(t) {
		a.downloadToLocal(t, a.localDir, e.Path, e.Name, e.IsDir)
	}
}

func (a *app) batchRemoteToRemote(queueTab, srcTab, dstTab *tab) {
	if queueTab == nil || srcTab == nil || dstTab == nil || srcTab.files == nil || dstTab.files == nil || dstTab.dir == "" {
		return
	}
	if a.isTabReadOnly(dstTab) {
		a.notifyReadOnlyBlocked(readOnlyPaneInTab(dstTab))
		return
	}
	for _, e := range selectedRemoteEntries(srcTab) {
		a.startRemoteToRemote(queueTab, srcTab, dstTab, e.Path, dstTab.dir, e.Name, e.IsDir)
	}
}

func (a *app) askBatchDeleteLocal() {
	entries := a.selectedLocalEntries()
	if len(entries) == 0 {
		return
	}
	if len(entries) == 1 {
		a.askDeleteLocalFile(entries[0].Path, entries[0].Name, entries[0].IsDir)
		return
	}
	items := make([]fileDeleteItem, len(entries))
	for i, e := range entries {
		items[i] = fileDeleteItem{path: e.Path, name: e.Name, isDir: e.IsDir}
	}
	a.fileDelete.Set(&fileDeleteState{local: true, items: items})
}

func (a *app) askBatchDeleteRemote(t *tab) {
	if t == nil || t.files == nil {
		return
	}
	if a.isTabReadOnly(t) {
		a.notifyReadOnlyBlocked(readOnlyPaneInTab(t))
		return
	}
	entries := selectedRemoteEntries(t)
	if len(entries) == 0 {
		return
	}
	if len(entries) == 1 {
		a.askDeleteFile(t, entries[0].Path, entries[0].Name, entries[0].IsDir)
		return
	}
	items := make([]fileDeleteItem, len(entries))
	for i, e := range entries {
		items[i] = fileDeleteItem{path: e.Path, name: e.Name, isDir: e.IsDir}
	}
	a.fileDelete.Set(&fileDeleteState{tab: t, items: items})
}

func (a *app) openBatchPermissions(t *tab) {
	if t == nil || t.files == nil {
		return
	}
	if a.isTabReadOnly(t) {
		a.notifyReadOnlyBlocked(readOnlyPaneInTab(t))
		return
	}
	entries := selectedRemoteEntries(t)
	if len(entries) == 0 {
		return
	}
	if len(entries) == 1 {
		a.openPermissions(t, entries[0].Path, entries[0].Name, entries[0].Mode)
		return
	}
	paths := make([]string, len(entries))
	for i, e := range entries {
		paths[i] = e.Path
	}
	a.fileOp.reset()
	a.fileOp.kind = fileOpPermissions
	a.fileOp.tab = t
	a.fileOp.paths = paths
	a.fileOp.input.Set("0644")
	a.fileOp.open.Set(true)
}

func (a *app) cleanupTransferPart(queueTab *tab, kind transferKind, dstTab *tab, partPath string) {
	if partPath == "" {
		return
	}
	switch kind {
	case transferDownload:
		go sshconn.CleanupPartLocal(partPath)
	case transferUpload:
		if queueTab != nil && queueTab.files != nil {
			files := queueTab.files
			go files.CleanupPart(partPath)
		}
	case transferRemoteToRemote:
		if dstTab != nil && dstTab.files != nil {
			files := dstTab.files
			go files.CleanupPart(partPath)
		}
	}
}

// collectPausedCleanups 必须在主线程调用，收集待清理的断点临时文件快照后再交给关闭 goroutine，避免跨线程读 tr.checkpoint。
func collectPausedCleanups(t *tab) (localParts, remoteParts []string, peerCleanups []func()) {
	if t == nil {
		return nil, nil, nil
	}
	for _, tr := range t.transfers {
		if !tr.paused.Load() || tr.checkpoint == nil || tr.checkpoint.PartPath == "" {
			continue
		}
		part := tr.checkpoint.PartPath
		switch tr.kind {
		case transferDownload:
			localParts = append(localParts, part)
		case transferUpload:
			remoteParts = append(remoteParts, part)
		case transferRemoteToRemote:
			if tr.dstTab != nil && tr.dstTab.files != nil {
				dstFiles := tr.dstTab.files
				peerCleanups = append(peerCleanups, func() { dstFiles.CleanupPart(part) })
			}
		}
	}
	return localParts, remoteParts, peerCleanups
}

func cleanupPausedSnapshots(files *sshconn.Files, localParts, remoteParts []string, peerCleanups []func()) {
	for _, p := range localParts {
		sshconn.CleanupPartLocal(p)
	}
	if files != nil {
		for _, p := range remoteParts {
			files.CleanupPart(p)
		}
	}
	for _, fn := range peerCleanups {
		fn()
	}
}

func (a *app) pauseTransfer(t *tab, tr *fileTransfer) {
	if t == nil || tr == nil || tr.done.Load() || tr.folder || tr.pauseCancel == nil {
		return
	}
	tr.pauseCancel()
}

func (a *app) resumeTransfer(t *tab, tr *fileTransfer) {
	if t == nil || tr == nil || !tr.done.Load() || tr.folder || tr.checkpoint == nil {
		return
	}
	cp := *tr.checkpoint
	if tr.kind == transferRemoteToRemote {
		if a.isTabReadOnly(tr.dstTab) {
			a.notifyReadOnlyBlocked(readOnlyPaneInTab(tr.dstTab))
			return
		}
		if tr.srcTab == nil || tr.dstTab == nil ||
			!slices.Contains(a.tabs, tr.srcTab) || !slices.Contains(a.tabs, tr.dstTab) ||
			tr.srcTab.files == nil || tr.dstTab.files == nil {
			a.toast(ui.Toast{Title: locales.DualS2SFailedNamed(tr.fileName), Description: locales.DualS2SSourceClosed(), Type: "error"})
			return
		}
		a.runRemoteToRemoteTransfer(t, tr.srcTab, tr.dstTab, tr.remotePath, tr.localPath, tr.fileName, &cp, tr)
		return
	}
	if t.files == nil {
		return
	}
	if tr.kind == transferUpload && a.isTabReadOnly(t) {
		a.notifyReadOnlyBlocked(readOnlyPaneInTab(t))
		return
	}
	a.runTransferWithResume(t, tr.kind, tr.remotePath, tr.localPath, tr.fileName, tr.guardLocal, tr.owner, tr.targetUser, &cp, tr)
}

func tabHostLabel(t *tab) string {
	if t == nil {
		return ""
	}
	if strings.TrimSpace(t.host.Name) != "" {
		return strings.TrimSpace(t.host.Name)
	}
	return t.host.Target()
}

func (a *app) sftpPeerTab(t *tab) *tab {
	if t == nil || t.leftPeerTabID == nil {
		return nil
	}
	id := t.leftPeerTabID.Peek()
	if id == 0 || id == t.id {
		return nil
	}
	for _, other := range a.tabs {
		if other.id == id && !other.local && other.client != nil {
			return other
		}
	}
	return nil
}

func (a *app) sftpPeerTabTracked(t *tab) *tab {
	if t == nil || t.leftPeerTabID == nil {
		return nil
	}
	id := t.leftPeerTabID.Get()
	tabs := a.tabsSig.Get()
	if id == 0 || id == t.id {
		return nil
	}
	for _, other := range tabs {
		if other.id == id && !other.local && other.client != nil {
			return other
		}
	}
	return nil
}

func (a *app) setLeftPanePeer(t *tab, peerID int) {
	if t == nil {
		return
	}
	t.initSignals()
	if peerID == 0 || peerID == t.id {
		t.leftPeerTabID.Set(0)
		return
	}
	peer := a.tabByID(peerID)
	if peer == nil || peer.local || peer.client == nil {
		t.leftPeerTabID.Set(0)
		return
	}
	peer.initSignals()
	t.leftPeerTabID.Set(peer.id)
	a.ensureFiles(peer)
}

func (a *app) startRemoteToRemote(queueTab, srcTab, dstTab *tab, srcPath, dstDir, name string, isDir bool) {
	if queueTab == nil || srcTab == nil || dstTab == nil || srcTab.files == nil || dstTab.files == nil || dstDir == "" {
		return
	}
	if a.isTabReadOnly(dstTab) {
		a.notifyReadOnlyBlocked(readOnlyPaneInTab(dstTab))
		return
	}
	if err := validateFileName(name); err != nil {
		a.toast(ui.Toast{Title: locales.DualS2SFailedNamed(name), Description: err.Error(), Type: "error"})
		return
	}
	dstPath := path.Join(dstDir, name)
	srcClean := path.Clean(srcPath)
	dstClean := path.Clean(dstPath)
	if srcTab == dstTab {
		if dstClean == srcClean || (isDir && strings.HasPrefix(dstClean, strings.TrimSuffix(srcClean, "/")+"/")) {
			a.toast(ui.Toast{Title: locales.DualS2SFailedNamed(name), Description: locales.DualS2SSameTarget(), Type: "error"})
			return
		}
	}
	if isDir {
		a.runRemoteToRemoteFolder(queueTab, srcTab, dstTab, srcClean, dstClean, name)
		return
	}
	dstFiles := dstTab.files
	go func() {
		exists, err := dstFiles.Exists(dstClean)
		a.post(func() {
			if !a.vaultOpen() || !slices.Contains(a.tabs, queueTab) || !slices.Contains(a.tabs, srcTab) || !slices.Contains(a.tabs, dstTab) {
				return
			}
			if err != nil {
				a.toast(ui.Toast{Title: locales.DualS2SFailedNamed(name), Description: transferReason(err), Type: "error"})
				a.maybeScheduleHideFloatingQueue(queueTab)
				return
			}
			if exists {
				a.pendingRemoteCopies = append(a.pendingRemoteCopies, &pendingRemoteCopy{
					queueTab: queueTab,
					srcTab:   srcTab,
					dstTab:   dstTab,
					srcPath:  srcClean,
					dstPath:  dstClean,
					name:     name,
				})
				a.emitPendingRemoteCopies()
				return
			}
			a.runRemoteToRemoteTransfer(queueTab, srcTab, dstTab, srcClean, dstClean, name, nil, nil)
		})
	}()
}

func (a *app) runRemoteToRemoteTransfer(queueTab, srcTab, dstTab *tab, srcPath, dstPath, name string, resume *sshconn.TransferCheckpoint, existing *fileTransfer) {
	if queueTab == nil || srcTab == nil || dstTab == nil || srcTab.files == nil || dstTab.files == nil ||
		!a.vaultOpen() || !slices.Contains(a.tabs, queueTab) || !slices.Contains(a.tabs, srcTab) || !slices.Contains(a.tabs, dstTab) {
		return
	}
	if a.isTabReadOnly(dstTab) {
		a.notifyReadOnlyBlocked(readOnlyPaneInTab(dstTab))
		return
	}
	ctx, cancel := context.WithCancel(a.vaultContext())
	pauseCtx, pauseCancel := context.WithCancel(ctx)
	var tr *fileTransfer
	if existing != nil {
		tr = existing
		tr.done.Store(false)
		tr.paused.Store(false)
		tr.err = ""
		tr.speed.Store(0)
		tr.cancel = cancel
		tr.pauseCancel = pauseCancel
		if resume != nil {
			tr.transferred.Store(resume.Offset)
			tr.total.Store(resume.SourceSize)
		}
	} else {
		a.nextID++
		tr = &fileTransfer{
			id:          a.nextID,
			kind:        transferRemoteToRemote,
			remotePath:  srcPath,
			localPath:   dstPath,
			fileName:    name,
			cancel:      cancel,
			pauseCancel: pauseCancel,
			srcTab:      srcTab,
			dstTab:      dstTab,
			srcHostName: tabHostLabel(srcTab),
			dstHostName: tabHostLabel(dstTab),
		}
		queueTab.transfers = append(queueTab.transfers, tr)
	}
	queueTab.emitTransfers()
	a.noteTransferStarted(queueTab)
	srcFiles := srcTab.files
	dstFiles := dstTab.files
	var resumeCopy *sshconn.TransferCheckpoint
	if resume != nil {
		c := *resume
		resumeCopy = &c
	}
	go func() {
		lastBytes, lastTime := int64(0), time.Now()
		var lastWake atomic.Int64
		progress := func(transferred, total int64) {
			tr.total.Store(total)
			tr.transferred.Store(transferred)
			if dur := time.Since(lastTime); dur >= 500*time.Millisecond {
				tr.speed.Store((transferred - lastBytes) * int64(time.Second) / int64(dur))
				lastBytes, lastTime = transferred, time.Now()
			}
			a.wakeUI(&lastWake, 100*time.Millisecond, queueTab.emitTransfers)
		}
		cp, err := srcFiles.CopyFileTo(ctx, pauseCtx, dstFiles, srcPath, dstPath, resumeCopy, progress)
		a.post(func() {
			defer cancel()
			defer pauseCancel()
			tr.pauseCancel = nil
			tr.speed.Store(0)
			if !a.vaultOpen() || !slices.Contains(a.tabs, queueTab) {
				tr.done.Store(true)
				return
			}
			switch {
			case ctx.Err() != nil:
				tr.checkpoint = nil
				tr.paused.Store(false)
				tr.err = locales.FileCancelled()
				tr.done.Store(true)
				a.toast(ui.Toast{Title: locales.DualS2SCanceledNamed(name)})
			case errors.Is(err, sshconn.ErrPaused):
				cpCopy := cp
				tr.checkpoint = &cpCopy
				tr.paused.Store(true)
				tr.transferred.Store(cp.Offset)
				tr.total.Store(cp.SourceSize)
				tr.err = ""
				tr.done.Store(true)
				a.toast(ui.Toast{Title: locales.TransferPausedNamed(name)})
			case err != nil:
				tr.paused.Store(false)
				if cp.PartPath != "" && cp.Offset > 0 {
					cpCopy := cp
					tr.checkpoint = &cpCopy
				} else {
					tr.checkpoint = nil
				}
				tr.err = transferReason(err)
				tr.done.Store(true)
				a.toast(ui.Toast{Title: locales.DualS2SFailedNamed(name), Description: tr.err, Type: "error"})
			default:
				tr.checkpoint = nil
				tr.paused.Store(false)
				tr.done.Store(true)
				a.toast(ui.Toast{Title: locales.DualS2SDoneNamed(name), Description: locales.DualS2SRoute(tr.srcHostName, tr.dstHostName)})
				if slices.Contains(a.tabs, dstTab) {
					a.refreshRemoteDir(dstTab)
				}
			}
			queueTab.emitTransfers()
			a.maybeScheduleHideFloatingQueue(queueTab)
		})
	}()
}

func (a *app) runRemoteToRemoteFolder(queueTab, srcTab, dstTab *tab, srcRoot, dstRoot, name string) {
	if queueTab == nil || srcTab == nil || dstTab == nil || srcTab.files == nil || dstTab.files == nil ||
		!a.vaultOpen() || !slices.Contains(a.tabs, queueTab) || !slices.Contains(a.tabs, srcTab) || !slices.Contains(a.tabs, dstTab) {
		return
	}
	if a.isTabReadOnly(dstTab) {
		a.notifyReadOnlyBlocked(readOnlyPaneInTab(dstTab))
		return
	}
	ctx, cancel := context.WithCancel(a.vaultContext())
	a.nextID++
	tr := &fileTransfer{
		id:          a.nextID,
		kind:        transferRemoteToRemote,
		remotePath:  srcRoot,
		localPath:   dstRoot,
		fileName:    name,
		folder:      true,
		cancel:      cancel,
		srcTab:      srcTab,
		dstTab:      dstTab,
		srcHostName: tabHostLabel(srcTab),
		dstHostName: tabHostLabel(dstTab),
	}
	queueTab.transfers = append(queueTab.transfers, tr)
	queueTab.emitTransfers()
	a.noteTransferStarted(queueTab)
	srcFiles := srcTab.files
	dstFiles := dstTab.files
	go func() {
		lastBytes, lastTime := int64(0), time.Now()
		var lastWake atomic.Int64
		skipped, err := srcFiles.CopyTreeTo(ctx, dstFiles, srcRoot, dstRoot, func(doneFiles, totalFiles, doneBytes, totalBytes int64) {
			tr.filesDone.Store(doneFiles)
			tr.filesTotal.Store(totalFiles)
			tr.transferred.Store(doneBytes)
			tr.total.Store(totalBytes)
			if dur := time.Since(lastTime); dur >= 500*time.Millisecond {
				tr.speed.Store((doneBytes - lastBytes) * int64(time.Second) / int64(dur))
				lastBytes, lastTime = doneBytes, time.Now()
			}
			a.wakeUI(&lastWake, 100*time.Millisecond, queueTab.emitTransfers)
		})
		a.post(func() {
			defer cancel()
			tr.done.Store(true)
			if !a.vaultOpen() || !slices.Contains(a.tabs, queueTab) {
				return
			}
			done := tr.filesDone.Load()
			switch {
			case ctx.Err() != nil:
				tr.err = locales.FileCancelled()
				a.toast(ui.Toast{Title: locales.DualS2SFolderCanceledNamed(name), Description: locales.FileDownloadFolderPartial(int(done))})
			case err != nil:
				tr.err = transferReason(err)
				a.toast(ui.Toast{Title: locales.DualS2SFolderFailedNamed(name), Description: tr.err, Type: "error"})
			default:
				desc := locales.FileCountDone(int(done))
				if skipped > 0 {
					desc += locales.FileSkippedSpecialSuffix(skipped)
				}
				a.toast(ui.Toast{Title: locales.DualS2SFolderDoneNamed(name), Description: desc})
				if slices.Contains(a.tabs, dstTab) {
					a.refreshRemoteDir(dstTab)
				}
			}
			queueTab.emitTransfers()
			a.maybeScheduleHideFloatingQueue(queueTab)
		})
	}()
}

// remoteCopyConfirmDialog 确认替换目标主机上的同名文件。默认按钮是“取消”。
func (a *app) remoteCopyConfirmDialog() {
	ui.DynamicOn(a.pendingRemoteCopiesHead.Get, func(c *pendingRemoteCopy) {
		if c == nil {
			return
		}
		open := ui.NewSignal(true)
		handled := false
		body := locales.DualS2SReplaceBody(tabHostLabel(c.dstTab), path.Dir(c.dstPath))
		multi := len(a.pendingRemoteCopies) > 1
		if multi {
			body = locales.FileConfirmMoreSameName(body, len(a.pendingRemoteCopies)-1)
		}
		popOne := func() bool {
			if handled {
				return false
			}
			handled = true
			if len(a.pendingRemoteCopies) > 0 && a.pendingRemoteCopies[0] == c {
				a.pendingRemoteCopies = a.pendingRemoteCopies[1:]
				a.emitPendingRemoteCopies()
			}
			return true
		}
		cancelOne := func() {
			if popOne() {
				a.maybeScheduleHideFloatingQueue(c.queueTab)
			}
		}
		ui.Watch(open.Get, func(cur, prev bool) {
			if prev && !cur {
				cancelOne()
			}
		})
		replaceOne := ui.AlertButton{Label: locales.FileReplace(), Destructive: true, OnClick: func() {
			if !popOne() {
				return
			}
			if slices.Contains(a.tabs, c.queueTab) && slices.Contains(a.tabs, c.srcTab) && slices.Contains(a.tabs, c.dstTab) {
				a.runRemoteToRemoteTransfer(c.queueTab, c.srcTab, c.dstTab, c.srcPath, c.dstPath, c.name, nil, nil)
			} else {
				a.maybeScheduleHideFloatingQueue(c.queueTab)
			}
		}}
		if multi {
			ui.AlertDialog(open, locales.DualS2SReplaceTitle(c.name), body,
				replaceOne,
				ui.AlertButton{Label: locales.FolderReplaceAll(), Destructive: true, OnClick: func() {
					if handled {
						return
					}
					handled = true
					pending := a.pendingRemoteCopies
					a.pendingRemoteCopies = nil
					a.emitPendingRemoteCopies()
					for _, item := range pending {
						if slices.Contains(a.tabs, item.queueTab) && slices.Contains(a.tabs, item.srcTab) && slices.Contains(a.tabs, item.dstTab) {
							a.runRemoteToRemoteTransfer(item.queueTab, item.srcTab, item.dstTab, item.srcPath, item.dstPath, item.name, nil, nil)
						}
					}
				}},
				ui.AlertButton{Label: locales.FolderSkipAll(), OnClick: func() {
					if handled {
						return
					}
					handled = true
					pending := a.pendingRemoteCopies
					a.pendingRemoteCopies = nil
					a.emitPendingRemoteCopies()
					for _, item := range pending {
						a.maybeScheduleHideFloatingQueue(item.queueTab)
					}
				}},
				ui.AlertButton{Label: locales.Cancel(), OnClick: cancelOne},
			)
			return
		}
		ui.AlertDialog(open, locales.DualS2SReplaceTitle(c.name), body,
			replaceOne,
			ui.AlertButton{Label: locales.Cancel(), OnClick: cancelOne},
		)
	})
}
