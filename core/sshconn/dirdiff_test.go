package sshconn

import (
	"testing"
	"time"
)

func TestCompareDirs(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	left := []DiffItem{
		{Name: "same.txt", Size: 10, ModTime: base},
		{Name: "tol.txt", Size: 10, ModTime: base.Add(1500 * time.Millisecond)},
		{Name: "diff-size.txt", Size: 10, ModTime: base},
		{Name: "diff-time.txt", Size: 10, ModTime: base},
		{Name: "only-left.txt", Size: 5, ModTime: base},
		{Name: "clash", IsDir: true},
		{Name: "dir-both", IsDir: true},
	}
	right := []DiffItem{
		{Name: "same.txt", Size: 10, ModTime: base},
		{Name: "tol.txt", Size: 10, ModTime: base},
		{Name: "diff-size.txt", Size: 20, ModTime: base},
		{Name: "diff-time.txt", Size: 10, ModTime: base.Add(5 * time.Second)},
		{Name: "only-right.txt", Size: 8, ModTime: base},
		{Name: "clash", IsDir: false, Size: 12},
		{Name: "dir-both", IsDir: true},
	}
	res := CompareDirs(left, right)
	got := map[string]DiffStatus{}
	for _, e := range res {
		got[e.Name] = e.Status
	}
	want := map[string]DiffStatus{
		"same.txt":       DiffSame,
		"tol.txt":        DiffSame,
		"diff-size.txt":  DiffDifferent,
		"diff-time.txt":  DiffDifferent,
		"only-left.txt":  DiffOnlyLeft,
		"only-right.txt": DiffOnlyRight,
		"clash":          DiffTypeMismatch,
		"dir-both":       DiffSame,
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("CompareDirs[%s] = %v, want %v", k, got[k], w)
		}
	}
}
