package main

import (
	"cmp"
	"slices"
	"strings"

	"serval/core/hosts"
	"serval/core/vault"
	"serval/locales"

	"github.com/egoist/mygo/ui"
)

const workspaceLocalTarget = "__local__"

// workspacePanel 管理工作区列表、编辑表单、删除确认与替换当前窗口确认状态。
type workspacePanel struct {
	open        *ui.Signal[bool]
	filter      *ui.Signal[string]
	editing     *ui.Signal[bool]
	id          *ui.Signal[string]
	name        *ui.Signal[string]
	description *ui.Signal[string]
	autoMonitor *ui.Signal[bool]
	tabs        *ui.Signal[[]hosts.WorkspaceTab]
	tabsRev     *ui.Signal[int]
	active      int
	skippedTemp *ui.Signal[int]
	err         *ui.Signal[string]
	deleting    *ui.Signal[*hosts.Workspace]
	replacing   *ui.Signal[*hosts.Workspace]
	addTarget   *ui.Signal[string]
	addPreset   *ui.Signal[string]
}

func (p *workspacePanel) init() {
	if p.open != nil {
		return
	}
	p.open = ui.NewSignal(false)
	p.filter = ui.NewSignal("")
	p.editing = ui.NewSignal(false)
	p.id = ui.NewSignal("")
	p.name = ui.NewSignal("")
	p.description = ui.NewSignal("")
	p.autoMonitor = ui.NewSignal(false)
	p.tabs = ui.NewSignalFunc[[]hosts.WorkspaceTab](nil, nil)
	p.tabsRev = ui.NewSignal(0)
	p.skippedTemp = ui.NewSignal(0)
	p.err = ui.NewSignal("")
	p.deleting = ui.NewSignalFunc[*hosts.Workspace](nil, func(x, y *hosts.Workspace) bool { return x == y })
	p.replacing = ui.NewSignalFunc[*hosts.Workspace](nil, func(x, y *hosts.Workspace) bool { return x == y })
	p.addTarget = ui.NewSignal(workspaceLocalTarget)
	p.addPreset = ui.NewSignal(hosts.PresetSingle)
}

func (p *workspacePanel) setTabs(tabs []hosts.WorkspaceTab) {
	p.init()
	p.tabs.Set(tabs)
	p.tabsRev.Update(func(n int) int { return n + 1 })
}

func (p *workspacePanel) resetDialogFields() {
	p.init()
	p.open.Set(false)
	p.filter.Set("")
	p.editing.Set(false)
	p.id.Set("")
	p.name.Set("")
	p.description.Set("")
	p.autoMonitor.Set(false)
	p.setTabs(nil)
	p.active = 0
	p.skippedTemp.Set(0)
	p.err.Set("")
	p.addTarget.Set(workspaceLocalTarget)
	p.addPreset.Set(hosts.PresetSingle)
}

func (p *workspacePanel) reset() {
	p.resetDialogFields()
	p.deleting.Set(nil)
	p.replacing.Set(nil)
}

func (a *app) sortedWorkspaces() []hosts.Workspace {
	out := slices.Clone(a.workspaces)
	slices.SortStableFunc(out, func(x, y hosts.Workspace) int {
		if c := cmp.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)); c != 0 {
			return c
		}
		return cmp.Compare(x.ID, y.ID)
	})
	return out
}

func workspacePaneFromPane(p *pane) *hosts.WorkspacePane {
	if p == nil {
		return nil
	}
	if p.term != nil {
		return &hosts.WorkspacePane{}
	}
	pct := float32(50)
	if p.percent != nil {
		pct = p.percent.Peek()
	}
	return &hosts.WorkspacePane{
		Vertical: p.vertical,
		Percent:  pct,
		First:    workspacePaneFromPane(p.first),
		Second:   workspacePaneFromPane(p.second),
	}
}

func savedPaneFromWorkspace(p *hosts.WorkspacePane) *savedPane {
	if p == nil {
		return nil
	}
	if p.First == nil && p.Second == nil {
		return &savedPane{}
	}
	return &savedPane{
		Vertical: p.Vertical,
		Percent:  p.Percent,
		First:    savedPaneFromWorkspace(p.First),
		Second:   savedPaneFromWorkspace(p.Second),
	}
}

// captureCurrentWorkspace 采集当前窗口的本机终端与已保存主机标签及分屏树。
// 未保存的临时快速连接会被忽略并计入 skippedTemp。
func (a *app) captureCurrentWorkspace() (tabs []hosts.WorkspaceTab, active int, skippedTemp int) {
	for i, t := range a.tabs {
		if t == nil {
			continue
		}
		var wt hosts.WorkspaceTab
		switch {
		case t.local || t.host.ID == "local":
			wt = hosts.WorkspaceTab{Local: true, Root: workspacePaneFromPane(t.root)}
		case a.isSavedHost(t.host.ID):
			wt = hosts.WorkspaceTab{HostID: t.host.ID, Root: workspacePaneFromPane(t.root)}
		default:
			skippedTemp++
			continue
		}
		if i == a.active {
			active = len(tabs)
		}
		tabs = append(tabs, wt)
	}
	if active >= len(tabs) {
		active = 0
	}
	return tabs, active, skippedTemp
}

func (a *app) openWorkspaces() {
	p := &a.workspacePanel
	p.init()
	p.editing.Set(false)
	p.filter.Set("")
	p.err.Set("")
	p.open.Set(true)
}

func (a *app) defaultWorkspaceAddTarget() string {
	if len(a.hosts) > 0 {
		return a.hosts[0].ID
	}
	return workspaceLocalTarget
}

func (a *app) startAddWorkspace() {
	p := &a.workspacePanel
	p.init()
	p.id.Set("")
	p.name.Set("")
	p.description.Set("")
	p.autoMonitor.Set(false)
	p.setTabs(nil)
	p.active = 0
	p.skippedTemp.Set(0)
	p.err.Set("")
	p.addTarget.Set(a.defaultWorkspaceAddTarget())
	p.addPreset.Set(hosts.PresetSingle)
	p.editing.Set(true)
	p.open.Set(true)
}

func (a *app) openSaveCurrentWorkspace() {
	tabs, active, skipped := a.captureCurrentWorkspace()
	if len(tabs) == 0 {
		a.toast(ui.Toast{Title: locales.WorkspaceNoSavableTabs()})
		return
	}
	p := &a.workspacePanel
	p.init()
	p.id.Set("")
	p.name.Set("")
	p.description.Set("")
	p.autoMonitor.Set(false)
	p.setTabs(tabs)
	p.active = active
	p.skippedTemp.Set(skipped)
	p.err.Set("")
	p.addTarget.Set(a.defaultWorkspaceAddTarget())
	p.addPreset.Set(hosts.PresetSingle)
	p.editing.Set(true)
	p.open.Set(true)
}

func (a *app) editWorkspace(w hosts.Workspace) {
	cp := w.Clone()
	p := &a.workspacePanel
	p.init()
	p.id.Set(cp.ID)
	p.name.Set(cp.Name)
	p.description.Set(cp.Description)
	p.autoMonitor.Set(cp.AutoMonitor)
	p.setTabs(cp.Tabs)
	p.active = cp.Active
	p.skippedTemp.Set(0)
	p.err.Set("")
	p.addTarget.Set(a.defaultWorkspaceAddTarget())
	p.addPreset.Set(hosts.PresetSingle)
	p.editing.Set(true)
	p.open.Set(true)
}

func (a *app) recaptureCurrentIntoForm() {
	tabs, active, skipped := a.captureCurrentWorkspace()
	p := &a.workspacePanel
	p.init()
	if len(tabs) == 0 {
		p.err.Set(locales.WorkspaceNoSavableTabs())
		return
	}
	p.setTabs(tabs)
	p.active = active
	p.skippedTemp.Set(skipped)
	p.err.Set("")
}

func (a *app) addWorkspaceFormTab() {
	p := &a.workspacePanel
	p.init()
	target := strings.TrimSpace(p.addTarget.Peek())
	preset := p.addPreset.Peek()
	var wt hosts.WorkspaceTab
	if target == "" || target == workspaceLocalTarget {
		wt = hosts.WorkspaceTab{Local: true, Root: hosts.WorkspacePanePreset(preset)}
	} else {
		if _, ok := a.hostByID(target); !ok {
			p.err.Set(locales.WorkspaceHostMissing())
			return
		}
		wt = hosts.WorkspaceTab{HostID: target, Root: hosts.WorkspacePanePreset(preset)}
	}
	cur := slices.Clone(p.tabs.Peek())
	cur = append(cur, wt)
	p.setTabs(cur)
	p.err.Set("")
}

func (a *app) removeWorkspaceFormTab(idx int) {
	p := &a.workspacePanel
	p.init()
	cur := slices.Clone(p.tabs.Peek())
	if idx < 0 || idx >= len(cur) {
		return
	}
	cur = slices.Delete(cur, idx, idx+1)
	if p.active >= len(cur) {
		p.active = max(0, len(cur)-1)
	}
	p.setTabs(cur)
}

func (a *app) moveWorkspaceFormTab(idx, delta int) {
	p := &a.workspacePanel
	p.init()
	cur := slices.Clone(p.tabs.Peek())
	dst := idx + delta
	if idx < 0 || idx >= len(cur) || dst < 0 || dst >= len(cur) {
		return
	}
	cur[idx], cur[dst] = cur[dst], cur[idx]
	switch p.active {
	case idx:
		p.active = dst
	case dst:
		p.active = idx
	}
	p.setTabs(cur)
}

var workspacePresetCycle = []string{
	hosts.PresetSingle,
	hosts.PresetHSplit,
	hosts.PresetVSplit,
	hosts.PresetGrid2x2,
}

func (a *app) cycleWorkspaceFormTabPreset(idx int) {
	p := &a.workspacePanel
	p.init()
	cur := slices.Clone(p.tabs.Peek())
	if idx < 0 || idx >= len(cur) {
		return
	}
	kind := hosts.WorkspacePanePresetKind(cur[idx].Root)
	nextIdx := 0
	if i := slices.Index(workspacePresetCycle, kind); i >= 0 {
		nextIdx = (i + 1) % len(workspacePresetCycle)
	}
	cur[idx].Root = hosts.WorkspacePanePreset(workspacePresetCycle[nextIdx])
	p.setTabs(cur)
}

func (a *app) saveWorkspace() {
	p := &a.workspacePanel
	p.init()
	name := strings.TrimSpace(p.name.Peek())
	if name == "" {
		p.err.Set(locales.WorkspaceNameRequired())
		return
	}
	id := p.id.Peek()
	for _, existing := range a.workspaces {
		if existing.ID != id && strings.EqualFold(existing.Name, name) {
			p.err.Set(locales.WorkspaceNameExists(name))
			return
		}
	}
	tabs := p.tabs.Peek()
	if len(tabs) == 0 {
		p.err.Set(locales.WorkspaceTabsRequired())
		return
	}
	active := p.active
	if active < 0 || active >= len(tabs) {
		active = 0
	}
	if id == "" {
		id = vault.NewID()
	}
	w := hosts.Workspace{
		ID:          id,
		Name:        name,
		Description: strings.TrimSpace(p.description.Peek()),
		Tabs:        tabs,
		Active:      active,
		AutoMonitor: p.autoMonitor.Peek(),
	}.Clone()
	if err := w.Validate(); err != nil {
		p.err.Set(err.Error())
		return
	}
	if err := a.apply(workspaceChange(w)); err != nil {
		p.err.Set(err.Error())
		return
	}
	p.editing.Set(false)
	p.err.Set("")
	a.toast(ui.Toast{Title: locales.WorkspaceSaved(w.Name)})
}

func (a *app) deleteWorkspace(w hosts.Workspace) {
	if err := a.apply(vault.Change{Kind: kindWorkspace, ID: w.ID, Delete: true}); err != nil {
		a.workspacePanel.err.Set(err.Error())
		return
	}
	a.toast(ui.Toast{Title: locales.WorkspaceDeleted(w.Name)})
}

func (a *app) requestReplaceWorkspace(w hosts.Workspace) {
	if len(a.tabs) == 0 {
		a.launchWorkspace(w, false)
		return
	}
	cp := w.Clone()
	a.workspacePanel.init()
	a.workspacePanel.replacing.Set(&cp)
}

func (a *app) workspaceHostNames(w hosts.Workspace) (names []string, missing int) {
	seen := map[string]bool{}
	for _, wt := range w.Tabs {
		if wt.Local {
			if !seen[workspaceLocalTarget] {
				seen[workspaceLocalTarget] = true
				names = append(names, locales.ThisMachine())
			}
			continue
		}
		h, ok := a.hostByID(wt.HostID)
		if !ok {
			missing++
			continue
		}
		if !seen[h.ID] {
			seen[h.ID] = true
			names = append(names, h.Name)
		}
	}
	return names, missing
}

func (a *app) launchWorkspace(w hosts.Workspace, replace bool) {
	type resolvedTab struct {
		local  bool
		host   hosts.Host
		layout *savedPane
	}
	var resolved []resolvedTab
	missing := 0
	activeIdx := 0
	for i, wt := range w.Tabs {
		if wt.Local {
			if i == w.Active {
				activeIdx = len(resolved)
			}
			resolved = append(resolved, resolvedTab{
				local:  true,
				layout: savedPaneFromWorkspace(wt.Root),
			})
			continue
		}
		h, ok := a.hostByID(wt.HostID)
		if !ok {
			missing++
			continue
		}
		if i == w.Active {
			activeIdx = len(resolved)
		}
		resolved = append(resolved, resolvedTab{
			host:   h,
			layout: savedPaneFromWorkspace(wt.Root),
		})
	}
	if len(resolved) == 0 {
		a.toast(ui.Toast{Title: locales.WorkspaceAllHostsMissing(w.Name), Type: "error"})
		return
	}
	if activeIdx >= len(resolved) {
		activeIdx = 0
	}

	base := 0
	if replace {
		if !a.closeAllTabs() {
			return
		}
	} else {
		base = a.stampExistingRestoreSlots()
	}
	a.restoreActive = base + activeIdx + 1
	a.workspacePanel.reset()

	for i, rt := range resolved {
		slot := base + i + 1
		if rt.local {
			a.openLocalTerminalWithLayout(rt.layout, slot)
			continue
		}
		a.connectWithOptions(rt.host, nil, connectOpts{
			layout:        rt.layout,
			slot:          slot,
			allowParallel: true,
			autoMonitor:   w.AutoMonitor,
		})
	}
	if missing > 0 {
		a.toast(ui.Toast{Title: locales.WorkspaceOpenedPartial(w.Name, missing)})
	} else {
		a.toast(ui.Toast{Title: locales.WorkspaceOpened(w.Name)})
	}
}
