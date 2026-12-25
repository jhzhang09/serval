package sshconn

import (
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"time"

	"github.com/pkg/sftp"
)

// FileDetail 保存远程文件或目录的详细属性（含符号链接目标与数值 UID/GID）。
type FileDetail struct {
	Path          string
	Mode          fs.FileMode
	Size          int64
	ModTime       time.Time
	IsDir         bool
	IsSymlink     bool
	LinkTarget    string
	TargetIsDir   bool
	TargetMissing bool
	UID           uint32
	GID           uint32
	HasOwnerID    bool
}

// DetailedStat 通过 Lstat 查询文件属性；若是符号链接则补查 ReadLink 与目标类型。
func (f *Files) DetailedStat(remotePath string) (FileDetail, error) {
	info, err := f.client.Lstat(remotePath)
	if err != nil {
		return FileDetail{}, fmt.Errorf("获取文件属性失败: %w", err)
	}
	d := FileDetail{
		Path:      remotePath,
		Mode:      info.Mode(),
		Size:      info.Size(),
		ModTime:   info.ModTime(),
		IsDir:     info.IsDir(),
		IsSymlink: info.Mode()&fs.ModeSymlink != 0,
	}
	if st, ok := info.Sys().(*sftp.FileStat); ok && st != nil {
		d.UID = st.UID
		d.GID = st.GID
		d.HasOwnerID = true
	}
	if d.IsSymlink {
		if target, err := f.client.ReadLink(remotePath); err == nil {
			d.LinkTarget = target
		}
		if tInfo, err := f.client.Stat(remotePath); err == nil {
			d.TargetIsDir = tInfo.IsDir()
			d.IsDir = tInfo.IsDir()
			if !tInfo.IsDir() {
				d.Size = tInfo.Size()
			}
		} else {
			d.TargetMissing = true
		}
	}
	return d, nil
}

// FormatOctalMode 返回四位八进制权限字符串（如 0755 或 0644）。
func FormatOctalMode(mode fs.FileMode) string {
	return fmt.Sprintf("%04o", mode.Perm())
}

// ParseDuOutput 解析 `du -sh -- <path>` 输出中的首列大小文字。
func ParseDuOutput(raw string) string {
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 1 && fields[0] != "" {
			return fields[0]
		}
	}
	return ""
}

// ParseStatOwnerOutput 解析 `stat -c '%U:%G'`（或 BSD `stat -f '%Su:%Sg'`）输出的属主属组。
func ParseStatOwnerOutput(raw string) (owner, group string, ok bool) {
	line := strings.TrimSpace(raw)
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	u, g, found := strings.Cut(line, ":")
	if !found || strings.TrimSpace(u) == "" {
		return "", "", false
	}
	return strings.TrimSpace(u), strings.TrimSpace(g), true
}

// ParseUIDGID 解析 `uid:gid` 辅助格式。
func ParseUIDGID(uid, gid uint32) string {
	return strconv.FormatUint(uint64(uid), 10) + ":" + strconv.FormatUint(uint64(gid), 10)
}
