package cast

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestRecorderRoundTripAndConcurrentWrites(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "session.cast")
	base := time.Unix(1700000000, 0)
	var mu sync.Mutex
	cur := base
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return cur
	}

	rec, err := NewRecorder(p, 120, 40, "demo session", nowFn)
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Fatalf("expected 0600 perms, got %o", mode)
		}
	}

	if err := rec.WriteOutput([]byte("hello ")); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	cur = base.Add(1500 * time.Millisecond)
	mu.Unlock()
	if err := rec.WriteResize(100, 30); err != nil {
		t.Fatal(err)
	}
	if err := rec.WriteResize(0, -1); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_ = rec.WriteOutput([]byte{byte('a' + idx)})
		}(i)
	}
	wg.Wait()

	mu.Lock()
	cur = base.Add(3 * time.Second)
	mu.Unlock()
	if err := rec.WriteOutput([]byte("\r\nbye")); err != nil {
		t.Fatal(err)
	}
	_, events, bytesWritten := rec.Stats()
	if events != 11 || bytesWritten == 0 {
		t.Fatalf("unexpected stats: events=%d bytes=%d", events, bytesWritten)
	}
	if err := rec.Close(); err != nil {
		t.Fatal(err)
	}
	// Close 必须幂等，关闭后写入被忽略。
	if err := rec.Close(); err != nil {
		t.Fatal(err)
	}
	if err := rec.WriteOutput([]byte("ignored")); err != nil {
		t.Fatal(err)
	}

	parsed, err := LoadFile(p, DefaultMaxRecordingBytes)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Header.Version != 2 || parsed.Header.Width != 120 || parsed.Header.Height != 40 || parsed.Header.Title != "demo session" {
		t.Fatalf("unexpected header: %+v", parsed.Header)
	}
	if len(parsed.Events) != 11 {
		t.Fatalf("len(Events) = %d, want 11", len(parsed.Events))
	}
	if parsed.Duration != 3.0 {
		t.Fatalf("Duration = %v, want 3.0", parsed.Duration)
	}
	cols, rows, ok := ParseResizeData(parsed.Events[1].Data)
	if !ok || cols != 100 || rows != 30 {
		t.Fatalf("ParseResizeData = (%d,%d,%v)", cols, rows, ok)
	}
	if got := EventIndexAt(parsed, -1); got != 0 {
		t.Fatalf("EventIndexAt(-1) = %d, want 0", got)
	}
	if got := EventIndexAt(parsed, 1.5); got != 10 {
		t.Fatalf("EventIndexAt(1.5) = %d, want 10", got)
	}
	if got := EventIndexAt(parsed, 9.0); got != 11 {
		t.Fatalf("EventIndexAt(9.0) = %d, want 11", got)
	}
	if _, _, ok := ParseResizeData("100000x100000"); ok {
		t.Fatal("ParseResizeData 应拒绝超大维度")
	}
}

func TestParseErrorsAndSizeCap(t *testing.T) {
	for name, body := range map[string]string{
		"empty":     "",
		"badHeader": "{oops}\n",
		"badVer":    `{"version":1,"width":80,"height":24}` + "\n",
		"badDim":    `{"version":2,"width":0,"height":24}` + "\n",
		"badEvent":  `{"version":2,"width":80,"height":24}` + "\n" + `[0.1, "o"]` + "\n",
		"hugeWidth": `{"version":2,"width":100000,"height":24}` + "\n",
		"hugeRows":  `{"version":2,"width":80,"height":100000}` + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse(bytes.NewBufferString(body)); err == nil {
				t.Fatalf("expected error for %s", name)
			}
		})
	}

	p := filepath.Join(t.TempDir(), "big.cast")
	if err := os.WriteFile(p, bytes.Repeat([]byte("x"), 256), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(p, 100); !errors.Is(err, ErrRecordingTooLarge) {
		t.Fatalf("expected ErrRecordingTooLarge, got %v", err)
	}
	if _, err := LoadFile(t.TempDir(), DefaultMaxRecordingBytes); err == nil {
		t.Fatal("expected error when loading a directory")
	}

	outOfOrder := "{\"version\":2,\"width\":80,\"height\":24}\n[2.0,\"o\",\"a\"]\n[1.0,\"o\",\"b\"]\n[3.5,\"o\",\"c\"]\n"
	rec, err := Parse(bytes.NewBufferString(outOfOrder))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Events[0].Time != 2.0 || rec.Events[1].Time != 2.0 || rec.Events[2].Time != 3.5 || rec.Duration != 3.5 {
		t.Fatalf("expected monotonic clamped timestamps, got events=%+v dur=%v", rec.Events, rec.Duration)
	}
}
