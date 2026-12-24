package main

import (
	"path/filepath"
	"strings"
	"testing"

	"serval/core/hosts"
	"serval/core/vault"

	"github.com/egoist/mygo/ui"
)

func TestWorkspaceCaptureSaveAndSyncMerge(t *testing.T) {
	h := newHarness(t)

	// 连接 dev 并向右拆分形成 2 窗格，再打开一个本机终端标签。
	tb := h.connectDev()
	h.a.split(tb, false)
	h.pump("拆分窗格", func() bool { return tb.root.leaves() == 2 })
	h.a.openLocalTerminal()
	h.tt.Frame()
	if len(h.a.tabs) != 2 {
		t.Fatalf("期望 2 个标签，实际 %d", len(h.a.tabs))
	}

	h.a.openSaveCurrentWorkspace()
	h.tt.Frame()
	if !h.a.workspacePanel.open.Peek() || !h.a.workspacePanel.editing.Peek() {
		t.Fatal("保存当前窗口应直接打开工作区编辑页")
	}
	h.a.workspacePanel.name.Set("值班布局")
	h.a.workspacePanel.description.Set("SSH 双分屏 + 本机终端")
	h.a.workspacePanel.autoMonitor.Set(true)
	h.a.saveWorkspace()
	h.tt.Frame()

	if len(h.a.workspaces) != 1 {
		t.Fatalf("期望保存 1 个工作区，实际 %d", len(h.a.workspaces))
	}
	ws := h.a.workspaces[0]
	if ws.Name != "值班布局" || !ws.AutoMonitor || len(ws.Tabs) != 2 || ws.TotalPanes() != 3 {
		t.Fatalf("工作区内容不符合预期: %+v", ws)
	}
	if ws.Tabs[0].HostID != tb.host.ID || ws.Tabs[0].Root.Leaves() != 2 || !ws.Tabs[1].Local || ws.Active != 1 {
		t.Fatalf("采集的标签/分屏/激活位置不符合预期: %+v", ws)
	}

	// 验证磁盘加密保险库与另一台设备 Merge 后收敛。
	otherPath := filepath.Join(t.TempDir(), "other.json")
	other, err := vault.OpenWithID(otherPath, "device-b", h.a.vault.ID())
	if err != nil {
		t.Fatal(err)
	}
	if err := other.ProtectWithKey(h.a.vault.Key()); err != nil {
		t.Fatal(err)
	}
	raw, err := h.a.vault.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Merge(raw); err != nil {
		t.Fatal(err)
	}
	var merged []hosts.Workspace
	if err := decodeAll(other, kindWorkspace, &merged); err != nil {
		t.Fatal(err)
	}
	if len(merged) != 1 || merged[0].Name != "值班布局" || merged[0].TotalPanes() != 3 {
		t.Fatalf("多设备 Merge 后工作区不一致: %+v", merged)
	}

	// 验证跨库备份合并（applyBackupRecords）会导入新工作区并处理重名。
	backupPath := filepath.Join(t.TempDir(), "backup.json")
	bv, err := vault.Open(backupPath, "backup-dev")
	if err != nil {
		t.Fatal(err)
	}
	if err := bv.Protect("backup-pass-1234"); err != nil {
		t.Fatal(err)
	}
	dupWS := ws.Clone()
	dupWS.ID = "ws-backup-dup"
	if err := bv.Apply([]vault.Change{workspaceChange(dupWS)}); err != nil {
		t.Fatal(err)
	}
	h.a.applyBackupRecords(bv)
	if len(h.a.workspaces) != 2 {
		t.Fatalf("跨库备份合并后期望 2 个工作区，实际 %d: %+v", len(h.a.workspaces), h.a.workspaces)
	}
}

func TestWorkspaceLaunchAppendAndReplace(t *testing.T) {
	h := newHarness(t)
	// 先完成一次密码认证与指纹信任并把密码写入保险库，以便测试一键启动工作区（含同主机并行多开）。
	initial := h.connectDev()
	dev := h.a.hosts[0]
	dev.Password = testPassword
	if err := h.a.apply(hostChange(dev)); err != nil {
		t.Fatal(err)
	}
	h.a.closeTab(initial)
	h.pump("关闭初始标签", func() bool { return len(h.a.tabs) == 0 })

	ws := hosts.Workspace{
		ID:          "ws-launch",
		Name:        "测试工作区",
		AutoMonitor: true,
		Active:      0,
		Tabs: []hosts.WorkspaceTab{
			{HostID: dev.ID, Root: hosts.WorkspacePanePreset(hosts.PresetHSplit)},
			{Local: true, Root: hosts.WorkspacePanePreset(hosts.PresetVSplit)},
		},
	}
	if err := h.a.apply(workspaceChange(ws)); err != nil {
		t.Fatal(err)
	}

	// 1. 空窗口启动：SSH 双窗格（自动开监控）+ 本机上下分屏，按序排列。
	h.a.launchWorkspace(ws, false)
	h.pump("等待工作区 SSH 标签连接", func() bool { return len(h.a.tabs) == 2 })
	if h.a.tabs[0].local || h.a.tabs[0].root.leaves() != 2 || !h.a.tabs[0].monitorOpen.Peek() {
		t.Fatalf("首个工作区标签应为双窗格 SSH 且开启监控: local=%v leaves=%d monitor=%v",
			h.a.tabs[0].local, h.a.tabs[0].root.leaves(), h.a.tabs[0].monitorOpen.Peek())
	}
	if !h.a.tabs[1].local || h.a.tabs[1].root.leaves() != 2 {
		t.Fatalf("第二个工作区标签应为双窗格本机终端: local=%v leaves=%d",
			h.a.tabs[1].local, h.a.tabs[1].root.leaves())
	}
	if h.a.active != 0 {
		t.Fatalf("应激活工作区配置的 Active=0 标签，实际 %d", h.a.active)
	}

	// 2. 追加启动：保留现有 2 个标签顺序，新增工作区标签严格排在其后（同主机允许并行连接）。
	h.a.launchWorkspace(ws, false)
	h.pump("追加打开工作区", func() bool { return len(h.a.tabs) == 4 })
	if h.a.tabs[0].local || !h.a.tabs[1].local || h.a.tabs[2].local || !h.a.tabs[3].local {
		t.Fatalf("追加模式标签顺序不符合预期: [%v %v %v %v]",
			h.a.tabs[0].local, h.a.tabs[1].local, h.a.tabs[2].local, h.a.tabs[3].local)
	}

	// 3. 替换打开：先弹出确认框，点取消不关闭既有标签；确认后替换为工作区的 2 个标签。
	h.a.requestReplaceWorkspace(ws)
	h.tt.Frame()
	if !h.tt.HasText("替换为工作区“测试工作区”？") {
		t.Fatalf("替换打开应弹出确认框: %q", h.tt.Texts())
	}
	h.click("取消")
	h.tt.Frame()
	if len(h.a.tabs) != 4 {
		t.Fatalf("取消替换后应保留原有 4 个标签，实际 %d", len(h.a.tabs))
	}

	h.a.requestReplaceWorkspace(ws)
	h.tt.Frame()
	h.click("关闭并打开")
	h.pump("确认替换打开工作区", func() bool { return len(h.a.tabs) == 2 })
	if h.a.tabs[0].local || !h.a.tabs[1].local {
		t.Fatalf("替换后标签顺序不符合预期: [%v %v]", h.a.tabs[0].local, h.a.tabs[1].local)
	}
}

func TestWorkspaceMissingHostAndTempTabs(t *testing.T) {
	h := newHarness(t)

	// 仅有一个未保存临时连接标签时，保存当前窗口应提示没有可保存标签。
	h.a.nextID++
	tempTab := &tab{
		id:    h.a.nextID,
		host:  hosts.Host{ID: "temp:nobody@127.0.0.1", Name: "temp"},
		local: false,
	}
	tempTab.initSignals()
	h.a.setTabs([]*tab{tempTab}, 0)
	h.a.openSaveCurrentWorkspace()
	h.tt.Frame()
	if h.a.workspacePanel.open.Peek() {
		t.Fatal("仅有临时连接时不应打开工作区编辑页")
	}

	// 混有临时标签 + 本机标签时，应跳过临时标签并提示跳过数。
	h.a.openLocalTerminal()
	h.a.openSaveCurrentWorkspace()
	h.tt.Frame()
	if h.a.workspacePanel.skippedTemp.Peek() != 1 || len(h.a.workspacePanel.tabs.Peek()) != 1 {
		t.Fatalf("期望跳过 1 个临时标签保留 1 个本机标签: skipped=%d tabs=%d",
			h.a.workspacePanel.skippedTemp.Peek(), len(h.a.workspacePanel.tabs.Peek()))
	}
	h.a.workspacePanel.reset()

	// 引用全部已删除主机的工作区启动时，不应关闭当前标签。
	deadWS := hosts.Workspace{
		ID:   "ws-dead",
		Name: "失效工作区",
		Tabs: []hosts.WorkspaceTab{{HostID: "missing-host-id"}},
	}
	if err := h.a.apply(workspaceChange(deadWS)); err != nil {
		t.Fatal(err)
	}
	before := len(h.a.tabs)
	h.a.launchWorkspace(deadWS, true)
	h.tt.Frame()
	if len(h.a.tabs) != before {
		t.Fatalf("全部主机缺失时不应关闭当前标签: before=%d after=%d", before, len(h.a.tabs))
	}

	// 部分主机缺失时，跳过失效项并正常打开其余标签。
	partialWS := hosts.Workspace{
		ID:   "ws-partial",
		Name: "部分可用",
		Tabs: []hosts.WorkspaceTab{
			{HostID: "missing-host-id"},
			{Local: true, Root: hosts.WorkspacePanePreset(hosts.PresetSingle)},
		},
	}
	h.a.launchWorkspace(partialWS, true)
	h.pump("部分可用工作区打开本机标签", func() bool { return len(h.a.tabs) == 1 && h.a.tabs[0].local })
}

func TestWorkspaceManualCRUDPaletteAndLock(t *testing.T) {
	h := newHarness(t)
	h.tt.Frame()

	// 手工新建工作区：添加本机标签、切换预设、保存。
	h.click("工作区")
	h.tt.Frame()
	h.click("新建工作区")
	h.tt.Frame()
	h.a.workspacePanel.name.Set("日常开发")
	h.a.workspacePanel.addTarget.Set(workspaceLocalTarget)
	h.click("添加标签")
	h.tt.Frame()
	h.click("切换第 1 个标签的分屏布局")
	h.tt.Frame()
	if got := hosts.WorkspacePanePresetKind(h.a.workspacePanel.tabs.Peek()[0].Root); got != hosts.PresetHSplit {
		t.Fatalf("切换预设后期望 PresetHSplit，实际 %q", got)
	}
	h.click("保存工作区")
	h.tt.Frame()
	if len(h.a.workspaces) != 1 || h.a.workspaces[0].Name != "日常开发" {
		t.Fatalf("手工保存工作区失败: %+v", h.a.workspaces)
	}
	h.click("完成")
	h.tt.Frame()

	// 命令面板检索工作区并回车启动。
	h.a.openPaletteWith("日常开发", paletteActions)
	h.tt.Frame()
	if !h.tt.HasText("日常开发") {
		t.Fatalf("命令面板应能搜索到工作区: %q", h.tt.Texts())
	}
	h.tt.Key(0, ui.KeyEnter)
	h.pump("命令面板启动工作区", func() bool { return len(h.a.tabs) == 1 && h.a.tabs[0].local })

	// 命令面板 ⌘E 直接编辑工作区。
	h.a.openPaletteWith("日常开发", paletteActions)
	h.tt.Frame()
	h.tt.Key(chromeShortcut(), ui.KeyE)
	h.tt.Frame()
	if !h.a.workspacePanel.open.Peek() || !h.a.workspacePanel.editing.Peek() {
		t.Fatal("命令面板 ⌘E 应打开工作区编辑页")
	}
	h.a.workspacePanel.name.Set("日常开发 v2")
	h.a.saveWorkspace()
	h.tt.Frame()
	if h.a.workspaces[0].Name != "日常开发 v2" {
		t.Fatalf("编辑工作区未生效: %+v", h.a.workspaces)
	}

	// 验证最小侧栏宽度（200px）下底部工具栏 7 个图标按钮均在栏内且互不重叠。
	h.a.workspacePanel.reset()
	h.a.sidebarWidth.Set(200)
	h.tt.Frame()
	labels := []string{"密钥", "身份", "代理", "端口转发", "片段", "工作区", "设置"}
	var rects []ui.Rect
	for _, lbl := range labels {
		r, ok := h.tt.Find(lbl)
		if !ok {
			t.Fatalf("侧栏底部缺少按钮 %s; 现有文本=%q", lbl, h.tt.Texts())
		}
		if r.W < 16 || r.X < 0 || r.X+r.W > 201 {
			t.Fatalf("200px 窄侧栏下按钮 %s 越界或过窄: btn=%+v", lbl, r)
		}
		for i, prev := range rects {
			if r.X < prev.X+prev.W-0.5 && prev.X < r.X+r.W-0.5 {
				t.Fatalf("侧栏按钮 %s 与 %s 重叠: %+v vs %+v", lbl, labels[i], r, prev)
			}
		}
		rects = append(rects, r)
	}

	// 删除工作区。
	h.a.deleteWorkspace(h.a.workspaces[0])
	if len(h.a.workspaces) != 0 {
		t.Fatalf("删除后工作区应为空，实际 %d", len(h.a.workspaces))
	}

	// 锁库后清空内存中的工作区列表与面板草稿。
	if err := h.a.apply(workspaceChange(hosts.Workspace{ID: "ws-lock", Name: "临时测试", Tabs: []hosts.WorkspaceTab{{Local: true}}})); err != nil {
		t.Fatal(err)
	}
	h.a.workspacePanel.open.Set(true)
	h.a.workspacePanel.name.Set("secret-draft")
	h.a.lockVault()
	h.tt.Frame()
	if len(h.a.workspaces) != 0 || h.a.workspacePanel.open.Peek() || strings.TrimSpace(h.a.workspacePanel.name.Peek()) != "" {
		t.Fatalf("锁库后应清空工作区内存状态与草稿: len=%d open=%v name=%q",
			len(h.a.workspaces), h.a.workspacePanel.open.Peek(), h.a.workspacePanel.name.Peek())
	}
}
