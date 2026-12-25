package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"serval/core/sshconn"
	"serval/locales"

	"github.com/egoist/mygo/ui/editor"
)

func TestDirCompareDiffOnlyAndSync(t *testing.T) {
	h := newHarness(t)
	localDir := t.TempDir()
	remoteDir := t.TempDir()
	base := time.Now().Truncate(time.Second)

	os.WriteFile(filepath.Join(localDir, "same.txt"), []byte("12345"), 0o600)
	os.Chtimes(filepath.Join(localDir, "same.txt"), base, base)
	os.WriteFile(filepath.Join(remoteDir, "same.txt"), []byte("12345"), 0o600)
	os.Chtimes(filepath.Join(remoteDir, "same.txt"), base, base)
	os.WriteFile(filepath.Join(localDir, "only-left.txt"), []byte("left"), 0o600)
	os.WriteFile(filepath.Join(remoteDir, "only-right.txt"), []byte("right"), 0o600)
	os.WriteFile(filepath.Join(localDir, "diff.txt"), []byte("aaa"), 0o600)
	os.WriteFile(filepath.Join(remoteDir, "diff.txt"), []byte("bbbbbb"), 0o600)

	tb := h.connectDev()
	h.a.localDir = localDir
	h.a.toggleFiles()
	h.pump("等待文件列表加载", func() bool { return tb.dir != "" && h.a.localGen > 0 })
	h.a.openLocal(localDir)
	h.a.openDir(tb, remoteDir)
	h.pump("等待切换目录", func() bool { return tb.dir == remoteDir && len(h.a.localEntries) == 3 && len(tb.entries) == 3 })

	h.a.toggleDirCompare(tb)
	h.tt.Frame()
	if !tb.compareMode.Peek() {
		t.Fatal("预期已开启双栏目录对比模式")
	}
	sum := h.a.computeDirDiff(tb, false)
	if sum.onlyLeft != 1 || sum.onlyRight != 1 || sum.different != 1 {
		t.Fatalf("对比统计异常: %+v", sum)
	}
	tb.compareOnlyDiff.Set(true)
	h.tt.Frame()
	filteredLocal := h.a.filterLocalEntriesForCompare(tb, h.a.localEntries)
	for _, e := range filteredLocal {
		if e.Name == "same.txt" {
			t.Fatal("开启只看差异后应过滤掉 same.txt")
		}
	}

	// 单向同步左 -> 右会上传 only-left.txt。
	h.a.syncCompareLeftToRight(tb)
	h.pump("等待同步上传", func() bool {
		_, err := os.Stat(filepath.Join(remoteDir, "only-left.txt"))
		return err == nil
	})
}

func TestFileDiffModalAndLocalProps(t *testing.T) {
	h := newHarness(t)
	dir := t.TempDir()
	leftPath := filepath.Join(dir, "app.conf")
	rightPath := filepath.Join(dir, "app-remote.conf")
	os.WriteFile(leftPath, []byte("port = 80\nmode = dev\n"), 0o644)
	os.WriteFile(rightPath, []byte("port = 443\nmode = dev\n"), 0o644)

	tb := h.connectDev()
	h.a.ensureFiles(tb)
	h.pump("等待 SFTP 就绪", func() bool { return tb.files != nil })
	h.a.openFileDiffLocalVsRemote(tb, leftPath, rightPath, "app.conf")
	h.pump("等待 DiffView 加载", func() bool { return h.a.fileDiff.open.Peek() && !h.a.fileDiff.loading.Peek() })
	if h.a.fileDiff.err.Peek() != "" {
		t.Fatalf("打开 DiffView 出错: %s", h.a.fileDiff.err.Peek())
	}
	if !strings.Contains(h.a.fileDiff.statsText.Peek(), "+1") || !strings.Contains(h.a.fileDiff.statsText.Peek(), "-1") {
		t.Fatalf("DiffView 统计不正确: %q", h.a.fileDiff.statsText.Peek())
	}
	if h.a.fileDiff.diff.Layout != editor.DiffSplit {
		t.Fatal("默认应为并排 Diff 视图")
	}
	h.a.fileDiff.layoutIdx.Set(1)
	h.a.fileDiff.diff.Layout = editor.DiffUnified
	h.a.fileDiff.diff.Refresh()
	h.tt.Frame()
	if !h.a.hasModalOpenPeek() {
		t.Fatal("DiffView 打开时 hasModalOpenPeek 应为 true")
	}
	h.a.fileDiff.reset()
	h.tt.Frame()

	// 本地符号链接属性详情测试。
	targetPath := filepath.Join(dir, "real.txt")
	linkPath := filepath.Join(dir, "link.txt")
	os.WriteFile(targetPath, []byte("hi"), 0o640)
	_ = os.Symlink(targetPath, linkPath)
	h.a.openLocalProps(linkPath, "link.txt")
	h.pump("等待属性读取", func() bool { return h.a.fileProps.open.Peek() && h.a.fileProps.kind.Peek() != "" })
	if h.a.fileProps.kind.Peek() != locales.PropsKindSymlink() || h.a.fileProps.linkTarget.Peek() != targetPath {
		t.Fatalf("符号链接属性不正确: kind=%q target=%q", h.a.fileProps.kind.Peek(), h.a.fileProps.linkTarget.Peek())
	}
	h.a.fileProps.reset()
	_ = sshconn.ArchiveTarGz
}
