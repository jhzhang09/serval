package hosts

import (
	"errors"
	"fmt"
	"strings"
)

// 工作区校验哨兵错误。
var (
	ErrWorkspaceNameEmpty  = errors.New("工作区名称不能为空")
	ErrWorkspaceTabsEmpty  = errors.New("工作区至少需要包含一个标签页")
	ErrWorkspaceInvalidTab = errors.New("工作区标签页缺少目标主机")
)

// 分屏预设常量。
const (
	PresetSingle  = "single"
	PresetHSplit  = "hsplit"
	PresetVSplit  = "vsplit"
	PresetGrid2x2 = "grid2x2"
	PresetCustom  = "custom"
)

// Workspace 是一套可跨设备同步的多标签与分屏工作区模板（保险库记录类型 workspace）。
// 不含密码、私钥等秘密，仅引用已保存主机的 ID 或本机终端。
type Workspace struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Tabs        []WorkspaceTab `json:"tabs"`
	Active      int            `json:"active,omitempty"`
	// AutoMonitor 为真时，打开工作区内的远程 SSH 标签后自动展开服务器监控栏。
	AutoMonitor bool `json:"autoMonitor,omitempty"`
}

// WorkspaceTab 描述工作区中的一个标签页：要么是本机终端（Local=true），要么引用已保存主机（HostID）。
type WorkspaceTab struct {
	HostID string         `json:"hostId,omitempty"`
	Local  bool           `json:"local,omitempty"`
	Root   *WorkspacePane `json:"root,omitempty"`
}

// WorkspacePane 描述标签页内的分屏树节点。叶子节点时 First 和 Second 均为空。
type WorkspacePane struct {
	Vertical bool           `json:"vertical,omitempty"`
	Percent  float32        `json:"percent,omitempty"`
	First    *WorkspacePane `json:"first,omitempty"`
	Second   *WorkspacePane `json:"second,omitempty"`
}

// Leaves 返回分屏树中的叶子窗格数量，至少为 1。
func (p *WorkspacePane) Leaves() int {
	if p == nil || (p.First == nil && p.Second == nil) {
		return 1
	}
	n := 0
	if p.First != nil {
		n += p.First.Leaves()
	}
	if p.Second != nil {
		n += p.Second.Leaves()
	}
	if n == 0 {
		return 1
	}
	return n
}

// Clone 返回分屏树的深拷贝。
func (p *WorkspacePane) Clone() *WorkspacePane {
	if p == nil {
		return nil
	}
	return &WorkspacePane{
		Vertical: p.Vertical,
		Percent:  p.Percent,
		First:    p.First.Clone(),
		Second:   p.Second.Clone(),
	}
}

// Clone 返回工作区的深拷贝，避免编辑草稿与保险库副本共享切片或指针。
func (w Workspace) Clone() Workspace {
	cp := w
	if len(w.Tabs) > 0 {
		cp.Tabs = make([]WorkspaceTab, len(w.Tabs))
		for i, t := range w.Tabs {
			cp.Tabs[i] = WorkspaceTab{
				HostID: t.HostID,
				Local:  t.Local,
				Root:   t.Root.Clone(),
			}
		}
	}
	return cp
}

// TotalPanes 返回所有标签页的窗格总数。
func (w Workspace) TotalPanes() int {
	total := 0
	for _, t := range w.Tabs {
		total += t.Root.Leaves()
	}
	return total
}

// HostIDs 按首次出现顺序去重返回非本机标签页引用的主机 ID 列表。
func (w Workspace) HostIDs() []string {
	seen := make(map[string]bool, len(w.Tabs))
	var ids []string
	for _, t := range w.Tabs {
		if t.Local {
			continue
		}
		id := strings.TrimSpace(t.HostID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids
}

const (
	maxWorkspacePaneDepth = 8
	maxWorkspacePanes     = 32
)

func validateWorkspacePane(p *WorkspacePane, depth int, total *int) error {
	if p == nil {
		return nil
	}
	if depth > maxWorkspacePaneDepth {
		return fmt.Errorf("工作区分屏层级过深（超过 %d 层）", maxWorkspacePaneDepth)
	}
	if p.First == nil && p.Second == nil {
		*total++
		if *total > maxWorkspacePanes {
			return fmt.Errorf("工作区窗格数量过多（超过 %d 个）", maxWorkspacePanes)
		}
		return nil
	}
	if err := validateWorkspacePane(p.First, depth+1, total); err != nil {
		return err
	}
	return validateWorkspacePane(p.Second, depth+1, total)
}

// Validate 校验工作区名称、标签数量和每个标签的目标完整性。
func (w Workspace) Validate() error {
	if strings.TrimSpace(w.Name) == "" {
		return ErrWorkspaceNameEmpty
	}
	if len(w.Tabs) == 0 {
		return ErrWorkspaceTabsEmpty
	}
	totalPanes := 0
	for _, t := range w.Tabs {
		if !t.Local && strings.TrimSpace(t.HostID) == "" {
			return ErrWorkspaceInvalidTab
		}
		if t.Root == nil {
			totalPanes++
			if totalPanes > maxWorkspacePanes {
				return fmt.Errorf("工作区窗格数量过多（超过 %d 个）", maxWorkspacePanes)
			}
			continue
		}
		if err := validateWorkspacePane(t.Root, 0, &totalPanes); err != nil {
			return err
		}
	}
	return nil
}

// WorkspacePanePreset 根据预设名称构造分屏树。
func WorkspacePanePreset(kind string) *WorkspacePane {
	switch kind {
	case PresetHSplit:
		return &WorkspacePane{
			Vertical: false,
			Percent:  50,
			First:    &WorkspacePane{},
			Second:   &WorkspacePane{},
		}
	case PresetVSplit:
		return &WorkspacePane{
			Vertical: true,
			Percent:  50,
			First:    &WorkspacePane{},
			Second:   &WorkspacePane{},
		}
	case PresetGrid2x2:
		return &WorkspacePane{
			Vertical: false,
			Percent:  50,
			First: &WorkspacePane{
				Vertical: true,
				Percent:  50,
				First:    &WorkspacePane{},
				Second:   &WorkspacePane{},
			},
			Second: &WorkspacePane{
				Vertical: true,
				Percent:  50,
				First:    &WorkspacePane{},
				Second:   &WorkspacePane{},
			},
		}
	default:
		return &WorkspacePane{}
	}
}

func isLeafPane(p *WorkspacePane) bool {
	return p == nil || (p.First == nil && p.Second == nil)
}

func isDefaultSplitPercent(pct float32) bool {
	return pct == 0 || pct == 50
}

// WorkspacePanePresetKind 识别分屏树对应的预设名称；非标准结构返回 PresetCustom。
func WorkspacePanePresetKind(p *WorkspacePane) string {
	if isLeafPane(p) {
		return PresetSingle
	}
	if isLeafPane(p.First) && isLeafPane(p.Second) && isDefaultSplitPercent(p.Percent) {
		if p.Vertical {
			return PresetVSplit
		}
		return PresetHSplit
	}
	if !p.Vertical && isDefaultSplitPercent(p.Percent) &&
		p.First != nil && p.First.Vertical && isDefaultSplitPercent(p.First.Percent) && isLeafPane(p.First.First) && isLeafPane(p.First.Second) &&
		p.Second != nil && p.Second.Vertical && isDefaultSplitPercent(p.Second.Percent) && isLeafPane(p.Second.First) && isLeafPane(p.Second.Second) {
		return PresetGrid2x2
	}
	return PresetCustom
}
