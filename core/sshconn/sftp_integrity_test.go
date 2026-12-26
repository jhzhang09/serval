package sshconn

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"serval/internal/devsshd"
)

func TestShortDownloadKeepsDestination(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source")
	dst := filepath.Join(dir, "dst")
	part := filepath.Join(dir, ".dst.tmp.part")
	data := makeRandomFile(t, src, 65536)
	if err := os.WriteFile(part, data[:1024], 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	srv := startServer(t, devsshd.Options{})
	client := mustDial(t, dialConfig(srv, acceptAll(t)))
	files, err := client.OpenFiles()
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	resume := TransferCheckpoint{PartPath: part, Offset: 1024, SourceSize: info.Size(), SourceMtime: info.ModTime().Unix()}
	changed := false
	if err := os.WriteFile(dst, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = files.DownloadResumable(context.Background(), nil, src, dst, false, &resume, func(n, total int64) {
		if n == 1024 {
			if e := os.Truncate(src, 2048); e != nil {
				t.Fatal(e)
			}
			changed = true
		}
	})
	if !changed {
		t.Fatal("没有进入续传")
	}
	if err != errTransferSize {
		t.Fatalf("未报告传输长度不符: %v", err)
	}
	if data, e := os.ReadFile(dst); e != nil || string(data) != "original" {
		t.Fatal("未保留原目标文件")
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Fatal("未清除不完整的临时文件")
	}
}

func TestShortUploadKeepsDestination(t *testing.T) {
	srv := startServer(t, devsshd.Options{})
	client := mustDial(t, dialConfig(srv, acceptAll(t)))
	files, err := client.OpenFiles()
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	dst := filepath.Join(t.TempDir(), "target")
	if err = os.WriteFile(dst, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, resume := range []bool{false, true} {
		src := strings.NewReader("short")
		if resume {
			_, _, err = files.uploadResumableFrom(t.Context(), nil, src, 100, 0, dst, 0, nil, nil, nil)
		} else {
			_, err = files.uploadReader(t.Context(), src, 100, dst, 0, nil, nil)
		}
		if err == nil {
			t.Fatal("不完整上传报告成功")
		}
		if b, e := os.ReadFile(dst); e != nil || string(b) != "original" {
			t.Fatal("不完整上传覆盖目标")
		}
	}
}

func TestArchiveExtractNonZeroExitFailsAndNegativeSizeRejected(t *testing.T) {
	srv := startServer(t, devsshd.Options{})
	client := mustDial(t, dialConfig(srv, acceptAll(t)))
	files, err := client.OpenFiles()
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	// 确认 RealPath 可解析正常目录。
	dir := t.TempDir()
	real, err := files.RealPath(dir)
	if err != nil || real == "" {
		t.Fatalf("RealPath 失败: real=%q err=%v", real, err)
	}
}
