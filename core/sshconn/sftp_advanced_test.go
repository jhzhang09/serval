package sshconn

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"serval/internal/devsshd"
)

func makeRandomFile(t *testing.T, path string, size int) []byte {
	t.Helper()
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		t.Fatal(err)
	}
	return buf
}

func TestDownloadResumablePauseAndContinue(t *testing.T) {
	remoteDir := t.TempDir()
	remoteFile := filepath.Join(remoteDir, "big-dl.bin")
	want := makeRandomFile(t, remoteFile, 1<<20)

	srv := startServer(t, devsshd.Options{})
	client := mustDial(t, dialConfig(srv, acceptAll(t)))
	files, err := client.OpenFiles()
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()

	localDir := t.TempDir()
	localFile := filepath.Join(localDir, "big-dl.bin")

	pauseCtx, pauseCancel := context.WithCancel(context.Background())
	var pausedOnce atomic.Bool
	cp, err := files.DownloadResumable(context.Background(), pauseCtx, filepath.ToSlash(remoteFile), localFile, false, nil, func(transferred, total int64) {
		if transferred >= 128<<10 && pausedOnce.CompareAndSwap(false, true) {
			pauseCancel()
		}
	})
	if !errors.Is(err, ErrPaused) {
		t.Fatalf("应返回 ErrPaused，得到 %v", err)
	}
	if cp.PartPath == "" || cp.Offset <= 0 || cp.Offset >= int64(len(want)) {
		t.Fatalf("断点元数据异常: %+v", cp)
	}
	if _, err := os.Stat(cp.PartPath); err != nil {
		t.Fatalf("暂停后应保留 .part 临时文件: %v", err)
	}

	cp2, err := files.DownloadResumable(context.Background(), nil, filepath.ToSlash(remoteFile), localFile, false, &cp, nil)
	if err != nil {
		t.Fatalf("续传下载失败: %v", err)
	}
	if cp2.Offset != int64(len(want)) {
		t.Fatalf("续传完成偏移异常: got=%d want=%d", cp2.Offset, len(want))
	}
	got, err := os.ReadFile(localFile)
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(got) != sha256.Sum256(want) {
		t.Fatal("续传下载文件内容校验不一致")
	}
	if _, err := os.Stat(cp.PartPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("完成后应移除 .part 文件: %v", err)
	}
}

func TestUploadResumablePauseAndContinue(t *testing.T) {
	localDir := t.TempDir()
	localFile := filepath.Join(localDir, "big-up.bin")
	want := makeRandomFile(t, localFile, 1<<20)

	remoteDir := t.TempDir()
	remoteFile := filepath.Join(remoteDir, "big-up.bin")

	srv := startServer(t, devsshd.Options{})
	client := mustDial(t, dialConfig(srv, acceptAll(t)))
	files, err := client.OpenFiles()
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()

	pauseCtx, pauseCancel := context.WithCancel(context.Background())
	var pausedOnce atomic.Bool
	_, cp, err := files.UploadResumable(context.Background(), pauseCtx, localFile, filepath.ToSlash(remoteFile), nil, nil, func(transferred, total int64) {
		if transferred >= 128<<10 && pausedOnce.CompareAndSwap(false, true) {
			pauseCancel()
		}
	})
	if !errors.Is(err, ErrPaused) {
		t.Fatalf("应返回 ErrPaused，得到 %v", err)
	}
	if cp.PartPath == "" || cp.Offset <= 0 || cp.Offset >= int64(len(want)) {
		t.Fatalf("上传断点元数据异常: %+v", cp)
	}
	partInfo, err := os.Stat(cp.PartPath)
	if err != nil {
		t.Fatalf("暂停后远端应保留 .serval-part-* 文件: %v", err)
	}
	if partInfo.Size() != cp.Offset {
		t.Fatalf("暂停后应截断到安全偏移无空洞: file=%d offset=%d", partInfo.Size(), cp.Offset)
	}

	_, cp2, err := files.UploadResumable(context.Background(), nil, localFile, filepath.ToSlash(remoteFile), nil, &cp, nil)
	if err != nil {
		t.Fatalf("续传上传失败: %v", err)
	}
	if cp2.Offset != int64(len(want)) {
		t.Fatalf("续传偏移异常: %+v", cp2)
	}
	got, err := os.ReadFile(remoteFile)
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(got) != sha256.Sum256(want) {
		t.Fatal("续传上传文件内容校验不一致")
	}
	if parts := partFiles(t, remoteDir); len(parts) != 0 {
		t.Fatalf("完成后不应残留临时文件: %v", parts)
	}
}

func TestResumableRestartsWhenSourceChanges(t *testing.T) {
	remoteDir := t.TempDir()
	remoteFile := filepath.Join(remoteDir, "changing.bin")
	makeRandomFile(t, remoteFile, 768<<10)

	srv := startServer(t, devsshd.Options{})
	client := mustDial(t, dialConfig(srv, acceptAll(t)))
	files, err := client.OpenFiles()
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()

	localFile := filepath.Join(t.TempDir(), "changing.bin")
	pauseCtx, pauseCancel := context.WithCancel(context.Background())
	var pausedOnce atomic.Bool
	cp, err := files.DownloadResumable(context.Background(), pauseCtx, filepath.ToSlash(remoteFile), localFile, false, nil, func(transferred, _ int64) {
		if transferred >= 64<<10 && pausedOnce.CompareAndSwap(false, true) {
			pauseCancel()
		}
	})
	if !errors.Is(err, ErrPaused) {
		t.Fatalf("应返回 ErrPaused，得到 %v", err)
	}

	// 源文件大小发生变化后，续传应自动丢弃旧断点并完整拉取新文件。
	newContent := bytes.Repeat([]byte("N"), 512<<10)
	if err := os.WriteFile(remoteFile, newContent, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := files.DownloadResumable(context.Background(), nil, filepath.ToSlash(remoteFile), localFile, false, &cp, nil); err != nil {
		t.Fatalf("源文件变化后重新下载失败: %v", err)
	}
	got, err := os.ReadFile(localFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, newContent) {
		t.Fatal("源文件变化后应写入完整新内容")
	}
}

func TestResumableHardCancelDeletesPart(t *testing.T) {
	remoteDir := t.TempDir()
	remoteFile := filepath.Join(remoteDir, "cancel.bin")
	makeRandomFile(t, remoteFile, 768<<10)

	srv := startServer(t, devsshd.Options{})
	client := mustDial(t, dialConfig(srv, acceptAll(t)))
	files, err := client.OpenFiles()
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()

	localDir := t.TempDir()
	localFile := filepath.Join(localDir, "cancel.bin")
	ctx, cancel := context.WithCancel(context.Background())
	var canceledOnce atomic.Bool
	_, err = files.DownloadResumable(ctx, nil, filepath.ToSlash(remoteFile), localFile, false, nil, func(transferred, _ int64) {
		if transferred >= 64<<10 && canceledOnce.CompareAndSwap(false, true) {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("硬取消应返回 context.Canceled，得到 %v", err)
	}
	if parts := partFiles(t, localDir); len(parts) != 0 {
		t.Fatalf("硬取消后应清除 .part 文件: %v", parts)
	}
}

func TestServerToServerCopyFileAndPauseResume(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	srcFile := filepath.Join(dirA, "s2s.bin")
	dstFile := filepath.Join(dirB, "s2s.bin")
	want := makeRandomFile(t, srcFile, 1<<20)

	srvA := startServer(t, devsshd.Options{})
	srvB := startServer(t, devsshd.Options{})
	clientA := mustDial(t, dialConfig(srvA, acceptAll(t)))
	clientB := mustDial(t, dialConfig(srvB, acceptAll(t)))
	filesA, err := clientA.OpenFiles()
	if err != nil {
		t.Fatal(err)
	}
	defer filesA.Close()
	filesB, err := clientB.OpenFiles()
	if err != nil {
		t.Fatal(err)
	}
	defer filesB.Close()

	// 同源同路径应直接拒绝。
	if _, err := filesA.CopyFileTo(context.Background(), nil, filesA, filepath.ToSlash(srcFile), filepath.ToSlash(srcFile), nil, nil); err == nil {
		t.Fatal("不应允许复制到自身")
	}

	pauseCtx, pauseCancel := context.WithCancel(context.Background())
	var pausedOnce atomic.Bool
	cp, err := filesA.CopyFileTo(context.Background(), pauseCtx, filesB, filepath.ToSlash(srcFile), filepath.ToSlash(dstFile), nil, func(transferred, _ int64) {
		if transferred >= 128<<10 && pausedOnce.CompareAndSwap(false, true) {
			pauseCancel()
		}
	})
	if !errors.Is(err, ErrPaused) {
		t.Fatalf("S2S 暂停应返回 ErrPaused，得到 %v", err)
	}
	if cp.PartPath == "" || cp.Offset <= 0 || cp.Offset >= int64(len(want)) {
		t.Fatalf("S2S 断点异常: %+v", cp)
	}

	if _, err := filesA.CopyFileTo(context.Background(), nil, filesB, filepath.ToSlash(srcFile), filepath.ToSlash(dstFile), &cp, nil); err != nil {
		t.Fatalf("S2S 续传失败: %v", err)
	}
	got, err := os.ReadFile(dstFile)
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(got) != sha256.Sum256(want) {
		t.Fatal("S2S 直传校验不一致")
	}
}

func TestServerToServerCopyTreeAndSkipsSymlinks(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	srcRoot := filepath.Join(dirA, "tree")
	if err := os.MkdirAll(filepath.Join(srcRoot, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcRoot, "a.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcRoot, "nested", "b.txt"), []byte("beta"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(srcRoot, "a.txt"), filepath.Join(srcRoot, "link.txt")); err != nil {
		t.Fatal(err)
	}

	srvA := startServer(t, devsshd.Options{})
	srvB := startServer(t, devsshd.Options{})
	clientA := mustDial(t, dialConfig(srvA, acceptAll(t)))
	clientB := mustDial(t, dialConfig(srvB, acceptAll(t)))
	filesA, err := clientA.OpenFiles()
	if err != nil {
		t.Fatal(err)
	}
	defer filesA.Close()
	filesB, err := clientB.OpenFiles()
	if err != nil {
		t.Fatal(err)
	}
	defer filesB.Close()

	// 同机禁止复制到自身子目录。
	if _, err := filesA.CopyTreeTo(context.Background(), filesA, filepath.ToSlash(srcRoot), filepath.ToSlash(filepath.Join(srcRoot, "sub")), nil); err == nil || !strings.Contains(err.Error(), "子目录") {
		t.Fatalf("应拒绝复制到自身子目录，得到 %v", err)
	}

	dstRoot := filepath.Join(dirB, "tree-copy")
	skipped, err := filesA.CopyTreeTo(context.Background(), filesB, filepath.ToSlash(srcRoot), filepath.ToSlash(dstRoot), nil)
	if err != nil {
		t.Fatalf("S2S 目录直传失败: %v", err)
	}
	if skipped != 1 {
		t.Fatalf("应跳过 1 个符号链接，实际 %d", skipped)
	}
	if got := readLocal(t, filepath.Join(dstRoot, "a.txt")); got != "alpha" {
		t.Fatalf("a.txt = %q", got)
	}
	if got := readLocal(t, filepath.Join(dstRoot, "nested", "b.txt")); got != "beta" {
		t.Fatalf("b.txt = %q", got)
	}
	if _, err := os.Lstat(filepath.Join(dstRoot, "link.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("符号链接不应被直传")
	}
}

func TestFilesDownloadToStreamingAndProgress(t *testing.T) {
	remoteDir := t.TempDir()
	remoteFile := filepath.Join(remoteDir, "stream.bin")
	want := makeRandomFile(t, remoteFile, 1<<20+137)

	srv := startServer(t, devsshd.Options{})
	client := mustDial(t, dialConfig(srv, acceptAll(t)))
	files, err := client.OpenFiles()
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()

	var buf bytes.Buffer
	var lastTransferred, lastTotal int64
	var calls int
	err = files.DownloadTo(context.Background(), filepath.ToSlash(remoteFile), &buf, func(transferred, total int64) {
		calls++
		if transferred < lastTransferred {
			t.Fatalf("进度未单调递增: prev=%d cur=%d", lastTransferred, transferred)
		}
		lastTransferred, lastTotal = transferred, total
	})
	if err != nil {
		t.Fatalf("DownloadTo 失败: %v", err)
	}
	if !bytes.Equal(buf.Bytes(), want) {
		t.Fatalf("流式下载内容不一致: got=%d want=%d", buf.Len(), len(want))
	}
	if calls == 0 || lastTransferred != int64(len(want)) || lastTotal != int64(len(want)) {
		t.Fatalf("进度统计异常: calls=%d transferred=%d total=%d want=%d", calls, lastTransferred, lastTotal, len(want))
	}
}

type cancelAfterWriter struct {
	limit  int
	n      int
	cancel context.CancelFunc
}

func (w *cancelAfterWriter) Write(p []byte) (int, error) {
	w.n += len(p)
	if w.n >= w.limit {
		w.cancel()
	}
	return len(p), nil
}

func TestFilesDownloadToRejectsDirAndCancel(t *testing.T) {
	remoteDir := t.TempDir()
	remoteFile := filepath.Join(remoteDir, "cancel-stream.bin")
	makeRandomFile(t, remoteFile, 2<<20)

	srv := startServer(t, devsshd.Options{})
	client := mustDial(t, dialConfig(srv, acceptAll(t)))
	files, err := client.OpenFiles()
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()

	var buf bytes.Buffer
	if err := files.DownloadTo(context.Background(), filepath.ToSlash(remoteDir), &buf, nil); err == nil || !strings.Contains(err.Error(), "目录") {
		t.Fatalf("传入目录应拒绝下载，得到 %v", err)
	}

	preCanceled, cancelPre := context.WithCancel(context.Background())
	cancelPre()
	if err := files.DownloadTo(preCanceled, filepath.ToSlash(remoteFile), &buf, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("预先取消的 ctx 应返回 context.Canceled，得到 %v", err)
	}

	midCtx, cancelMid := context.WithCancel(context.Background())
	defer cancelMid()
	w := &cancelAfterWriter{limit: 64 << 10, cancel: cancelMid}
	if err := files.DownloadTo(midCtx, filepath.ToSlash(remoteFile), w, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("中途取消的 ctx 应返回 context.Canceled，得到 %v", err)
	}
}

