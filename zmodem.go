package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"serval/core/zmodem"
	"serval/design"
	"serval/locales"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// 终端里的 rz（上传）和 sz（下载）。
//
// zmodemConn 位于 SSH shell 和终端之间，作为终端的 Conn。一个 goroutine 统一读 shell：平时把数据
// 交给终端显示；发现 ZMODEM 起始信号后，之后的数据交给传输会话，会话结束时把多读到的数据还给终端。
// 只有这一个 goroutine 读 shell，所以传输结束后不会有卡在 Read 里的 goroutine 抢走终端输出。

// lrzsz 的等待时间（实测 lrzsz 0.13.1）：rz 每 10 秒重发一次 ZRINIT，约 50 秒后退出；sz 发出文件信息后
// 最多等 60 秒。超过这些时间对端多半已经退出，再写数据会被当成键盘输入交给 shell，所以留出余量后放弃。
const (
	zmodemUploadPatience   = 45 * time.Second
	zmodemDownloadPatience = 50 * time.Second
)

// 取消会话后等对端真正退出再交还终端：本地发完取消序列就撤会话时，远端 rz/sz 还在
// 退出中（实测本机回环约数十毫秒，跨网络更久），这期间的键盘输入会被对端当协议
// 数据吞掉。判据是流量安静：对端退出时还会发最后一批输出（退出消息、shell 提示符），
// 之后不再发数据；安静超过 quiet 窗口即认为已退出，总等待以 max 兜底防对端不退。
const (
	cancelDrainQuiet = 500 * time.Millisecond
	cancelDrainMax   = 3 * time.Second
)

// maxZmodemQueue 是会话来不及处理时最多缓存的数据，超过后暂停读取 shell（SSH 的流控会让对端等）。
const maxZmodemQueue = 4 << 20

// shellConn 是 zmodemConn 需要的 shell 能力，*sshconn.Shell 满足它。
type shellConn interface {
	io.ReadWriteCloser
	Resize(cols, rows int) error
}

type zmodemConn struct {
	shell shellConn
	pr    *io.PipeReader
	pw    *io.PipeWriter
	// onRequest 在读取 goroutine 上调用，应该尽快返回（投递到主线程）。
	onRequest func(*zmodemSession)
	// onOutput 在写给终端显示的数据写进管道之后调用，参数只在回调返回前有效。
	// 在读取 goroutine 上、并且正拿着 wmu：只能做短的写文件，不能再拿 zmodem 的锁。
	onOutput func([]byte)
	// onInput 在键盘输入成功写进 shell 之后调用，参数只在回调返回前有效。
	// 在终端的输入 goroutine 上调用，应该尽快返回，不能读界面状态。
	// 传输进行中不调用：那些字节没有写进 shell。
	onInput func([]byte)
	// beforeInput 在非传输态的用户键盘输入写进 shell 之前调用，返回写完后的收尾回调。
	// 用于在回车真正发往远端回显前捕获当前终端提示符快照，避免密码提示被回显/清屏覆盖后漏判。
	beforeInput func([]byte) func(ok bool)

	// wmu 保证写终端的顺序（读取 goroutine 平时写、会话结束时交还数据），持有期间可能阻塞在终端读取上。
	// mu 只保护会话状态，持有期间绝不做阻塞的写：终端在读输出时会把应答（比如光标位置）写回 Conn，
	// 如果写终端时持有 mu，终端的应答又要拿 mu，两边就会互相等待。
	wmu sync.Mutex

	mu       sync.Mutex
	space    *sync.Cond // 队列有空间了
	det      zmodem.Detector
	active   *zmodemSession
	readErr  error
	closed   bool
	readOnly atomic.Bool
}

// zmodemSession 是一次 rz/sz 请求。
type zmodemSession struct {
	kind    zmodem.Kind
	prefix  []byte // 从起始信号开始的数据
	started time.Time

	// 以下字段由 zmodemConn.mu 保护。
	queue  [][]byte
	queued int
	notify chan struct{}
	cancel context.CancelFunc
}

func newZmodemConn(shell shellConn, onRequest func(*zmodemSession)) *zmodemConn {
	z := newZmodemConnPaused(shell, onRequest)
	z.start()
	return z
}

func newZmodemConnPaused(shell shellConn, onRequest func(*zmodemSession)) *zmodemConn {
	pr, pw := io.Pipe()
	z := &zmodemConn{shell: shell, pr: pr, pw: pw, onRequest: onRequest}
	z.space = sync.NewCond(&z.mu)
	return z
}

func (z *zmodemConn) start() {
	go z.pump()
}

func (z *zmodemConn) Read(p []byte) (int, error) { return z.pr.Read(p) }

// Write 把键盘输入发给 shell。传输期间不发：输入会打乱协议数据；按 Ctrl+C 取消传输。
// 只读锁定时放行终端查询应答，阻断其余用户输入字节（涵盖 Linux 下不经过 OnKey 的文本输入）。
func (z *zmodemConn) Write(p []byte) (int, error) {
	z.mu.Lock()
	s := z.active
	var cancel context.CancelFunc
	if s != nil {
		cancel = s.cancel
	}
	z.mu.Unlock()
	if s == nil {
		isReply := isTerminalReply(p)
		if z.readOnly.Load() && !isReply {
			return len(p), nil
		}
		var after func(bool)
		if !isReply && len(p) > 0 && z.beforeInput != nil {
			after = z.beforeInput(p)
		}
		n, err := z.shell.Write(p)
		ok := err == nil && n == len(p) && n > 0
		if after != nil {
			after(ok)
		}
		// 终端应答和用户按键走同一个 Write。应答不通知 onInput，避免广播到其他机器。
		if ok && z.onInput != nil && !isReply {
			z.onInput(p)
		}
		return n, err
	}
	if cancel != nil && bytes.IndexByte(p, 0x03) >= 0 {
		cancel()
	}
	return len(p), nil
}

func (z *zmodemConn) Resize(cols, rows int) error { return z.shell.Resize(cols, rows) }

func (z *zmodemConn) Close() error {
	z.mu.Lock()
	z.closed = true
	if z.active != nil {
		signal(z.active.notify)
	}
	z.space.Broadcast()
	z.mu.Unlock()
	// 先关管道读端唤醒可能阻塞在 z.pw.Write 的读取 goroutine，避免 Close 后 pump 永久挂起。
	_ = z.pr.Close()
	return z.shell.Close()
}

func (z *zmodemConn) pump() {
	buf := make([]byte, 32*1024)
	for {
		n, err := z.shell.Read(buf)
		if n > 0 {
			z.deliver(append([]byte(nil), buf[:n]...))
		}
		if err != nil {
			z.mu.Lock()
			z.readErr = err
			if z.active != nil {
				signal(z.active.notify)
			}
			z.mu.Unlock()
			z.pw.CloseWithError(err)
			return
		}
	}
}

func (z *zmodemConn) deliver(chunk []byte) {
	z.mu.Lock()
	for !z.closed && z.active != nil && z.active.queued > maxZmodemQueue {
		z.space.Wait()
	}
	if z.closed {
		z.mu.Unlock()
		return
	}
	if s := z.active; s != nil {
		s.queue = append(s.queue, chunk)
		s.queued += len(chunk)
		signal(s.notify)
		z.mu.Unlock()
		return
	}
	kind, show, prefix := z.det.Scan(chunk)
	if kind == 0 {
		z.mu.Unlock()
		z.writeTerminal(chunk)
		return
	}
	s := &zmodemSession{kind: kind, prefix: prefix, started: time.Now(), notify: make(chan struct{}, 1)}
	z.active = s
	z.mu.Unlock()
	if show > 0 {
		z.writeTerminal(chunk[:show])
	}
	z.onRequest(s)
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// stream 返回会话的两端：从队列里取对端数据，直接写 shell。
func (z *zmodemConn) stream(s *zmodemSession) zmodem.Stream {
	return zmodem.Stream{
		Send: z.shell,
		Recv: func(ctx context.Context) ([]byte, error) {
			for {
				if err := ctx.Err(); err != nil {
					return nil, err // 先看 ctx：已取消的会话不再拿走数据，留给终端
				}
				z.mu.Lock()
				if len(s.queue) > 0 {
					chunk := s.queue[0]
					s.queue = s.queue[1:]
					s.queued -= len(chunk)
					z.space.Broadcast()
					z.mu.Unlock()
					return chunk, nil
				}
				err := z.readErr
				z.mu.Unlock()
				if err != nil {
					return nil, err
				}
				select {
				case <-s.notify:
				case <-ctx.Done():
				}
			}
		},
	}
}

// transferring 报告是否有 rz/sz 会话在进行。
func (z *zmodemConn) transferring() bool {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.active != nil
}

// setCancel 记下取消函数，键盘上的 Ctrl+C 会调用它。
func (z *zmodemConn) setCancel(s *zmodemSession, cancel context.CancelFunc) {
	z.mu.Lock()
	s.cancel = cancel
	z.mu.Unlock()
}

func (z *zmodemConn) writeTerminal(b []byte) {
	z.wmu.Lock()
	defer z.wmu.Unlock()
	z.emit(b)
}

// emit 把字节交给终端显示，并通知会话日志。调用方必须正拿着 wmu。
func (z *zmodemConn) emit(b []byte) {
	if len(b) == 0 {
		return
	}
	z.pw.Write(b)
	if z.onOutput != nil {
		z.onOutput(b)
	}
}

// finish 结束会话，把会话多读到的数据和还没交给会话的数据按顺序还给终端。
func (z *zmodemConn) finish(s *zmodemSession, leftover []byte) {
	// 严格遵守 wmu -> mu 锁顺序，避免持 mu 阻塞等 wmu 时与终端查询应答（Write 需要 mu）形成三方死锁。
	z.wmu.Lock()
	defer z.wmu.Unlock()
	z.mu.Lock()
	if z.active != s {
		z.mu.Unlock()
		return
	}
	rest := s.queue
	s.queue = nil
	z.active = nil
	z.det.Reset()
	z.space.Broadcast()
	z.mu.Unlock()
	if len(leftover) > 0 {
		z.emit(leftover)
	}
	for _, chunk := range rest {
		z.emit(chunk)
	}
}

// finishAbandoned 在会话以失败/取消告终（已向对端发过取消序列）时结束会话：先把对端
// 剩余输出读到安静为止再 finish，让这期间的键盘输入仍走会话（不发给 shell 被对端吞掉），
// 等对端真退出后才恢复键盘。读到的输出拼在 leftover 之后一并交还终端，保持顺序。
func (z *zmodemConn) finishAbandoned(s *zmodemSession, leftover []byte) {
	go func() {
		z.finish(s, append(leftover, z.drainUntilQuiet(s)...))
	}()
}

// drainUntilQuiet 消费会话队列直到对端安静（quiet 窗口内无新数据）、shell 出错或超过
// 总上限，返回读到的全部数据。
func (z *zmodemConn) drainUntilQuiet(s *zmodemSession) []byte {
	stream := z.stream(s)
	deadline := time.Now().Add(cancelDrainMax)
	var drained []byte
	for {
		remain := time.Until(deadline)
		if remain <= 0 {
			break
		}
		quiet := cancelDrainQuiet
		if remain < quiet {
			quiet = remain
		}
		ctx, cancel := context.WithTimeout(context.Background(), quiet)
		chunk, err := stream.Recv(ctx)
		cancel()
		if err != nil {
			break
		}
		drained = append(drained, chunk...)
	}
	return drained
}

// zmodemTransfer 是窗格上正在进行的 rz/sz，供界面显示进度。进度字段在传输 goroutine 里写、
// 界面上读，用原子操作。
type zmodemTransfer struct {
	kind       zmodem.Kind
	name       atomic.Pointer[string]
	done       atomic.Int64
	total      atomic.Int64
	filesDone  atomic.Int64
	filesTotal atomic.Int64
	speed      atomic.Int64
	speedMu    sync.Mutex
	lastBytes  int64
	lastTime   time.Time
	cancel     context.CancelFunc
	app        *app
	pane       *pane
	lastWake   atomic.Int64
}

func (tr *zmodemTransfer) progress(info zmodem.FileInfo, done int64) {
	now := time.Now()
	tr.speedMu.Lock()
	if cur := tr.name.Load(); cur == nil || *cur != info.Name {
		name := info.Name
		tr.name.Store(&name)
		tr.total.Store(info.Size)
		tr.filesDone.Add(1)
		tr.lastBytes = done
		tr.lastTime = now
		tr.speed.Store(0)
	} else if elapsed := now.Sub(tr.lastTime); elapsed >= 500*time.Millisecond {
		if delta := done - tr.lastBytes; delta >= 0 {
			tr.speed.Store(int64(float64(delta) / elapsed.Seconds()))
		}
		tr.lastBytes = done
		tr.lastTime = now
	}
	tr.speedMu.Unlock()
	tr.done.Store(done)
	if tr.app != nil {
		tr.app.wakeUI(&tr.lastWake, 100*time.Millisecond, func() {
			if tr.pane != nil && tr.pane.zmodemRev != nil {
				tr.pane.zmodemRev.Update(func(n int) int { return n + 1 })
			}
		})
	}
}

// errZmodemDeclined 表示用户在选择框里取消了。
var errZmodemDeclined = errors.New("没有选择")

// startZmodem 在主线程上处理一次 rz/sz 请求。
func (a *app) startZmodem(t *tab, p *pane, z *zmodemConn, s *zmodemSession) {
	if !a.vaultOpen() || !slices.Contains(a.tabs, t) || p.zconn != z {
		// 不在主线程同步调用 finish：避免与终端管道写端阻塞互相等待。
		go z.finish(s, nil)
		return
	}
	if s.kind == zmodem.Upload {
		a.startZmodemUpload(t, p, z, s)
	} else {
		a.startZmodemDownload(t, p, z, s)
	}
}

func (a *app) startZmodemUpload(t *tab, p *pane, z *zmodemConn, s *zmodemSession) {
	abandon := func() {
		go func() {
			zmodem.Cancel(z.shell)
			z.finishAbandoned(s, nil)
		}()
	}
	if a.isPaneReadOnly(p) {
		a.notifyReadOnlyBlocked(p)
		abandon()
		return
	}
	paths, err := a.chooseUploadFiles()
	if !a.vaultOpen() || !slices.Contains(a.tabs, t) || p.zconn != z {
		go z.finish(s, nil)
		return
	}
	if a.isPaneReadOnly(p) {
		a.notifyReadOnlyBlocked(p)
		abandon()
		return
	}
	if err == nil && len(paths) == 0 {
		err = errZmodemDeclined
	}
	if time.Since(s.started) > zmodemUploadPatience {
		// rz 多半已经退出：不写任何东西，否则 ZMODEM 数据会被当成命令交给 shell。
		go z.finish(s, nil)
		a.toast(ui.Toast{Title: locales.ZmRzNotWaiting(), Description: locales.ZmRzWaitHint(), Type: "error"})
		return
	}
	var files []zmodem.File
	var folders []string
	for _, path := range paths {
		info, statErr := os.Stat(path)
		if statErr != nil {
			err = statErr
			break
		}
		if info.IsDir() {
			folders = append(folders, info.Name())
			continue
		}
		path := path
		files = append(files, zmodem.File{
			FileInfo: zmodem.FileInfo{Name: info.Name(), Size: info.Size(), ModTime: info.ModTime(), Mode: info.Mode()},
			Open:     func() (io.ReadSeekCloser, error) { return os.Open(path) },
		})
	}
	if len(folders) > 0 {
		a.toast(ui.Toast{Title: locales.ZmRzNoFolders(), Description: locales.ZmSkippedNames(strings.Join(folders, locales.FileListSeparator())), Type: "error"})
	}
	if err != nil || len(files) == 0 {
		// 告诉 rz 不传了，让它退出，回到命令提示符。等它真退出再交还键盘，
		// 否则用户紧接着的按键会被还在退出的 rz 吃掉。
		abandon()
		if err != nil && !errors.Is(err, errZmodemDeclined) {
			a.toast(ui.Toast{Title: locales.FileCannotUpload(), Description: err.Error(), Type: "error"})
		}
		return
	}

	ctx, cancel := context.WithCancel(a.vaultContext())
	tr := &zmodemTransfer{kind: zmodem.Upload, cancel: cancel, app: a, pane: p}
	tr.filesTotal.Store(int64(len(files)))
	p.setZmodem(tr)
	z.setCancel(s, cancel)
	var skipped []string
	var skippedMu sync.Mutex
	sender := &zmodem.Sender{
		Progress: tr.progress,
		Skipped: func(f zmodem.FileInfo) {
			skippedMu.Lock()
			skipped = append(skipped, f.Name)
			skippedMu.Unlock()
		},
	}
	go func() {
		leftover, err := sender.Run(ctx, z.stream(s), s.prefix, files)
		cancel()
		if err != nil {
			z.finishAbandoned(s, leftover)
		} else {
			z.finish(s, leftover)
		}
		a.post(func() {
			if p.zmodem == tr {
				p.setZmodem(nil)
			}
			if !slices.Contains(a.tabs, t) {
				return // 标签已经关了，连接随之断开，不用再提示结果
			}
			skippedMu.Lock()
			defer skippedMu.Unlock()
			a.zmodemFinished(zmodem.Upload, len(files)-len(skipped), skipped, "", err)
		})
	}()
}

func (a *app) startZmodemDownload(t *tab, p *pane, z *zmodemConn, s *zmodemSession) {
	ctx, cancel := context.WithCancel(a.vaultContext())
	tr := &zmodemTransfer{kind: zmodem.Download, cancel: cancel, app: a, pane: p}
	p.setZmodem(tr)
	z.setCancel(s, cancel)
	var (
		dir   string
		saved []string
	)
	receiver := &zmodem.Receiver{
		Progress: tr.progress,
		Accept: func(info zmodem.FileInfo) (zmodem.Sink, error) {
			if dir == "" {
				// 第一个文件到了才问保存位置：sz 在发出文件信息后会等我们，而开始前只等 30 秒。
				asked := time.Now()
				chosen, err := a.askOnMain(ctx, a.chooseFolder)
				if err != nil {
					return nil, err
				}
				if time.Since(asked) > zmodemDownloadPatience {
					return nil, zmodem.ErrAbandon
				}
				if chosen == "" {
					return nil, errZmodemDeclined
				}
				dir = chosen
			}
			tr.progress(info, 0)
			return newLocalSink(dir, info, func(path string) { saved = append(saved, path) })
		},
	}
	go func() {
		leftover, err := receiver.Run(ctx, z.stream(s), s.prefix)
		cancel()
		if err != nil {
			z.finishAbandoned(s, leftover)
		} else {
			z.finish(s, leftover)
		}
		a.post(func() {
			if p.zmodem == tr {
				p.setZmodem(nil)
			}
			if !slices.Contains(a.tabs, t) {
				return // 标签已经关了，连接随之断开，不用再提示结果
			}
			a.zmodemFinished(zmodem.Download, len(saved), nil, dir, err)
			targetLocal := a.localLoadingDir
			if targetLocal == "" {
				targetLocal = a.localDir
			}
			if len(saved) > 0 && targetLocal != "" && dir != "" && filepath.Clean(dir) == filepath.Clean(targetLocal) {
				a.refreshLocalDir()
			}
		})
	}()
}

// askOnMain 在主线程上调用 choose（系统对话框只能在主线程打开），等它返回。
func (a *app) askOnMain(ctx context.Context, choose func() (string, error)) (string, error) {
	type result struct {
		path string
		err  error
	}
	ch := make(chan result, 1)
	if !a.post(func() {
		path, err := choose()
		ch <- result{path, err}
	}) {
		return "", zmodem.ErrCancelled
	}
	select {
	case r := <-ch:
		return r.path, r.err
	case <-ctx.Done():
		return "", zmodem.ErrCancelled
	}
}

// zmodemFinished 告诉用户传输的结果。
func (a *app) zmodemFinished(kind zmodem.Kind, count int, skipped []string, dir string, err error) {
	switch {
	case err == nil:
		if count > 0 {
			desc := ""
			if dir != "" {
				desc = locales.ZmSavedIn(shortPath(dir))
			}
			title := locales.ZmUploadedCount(count)
			if kind == zmodem.Download {
				title = locales.ZmReceivedCount(count)
			}
			a.toast(ui.Toast{Title: title, Description: desc})
		}
		if len(skipped) > 0 {
			a.toast(ui.Toast{
				Title:       locales.ZmSkippedExistingTitle(),
				Description: locales.ZmSkippedExistingHint(strings.Join(skipped, locales.FileListSeparator())),
				Type:        "error",
			})
		}
	case errors.Is(err, errZmodemDeclined):
		// 用户在选择框里取消了，不用提示
	case errors.Is(err, zmodem.ErrAbandon):
		a.toast(ui.Toast{Title: locales.ZmSzNotWaiting(), Description: locales.ZmSzWaitHint(), Type: "error"})
	case errors.Is(err, zmodem.ErrCommandRefused):
		a.toast(ui.Toast{Title: locales.ZmCommandRefused(), Description: locales.ZmCommandRefusedHint(), Type: "error"})
	case errors.Is(err, zmodem.ErrCancelled):
		title := locales.ZmUploadCancelled()
		if kind == zmodem.Download {
			title = locales.ZmReceiveCancelled()
		}
		a.toast(ui.Toast{Title: title})
	case errors.Is(err, zmodem.ErrTimeout):
		title := locales.ZmUploadFailed()
		if kind == zmodem.Download {
			title = locales.ZmReceiveFailed()
		}
		a.toast(ui.Toast{Title: title, Description: locales.ZmTimeout(), Type: "error"})
	default:
		title := locales.ZmUploadFailed()
		if kind == zmodem.Download {
			title = locales.ZmReceiveFailed()
		}
		a.toast(ui.Toast{Title: title, Description: err.Error(), Type: "error"})
	}
}

// localSink 把收到的文件先写进同目录的临时文件，收完再改成正式名字；同名文件不覆盖，自动编号。
type localSink struct {
	f       *os.File
	dir     string
	name    string
	modTime time.Time
	onSaved func(path string)
}

func newLocalSink(dir string, info zmodem.FileInfo, onSaved func(string)) (zmodem.Sink, error) {
	f, err := os.CreateTemp(dir, "."+info.Name+".*.part")
	if err != nil {
		return nil, err
	}
	return &localSink{f: f, dir: dir, name: info.Name, modTime: info.ModTime, onSaved: onSaved}, nil
}

func (s *localSink) Write(p []byte) (int, error) { return s.f.Write(p) }

func (s *localSink) Commit() error {
	tmp := s.f.Name()
	if err := s.f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	defer os.Remove(tmp)
	if !s.modTime.IsZero() {
		os.Chtimes(tmp, s.modTime, s.modTime)
	}
	// 用硬链接放到正式名字：目标已存在时失败而不是覆盖，换下一个编号再试。
	ext := filepath.Ext(s.name)
	base := strings.TrimSuffix(s.name, ext)
	for i := 0; i < 1000; i++ {
		name := s.name
		if i > 0 {
			name = fmt.Sprintf("%s (%d)%s", base, i, ext)
		}
		final := filepath.Join(s.dir, name)
		err := os.Link(tmp, final)
		if err == nil {
			s.onSaved(final)
			return nil
		}
		if !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	return fmt.Errorf("%s", locales.ZmTooManyNames(s.dir))
}

func (s *localSink) Abort() {
	s.f.Close()
	os.Remove(s.f.Name())
}

// zmodemBar 是窗格里 rz/sz 传输的进度条：传的是哪个文件、传了多少，可以取消。
// 传输期间终端不接受键盘输入，这一行也说明了原因和 Ctrl+C 取消。
func (a *app) zmodemBar(p *pane) {
	ui.DynamicOn(p.zmodemSeq.Get, func(seq int) {
		tr := p.zmodem
		if seq <= 0 || tr == nil {
			return
		}
		verb, icon := locales.ZmUploading(), "arrow-up"
		if tr.kind == zmodem.Download {
			verb, icon = locales.ZmReceiving(), "arrow-down"
		}
		readName := func() string {
			_ = p.zmodemRev.Get()
			if n := tr.name.Load(); n != nil {
				return *n
			}
			return ""
		}
		displayName := func() string {
			if n := readName(); n != "" {
				return n
			}
			if tr.kind == zmodem.Download {
				return locales.ZmodemWaitingReceive()
			}
			return locales.ZmodemWaitingPeer()
		}
		hasFiles := func() bool {
			_ = p.zmodemRev.Get()
			filesDone, filesTotal := tr.filesDone.Load(), tr.filesTotal.Load()
			return filesDone > 0 && (filesTotal > 1 || (filesTotal == 0 && filesDone > 1))
		}
		filesLabel := func() string {
			_ = p.zmodemRev.Get()
			filesDone, filesTotal := tr.filesDone.Load(), tr.filesTotal.Load()
			if filesTotal > 1 {
				return fmt.Sprintf("(%d/%d)", filesDone, filesTotal)
			}
			return fmt.Sprintf("(#%d)", filesDone)
		}
		hasTotal := func() bool {
			_ = p.zmodemRev.Get()
			return tr.total.Load() > 0
		}
		progressText := func() string {
			_ = p.zmodemRev.Get()
			done, total := tr.done.Load(), tr.total.Load()
			text := fmt.Sprintf("%s / %s", formatSize(done), formatSize(total))
			if sp := tr.speed.Load(); sp > 0 {
				text += " · " + formatSize(sp) + "/s"
			}
			return text
		}
		barWidth := func() style.Length {
			_ = p.zmodemRev.Get()
			done, total := tr.done.Load(), tr.total.Load()
			var frac float32
			if total > 0 {
				frac = min(float32(done)/float32(total), 1)
			}
			return style.Percent(frac * 100)
		}

		ui.Column().Key("zmodemBar").Style(
			style.NoShrink(true),
			style.BorderColor(design.ColorHairline),
			style.Background(design.ColorHover),
			style.BorderWidth(0, 0, 1, 0),
		).Children(func() {
			ui.Row().Style(style.Height(32), style.Padding(0, 12), style.Gap(8), style.Align(style.Center), style.FontSize(design.TextSmall)).Children(func() {
				ui.Icon(design.Icon(icon)).Style(style.FontSize(13), style.TextColor(style.Palette.Accent))
				ui.Text(verb).Style(style.NoWrap(true), style.NoShrink(true))
				ui.Text(displayName).Tooltip(readName).Style(
					style.FontWeight(600), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0), style.Shrink(1),
					style.TextColor(func() style.Color {
						if readName() == "" {
							return style.Palette.TextMuted
						}
						return style.Palette.Text
					}),
				)
				ui.Show(hasFiles, func() {
					ui.Text(filesLabel).Style(style.TextColor(design.ColorTextFaint), style.FontFeatures("tnum"), style.NoWrap(true), style.NoShrink(true))
				})
				ui.Box().Style(style.Grow(1))
				ui.Show(hasTotal, func() {
					ui.Text(progressText).Style(style.TextColor(design.ColorTextFaint), style.FontFeatures("tnum"), style.NoWrap(true), style.NoShrink(true))
				})
				ui.Text(locales.ZmCancelHint()).Style(style.TextColor(design.ColorTextFaint), style.FontSize(design.TextSmall-1), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0), style.Shrink(1))
				ui.ButtonBase().Key("cancelZmodem").Label(locales.ZmCancelTransfer()).Style(style.NoShrink(true)).Tooltip(locales.ZmCancelHint()).Children(func() {
					ui.Text(locales.Cancel()).Style(style.TextColor(style.Palette.Accent), style.FontWeight(600), style.NoWrap(true))
				}).OnClick(tr.cancel)
			})
			ui.Box().Style(style.Height(2)).Children(func() {
				ui.Box().Style(style.Height(style.Fill), style.Width(barWidth), style.Background(style.Palette.Accent))
			})
		})
	})
}
