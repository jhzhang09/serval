// Package cast 实现 asciinema v2 (.cast) 格式的纯 Go 录制与解析，不依赖 UI。
package cast

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// FormatVersion 是 asciinema v2 协议版本号。
	FormatVersion = 2
	// DefaultMaxRecordingBytes 是内置回放器允许加载的默认最大文件体积（20 MB）。
	DefaultMaxRecordingBytes int64 = 20 << 20
	// MaxCols 和 MaxRows 限制录制与回放终端维度上限，防止恶意小文件诱发巨额内存分配。
	MaxCols = 1000
	MaxRows = 500
)

// ErrRecordingTooLarge 表示录制文件超过允许加载的最大字节上限。
var ErrRecordingTooLarge = errors.New("cast: 录制文件过大")

// Header 是 asciinema v2 文件首行的元数据头。
type Header struct {
	Version   int    `json:"version"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Timestamp int64  `json:"timestamp,omitempty"`
	Title     string `json:"title,omitempty"`
}

// Event 是 asciinema v2 文件中的单条事件（"o" 为输出，"r" 为尺寸变化）。
type Event struct {
	Time float64
	Type string
	Data string
}

// Recording 是解析后的完整录制内容。
type Recording struct {
	Header   Header
	Events   []Event
	Duration float64
}

// Recorder 是线程安全的 asciinema v2 会话录制器。
type Recorder struct {
	mu      sync.Mutex
	file    *os.File
	buf     *bufio.Writer
	start   time.Time
	nowFn   func() time.Time
	closed  bool
	events  int
	written int64
}

// NewRecorder 创建权限为 0600 的 .cast v2 文件并立即写入头部元数据。
func NewRecorder(path string, width, height int, title string, nowFn func() time.Time) (*Recorder, error) {
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 24
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("cast: 创建录制文件失败: %w", err)
	}
	start := nowFn()
	hdr := Header{
		Version:   FormatVersion,
		Width:     width,
		Height:    height,
		Timestamp: start.Unix(),
		Title:     title,
	}
	hdrLine, err := json.Marshal(hdr)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("cast: 序列化录制头失败: %w", err)
	}
	hdrLine = append(hdrLine, '\n')
	bw := bufio.NewWriterSize(f, 16*1024)
	n, err := bw.Write(hdrLine)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("cast: 写入录制头失败: %w", err)
	}
	if err := bw.Flush(); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("cast: 刷新录制头失败: %w", err)
	}
	return &Recorder{
		file:    f,
		buf:     bw,
		start:   start,
		nowFn:   nowFn,
		written: int64(n),
	}, nil
}

// WriteOutput 写入一条终端输出事件（"o"）。关闭后或空切片直接忽略。
func (r *Recorder) WriteOutput(p []byte) error {
	if r == nil || len(p) == 0 {
		return nil
	}
	return r.writeEvent("o", string(p))
}

// WriteResize 写入一条终端尺寸变化事件（"r"）。非正尺寸直接忽略。
func (r *Recorder) WriteResize(cols, rows int) error {
	if r == nil || cols <= 0 || rows <= 0 {
		return nil
	}
	return r.writeEvent("r", fmt.Sprintf("%dx%d", cols, rows))
}

func (r *Recorder) writeEvent(kind, data string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	elapsed := r.nowFn().Sub(r.start).Seconds()
	if elapsed < 0 {
		elapsed = 0
	}
	line, err := json.Marshal([]any{elapsed, kind, data})
	if err != nil {
		return fmt.Errorf("cast: 序列化事件失败: %w", err)
	}
	line = append(line, '\n')
	n, err := r.buf.Write(line)
	if err != nil {
		return fmt.Errorf("cast: 写入事件失败: %w", err)
	}
	r.events++
	r.written += int64(n)
	return nil
}

// Stats 返回当前已录制时长、事件数与写入字节数。
func (r *Recorder) Stats() (elapsed time.Duration, events int, bytesWritten int64) {
	if r == nil {
		return 0, 0, 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.nowFn().Sub(r.start)
	if d < 0 {
		d = 0
	}
	return d, r.events, r.written
}

// Close 幂等地刷新缓冲并关闭底层文件。
func (r *Recorder) Close() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	flushErr := r.buf.Flush()
	closeErr := r.file.Close()
	if flushErr != nil {
		return fmt.Errorf("cast: 刷新录制文件失败: %w", flushErr)
	}
	if closeErr != nil {
		return fmt.Errorf("cast: 关闭录制文件失败: %w", closeErr)
	}
	return nil
}

// Parse 解析 asciinema v2 格式流并校验版本与终端宽高。
func Parse(r io.Reader) (*Recording, error) {
	if r == nil {
		return nil, errors.New("cast: 空输入")
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16<<20)

	var hdr Header
	hasHeader := false
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if err := json.Unmarshal(line, &hdr); err != nil {
			return nil, fmt.Errorf("cast: 头部 JSON 无效: %w", err)
		}
		hasHeader = true
		break
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("cast: 读取录制流失败: %w", err)
	}
	if !hasHeader {
		return nil, errors.New("cast: 录制文件为空")
	}
	if hdr.Version != FormatVersion {
		return nil, fmt.Errorf("cast: 不支持的格式版本 %d（仅支持 v2）", hdr.Version)
	}
	if hdr.Width <= 0 || hdr.Height <= 0 || hdr.Width > MaxCols || hdr.Height > MaxRows {
		return nil, fmt.Errorf("cast: 无效的终端尺寸 %dx%d", hdr.Width, hdr.Height)
	}

	var events []Event
	var maxTime float64
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var raw []json.RawMessage
		if err := json.Unmarshal(line, &raw); err != nil || len(raw) < 3 {
			return nil, fmt.Errorf("cast: 事件行无效: %q", string(line))
		}
		var ts float64
		var kind, data string
		if err := json.Unmarshal(raw[0], &ts); err != nil {
			return nil, fmt.Errorf("cast: 事件时间戳无效: %w", err)
		}
		if err := json.Unmarshal(raw[1], &kind); err != nil {
			return nil, fmt.Errorf("cast: 事件类型无效: %w", err)
		}
		if err := json.Unmarshal(raw[2], &data); err != nil {
			return nil, fmt.Errorf("cast: 事件内容无效: %w", err)
		}
		if ts < 0 {
			ts = 0
		}
		if ts < maxTime {
			ts = maxTime
		} else {
			maxTime = ts
		}
		events = append(events, Event{Time: ts, Type: kind, Data: data})
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("cast: 读取事件失败: %w", err)
	}
	return &Recording{
		Header:   hdr,
		Events:   events,
		Duration: maxTime,
	}, nil
}

// LoadFile 从磁盘加载并解析 .cast v2 文件，超过 maxBytes 上限时拒绝读取。
func LoadFile(path string, maxBytes int64) (*Recording, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxRecordingBytes
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("cast: 无法读取录制文件: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("cast: 无法读取录制文件: %w", err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("cast: 目标路径是目录: %s", path)
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("%w: %d > %d", ErrRecordingTooLarge, info.Size(), maxBytes)
	}
	lr := &io.LimitedReader{R: f, N: maxBytes + 1}
	rec, err := Parse(lr)
	if lr.N <= 0 {
		return nil, fmt.Errorf("%w: > %d", ErrRecordingTooLarge, maxBytes)
	}
	return rec, err
}

// EventIndexAt 使用二分查找返回时间戳 <= sec 的事件数量（即下一个待播放索引）。
func EventIndexAt(rec *Recording, sec float64) int {
	if rec == nil || len(rec.Events) == 0 {
		return 0
	}
	return sort.Search(len(rec.Events), func(i int) bool {
		return rec.Events[i].Time > sec
	})
}

// ParseResizeData 解析 "COLSxROWS" 格式的尺寸事件载荷。
func ParseResizeData(data string) (cols, rows int, ok bool) {
	cStr, rStr, found := strings.Cut(strings.TrimSpace(data), "x")
	if !found {
		return 0, 0, false
	}
	c, err1 := strconv.Atoi(cStr)
	r, err2 := strconv.Atoi(rStr)
	if err1 != nil || err2 != nil || c <= 0 || r <= 0 || c > MaxCols || r > MaxRows {
		return 0, 0, false
	}
	return c, r, true
}
