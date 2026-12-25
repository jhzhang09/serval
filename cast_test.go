package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"serval/core/cast"
)

func TestCastRecordAndPlayback(t *testing.T) {
	h := newHarness(t)
	tb := h.connectDev()
	p := tb.focus

	dir := t.TempDir()
	castPath := filepath.Join(dir, "demo.cast")
	if err := h.a.startPaneRecordingAt(tb, p, castPath); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	if !p.recording.Peek() || p.castRec.Load() == nil {
		t.Fatal("录制状态应为 true")
	}

	// 通过真实 devsshd 会话输出一段内容。
	p.term.Send([]byte("echo cast-record-check\n"))
	h.pump("等待终端回显", func() bool {
		return strings.Contains(p.term.Text(), "cast-record-check")
	})

	h.a.stopPaneRecording(p, true)
	h.tt.Frame()
	if p.recording.Peek() || p.castRec.Load() != nil {
		t.Fatal("停止录制后状态应复位")
	}

	info, err := os.Stat(castPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("录制文件权限应为 0600，实际 %o", info.Mode().Perm())
	}
	rec, err := cast.LoadFile(castPath, cast.DefaultMaxRecordingBytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Events) == 0 {
		t.Fatal("录制文件应包含至少一条输出事件")
	}

	// 打开内置回放器，测试播放、倍速与跳转。
	h.a.openCastFile(castPath)
	h.tt.Frame()
	if !h.a.castPlay.open.Peek() || h.a.castPlay.term == nil {
		t.Fatalf("内置回放器未正确打开: err=%q", h.a.castPlay.err.Peek())
	}
	h.a.castPlay.speedIdx.Set(1) // 2x
	h.a.seekCast(rec.Duration)
	h.tt.Frame()
	if h.a.castPlay.posSec.Peek() != rec.Duration {
		t.Fatalf("跳转位置不正确: got=%v want=%v", h.a.castPlay.posSec.Peek(), rec.Duration)
	}
	h.a.seekCast(0)
	h.tt.Frame()
	if h.a.castPlay.posSec.Peek() != 0 {
		t.Fatalf("回到开头后位置应为 0，实际 %v", h.a.castPlay.posSec.Peek())
	}
	time.Sleep(50 * time.Millisecond)
	h.a.lockVault()
	h.tt.Frame()
	if h.a.castPlay.open.Peek() || h.a.castPlay.term != nil {
		t.Fatal("锁定保险库应关闭回放器并释放终端资源")
	}
}
