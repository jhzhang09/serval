package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"serval/core/sshconn"
	"serval/locales"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// dragCopy 是回退路径（Linux 或文件夹拖出）为了拖到桌面而先下载到本地的一份副本。
// macOS 和 Windows 上的远程普通文件已直接走 mygo.StartFileDrag + transfer.FilePromise 一次拖出。
type dragCopy struct {
	size      int64
	modUnix   int64
	local     string
	preparing bool
	cancel    context.CancelFunc
	// offered 表示已经有一次拖动把 local 交给了系统。测试用来确认拖动源接上了。
	offered bool
}

// dragKey 唯一确定一份拖出副本。只按远程路径记会把不同主机的同名文件混在一起：
// 两台机器上路径、大小、修改时间都相同的文件，内容可能完全不同。
type dragKey struct {
	tab  int
	path string
}

// paneDragSession 跟踪当前正在进行的一笔远程 paneDrag 手势，仅主线程读写。
type paneDragSession struct {
	active       bool
	seq          int
	item         paneDrag
	overCount    int
	checkQueued  bool
	handedOff    bool
	fallbackOnly bool
	stopPoll     func()
}

// activeFileDrag 记录已经移交给系统、可能仍在等待或进行写入的 FilePromise 批次。
type activeFileDrag struct {
	tabID  int
	cancel context.CancelFunc
}

// installWindowDragHooks 把窗口级原生文件承诺拖放与指针窗外判定接到 app 上。
// win 为 nil 时安全跳过。
func installWindowDragHooks(a *app, win *mygo.Window) {
	if a == nil || win == nil {
		return
	}
	a.startFileDrag = func(ctx context.Context, files []transfer.FilePromise, opts mygo.FileDragOptions) error {
		return mygo.StartFileDrag(ctx, win, files, opts)
	}
	a.pointerOutsideWindow = func() bool {
		b := win.ContentBounds()
		if b.Width <= 0 || b.Height <= 0 {
			return false
		}
		pt := mygo.Screen.CursorScreenPoint()
		return pt.X < b.X || pt.Y < b.Y || pt.X >= b.X+b.Width || pt.Y >= b.Y+b.Height
	}
}

func (a *app) stopPaneDragPoll() {
	if a.paneDrag.stopPoll != nil {
		a.paneDrag.stopPoll()
		a.paneDrag.stopPoll = nil
	}
}

// setPaneDragging 在远程文件行开始或结束窗口内拖动时更新会话状态。
// 启动时立刻安排一次窗外核查，避免用户在窗口边缘快速拖出导致 OnDragOver 从未触发离开。
func (a *app) setPaneDragging(c *ui.Context, active bool, item paneDrag) {
	if !active {
		a.stopPaneDragPoll()
		a.paneDrag.active = false
		a.paneDrag.overCount = 0
		a.paneDrag.checkQueued = false
		a.paneDrag.fallbackOnly = false
		return
	}
	if item.local || item.srcTab == nil {
		return
	}
	a.stopPaneDragPoll()
	a.paneDrag.seq++
	a.paneDrag.active = true
	a.paneDrag.item = item
	a.paneDrag.overCount = 0
	a.paneDrag.checkQueued = false
	a.paneDrag.handedOff = false
	a.paneDrag.fallbackOnly = false
	if c != nil {
		a.schedulePaneDragOutsideCheck(c)
	}
}

// notePaneDragTarget 汇总窗口内所有 paneDrag 目标的悬停进出，归零时检查是否已移出窗口。
func (a *app) notePaneDragTarget(_ paneDrag, inside bool) {
	if !a.paneDrag.active || a.paneDrag.handedOff || a.paneDrag.fallbackOnly {
		return
	}
	if inside {
		a.paneDrag.overCount++
		a.stopPaneDragPoll()
		return
	}
	if a.paneDrag.overCount > 0 {
		a.paneDrag.overCount--
	}
	if a.paneDrag.overCount == 0 && a.uiCtx != nil {
		a.schedulePaneDragOutsideCheck(a.uiCtx)
	}
}

func (a *app) schedulePaneDragOutsideCheck(c *ui.Context) {
	if c == nil || !a.paneDrag.active || a.paneDrag.handedOff || a.paneDrag.fallbackOnly || a.paneDrag.overCount > 0 {
		return
	}
	if a.startFileDrag == nil || a.pointerOutsideWindow == nil {
		return
	}
	if a.paneDrag.checkQueued {
		return
	}
	seq := a.paneDrag.seq
	a.paneDrag.checkQueued = true
	c.Post(func() {
		if a.paneDrag.seq != seq {
			return
		}
		a.paneDrag.checkQueued = false
		if !a.paneDrag.active || a.paneDrag.handedOff || a.paneDrag.fallbackOnly || a.paneDrag.overCount > 0 {
			return
		}
		if a.pointerOutsideWindow != nil && a.pointerOutsideWindow() {
			a.tryStartPromisedFileDrag()
			return
		}
		// 指针可能暂时停在窗内无法命中 drag target 的禁用控件上，低频复查直到离开或拖动结束。
		a.stopPaneDragPoll()
		a.paneDrag.stopPoll = c.After(32*time.Millisecond, func() {
			a.paneDrag.stopPoll = nil
			if !a.paneDrag.active || a.paneDrag.seq != seq || a.paneDrag.handedOff || a.paneDrag.fallbackOnly || a.paneDrag.overCount > 0 {
				return
			}
			a.schedulePaneDragOutsideCheck(c)
		})
	})
}

func draggedRemoteEntries(item paneDrag) []sshconn.Entry {
	srcTab := item.srcTab
	if srcTab == nil {
		return nil
	}
	if srcTab.remoteSelected != nil && srcTab.remoteSelected.PeekHas(item.path) && srcTab.remoteSelected.PeekLen() > 1 {
		return selectedRemoteEntries(srcTab)
	}
	for _, e := range srcTab.entries {
		if e.Path == item.path {
			return []sshconn.Entry{e}
		}
	}
	if item.path == "" || item.name == "" {
		return nil
	}
	return []sshconn.Entry{{Name: item.name, Path: item.path, IsDir: item.dir}}
}

// tryStartPromisedFileDrag 在拖动离开窗口瞬间把远程普通文件切换为原生 FilePromise 拖放。
// 目录、非法文件名或不支持 FilePromise 的平台（如 Linux）会标记 fallbackOnly 并交给 OnDragMissed 回退。
func (a *app) tryStartPromisedFileDrag() {
	item := a.paneDrag.item
	srcTab := item.srcTab
	if srcTab == nil || srcTab.local || srcTab.files == nil || !slices.Contains(a.tabs, srcTab) {
		a.paneDrag.fallbackOnly = true
		return
	}
	entries := draggedRemoteEntries(item)
	if len(entries) == 0 {
		a.paneDrag.fallbackOnly = true
		return
	}
	for _, e := range entries {
		if e.IsDir {
			a.paneDrag.fallbackOnly = true
			return
		}
		if err := validateFileName(e.Name); err != nil {
			a.paneDrag.fallbackOnly = true
			a.toast(ui.Toast{Title: locales.DragCannotFile(), Description: err.Error(), Type: "error"})
			return
		}
	}
	if a.startFileDrag == nil {
		a.paneDrag.fallbackOnly = true
		return
	}

	batchCtx, batchCancel := context.WithCancel(context.Background())
	a.nextID++
	batchID := a.nextID
	files := srcTab.files
	promises := make([]transfer.FilePromise, 0, len(entries))
	for _, entry := range entries {
		remotePath, fileName, entrySize := entry.Path, entry.Name, entry.Size
		promises = append(promises, transfer.FilePromise{
			Name: fileName,
			Size: entrySize,
			Write: func(writeCtx context.Context, w io.Writer) error {
				if err := writeCtx.Err(); err != nil {
					return err
				}
				fileCtx, fileCancel := context.WithCancel(writeCtx)
				defer fileCancel()
				tr := &fileTransfer{
					kind:       transferDownload,
					remotePath: remotePath,
					fileName:   fileName,
					promised:   true,
					cancel:     fileCancel,
				}
				tr.total.Store(entrySize)
				a.post(func() {
					if !slices.Contains(a.tabs, srcTab) {
						return
					}
					a.nextID++
					tr.id = a.nextID
					srcTab.transfers = append(srcTab.transfers, tr)
					srcTab.emitTransfers()
					a.noteTransferStarted(srcTab)
				})

				lastBytes, lastTime := int64(0), time.Now()
				var lastWake atomic.Int64
				progress := func(transferred, total int64) {
					tr.total.Store(total)
					tr.transferred.Store(transferred)
					if dur := time.Since(lastTime); dur >= 500*time.Millisecond {
						tr.speed.Store((transferred - lastBytes) * int64(time.Second) / int64(dur))
						lastBytes, lastTime = transferred, time.Now()
					}
					a.wakeUI(&lastWake, 100*time.Millisecond, srcTab.emitTransfers)
				}
				err := files.DownloadTo(fileCtx, remotePath, w, progress)
				canceled := fileCtx.Err() != nil
				if canceled {
					err = fileCtx.Err()
				}
				a.post(func() {
					tr.speed.Store(0)
					switch {
					case canceled:
						tr.err = locales.FileCancelled()
						tr.done.Store(true)
						if slices.Contains(a.tabs, srcTab) {
							a.toast(ui.Toast{Title: locales.FileDownloadCancelledNamed(fileName)})
						}
					case err != nil:
						tr.err = transferReason(err)
						tr.done.Store(true)
						if slices.Contains(a.tabs, srcTab) {
							a.toast(ui.Toast{Title: locales.FileDownloadFailedNamed(fileName), Description: tr.err, Type: "error"})
						}
					default:
						tr.done.Store(true)
						if slices.Contains(a.tabs, srcTab) {
							a.toast(ui.Toast{Title: locales.FileDownloadedNamed(fileName)})
						}
					}
					if slices.Contains(a.tabs, srcTab) {
						srcTab.emitTransfers()
						a.maybeScheduleHideFloatingQueue(srcTab)
					}
				})
				return err
			},
		})
	}

	if a.activeFileDrags == nil {
		a.activeFileDrags = map[int]activeFileDrag{}
	}
	a.activeFileDrags[batchID] = activeFileDrag{tabID: srcTab.id, cancel: batchCancel}
	err := a.startFileDrag(batchCtx, promises, mygo.FileDragOptions{
		OnRelease: func() {
			batchCancel()
			delete(a.activeFileDrags, batchID)
		},
	})
	if err != nil {
		delete(a.activeFileDrags, batchID)
		batchCancel()
		a.paneDrag.fallbackOnly = true
		if !errors.Is(err, errors.ErrUnsupported) && !errors.Is(err, context.Canceled) {
			a.toast(ui.Toast{Title: locales.DragStartFailed(), Description: err.Error(), Type: "error"})
		}
		return
	}
	a.paneDrag.handedOff = true
	a.stopPaneDragPoll()
}

// handleRemoteDragMissed 处理未移交给 FilePromise 且释放在窗口外的远程文件拖动。
func (a *app) handleRemoteDragMissed(c *ui.Context, srcTab *tab, entry sshconn.Entry, at ui.Point) {
	if a.paneDrag.handedOff {
		return
	}
	if c != nil {
		sz := c.Size().Peek()
		if at.X >= 0 && at.Y >= 0 && at.X <= sz.Width && at.Y <= sz.Height {
			return
		}
	}
	entries := draggedRemoteEntries(paneDrag{srcTab: srcTab, path: entry.Path, name: entry.Name, dir: entry.IsDir})
	if len(entries) > 1 {
		hasDir := false
		for _, e := range entries {
			if e.IsDir {
				hasDir = true
				break
			}
		}
		desc := locales.DragMultiFallbackHint()
		if hasDir {
			desc = locales.DragMultiFolderHint()
		}
		a.toast(ui.Toast{Title: locales.DragMultiUnsupported(), Description: desc})
		return
	}
	a.prepareDragOut(srcTab, entry)
}

// bindDragOut 让文件行可以拖到桌面。只允许复制，避免文件管理器把临时文件移走。
func (a *app) bindDragOut(row ui.Element, t *tab, entry sshconn.Entry) {
	if t.local || t.files == nil {
		return
	}
	row.DragDataFrom(func() transfer.Data {
		return a.dragOutData(t, entry)
	}, transfer.DragOptions{Operations: transfer.Copy, Done: func(transfer.Result) {
		// 文件还没下好时这次拖动没有可提供的路径，系统会拒绝。错误是英文的，不展示。
	}})
}

func (a *app) dragOutData(t *tab, entry sshconn.Entry) transfer.Data {
	if local, ok := a.dragReady(t, entry); ok {
		data, err := transfer.FileData(local)
		if err == nil {
			if c := a.dragCopies[dragKey{t.id, entry.Path}]; c != nil {
				c.offered = true
			}
			return data
		}
	}
	a.prepareDragOut(t, entry)
	return transfer.Data{}
}

func (a *app) dragReady(t *tab, entry sshconn.Entry) (string, bool) {
	c := a.dragCopies[dragKey{t.id, entry.Path}]
	if c == nil || c.preparing || c.local == "" || c.size != entry.Size || c.modUnix != entry.ModTime.UnixNano() {
		return "", false
	}
	if _, err := os.Stat(c.local); err != nil {
		return "", false
	}
	return c.local, true
}

// prepareDragOut 在后台把远程文件或文件夹下到临时目录。已经在下载或已经就绪时不重复开始。
func (a *app) prepareDragOut(t *tab, entry sshconn.Entry) {
	if t == nil || t.local || t.files == nil || !slices.Contains(a.tabs, t) {
		return
	}
	if _, ok := a.dragReady(t, entry); ok {
		return
	}
	if err := validateFileName(entry.Name); err != nil {
		a.toast(ui.Toast{Title: locales.DragCannotFile(), Description: err.Error(), Type: "error"})
		return
	}
	if a.dragCopies == nil {
		a.dragCopies = map[dragKey]*dragCopy{}
	}
	key := dragKey{t.id, entry.Path}
	if c := a.dragCopies[key]; c != nil && c.preparing {
		a.toast(ui.Toast{Title: locales.DragStillDownloading(entry.Name), Description: locales.DragRetryAfterDone()})
		return
	}
	root, err := a.ensureDragRoot()
	if err != nil {
		a.toast(ui.Toast{Title: locales.DragPrepareFailed(entry.Name), Description: locales.DragCreateTempFailed(), Type: "error"})
		return
	}
	a.nextID++
	destDir := filepath.Join(root, strconv.Itoa(a.nextID))
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		a.toast(ui.Toast{Title: locales.DragPrepareFailed(entry.Name), Description: locales.DragCreateTempFailed(), Type: "error"})
		return
	}
	ctx, cancel := context.WithCancel(a.vaultContext())
	local := filepath.Join(destDir, entry.Name)
	copy := &dragCopy{size: entry.Size, modUnix: entry.ModTime.UnixNano(), preparing: true, cancel: cancel}
	a.dragCopies[key] = copy
	a.toast(ui.Toast{Title: locales.DragDownloading(entry.Name), Description: locales.DragRetryAfterDownload()})

	files := t.files
	remote, name, isDir := entry.Path, entry.Name, entry.IsDir
	go func() {
		var skipped int
		var err error
		if isDir {
			skipped, err = files.DownloadTree(ctx, remote, local, nil)
		} else {
			err = files.Download(ctx, remote, local, nil)
		}
		if ctx.Err() != nil {
			_ = os.RemoveAll(destDir)
		}
		posted := a.post(func() {
			defer cancel()
			cur := a.dragCopies[key]
			if cur != copy {
				os.RemoveAll(destDir)
				return
			}
			copy.preparing = false
			copy.cancel = nil
			if !a.vaultOpen() || !slices.Contains(a.tabs, t) || ctx.Err() != nil || err != nil {
				os.RemoveAll(destDir)
				delete(a.dragCopies, key)
				a.emitDragReady()
				if err != nil && ctx.Err() == nil && a.vaultOpen() && slices.Contains(a.tabs, t) {
					a.toast(ui.Toast{Title: locales.DragFailedNamed(name), Description: transferReason(err), Type: "error"})
				}
				return
			}
			copy.local = local
			a.emitDragReady()
			desc := locales.DragAgainToDesktop()
			if skipped > 0 {
				desc = locales.DragSkippedSpecial(skipped, desc)
			}
			a.toast(ui.Toast{Title: locales.DragReady(name), Description: desc})
		})
		if !posted {
			cancel()
			_ = os.RemoveAll(destDir)
		}
	}()
}

func (a *app) ensureDragRoot() (string, error) {
	if a.dragRoot != "" {
		return a.dragRoot, nil
	}
	dir, err := os.MkdirTemp("", "serval-drag-")
	if err != nil {
		return "", err
	}
	a.dragRoot = dir
	return dir, nil
}

// clearTabDragOut 删除指定标签页在当前会话里缓存的拖出副本、临时目录，并取消其进行中的文件承诺拖放批次。
func (a *app) clearTabDragOut(tabID int) {
	if tabID == 0 {
		return
	}
	if a.paneDrag.active && a.paneDrag.item.srcTab != nil && a.paneDrag.item.srcTab.id == tabID {
		a.stopPaneDragPoll()
		a.paneDrag.active = false
		a.paneDrag.overCount = 0
		a.paneDrag.checkQueued = false
		a.paneDrag.fallbackOnly = false
	}
	for id, d := range a.activeFileDrags {
		if d.tabID == tabID {
			if d.cancel != nil {
				d.cancel()
			}
			delete(a.activeFileDrags, id)
		}
	}
	if len(a.dragCopies) == 0 {
		return
	}
	removed := false
	for k, c := range a.dragCopies {
		if k.tab == tabID {
			if c != nil && c.cancel != nil {
				c.cancel()
			}
			if c != nil && c.local != "" {
				_ = os.RemoveAll(filepath.Dir(c.local))
			}
			delete(a.dragCopies, k)
			removed = true
		}
	}
	if removed {
		a.emitDragReady()
	}
}

// clearDragOut 删掉为拖出准备的临时文件，并取消全部进行中的文件承诺拖放批次。窗口关闭或锁库时调用。
func (a *app) clearDragOut() {
	a.stopPaneDragPoll()
	a.paneDrag = paneDragSession{}
	for id, d := range a.activeFileDrags {
		if d.cancel != nil {
			d.cancel()
		}
		delete(a.activeFileDrags, id)
	}
	for _, c := range a.dragCopies {
		if c != nil && c.cancel != nil {
			c.cancel()
		}
	}
	had := a.dragRoot != "" || len(a.dragCopies) > 0
	if a.dragRoot != "" {
		os.RemoveAll(a.dragRoot)
	}
	a.dragRoot = ""
	a.dragCopies = nil
	if had {
		a.emitDragReady()
	}
}
