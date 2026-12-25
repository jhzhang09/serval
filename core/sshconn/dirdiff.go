package sshconn

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// DiffStatus 表示双栏目录对比中某一条目的差异状态。
type DiffStatus uint8

const (
	DiffSame DiffStatus = iota
	DiffOnlyLeft
	DiffOnlyRight
	DiffDifferent
	DiffTypeMismatch
)

// DiffItem 描述参与目录对比的单侧条目（仅顶层文件名与元数据）。
type DiffItem struct {
	Name    string
	IsDir   bool
	Size    int64
	ModTime time.Time
}

// DirDiffEntry 是两侧目录按文件名对齐后的对比结果。
type DirDiffEntry struct {
	Name   string
	Status DiffStatus
	Left   *DiffItem
	Right  *DiffItem
}

const dirDiffModTolerance = 2 * time.Second

// CompareDirs 按名称对齐左右两侧目录条目并标记差异。
// 双方均为普通文件时，大小不同或非零修改时间相差超过 2 秒视为 DiffDifferent；
// 一侧是目录、另一侧是文件视为 DiffTypeMismatch。
func CompareDirs(left, right []DiffItem) []DirDiffEntry {
	rightMap := make(map[string]DiffItem, len(right))
	for _, r := range right {
		rightMap[r.Name] = r
	}
	seen := make(map[string]bool, len(left))
	out := make([]DirDiffEntry, 0, len(left)+len(right))

	for i := range left {
		l := left[i]
		seen[l.Name] = true
		r, ok := rightMap[l.Name]
		if !ok {
			lc := l
			out = append(out, DirDiffEntry{Name: l.Name, Status: DiffOnlyLeft, Left: &lc})
			continue
		}
		lc, rc := l, r
		var status DiffStatus
		switch {
		case l.IsDir != r.IsDir:
			status = DiffTypeMismatch
		case l.IsDir && r.IsDir:
			status = DiffSame
		case l.Size != r.Size:
			status = DiffDifferent
		case !l.ModTime.IsZero() && !r.ModTime.IsZero() && absDuration(l.ModTime.Sub(r.ModTime)) > dirDiffModTolerance:
			status = DiffDifferent
		default:
			status = DiffSame
		}
		out = append(out, DirDiffEntry{Name: l.Name, Status: status, Left: &lc, Right: &rc})
	}
	for i := range right {
		r := right[i]
		if seen[r.Name] {
			continue
		}
		rc := r
		out = append(out, DirDiffEntry{Name: r.Name, Status: DiffOnlyRight, Right: &rc})
	}

	slices.SortFunc(out, func(a, b DirDiffEntry) int {
		aDir := (a.Left != nil && a.Left.IsDir) || (a.Right != nil && a.Right.IsDir)
		bDir := (b.Left != nil && b.Left.IsDir) || (b.Right != nil && b.Right.IsDir)
		if aDir != bDir {
			if aDir {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return out
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
