package sshconn

import (
	"errors"
	"fmt"
	"strings"
)

// ArchiveFormat 表示远程打包/解压支持的归档格式。
type ArchiveFormat string

const (
	ArchiveTarGz ArchiveFormat = "tar.gz"
	ArchiveZip   ArchiveFormat = "zip"
)

var (
	ErrInvalidArchiveName = errors.New("sshconn: 无效的归档或文件名")
	ErrUnsupportedArchive = errors.New("sshconn: 不支持的归档格式")
)

// ShellQuote 以 POSIX 单引号安全转义参数，防止远程命令注入。
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func validateBaseName(name string) error {
	if name == "" || name == "." || name == ".." {
		return ErrInvalidArchiveName
	}
	// 同时拒绝反斜杠，避免 Windows 路径穿越及 fish 登录 Shell 下 \' 逃逸单引号。
	if strings.ContainsAny(name, "/\\\x00\r\n") {
		return ErrInvalidArchiveName
	}
	return nil
}

// IsSupportedArchive 判断文件名是否为支持的远程一键解压格式。
func IsSupportedArchive(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	return strings.HasSuffix(low, ".tar.gz") ||
		strings.HasSuffix(low, ".tgz") ||
		strings.HasSuffix(low, ".tar.bz2") ||
		strings.HasSuffix(low, ".tar.xz") ||
		strings.HasSuffix(low, ".tar") ||
		strings.HasSuffix(low, ".zip")
}

// BuildPackCommand 构造在 dir 内将 names 打包到 archivePath 的安全 shell 命令。
// 所有输入均严格校验基名并使用 -- 终止选项解析，避免参数注入。
func BuildPackCommand(dir string, names []string, archivePath string, format ArchiveFormat) (string, error) {
	if strings.TrimSpace(dir) == "" || strings.ContainsAny(dir, "\\\x00\r\n") {
		return "", ErrInvalidArchiveName
	}
	if strings.TrimSpace(archivePath) == "" || strings.ContainsAny(archivePath, "\\\x00\r\n") {
		return "", ErrInvalidArchiveName
	}
	if len(names) == 0 {
		return "", ErrInvalidArchiveName
	}
	quotedNames := make([]string, 0, len(names))
	for _, n := range names {
		if err := validateBaseName(n); err != nil {
			return "", fmt.Errorf("%w: %s", err, n)
		}
		quotedNames = append(quotedNames, ShellQuote(n))
	}
	args := strings.Join(quotedNames, " ")
	switch format {
	case ArchiveTarGz:
		tarArc := archivePath
		if !strings.HasPrefix(tarArc, "/") && !strings.HasPrefix(tarArc, "./") {
			tarArc = "./" + tarArc
		}
		return fmt.Sprintf("cd %s && tar -czf %s -- %s", ShellQuote(dir), ShellQuote(tarArc), args), nil
	case ArchiveZip:
		return fmt.Sprintf("cd %s && zip -r %s -- %s", ShellQuote(dir), ShellQuote(archivePath), args), nil
	default:
		return "", ErrUnsupportedArchive
	}
}

// BuildExtractCommand 构造带路径穿越检查的安全解压命令。
// 在真正解压前先扫描归档条目，拒绝包含绝对路径 "/" 或 ".." 的恶意压缩包。
func BuildExtractCommand(dir, archiveName string) (string, error) {
	if strings.TrimSpace(dir) == "" || strings.ContainsAny(dir, "\\\x00\r\n") {
		return "", ErrInvalidArchiveName
	}
	if err := validateBaseName(archiveName); err != nil {
		return "", err
	}
	low := strings.ToLower(archiveName)
	qDir := ShellQuote(dir)
	qArc := ShellQuote(archiveName)
	qTarArc := ShellQuote("./" + archiveName)
	switch {
	case strings.HasSuffix(low, ".tar.gz"), strings.HasSuffix(low, ".tgz"):
		return tarSafeExtractCmd(qDir, qTarArc, "-tzf", "-xzf"), nil
	case strings.HasSuffix(low, ".tar.bz2"):
		return tarSafeExtractCmd(qDir, qTarArc, "-tjf", "-xjf"), nil
	case strings.HasSuffix(low, ".tar.xz"):
		return tarSafeExtractCmd(qDir, qTarArc, "-tJf", "-xJf"), nil
	case strings.HasSuffix(low, ".tar"):
		return tarSafeExtractCmd(qDir, qTarArc, "-tf", "-xf"), nil
	case strings.HasSuffix(low, ".zip"):
		return fmt.Sprintf(
			"cd %s && if unzip -Z1 -- %s | grep -qE '(^/|(^|/)\\.\\.(/|$))' || unzip -Z -- %s | grep -qE '^l'; then echo 'unsafe archive path' >&2; exit 2; fi && unzip -o -- %s",
			qDir, qArc, qArc, qArc,
		), nil
	default:
		return "", ErrUnsupportedArchive
	}
}

func tarSafeExtractCmd(qDir, qArc, listFlag, extractFlag string) string {
	verboseFlag := strings.Replace(listFlag, "-t", "-tv", 1)
	return fmt.Sprintf(
		"cd %s && if tar %s %s | grep -qE '(^/|(^|/)\\.\\.(/|$))' || tar %s %s | grep -qE '^[lh].*( -> | link to )(.*/|/|.*\\.\\.(/|$))'; then echo 'unsafe archive path' >&2; exit 2; fi && tar %s %s",
		qDir, listFlag, qArc, verboseFlag, qArc, extractFlag, qArc,
	)
}
