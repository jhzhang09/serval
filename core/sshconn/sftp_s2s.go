package sshconn

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

// CopyFileTo 在两台远程 SFTP 会话之间直接流式传输单个普通文件（零本地磁盘落盘），
// 并支持优雅暂停（pauseCtx）与断点续传。
func (f *Files) CopyFileTo(
	ctx, pauseCtx context.Context,
	dst *Files,
	srcPath, dstPath string,
	resume *TransferCheckpoint,
	progress func(transferred, total int64),
) (TransferCheckpoint, error) {
	if f == nil || f.client == nil || dst == nil || dst.client == nil {
		return TransferCheckpoint{}, errors.New("SFTP 连接未就绪")
	}
	if f == dst && path.Clean(srcPath) == path.Clean(dstPath) {
		return TransferCheckpoint{}, errors.New("不能将文件复制到自身")
	}
	if cerr := checkTransferCtx(ctx, pauseCtx); cerr != nil {
		if errors.Is(cerr, ErrPaused) && resume != nil {
			return *resume, ErrPaused
		}
		if resume != nil {
			dst.CleanupPart(resume.PartPath)
		}
		return TransferCheckpoint{}, cerr
	}

	src, err := f.client.Open(srcPath)
	if err != nil {
		return TransferCheckpoint{}, fmt.Errorf("打开源远程文件失败: %w", err)
	}
	defer src.Close()
	stat, err := src.Stat()
	if err != nil {
		return TransferCheckpoint{}, fmt.Errorf("获取源远程文件信息失败: %w", err)
	}
	if !stat.Mode().IsRegular() {
		return TransferCheckpoint{}, errors.New("只能直传普通文件")
	}

	// 若目标已存在同名文件则优先保留目标权限；新建文件继承源文件权限。
	var mode os.FileMode
	if _, lerr := dst.client.Lstat(dstPath); errors.Is(lerr, os.ErrNotExist) {
		mode = stat.Mode().Perm()
	}

	stopSrc := context.AfterFunc(ctx, func() {
		_ = src.Close()
	})
	defer stopSrc()

	_, cp, err := dst.uploadResumableFrom(ctx, pauseCtx, src, stat.Size(), stat.ModTime().Unix(), dstPath, mode, nil, resume, progress)
	return cp, err
}

// CopyTreeTo 在两台远程 SFTP 会话之间递归流式传输目录（零本地磁盘落盘）。
// 不跟随符号链接，也不传输设备、管道等特殊文件；同机禁止复制到自身或其子目录。
func (f *Files) CopyTreeTo(
	ctx context.Context,
	dst *Files,
	srcRoot, dstRoot string,
	progress func(doneFiles, totalFiles, doneBytes, totalBytes int64),
) (skipped int, err error) {
	if f == nil || f.client == nil || dst == nil || dst.client == nil {
		return 0, errors.New("SFTP 连接未就绪")
	}
	srcClean := path.Clean(srcRoot)
	dstClean := path.Clean(dstRoot)
	if f == dst && (dstClean == srcClean || strings.HasPrefix(dstClean, strings.TrimSuffix(srcClean, "/")+"/")) {
		return 0, errors.New("不能将目录复制到自身或其子目录")
	}
	if err = ctx.Err(); err != nil {
		return 0, err
	}
	dirs, treeFiles, skippedPaths, err := f.readTree(ctx, srcClean)
	if err != nil {
		return 0, err
	}
	if err = dst.MkdirAll(dstClean); err != nil {
		return len(skippedPaths), fmt.Errorf("创建目标目录失败: %w", err)
	}
	var totalBytes int64
	for _, tf := range treeFiles {
		totalBytes += tf.size
	}
	totalFiles := int64(len(treeFiles))
	if progress != nil {
		progress(0, totalFiles, 0, totalBytes)
	}
	for _, dir := range dirs {
		if err = ctx.Err(); err != nil {
			return len(skippedPaths), err
		}
		if err = dst.MkdirAll(path.Join(dstClean, dir)); err != nil {
			return len(skippedPaths), fmt.Errorf("创建目标目录失败: %w", err)
		}
	}
	var doneFiles, doneBytes int64
	for _, tf := range treeFiles {
		if err = ctx.Err(); err != nil {
			return len(skippedPaths), err
		}
		srcFile := path.Join(srcClean, tf.rel)
		dstFile := path.Join(dstClean, tf.rel)
		_, err = f.CopyFileTo(ctx, nil, dst, srcFile, dstFile, nil, func(transferred, _ int64) {
			if progress != nil {
				progress(doneFiles, totalFiles, doneBytes+transferred, totalBytes)
			}
		})
		if err != nil {
			if ctx.Err() != nil {
				return len(skippedPaths), ctx.Err()
			}
			return len(skippedPaths), fmt.Errorf("%s: %w", tf.rel, err)
		}
		doneBytes += tf.size
		doneFiles++
		if progress != nil {
			progress(doneFiles, totalFiles, doneBytes, totalBytes)
		}
	}
	return len(skippedPaths), nil
}

// 确保 io 包使用（resumableReader 需要 io.ReadSeeker）。
var _ io.ReadSeeker = (*os.File)(nil)
