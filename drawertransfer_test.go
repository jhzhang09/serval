package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"serval/core/hosts"
	"serval/internal/devsshd"
	"serval/locales"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

func TestDrawerDropUploadsIntoListedDir(t *testing.T) {
	h := newHarness(t)
	tb := h.connectDev()
	remote, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	setTerminalDir(t, h, tb, remote)
	h.click(locales.ViewFilesShortcut(shortcutText("J")))
	h.pump("抽屉跟随终端目录", func() bool { return tb.dir == remote })

	inbox := filepath.Join(remote, "inbox")
	if err := os.MkdirAll(inbox, 0o755); err != nil {
		t.Fatal(err)
	}
	h.click("刷新")
	h.pump("列出 inbox", func() bool {
		for _, e := range tb.entries {
			if e.Name == "inbox" && e.IsDir {
				return true
			}
		}
		return false
	})
	h.click("inbox")
	h.pump("进入 inbox", func() bool { return tb.dir == inbox })

	local := filepath.Join(t.TempDir(), "from-finder.txt")
	if err := os.WriteFile(local, []byte("drawer"), 0o644); err != nil {
		t.Fatal(err)
	}
	box, ok := h.tt.Find("上传文件")
	if !ok {
		t.Fatalf("找不到上传按钮: %q", h.tt.Texts())
	}
	if !h.tt.DropFiles(ui.Point{X: box.X + 4, Y: box.Y + 4}, local) {
		t.Fatal("拖进文件抽屉的文件应被接住")
	}
	h.pump("上传到抽屉当前目录", func() bool {
		got, err := os.ReadFile(filepath.Join(inbox, "from-finder.txt"))
		return err == nil && string(got) == "drawer"
	})
	if _, err := os.Stat(filepath.Join(remote, "from-finder.txt")); err == nil {
		t.Fatal("文件不应上传到终端目录，抽屉当时列的是 inbox")
	}
}

func TestUploadFolderFromButton(t *testing.T) {
	h := newHarness(t)
	tb := h.connectDev()
	h.click(locales.ViewFilesShortcut(shortcutText("J")))
	h.pump("打开文件列表", func() bool { return tb.dir != "" })

	local := filepath.Join(t.TempDir(), "bundle")
	makeTree(t, local, map[string]string{"note.txt": "hello", "sub/a.txt": "world"})
	h.a.chooseUploadFolder = func() (string, error) { return local, nil }
	h.click("上传文件夹")
	h.pump("文件夹上传完成", func() bool {
		return len(tb.transfers) == 1 && tb.transfers[0].done.Load() && tb.transfers[0].err == ""
	})
	dst := filepath.Join(tb.dir, "bundle")
	t.Cleanup(func() { os.RemoveAll(dst) })
	if got := readFile(t, filepath.Join(dst, "note.txt")); got != "hello" {
		t.Fatalf("note.txt = %q", got)
	}
	if got := readFile(t, filepath.Join(dst, "sub", "a.txt")); got != "world" {
		t.Fatalf("a.txt = %q", got)
	}
}

func TestDownloadFolderToChosenDir(t *testing.T) {
	h := newHarness(t)
	tb := h.connectDev()
	h.click(locales.ViewFilesShortcut(shortcutText("J")))
	h.pump("打开文件列表", func() bool { return tb.dir != "" })

	remote := filepath.Join(tb.dir, "pack-dl")
	makeTree(t, remote, map[string]string{"one.txt": "1", "nested/two.txt": "2"})
	t.Cleanup(func() { os.RemoveAll(remote) })
	if err := os.Symlink(filepath.Join(remote, "one.txt"), filepath.Join(remote, "skip.txt")); err != nil {
		t.Fatal(err)
	}
	h.click("刷新")
	h.pump("列出 pack-dl", func() bool {
		for _, e := range tb.entries {
			if e.Name == "pack-dl" {
				return true
			}
		}
		return false
	})
	h.tt.Frame()
	if err := h.tt.RightClick("pack-dl"); err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	h.a.chooseDownloadFolder = func() (string, error) { return parent, nil }
	if err := h.chooseMenu("下载文件夹"); err != nil {
		t.Fatalf("选择下载文件夹失败: %v，菜单 %q", err, h.menuItems())
	}
	h.pump("文件夹下载完成", func() bool {
		return len(tb.transfers) == 1 && tb.transfers[0].done.Load() && tb.transfers[0].err == ""
	})
	if got := readFile(t, filepath.Join(parent, "pack-dl", "one.txt")); got != "1" {
		t.Fatalf("one.txt = %q", got)
	}
	if got := readFile(t, filepath.Join(parent, "pack-dl", "nested", "two.txt")); got != "2" {
		t.Fatalf("two.txt = %q", got)
	}
	if _, err := os.Lstat(filepath.Join(parent, "pack-dl", "skip.txt")); err == nil {
		t.Fatal("符号链接不应下载")
	}
	if !h.tt.HasText("跳过了 1 个符号链接或特殊文件") {
		t.Fatalf("应说明跳过了符号链接: %q", h.tt.Texts())
	}
}

func TestDragOutOffersFileAfterDownload(t *testing.T) {
	h := newHarness(t)
	tb := h.connectDev()
	h.click(locales.ViewFilesShortcut(shortcutText("J")))
	h.pump("打开文件列表", func() bool { return tb.dir != "" })

	name := "drag-me.txt"
	remote := filepath.Join(tb.dir, name)
	if err := os.WriteFile(remote, []byte("carry"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(remote) })
	h.click("刷新")
	h.pump("列出要拖出的文件", func() bool {
		for _, e := range tb.entries {
			if e.Name == name {
				return true
			}
		}
		return false
	})

	dragRow(t, h, name)
	if !h.tt.HasText("正在下载 " + name) {
		t.Fatalf("第一次拖动应开始下载: %q", h.tt.Texts())
	}
	var path string
	h.pump("临时文件下好", func() bool {
		for _, e := range tb.entries {
			if e.Name != name {
				continue
			}
			c := h.a.dragCopies[dragKey{tb.id, e.Path}]
			if c != nil && c.local != "" && !c.preparing {
				path = c.local
				return true
			}
		}
		return false
	})
	if got := readFile(t, path); got != "carry" {
		t.Fatalf("临时文件内容 = %q", got)
	}
	for _, c := range h.a.dragCopies {
		if c.offered {
			t.Fatal("文件还没准备好时不应把路径交给拖放")
		}
	}

	dragRow(t, h, name)
	offered := false
	for _, c := range h.a.dragCopies {
		if c.local == path && c.offered {
			offered = true
		}
	}
	if !offered {
		t.Fatal("下载完成后再次拖动应交出本地路径")
	}
}

// 回归：两个标签连到不同主机、远端路径（和大小、修改时间）相同时，
// 拖出副本必须分开记录，否则会把 A 主机下载的内容当成 B 主机的交给用户。
func TestDragOutSeparatesTabs(t *testing.T) {
	dir2 := t.TempDir()
	second, err := devsshd.Start(devsshd.Options{Password: testPassword, Dir: dir2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { second.Close() })
	h := newHarness(t, hosts.Host{ID: "second", Name: "second", Address: "127.0.0.1", Port: second.Addr().Port, User: "tester"})

	// 第二台主机上先放好文件；第一台主机的文件等它的目录列出来再放。
	stamp := time.Now().Add(-time.Hour)
	secondFile := filepath.Join(dir2, "same.txt")
	if err := os.WriteFile(secondFile, []byte("AAAA-secnd"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(secondFile, stamp, stamp); err != nil {
		t.Fatal(err)
	}

	tb1 := h.connectDev()
	h.click(locales.ViewFilesShortcut(shortcutText("J")))
	h.pump("打开第一个标签的文件列表", func() bool { return tb1.dir != "" })
	first := filepath.Join(tb1.dir, "same.txt")
	if err := os.WriteFile(first, []byte("AAAA-first"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(first, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	h.click("刷新")
	h.pump("列出第一个标签的文件", func() bool {
		for _, e := range tb1.entries {
			if e.Name == "same.txt" {
				return true
			}
		}
		return false
	})
	dragRow(t, h, "same.txt")
	h.pump("第一个标签的副本下好", func() bool {
		for _, e := range tb1.entries {
			if e.Name != "same.txt" {
				continue
			}
			c := h.a.dragCopies[dragKey{tb1.id, e.Path}]
			return c != nil && c.local != "" && !c.preparing
		}
		return false
	})

	// 连上第二台主机，新标签成为当前标签。
	h.click("second")
	h.pump("密码询问", func() bool { return h.a.auth.open.Peek() })
	h.a.auth.secret.Set(testPassword)
	h.tt.Frame()
	h.click("连接")
	h.pump("第二台主机指纹", func() bool { return len(h.a.prompts) > 0 })
	h.click("信任并连接")
	h.pump("第二个会话建立", func() bool { return len(h.a.tabs) == 2 })
	tb2 := h.a.tabs[1]
	// 文件抽屉按标签页隔离，第二个标签默认收起，点开后再列出目录。
	h.click("文件（" + shortcutText("J") + "）")
	h.pump("打开第二个标签的文件列表", func() bool { return tb2.dir != "" })
	h.click("刷新")
	h.pump("列出第二个标签的文件", func() bool {
		for _, e := range tb2.entries {
			if e.Name == "same.txt" {
				return true
			}
		}
		return false
	})

	// 第一次拖动必须重新下载第二台主机上的文件，不能复用第一台的副本。
	dragRow(t, h, "same.txt")
	h.pump("第二个标签的副本下好", func() bool {
		for _, e := range tb2.entries {
			if e.Name != "same.txt" {
				continue
			}
			c := h.a.dragCopies[dragKey{tb2.id, e.Path}]
			return c != nil && c.local != "" && !c.preparing
		}
		return false
	})
	dragRow(t, h, "same.txt")
	var offered string
	for _, c := range h.a.dragCopies {
		if c.offered {
			offered = c.local
		}
	}
	if offered == "" {
		t.Fatal("下载完成后再次拖动应交出本地路径")
	}
	if got := readFile(t, offered); got != "AAAA-secnd" {
		t.Fatalf("交给系统的应是第二台主机的内容，得到 %q", got)
	}
}

// dragRow 在文件行上按下并移动，超过拖动阈值后再松开。
// 测试里的拖放后端不校验空数据，系统拖动会留着，所以用 Escape 结束它。
func dragRow(t *testing.T, h *harness, label string) {
	t.Helper()
	box, ok := h.tt.Find(label)
	if !ok {
		t.Fatalf("找不到 %s: %q", label, h.tt.Texts())
	}
	x, y := box.X+box.W/2, box.Y+min(box.H/2, 8)
	h.tt.Press(ui.Point{X: x, Y: y}, 0)
	h.tt.MoveTo(ui.Point{X: x + 24, Y: y})
	// 松手在窗口外：窗口里的另一栏不接这次拖动，才会开始准备拖到桌面的副本。
	h.tt.Release(ui.Point{X: -20, Y: -20})
	h.tt.Frame()
	h.tt.Key(0, ui.KeyEscape)
	h.tt.Frame()
}

func TestTransferQueueRetryDismissAndClearFinished(t *testing.T) {
	h := newHarness(t)
	tb := h.connectDev()
	h.click(locales.ViewFilesShortcut(shortcutText("J")))
	h.pump("打开文件抽屉", func() bool { return tb.dir != "" })

	// 触发一次必然失败的下载（远端文件尚不存在）
	remoteMissing := filepath.Join(tb.dir, "retry-target.txt")
	localDst := filepath.Join(t.TempDir(), "retry-target.txt")
	h.a.runTransfer(tb, transferDownload, remoteMissing, localDst, "retry-target.txt", false)
	h.pump("下载失败进入队列", func() bool {
		return len(tb.transfers) == 1 && tb.transfers[0].done.Load() && tb.transfers[0].err != ""
	})
	h.tt.Frame()
	if !h.tt.HasText("清除已完成") {
		t.Fatalf("队列有已结束项时应显示清除已完成: %q", h.tt.Texts())
	}

	// 补齐远端文件后点重试
	if err := os.WriteFile(remoteMissing, []byte("recovered"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(remoteMissing) })
	h.click("重试 retry-target.txt")
	h.pump("重试下载成功", func() bool {
		got, err := os.ReadFile(localDst)
		return err == nil && string(got) == "recovered" &&
			len(tb.transfers) == 1 && tb.transfers[0].done.Load() && tb.transfers[0].err == ""
	})

	// 再增加一条完成记录，先单条移除一条，再用“清除已完成”清空队列
	doneItem := &fileTransfer{id: 99999, kind: transferUpload, fileName: "second-done.txt"}
	doneItem.done.Store(true)
	tb.transfers = append(tb.transfers, doneItem)
	tb.emitTransfers()
	h.tt.Frame()
	h.click("移除传输记录 retry-target.txt")
	h.tt.Frame()
	if len(tb.transfers) != 1 || tb.transfers[0].fileName != "second-done.txt" {
		t.Fatalf("单条移除后应只剩 second-done.txt: %+v", tb.transfers)
	}

	h.click("清除已完成")
	h.tt.Frame()
	if len(tb.transfers) != 0 {
		t.Fatalf("清除已完成后队列应为空，实际 %d", len(tb.transfers))
	}
}

func TestDrawerDragFilesHoverOverlay(t *testing.T) {
	h := newHarness(t)
	tb := h.connectDev()
	h.click(locales.ViewFilesShortcut(shortcutText("J")))
	h.pump("打开文件抽屉", func() bool { return tb.dir != "" })

	box, ok := h.tt.Find("上传文件")
	if !ok {
		t.Fatalf("找不到上传按钮: %q", h.tt.Texts())
	}
	if !h.tt.DragFiles(ui.Point{X: box.X + 4, Y: box.Y + 4}) {
		t.Fatal("拖入文件抽屉区域时应接收文件悬停")
	}
	h.tt.Frame()
	if !h.tt.HasText(locales.ViewReleaseToUpload()) {
		t.Fatalf("文件悬停时应显示释放上传提示: %q", h.tt.Texts())
	}

	h.tt.DragFilesOut()
	h.tt.Frame()
	if h.tt.HasText(locales.ViewReleaseToUpload()) {
		t.Fatalf("拖离窗口后释放上传提示应消失: %q", h.tt.Texts())
	}
}

type capturedFileDrag struct {
	ctx   context.Context
	files []transfer.FilePromise
	opts  mygo.FileDragOptions
}

func dragRowOut(t *testing.T, h *harness, label string, outside *atomic.Bool) {
	t.Helper()
	box, ok := h.tt.Find(label)
	if !ok {
		t.Fatalf("找不到 %s: %q", label, h.tt.Texts())
	}
	x, y := box.X+box.W/2, box.Y+min(box.H/2, 8)
	h.tt.Press(ui.Point{X: x, Y: y}, 0)
	h.tt.MoveTo(ui.Point{X: x + 24, Y: y})
	h.tt.Frame()
	if outside != nil {
		outside.Store(true)
	}
	h.tt.MoveTo(ui.Point{X: -20, Y: -20})
	h.tt.Frame()
	h.tt.Release(ui.Point{X: -20, Y: -20})
	h.tt.Frame()
	h.tt.Key(0, ui.KeyEscape)
	h.tt.Frame()
}

type blockingPromiseWriter struct {
	startedOnce sync.Once
	started     chan struct{}
	release     chan struct{}
	ctx         context.Context
}

func (w *blockingPromiseWriter) Write(p []byte) (int, error) {
	w.startedOnce.Do(func() { close(w.started) })
	select {
	case <-w.release:
		return len(p), nil
	case <-w.ctx.Done():
		return 0, w.ctx.Err()
	}
}

func TestDragOutFilePromiseSingleAndMultiFile(t *testing.T) {
	dir2 := t.TempDir()
	second, err := devsshd.Start(devsshd.Options{Password: testPassword, Dir: dir2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { second.Close() })
	h := newHarness(t, hosts.Host{ID: "peer-host", Name: "peer-host", Address: "127.0.0.1", Port: second.Addr().Port, User: "tester"})

	peerFile := filepath.Join(dir2, "peer-drag.txt")
	if err := os.WriteFile(peerFile, []byte("from-peer-host"), 0o644); err != nil {
		t.Fatal(err)
	}

	tb1 := h.connectDev()
	h.click(locales.ViewFilesShortcut(shortcutText("J")))
	h.pump("打开文件列表", func() bool { return tb1.dir != "" })

	onePath := filepath.Join(tb1.dir, "promise-one.txt")
	twoPath := filepath.Join(tb1.dir, "promise-two.txt")
	oneBody := bytes.Repeat([]byte("alpha-stream-"), 1024)
	twoBody := []byte("beta-stream-payload")
	if err := os.WriteFile(onePath, oneBody, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(twoPath, twoBody, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		os.Remove(onePath)
		os.Remove(twoPath)
	})
	h.click("刷新")
	h.pump("列出测试文件", func() bool {
		return h.tt.HasText("promise-one.txt") && h.tt.HasText("promise-two.txt")
	})

	var outside atomic.Bool
	var drags []capturedFileDrag
	h.a.pointerOutsideWindow = func() bool { return outside.Load() }
	h.a.startFileDrag = func(ctx context.Context, files []transfer.FilePromise, opts mygo.FileDragOptions) error {
		drags = append(drags, capturedFileDrag{ctx: ctx, files: files, opts: opts})
		return nil
	}

	// 1. 单文件一次拖出，未触发 Write 前不下载、不建临时目录。
	dragRowOut(t, h, "promise-one.txt", &outside)
	if len(drags) != 1 || len(drags[0].files) != 1 {
		t.Fatalf("应触发一次单文件 FilePromise，实际 drags=%d", len(drags))
	}
	gotPromise := drags[0].files[0]
	if gotPromise.Name != "promise-one.txt" || gotPromise.Size != int64(len(oneBody)) {
		t.Fatalf("FilePromise 元数据异常: %+v", gotPromise)
	}
	if len(h.a.dragCopies) != 0 || h.a.dragRoot != "" || len(tb1.transfers) != 0 {
		t.Fatalf("松手前不应下载或创建临时目录: copies=%d root=%q transfers=%d", len(h.a.dragCopies), h.a.dragRoot, len(tb1.transfers))
	}

	var buf bytes.Buffer
	writeErr := make(chan error, 1)
	go func() {
		writeErr <- gotPromise.Write(drags[0].ctx, &buf)
	}()
	h.pump("单文件写入完成", func() bool {
		return len(tb1.transfers) == 1 && tb1.transfers[0].done.Load()
	})
	if err := <-writeErr; err != nil {
		t.Fatalf("FilePromise Write 失败: %v", err)
	}
	if !bytes.Equal(buf.Bytes(), oneBody) {
		t.Fatalf("流式写出内容不一致: got=%d want=%d", buf.Len(), len(oneBody))
	}
	if !tb1.transfers[0].promised {
		t.Fatal("传输记录应标记为 promised")
	}
	h.tt.Frame()
	if _, ok := h.tt.Find(locales.TransferPauseNamed("promise-one.txt")); ok {
		t.Fatal("FilePromise 下载不应显示暂停按钮")
	}
	if _, ok := h.tt.Find(locales.ViewRetryNamed("promise-one.txt")); ok {
		t.Fatal("FilePromise 下载不应显示重试按钮")
	}
	if !h.tt.HasText(locales.FileDownloadedNamed("promise-one.txt")) {
		t.Fatalf("应提示下载完成: %q", h.tt.Texts())
	}
	drags[0].opts.OnRelease()
	if len(h.a.activeFileDrags) != 0 {
		t.Fatalf("OnRelease 后应清理活动批次，实际 %d", len(h.a.activeFileDrags))
	}

	// 2. Cmd/Ctrl 多选两个普通文件，一次提交 2 个 FilePromise 并并发写出。
	outside.Store(false)
	pressRowWithMods(t, h, "promise-one.txt", 0)
	pressRowWithMods(t, h, "promise-two.txt", chromeShortcut())
	if tb1.remoteSelected.PeekLen() != 2 {
		t.Fatalf("应选中 2 个文件，实际 %d", tb1.remoteSelected.PeekLen())
	}
	dragRowOut(t, h, "promise-one.txt", &outside)
	if len(drags) != 2 || len(drags[1].files) != 2 {
		t.Fatalf("应提交 2 个 FilePromise，实际 drags=%d files=%d", len(drags), len(drags[len(drags)-1].files))
	}
	results := make(map[string][]byte, 2)
	var mu sync.Mutex
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, p := range drags[1].files {
		wg.Add(1)
		go func(p transfer.FilePromise) {
			defer wg.Done()
			var b bytes.Buffer
			if err := p.Write(drags[1].ctx, &b); err != nil {
				errs <- err
				return
			}
			mu.Lock()
			results[p.Name] = b.Bytes()
			mu.Unlock()
		}(p)
	}
	h.pump("多文件并发写入完成", func() bool {
		return len(tb1.transfers) == 3 && tb1.transfers[1].done.Load() && tb1.transfers[2].done.Load()
	})
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("多文件 Write 失败: %v", err)
	}
	if !bytes.Equal(results["promise-one.txt"], oneBody) || !bytes.Equal(results["promise-two.txt"], twoBody) {
		t.Fatalf("多文件流式内容不匹配: one=%d two=%d", len(results["promise-one.txt"]), len(results["promise-two.txt"]))
	}
	drags[1].opts.OnRelease()

	// 3. 左侧 peer 远程栏同样支持一次拖出。
	tb2 := connectNamedHost(t, h, "peer-host")
	h.a.setActiveTab(0)
	h.tt.Frame()
	if !tb1.filesOpen.Peek() {
		h.click(locales.ViewFilesShortcut(shortcutText("J")))
		h.tt.Frame()
	}
	h.click(locales.DualSwitchSource())
	if err := h.chooseMenu("peer-host"); err != nil {
		t.Fatalf("切换左侧来源到 peer-host 失败: %v，菜单=%q", err, h.menuItems())
	}
	h.pump("左侧加载 peer-host 文件", func() bool {
		return tb2.dir != "" && h.tt.HasText(locales.DualPeerItemLabel("peer-drag.txt"))
	})
	outside.Store(false)
	dragRowOut(t, h, locales.DualPeerItemLabel("peer-drag.txt"), &outside)
	if len(drags) != 3 || len(drags[2].files) != 1 || drags[2].files[0].Name != "peer-drag.txt" {
		t.Fatalf("左侧 peer 栏应提交 peer-drag.txt FilePromise，实际 %+v", drags)
	}
	var peerBuf bytes.Buffer
	peerErr := make(chan error, 1)
	go func() { peerErr <- drags[2].files[0].Write(drags[2].ctx, &peerBuf) }()
	h.pump("peer 文件写出完成", func() bool {
		return len(tb2.transfers) == 1 && tb2.transfers[0].done.Load()
	})
	if err := <-peerErr; err != nil || peerBuf.String() != "from-peer-host" {
		t.Fatalf("peer 文件写出异常: err=%v got=%q", err, peerBuf.String())
	}
	drags[2].opts.OnRelease()
}

func TestDragOutFilePromiseCancelAndCloseTab(t *testing.T) {
	h := newHarness(t)
	tb := h.connectDev()
	h.click(locales.ViewFilesShortcut(shortcutText("J")))
	h.pump("打开文件列表", func() bool { return tb.dir != "" })

	name := "cancel-promise.txt"
	remote := filepath.Join(tb.dir, name)
	if err := os.WriteFile(remote, bytes.Repeat([]byte("z"), 128<<10), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(remote) })
	h.click("刷新")
	h.pump("列出文件", func() bool { return h.tt.HasText(name) })

	var outside atomic.Bool
	var drags []capturedFileDrag
	h.a.pointerOutsideWindow = func() bool { return outside.Load() }
	h.a.startFileDrag = func(ctx context.Context, files []transfer.FilePromise, opts mygo.FileDragOptions) error {
		drags = append(drags, capturedFileDrag{ctx: ctx, files: files, opts: opts})
		return nil
	}

	// 1. 未落盘取消：不启动任何下载，队列为空。
	dragRowOut(t, h, name, &outside)
	if len(drags) != 1 {
		t.Fatalf("应触发 FilePromise，实际 %d", len(drags))
	}
	drags[0].opts.OnRelease()
	if drags[0].ctx.Err() != context.Canceled || len(tb.transfers) != 0 || len(h.a.activeFileDrags) != 0 {
		t.Fatalf("取消后状态异常: ctxErr=%v transfers=%d active=%d", drags[0].ctx.Err(), len(tb.transfers), len(h.a.activeFileDrags))
	}

	// 2. 写入中途通过传输队列取消按钮中止，且不显示重试按钮。
	outside.Store(false)
	dragRowOut(t, h, name, &outside)
	bw := &blockingPromiseWriter{started: make(chan struct{}), release: make(chan struct{}), ctx: drags[1].ctx}
	writeErr := make(chan error, 1)
	go func() {
		writeErr <- drags[1].files[0].Write(drags[1].ctx, bw)
	}()
	h.pump("等待进入队列", func() bool { return len(tb.transfers) == 1 })
	select {
	case <-bw.started:
	case <-time.After(5 * time.Second):
		close(bw.release)
		t.Fatal("等待 FilePromise Write 启动超时")
	}
	h.tt.Frame()
	h.click(locales.ViewCancelTransfer())
	close(bw.release)
	h.pump("等待取消完成", func() bool { return tb.transfers[0].done.Load() })
	if tb.transfers[0].err == "" {
		t.Fatal("取消后应记录取消原因")
	}
	h.tt.Frame()
	if _, ok := h.tt.Find(locales.ViewRetryNamed(name)); ok {
		t.Fatal("FilePromise 取消后不应显示重试按钮")
	}
	drags[1].opts.OnRelease()
	if err := <-writeErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("队列取消应返回 context.Canceled，得到 %v", err)
	}

	// 3. 锁库/退出清理 clearDragOut 会取消进行中的 FilePromise 批次。
	outside.Store(false)
	dragRowOut(t, h, name, &outside)
	h.a.clearDragOut()
	if drags[2].ctx.Err() != context.Canceled || len(h.a.activeFileDrags) != 0 {
		t.Fatalf("clearDragOut 应取消进行中的 FilePromise: ctxErr=%v active=%d", drags[2].ctx.Err(), len(h.a.activeFileDrags))
	}

	// 4. 关闭标签页 clearTabDragOut 会取消对应标签的 FilePromise 批次。
	outside.Store(false)
	dragRowOut(t, h, name, &outside)
	h.a.closeTab(tb)
	if drags[3].ctx.Err() != context.Canceled || len(h.a.activeFileDrags) != 0 {
		t.Fatalf("closeTab 应取消对应标签的 FilePromise: ctxErr=%v active=%d", drags[3].ctx.Err(), len(h.a.activeFileDrags))
	}
}

func TestDragOutFilePromiseFallbackForDirAndUnsupported(t *testing.T) {
	h := newHarness(t)
	tb := h.connectDev()
	h.click(locales.ViewFilesShortcut(shortcutText("J")))
	h.pump("打开文件列表", func() bool { return tb.dir != "" })

	fileName := "fallback-file.txt"
	dirName := "fallback-dir"
	filePath := filepath.Join(tb.dir, fileName)
	dirPath := filepath.Join(tb.dir, dirName)
	if err := os.WriteFile(filePath, []byte("fallback"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirPath, "inner.txt"), []byte("inside"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		os.Remove(filePath)
		os.RemoveAll(dirPath)
	})
	h.click("刷新")
	h.pump("列出文件和目录", func() bool { return h.tt.HasText(fileName) && h.tt.HasText(dirName) })

	var outside atomic.Bool
	var startCalls int
	h.a.pointerOutsideWindow = func() bool { return outside.Load() }
	h.a.startFileDrag = func(context.Context, []transfer.FilePromise, mygo.FileDragOptions) error {
		startCalls++
		return errors.ErrUnsupported
	}

	// 1. 平台返回 ErrUnsupported 时静默回退到两步 prepareDragOut。
	dragRowOut(t, h, fileName, &outside)
	if startCalls != 1 {
		t.Fatalf("应先尝试 FilePromise，实际调用 %d 次", startCalls)
	}
	if h.tt.HasText(locales.DragStartFailed()) {
		t.Fatal("ErrUnsupported 不应弹出错误提示")
	}
	h.pump("回退下载临时副本", func() bool {
		for k, v := range h.a.dragCopies {
			if k.tab == tb.id && filepath.Base(k.path) == fileName && v != nil && v.local != "" && !v.preparing {
				return true
			}
		}
		return false
	})

	// 2. 单个目录不走 FilePromise，沿用两步 prepareDragOut。
	h.a.startFileDrag = func(context.Context, []transfer.FilePromise, mygo.FileDragOptions) error {
		t.Fatal("单个文件夹不应走 FilePromise")
		return nil
	}
	outside.Store(false)
	dragRowOut(t, h, dirName, &outside)
	h.pump("目录回退下载临时副本", func() bool {
		for k, v := range h.a.dragCopies {
			if k.tab == tb.id && filepath.Base(k.path) == dirName && v != nil && v.local != "" && !v.preparing {
				return true
			}
		}
		return false
	})

	// 3. 多选包含文件夹拖到窗外时提示用户改用左侧本地栏或批量下载。
	// 先清空前两步准备的临时副本，确保拖动行处于初始未准备状态。
	h.a.clearDragOut()
	h.tt.Frame()
	beforeCopies := len(h.a.dragCopies)
	pressRowWithMods(t, h, fileName, 0)
	pressRowWithMods(t, h, dirName, chromeShortcut())
	outside.Store(false)
	dragRowOut(t, h, fileName, &outside)
	if !h.tt.HasText(locales.DragMultiUnsupported()) || !h.tt.HasText(locales.DragMultiFolderHint()) {
		t.Fatalf("多选含文件夹应弹出明确提示: %q", h.tt.Texts())
	}
	if len(h.a.dragCopies) != beforeCopies {
		t.Fatalf("多选含文件夹不应触发 prepareDragOut: before=%d after=%d", beforeCopies, len(h.a.dragCopies))
	}
}

func TestDragOutPreservesInWindowDualPaneDrop(t *testing.T) {
	h := newHarness(t)
	tb := h.connectDev()
	h.click(locales.ViewFilesShortcut(shortcutText("J")))
	h.pump("打开文件列表", func() bool { return tb.dir != "" })

	name := "stay-in-window.txt"
	remote := filepath.Join(tb.dir, name)
	if err := os.WriteFile(remote, []byte("dual-pane-ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(remote) })
	h.click("刷新")
	h.pump("列出远端文件", func() bool { return h.tt.HasText(name) })

	h.a.pointerOutsideWindow = func() bool { return false }
	h.a.startFileDrag = func(context.Context, []transfer.FilePromise, mygo.FileDragOptions) error {
		t.Fatal("窗内双栏拖放不应触发 FilePromise")
		return nil
	}
	dragOnto(t, h, name, "刷新本地")
	h.pump("窗内拖到本机完成", func() bool {
		got, err := os.ReadFile(filepath.Join(h.a.localDir, name))
		return err == nil && string(got) == "dual-pane-ok"
	})
}
