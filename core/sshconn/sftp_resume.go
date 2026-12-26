package sshconn

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/pkg/sftp"
)

var errTransferSize = errors.New("传输字节数与源文件大小不一致，请检查源文件后重新传输")

// ErrPaused 表示传输被用户主动暂停，已落盘的临时文件与断点位置会被保留以便续传。
var ErrPaused = errors.New("传输已暂停")

// TransferCheckpoint 记录单文件传输的安全断点元数据，供暂停继续或失败续传使用。
type TransferCheckpoint struct {
	PartPath    string
	Offset      int64
	SourceSize  int64
	SourceMtime int64
}

type resumableReader struct {
	ctx         context.Context
	pauseCtx    context.Context
	r           io.Reader
	baseOffset  int64
	total       int64
	remaining   int64
	transferred int64
	progress    func(transferred, total int64)
	mu          sync.Mutex
	abandoned   bool
}

func (r *resumableReader) abandon() {
	r.mu.Lock()
	r.abandoned = true
	r.mu.Unlock()
}

func (r *resumableReader) Size() int64 {
	if r.remaining < 0 {
		return 0
	}
	return r.remaining
}

func (r *resumableReader) Read(b []byte) (int, error) {
	r.mu.Lock()
	abandoned := r.abandoned
	r.mu.Unlock()
	if abandoned {
		return 0, r.ctx.Err()
	}
	if err := checkTransferCtx(r.ctx, r.pauseCtx); err != nil {
		return 0, err
	}
	n, err := r.r.Read(b)
	r.mu.Lock()
	if r.abandoned {
		r.mu.Unlock()
		return 0, r.ctx.Err()
	}
	if n > 0 {
		r.transferred += int64(n)
		if r.progress != nil {
			r.progress(r.baseOffset+r.transferred, r.total)
		}
	}
	r.mu.Unlock()
	if err == nil {
		if cerr := checkTransferCtx(r.ctx, r.pauseCtx); cerr != nil {
			return n, cerr
		}
	}
	return n, err
}

type resumableWriter struct {
	ctx         context.Context
	pauseCtx    context.Context
	w           io.Writer
	baseOffset  int64
	total       int64
	transferred int64
	progress    func(transferred, total int64)
	mu          sync.Mutex
	abandoned   bool
}

func (w *resumableWriter) abandon() {
	w.mu.Lock()
	w.abandoned = true
	w.mu.Unlock()
}

func (w *resumableWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	abandoned := w.abandoned
	w.mu.Unlock()
	if abandoned {
		return 0, w.ctx.Err()
	}
	if err := checkTransferCtx(w.ctx, w.pauseCtx); err != nil {
		return 0, err
	}
	if w.total >= 0 && w.baseOffset+w.transferred+int64(len(b)) > w.total {
		return 0, errors.New("远程文件大小超过预期，已中止下载")
	}
	n, err := w.w.Write(b)
	w.mu.Lock()
	if w.abandoned {
		w.mu.Unlock()
		return 0, w.ctx.Err()
	}
	if n > 0 {
		w.transferred += int64(n)
		if w.progress != nil {
			w.progress(w.baseOffset+w.transferred, w.total)
		}
	}
	w.mu.Unlock()
	if err == nil {
		if cerr := checkTransferCtx(w.ctx, w.pauseCtx); cerr != nil {
			return n, cerr
		}
	}
	return n, err
}

func checkTransferCtx(ctx, pauseCtx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if pauseCtx != nil && pauseCtx.Err() != nil {
		return ErrPaused
	}
	return nil
}

func isSafeLocalPartPath(p string) bool {
	if p == "" {
		return false
	}
	base := filepath.Base(p)
	return strings.HasPrefix(base, ".") && strings.HasSuffix(base, ".part")
}

func isSafeRemotePartPath(p string) bool {
	if p == "" {
		return false
	}
	return strings.Contains(path.Base(p), ".serval-part-")
}

// CleanupPartLocal 安全删除本地断点续传产生的 .part 临时文件。
func CleanupPartLocal(partPath string) {
	if !isSafeLocalPartPath(partPath) {
		return
	}
	_ = os.Remove(partPath)
}

// CleanupPart 安全删除远端断点续传产生的 .serval-part-* 临时文件。
func (f *Files) CleanupPart(partPath string) {
	if f == nil || f.client == nil || !isSafeRemotePartPath(partPath) {
		return
	}
	_ = f.client.Remove(partPath)
}

// DownloadResumable 流式下载远程文件并支持优雅暂停（pauseCtx）与断点续传。
// ctx 取消视为彻底终止并删除 .part 临时文件；pauseCtx 取消返回 ErrPaused 并保留断点。
func (f *Files) DownloadResumable(
	ctx, pauseCtx context.Context,
	remotePath, localPath string,
	guardLocal bool,
	resume *TransferCheckpoint,
	progress func(transferred, total int64),
) (TransferCheckpoint, error) {
	if err := checkTransferCtx(ctx, pauseCtx); err != nil {
		if errors.Is(err, ErrPaused) && resume != nil {
			return *resume, ErrPaused
		}
		if resume != nil {
			CleanupPartLocal(resume.PartPath)
		}
		return TransferCheckpoint{}, err
	}

	src, err := f.client.Open(remotePath)
	if err != nil {
		return TransferCheckpoint{}, fmt.Errorf("打开远程文件失败: %w", err)
	}
	abandoned := false
	defer func() {
		if !abandoned {
			_ = src.Close()
		}
	}()

	stat, err := src.Stat()
	if err != nil {
		return TransferCheckpoint{}, fmt.Errorf("获取远程文件信息失败: %w", err)
	}
	srcSize := stat.Size()
	srcMtime := stat.ModTime().Unix()

	var tmp *os.File
	var partPath string
	var startOff int64

	if resume != nil && resume.PartPath != "" && isSafeLocalPartPath(resume.PartPath) &&
		filepath.Dir(resume.PartPath) == filepath.Dir(localPath) &&
		resume.SourceSize == srcSize && resume.SourceMtime == srcMtime && resume.Offset >= 0 && resume.Offset <= srcSize {
		if info, serr := os.Lstat(resume.PartPath); serr == nil && info.Mode().IsRegular() && info.Size() >= resume.Offset {
			if ftmp, oerr := os.OpenFile(resume.PartPath, os.O_RDWR, 0o644); oerr == nil {
				if finfo, ferr := ftmp.Stat(); ferr == nil && finfo.Mode().IsRegular() && os.SameFile(info, finfo) {
					if terr := ftmp.Truncate(resume.Offset); terr == nil {
						if _, seekDst := ftmp.Seek(resume.Offset, io.SeekStart); seekDst == nil {
							if _, seekSrc := src.Seek(resume.Offset, io.SeekStart); seekSrc == nil {
								tmp = ftmp
								partPath = resume.PartPath
								startOff = resume.Offset
							}
						}
					}
				}
				if tmp == nil {
					_ = ftmp.Close()
				}
			}
		}
	}
	if tmp == nil {
		if resume != nil && resume.PartPath != "" {
			CleanupPartLocal(resume.PartPath)
		}
		ftmp, cerr := os.CreateTemp(filepath.Dir(localPath), "."+filepath.Base(localPath)+".*.part")
		if cerr != nil {
			return TransferCheckpoint{}, fmt.Errorf("创建本地文件失败: %w", cerr)
		}
		tmp = ftmp
		partPath = ftmp.Name()
		startOff = 0
	}

	cp := TransferCheckpoint{
		PartPath:    partPath,
		Offset:      startOff,
		SourceSize:  srcSize,
		SourceMtime: srcMtime,
	}

	if progress != nil && startOff > 0 {
		progress(startOff, srcSize)
	}

	// 硬取消 ctx 不直接关闭 src（避免与 pkg/sftp 的 f.mu 互锁），而是宽限等待后标记放弃并在后台回收；
	// 暂停仍只通过 pauseCtx 让 pkg/sftp 优雅排空在途请求。
	rw := &resumableWriter{
		ctx:        ctx,
		pauseCtx:   pauseCtx,
		w:          tmp,
		baseOffset: startOff,
		total:      srcSize,
		progress:   progress,
	}
	var n int64
	var copyErr error
	n, copyErr, abandoned = runCancelableCopy(ctx, func() (int64, error) {
		return io.Copy(rw, src)
	}, rw.abandon, func() {
		_ = src.Close()
		_ = tmp.Close()
		CleanupPartLocal(partPath)
	})
	if abandoned {
		return TransferCheckpoint{}, copyErr
	}
	if closeErr := tmp.Close(); copyErr == nil && closeErr != nil {
		copyErr = fmt.Errorf("写入本地文件失败: %w", closeErr)
	}

	if ctx.Err() != nil {
		CleanupPartLocal(partPath)
		return TransferCheckpoint{}, ctx.Err()
	}
	if copyErr != nil {
		if info, serr := os.Stat(partPath); serr == nil {
			cp.Offset = info.Size()
		}
		if errors.Is(copyErr, ErrPaused) || (pauseCtx != nil && pauseCtx.Err() != nil) {
			return cp, ErrPaused
		}
		if cp.Offset > 0 {
			return cp, fmt.Errorf("传输远程文件到本地文件失败: %w", copyErr)
		}
		CleanupPartLocal(partPath)
		return TransferCheckpoint{}, fmt.Errorf("传输远程文件到本地文件失败: %w", copyErr)
	}

	if startOff+n != srcSize {
		CleanupPartLocal(partPath)
		return TransferCheckpoint{}, errTransferSize
	}
	if guardLocal {
		if _, statErr := os.Lstat(localPath); statErr == nil {
			CleanupPartLocal(partPath)
			return TransferCheckpoint{}, ErrLocalExists
		}
	}
	if err = os.Rename(partPath, localPath); err != nil {
		CleanupPartLocal(partPath)
		return TransferCheckpoint{}, fmt.Errorf("保存本地文件失败: %w", err)
	}
	return TransferCheckpoint{SourceSize: srcSize, SourceMtime: srcMtime, Offset: srcSize}, nil
}

// UploadResumable 流式上传本地文件并支持优雅暂停（pauseCtx）与断点续传。
func (f *Files) UploadResumable(
	ctx, pauseCtx context.Context,
	localPath, remotePath string,
	owner *FileOwner,
	resume *TransferCheckpoint,
	progress func(transferred, total int64),
) (chownErr error, cp TransferCheckpoint, err error) {
	if cerr := checkTransferCtx(ctx, pauseCtx); cerr != nil {
		if errors.Is(cerr, ErrPaused) && resume != nil {
			return nil, *resume, ErrPaused
		}
		if resume != nil {
			f.CleanupPart(resume.PartPath)
		}
		return nil, TransferCheckpoint{}, cerr
	}
	src, err := os.Open(localPath)
	if err != nil {
		return nil, TransferCheckpoint{}, fmt.Errorf("打开本地文件失败: %w", err)
	}
	defer src.Close()
	stat, err := src.Stat()
	if err != nil {
		return nil, TransferCheckpoint{}, fmt.Errorf("获取本地文件信息失败: %w", err)
	}
	return f.uploadResumableFrom(ctx, pauseCtx, src, stat.Size(), stat.ModTime().Unix(), remotePath, 0, owner, resume, progress)
}

func (f *Files) uploadResumableFrom(
	ctx, pauseCtx context.Context,
	src io.ReadSeeker,
	srcSize, srcMtime int64,
	remotePath string,
	mode fs.FileMode,
	owner *FileOwner,
	resume *TransferCheckpoint,
	progress func(transferred, total int64),
) (chownErr error, cp TransferCheckpoint, err error) {
	chownErr, cp, _, err = f.uploadResumableFromOwned(ctx, pauseCtx, src, srcSize, srcMtime, remotePath, mode, owner, resume, progress, nil)
	return chownErr, cp, err
}

func (f *Files) uploadResumableFromOwned(
	ctx, pauseCtx context.Context,
	src io.ReadSeeker,
	srcSize, srcMtime int64,
	remotePath string,
	mode fs.FileMode,
	owner *FileOwner,
	resume *TransferCheckpoint,
	progress func(transferred, total int64),
	srcCloser io.Closer,
) (chownErr error, cp TransferCheckpoint, abandoned bool, err error) {
	var prevPerm fs.FileMode
	var hasPrevPerm bool
	var targetExists bool
	if existing, lstatErr := f.client.Lstat(remotePath); lstatErr == nil {
		targetExists = true
		if existing.Mode().IsRegular() {
			prevPerm = existing.Mode().Perm()
			hasPrevPerm = true
		}
	}

	var dst *sftp.File
	var partPath string
	var startOff int64

	if resume != nil && resume.PartPath != "" && isSafeRemotePartPath(resume.PartPath) &&
		path.Dir(resume.PartPath) == path.Dir(remotePath) &&
		resume.SourceSize == srcSize && resume.SourceMtime == srcMtime && resume.Offset >= 0 && resume.Offset <= srcSize {
		if info, serr := f.client.Lstat(resume.PartPath); serr == nil && info.Mode().IsRegular() && info.Size() >= resume.Offset {
			if fdst, oerr := f.client.OpenFile(resume.PartPath, os.O_RDWR); oerr == nil {
				if terr := fdst.Truncate(resume.Offset); terr == nil {
					if _, seekDst := fdst.Seek(resume.Offset, io.SeekStart); seekDst == nil {
						if _, seekSrc := src.Seek(resume.Offset, io.SeekStart); seekSrc == nil {
							dst = fdst
							partPath = resume.PartPath
							startOff = resume.Offset
						}
					}
				}
				if dst == nil {
					_ = fdst.Close()
				}
			}
		}
	}

	if dst == nil {
		if resume != nil && resume.PartPath != "" {
			f.CleanupPart(resume.PartPath)
		}
		partPath = remotePath + ".serval-part-" + randomHexSuffix()
		fdst, cerr := f.client.Create(partPath)
		if cerr != nil {
			return nil, TransferCheckpoint{}, false, fmt.Errorf("创建远程文件失败: %w", cerr)
		}
		dst = fdst
		startOff = 0
		if mode != 0 {
			if chErr := f.client.Chmod(partPath, mode.Perm()); chErr != nil {
				_ = dst.Close()
				f.CleanupPart(partPath)
				return nil, TransferCheckpoint{}, false, fmt.Errorf("设置文件权限失败: %w", chErr)
			}
		} else if hasPrevPerm {
			_ = f.client.Chmod(partPath, prevPerm)
		}
	}

	cp = TransferCheckpoint{
		PartPath:    partPath,
		Offset:      startOff,
		SourceSize:  srcSize,
		SourceMtime: srcMtime,
	}

	if progress != nil && startOff > 0 {
		progress(startOff, srcSize)
	}

	// 硬取消 ctx 不直接关闭 dst/src（避免与 pkg/sftp 的 f.mu 互锁），而是宽限等待后标记放弃并在后台回收；
	// 暂停仍通过 pauseCtx 让 ReadFrom 排空在途写请求并精确回退 f.offset。
	rr := &resumableReader{
		ctx:        ctx,
		pauseCtx:   pauseCtx,
		r:          src,
		baseOffset: startOff,
		total:      srcSize,
		remaining:  srcSize - startOff,
		progress:   progress,
	}
	n, copyErr, abandoned := runCancelableCopy(ctx, func() (int64, error) {
		return io.Copy(dst, rr)
	}, rr.abandon, func() {
		_ = dst.Close()
		if srcCloser != nil {
			_ = srcCloser.Close()
		}
		f.CleanupPart(partPath)
	})
	if abandoned {
		return nil, TransferCheckpoint{}, true, copyErr
	}

	if ctx.Err() != nil {
		_ = dst.Close()
		f.CleanupPart(partPath)
		return nil, TransferCheckpoint{}, false, ctx.Err()
	}

	if copyErr != nil {
		if safeOff, serr := dst.Seek(0, io.SeekCurrent); serr == nil && safeOff >= 0 {
			cp.Offset = safeOff
			_ = dst.Truncate(safeOff)
		}
		_ = dst.Close()
		if errors.Is(copyErr, ErrPaused) || (pauseCtx != nil && pauseCtx.Err() != nil) {
			return nil, cp, false, ErrPaused
		}
		if cp.Offset > 0 {
			return nil, cp, false, fmt.Errorf("传输本地文件到远程文件失败: %w", copyErr)
		}
		f.CleanupPart(partPath)
		return nil, TransferCheckpoint{}, false, fmt.Errorf("传输本地文件到远程文件失败: %w", copyErr)
	}

	if err = dst.Close(); err != nil {
		if cp.Offset > 0 {
			return nil, cp, false, fmt.Errorf("写入远程文件失败: %w", err)
		}
		f.CleanupPart(partPath)
		return nil, TransferCheckpoint{}, false, fmt.Errorf("写入远程文件失败: %w", err)
	}
	if startOff+n != srcSize {
		f.CleanupPart(partPath)
		return nil, TransferCheckpoint{}, false, errTransferSize
	}
	if owner != nil {
		chownErr = f.client.Chown(partPath, owner.UID, owner.GID)
	}
	if err = f.commitRemotePart(partPath, remotePath, targetExists); err != nil {
		f.CleanupPart(partPath)
		return chownErr, TransferCheckpoint{}, false, err
	}
	return chownErr, TransferCheckpoint{SourceSize: srcSize, SourceMtime: srcMtime, Offset: srcSize}, false, nil
}

func (f *Files) commitRemotePart(part, remotePath string, targetExists bool) error {
	if err := f.client.PosixRename(part, remotePath); err != nil {
		if !targetExists {
			if rerr := f.client.Rename(part, remotePath); rerr != nil {
				return fmt.Errorf("保存远程文件失败: %w", rerr)
			}
			return nil
		}
		bak := remotePath + ".serval-bak-" + randomHexSuffix()
		if berr := f.client.Rename(remotePath, bak); berr != nil {
			return fmt.Errorf("保存远程文件失败: %w", err)
		}
		if rerr := f.client.Rename(part, remotePath); rerr != nil {
			_ = f.client.Rename(bak, remotePath)
			return fmt.Errorf("保存远程文件失败: %w", rerr)
		}
		_ = f.client.Remove(bak)
	}
	return nil
}
