package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	"serval/core/hosts"
	"serval/internal/devsshd"
)

func TestPerHostTerminalThemeOverride(t *testing.T) {
	h := newHarness(t)

	// 生产主机未显式设置主题时，不应默认强制变红，而是严格跟随全局配色。
	prod := hosts.Host{ID: "prod-1", Name: "prod-1", Address: "127.0.0.1", Port: 22, User: "ops", Production: true}
	if !reflect.DeepEqual(h.a.terminalThemeFor(prod, false), h.a.terminalTheme(false)) {
		t.Fatal("生产主机在浅色窗口下未覆盖主题时应跟随全局浅色主题")
	}
	if !reflect.DeepEqual(h.a.terminalThemeFor(prod, true), h.a.terminalTheme(true)) {
		t.Fatal("生产主机在深色窗口下未覆盖主题时应跟随全局深色主题")
	}

	dracula, err := terminal.GhosttyTheme("Dracula")
	if err != nil {
		t.Fatal(err)
	}
	nord, err := terminal.GhosttyTheme("Nord")
	if err != nil {
		t.Fatal(err)
	}

	tb := h.connectDev()
	h.a.openEdit(tb.host)
	h.a.form.terminalTheme.Set("Dracula")
	h.tt.Frame()
	h.a.saveForm()
	h.tt.Frame()

	saved, ok := h.a.hostByID(tb.host.ID)
	if !ok || saved.TerminalTheme != "Dracula" {
		t.Fatalf("主机主题未持久化: ok=%v host=%+v", ok, saved)
	}
	if tb.host.TerminalTheme != "Dracula" {
		t.Fatalf("已打开标签页主机主题未即时更新: %+v", tb.host)
	}
	if !reflect.DeepEqual(h.a.terminalThemeFor(tb.host, false), dracula) ||
		!reflect.DeepEqual(h.a.terminalThemeFor(tb.host, true), dracula) {
		t.Fatal("已覆盖主机在明暗窗口下都应使用 Dracula 主题")
	}

	// 切换全局深色主题为 Nord：已覆盖主机保持 Dracula，未覆盖主机跟随 Nord。
	h.a.setTerminalThemeDark("Nord")
	h.tt.Frame()
	if !reflect.DeepEqual(h.a.terminalThemeFor(tb.host, true), dracula) {
		t.Fatal("修改全局主题不应覆盖单主机手动设置的 Dracula")
	}
	if !reflect.DeepEqual(h.a.terminalThemeFor(prod, true), nord) {
		t.Fatal("未覆盖主机应跟随全局新主题 Nord")
	}

	// 重置为跟随全局后，恢复跟随 Nord。
	h.a.openEdit(tb.host)
	h.a.form.terminalTheme.Set("")
	h.tt.Frame()
	h.a.saveForm()
	h.tt.Frame()
	if tb.host.TerminalTheme != "" {
		t.Fatalf("重置后主机主题应为空，得到 %q", tb.host.TerminalTheme)
	}
	if !reflect.DeepEqual(h.a.terminalThemeFor(tb.host, true), nord) {
		t.Fatal("重置后的主机在深色窗口下应恢复跟随全局 Nord")
	}
}

func TestLocalProfileCommandAndEnvParsing(t *testing.T) {
	// 命令行解析与往返格式化
	args, err := splitCommandArgs(`  `)
	if err != nil || len(args) != 0 {
		t.Fatalf("空命令解析异常: args=%v err=%v", args, err)
	}
	args, err = splitCommandArgs(`"C:\Program Files\Git\bin\bash.exe" --login -c 'echo "hi"' "a\"b"`)
	if err != nil {
		t.Fatalf("解析带引号与 Windows 反斜杠命令失败: %v", err)
	}
	wantArgs := []string{`C:\Program Files\Git\bin\bash.exe`, "--login", "-c", `echo "hi"`, `a"b`}
	if !slices.Equal(args, wantArgs) {
		t.Fatalf("解析结果不符: got=%q want=%q", args, wantArgs)
	}
	formatted := formatCommandArgs(args)
	roundTrip, err := splitCommandArgs(formatted)
	if err != nil || !slices.Equal(roundTrip, wantArgs) {
		t.Fatalf("formatCommandArgs 往返不一致: formatted=%q got=%q err=%v", formatted, roundTrip, err)
	}
	if _, err := splitCommandArgs(`"unclosed`); err == nil {
		t.Fatal("未闭合引号应返回错误")
	}

	// 环境变量解析
	env, err := parseProfileEnv("# comment\n\nFOO=bar\nCONN=a=b=c\n  EMPTY=\n")
	if err != nil {
		t.Fatalf("解析合法环境变量失败: %v", err)
	}
	wantEnv := []string{"FOO=bar", "CONN=a=b=c", "EMPTY="}
	if !slices.Equal(env, wantEnv) {
		t.Fatalf("环境变量结果不符: got=%q want=%q", env, wantEnv)
	}
	for _, bad := range []string{"NO_EQUALS", "=val", "BAD KEY=val"} {
		if _, err := parseProfileEnv(bad); err == nil {
			t.Errorf("非法环境变量 %q 应返回错误", bad)
		}
	}

	// applyLocalProfileOptions
	var opts terminal.Options
	if err := applyLocalProfileOptions(&opts, nil); err != nil {
		t.Fatalf("nil profile 不应报错: %v", err)
	}
	validDir := t.TempDir()
	prof := &localProfile{
		Name:    "test",
		Command: []string{"/bin/sh", "-l"},
		Dir:     validDir,
		Env:     []string{"SERVAL_X=1"},
	}
	if err := applyLocalProfileOptions(&opts, prof); err != nil {
		t.Fatalf("应用有效 profile 失败: %v", err)
	}
	if !slices.Equal(opts.Command, prof.Command) || opts.Dir != validDir || !slices.Equal(opts.Env, prof.Env) {
		t.Fatalf("应用结果不符: %+v", opts)
	}

	// ~/ 展开
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		var homeOpts terminal.Options
		if err := applyLocalProfileOptions(&homeOpts, &localProfile{Dir: "~/"}); err != nil {
			t.Fatalf("~/ 展开失败: %v", err)
		}
		if homeOpts.Dir != home {
			t.Fatalf("展开目录 = %q，期望 %q", homeOpts.Dir, home)
		}
	}

	if err := applyLocalProfileOptions(&terminal.Options{}, &localProfile{Dir: filepath.Join(validDir, "missing")}); err == nil {
		t.Fatal("不存在的工作目录应报错")
	}
	filePath := filepath.Join(validDir, "plain.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := applyLocalProfileOptions(&terminal.Options{}, &localProfile{Dir: filePath}); err == nil {
		t.Fatal("普通文件作为工作目录应报错")
	}
}

func TestLocalTerminalProfilesLifecycleAndLaunch(t *testing.T) {
	h := newBareHarness(t)
	workDir := t.TempDir()
	wantDir := workDir
	if resolved, err := filepath.EvalSymlinks(workDir); err == nil {
		wantDir = resolved
	}

	// 通过设置 → 终端页表单新建 Profile
	h.a.openSettingsAt(settingsTabTerminal, false)
	h.tt.Frame()
	h.a.startAddLocalProfile()
	h.tt.Frame()
	h.a.settingsPanel.lpName.Set("Dev Shell")
	h.a.settingsPanel.lpCmd.Set("/bin/sh")
	h.a.settingsPanel.lpDir.Set(workDir)
	h.a.settingsPanel.lpEnv.Set("SERVAL_PROFILE_TEST=hello_t8")
	h.tt.Frame()
	h.a.saveLocalProfile()
	h.tt.Frame()

	if len(h.a.local.LocalProfiles) != 1 || h.a.local.LocalProfiles[0].Name != "Dev Shell" {
		t.Fatalf("Profile 未保存到内存: %+v", h.a.local.LocalProfiles)
	}
	profID := h.a.local.LocalProfiles[0].ID

	// 验证 device.json 落盘
	raw, err := os.ReadFile(h.a.devicePath)
	if err != nil {
		t.Fatalf("读取 device.json 失败: %v", err)
	}
	var disk deviceSettings
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatalf("解析 device.json 失败: %v", err)
	}
	if len(disk.LocalProfiles) != 1 || disk.LocalProfiles[0].Dir != workDir {
		t.Fatalf("device.json 未正确持久化 Profile: %+v", disk.LocalProfiles)
	}

	// 设为默认后直接打开本机终端，验证真实 PTY 目录与环境变量
	h.a.setDefaultLocalProfile(profID)
	h.a.closeSettings()
	h.tt.Frame()
	h.a.openLocalTerminal()
	h.tt.Frame()
	if len(h.a.tabs) != 1 {
		t.Fatalf("应打开 1 个本地标签，得到 %d", len(h.a.tabs))
	}
	tb := h.a.tabs[0]
	if tabLabel(tb) != "Dev Shell" {
		t.Fatalf("标签名 = %q，期望 Dev Shell", tabLabel(tb))
	}
	tb.focus.term.Send([]byte("pwd && echo ENV=$SERVAL_PROFILE_TEST\n"))
	h.pump("等待本地 Profile 终端输出目录与环境变量", func() bool {
		txt := tb.focus.term.Text()
		return strings.Contains(txt, wantDir) && strings.Contains(txt, "ENV=hello_t8")
	})

	// 标签栏下拉菜单可显式打开系统默认 Shell（标签名回到“本机”）
	h.click("选择本机终端配置")
	h.tt.Frame()
	items := h.menuItems()
	for _, want := range []string{"系统默认 Shell", "✓ Dev Shell", "管理本机终端配置…"} {
		if !slices.Contains(items, want) {
			t.Fatalf("下拉菜单缺少 %q: %q", want, items)
		}
	}
	if err := h.chooseMenu("系统默认 Shell"); err != nil {
		t.Fatalf("选择系统默认 Shell 失败: %v", err)
	}
	h.tt.Frame()
	if len(h.a.tabs) != 2 {
		t.Fatalf("应打开第 2 个本地标签，得到 %d", len(h.a.tabs))
	}
	sysTab := h.a.tabs[1]
	if sysTab.localProfile != nil || tabLabel(sysTab) != "本机" {
		t.Fatalf("系统默认标签属性不正确: prof=%+v label=%q", sysTab.localProfile, tabLabel(sysTab))
	}

	// split 与 duplicateTab 均保留原标签 Profile
	h.a.split(tb, false)
	h.pump("Profile 标签分屏", func() bool { return tb.root.leaves() == 2 })
	h.a.duplicateTab(tb)
	h.tt.Frame()
	if len(h.a.tabs) != 3 || h.a.tabs[2].localProfile == nil || h.a.tabs[2].localProfile.Name != "Dev Shell" {
		t.Fatalf("duplicateTab 未保留 Profile: tabs=%d", len(h.a.tabs))
	}

	// 删除 Profile 后自动清空默认 ID
	h.a.deleteLocalProfile(profID)
	h.tt.Frame()
	if h.a.local.DefaultLocalProfileID != "" || len(h.a.local.LocalProfiles) != 0 {
		t.Fatalf("删除 Profile 后应清空列表和默认 ID: %+v", h.a.local)
	}
}

func TestBatchSnippetExecByGroupTagAndProdConfirm(t *testing.T) {
	dirB := t.TempDir()
	srvB, err := devsshd.Start(devsshd.Options{Password: testPassword, Dir: dirB})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srvB.Close() })

	h := newHarness(t)
	portA := h.a.hosts[0].Port
	portB := srvB.Addr().Port

	// 准备 4 台主机：web-1（复用默认 dev）、web-2（生产）、db-1（非生产）、sw-1（Telnet）
	web1 := hosts.Host{
		ID: "web-1", Name: "web-1", Address: "127.0.0.1", Port: portA, User: "tester",
		Password: testPassword, Group: "Web", Tags: []string{"linux", "canary"},
	}
	web2 := hosts.Host{
		ID: "web-2", Name: "web-2", Address: "127.0.0.1", Port: portB, User: "tester",
		Password: testPassword, Group: "Web", Tags: []string{"linux"}, Production: true,
	}
	db1 := hosts.Host{
		ID: "db-1", Name: "db-1", Address: "127.0.0.1", Port: portB, User: "tester",
		Password: testPassword, Group: "DB", Tags: []string{"canary"},
	}
	sw1 := hosts.Host{
		ID: "sw-1", Name: "sw-1", Address: "127.0.0.1", Port: 23, User: "admin",
		Group: "Web", Protocol: hosts.ProtocolTelnet,
	}
	snipHealth := snippet{ID: "snip-health", Name: "Health Check", Body: `echo "HOST={{env=staging}}"`}
	snipNonZero := snippet{ID: "snip-nz", Name: "NonZero Check", Body: `echo "OUT_LINE" && exit 7`}
	if err := h.a.apply(
		hostChange(web1), hostChange(web2), hostChange(db1), hostChange(sw1),
		snippetChange(snipHealth), snippetChange(snipNonZero),
	); err != nil {
		t.Fatal(err)
	}

	connectSavedHost := func(name string) *tab {
		t.Helper()
		before := len(h.a.tabs)
		h.click(name)
		h.pump("主机密钥询问 "+name, func() bool { return len(h.a.prompts) > 0 })
		h.click("信任并连接")
		h.pump("会话建立 "+name, func() bool { return len(h.a.tabs) == before+1 })
		return h.a.tabs[before]
	}

	// 预先连接信任两台 devsshd（保留 web-1 标签打开，验证复用现有连接）
	tbB := connectSavedHost("web-2")
	h.a.closeTab(tbB)
	h.tt.Frame()
	tbWeb1 := connectSavedHost("web-1")

	// 按分组 Web 打开：自动勾选 web-1、web-2，跳过 Telnet sw-1
	h.a.openBatchExecForGroup("Web")
	h.tt.Frame()
	if !h.a.batchExec.selected.PeekHas("web-1") || !h.a.batchExec.selected.PeekHas("web-2") {
		t.Fatalf("分组 Web 应自动预选 web-1 和 web-2")
	}
	if h.a.batchExec.selected.PeekHas("sw-1") || h.a.batchExec.selected.PeekHas("db-1") {
		t.Fatalf("不应选中 Telnet 主机 sw-1 或其他分组 db-1")
	}
	if len(h.a.batchExec.varValues) != 1 || h.a.batchExec.varValues[0].Peek() != "staging" {
		t.Fatalf("变量 env 应预填默认值 staging")
	}
	h.a.batchExec.varValues[0].Set("prod-check")
	h.tt.Frame()

	// 点击执行 → 生产确认弹窗拦住 → 点取消不执行
	h.click("开始批量执行")
	h.tt.Frame()
	if !h.a.batchExec.confirmProd.Peek() || h.a.batchExec.page.Peek() != 0 {
		t.Fatalf("包含生产主机时应弹出确认框且停留在配置页")
	}
	h.click("取消")
	h.tt.Frame()
	if h.a.batchExec.confirmProd.Peek() || h.a.batchExec.running.Peek() || len(h.a.batchExec.items.Peek()) != 0 {
		t.Fatalf("取消生产确认后不应启动执行")
	}

	// 再次执行并确认在生产环境执行
	h.click("开始批量执行")
	h.tt.Frame()
	h.click("确认在生产环境执行")
	h.pump("Web 分组批量执行完成", func() bool {
		return !h.a.batchExec.running.Peek() && len(h.a.batchExec.items.Peek()) == 2
	})
	for _, it := range h.a.batchExec.items.Peek() {
		if it.State != batchExecOK || it.ExitCode != 0 || !strings.Contains(it.Stdout, "HOST=prod-check") {
			t.Fatalf("主机 %s 执行结果不符: %+v", it.HostName, it)
		}
	}
	if !slices.Contains(h.a.tabs, tbWeb1) || tbWeb1.client == nil {
		t.Fatal("复用的 web-1 标签连接不应被批量执行关闭")
	}
	report := h.a.formatBatchExecReport()
	if !strings.Contains(report, "web-1") || !strings.Contains(report, "web-2") || !strings.Contains(report, "HOST=prod-check") {
		t.Fatalf("汇总报告内容不完整: %q", report)
	}

	// 按标签 canary 执行非零退出片段（均为非生产，无需确认）
	h.a.openBatchExecForTag("canary")
	h.a.selectBatchExecSnippet("snip-nz")
	h.tt.Frame()
	if !h.a.batchExec.selected.PeekHas("web-1") || !h.a.batchExec.selected.PeekHas("db-1") || h.a.batchExec.selected.PeekHas("web-2") {
		t.Fatalf("标签 canary 应预选 web-1 和 db-1 且排除 web-2")
	}
	h.click("开始批量执行")
	h.pump("canary 标签批量执行完成", func() bool {
		return !h.a.batchExec.running.Peek() && len(h.a.batchExec.items.Peek()) == 2
	})
	if h.a.batchExec.confirmProd.Peek() {
		t.Fatal("非生产标签执行不应弹出生产确认框")
	}
	for _, it := range h.a.batchExec.items.Peek() {
		if it.State != batchExecNonZero || it.ExitCode != 7 || !strings.Contains(it.Stdout, "OUT_LINE") {
			t.Fatalf("非零退出捕获不符 %s: %+v", it.HostName, it)
		}
	}

	// 锁库后应清理内存结果与命令
	h.a.lockVault()
	h.tt.Frame()
	if h.a.batchExec.open.Peek() || len(h.a.batchExec.items.Peek()) != 0 || h.a.batchExec.lastCmd != "" {
		t.Fatal("锁库后应关闭批量执行面板并清空内存记录")
	}
}
