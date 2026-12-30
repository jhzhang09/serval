package main

import (
	"fmt"
	"testing"
	"time"

	"serval/core/vault"
	"serval/design"

	"github.com/egoist/mygo/ui"
)

func TestSettingsScrollAndChoiceGeometry(t *testing.T) {
	h := newHarness(t)
	h.tt.Resize(760, 420)
	h.click("设置")
	h.tt.Frame()
	h.click("终端")
	h.tt.Advance(300 * time.Millisecond)
	h.tt.Frame()

	var viewport ui.Rect
	for _, n := range h.tt.AccessAll() {
		if n.Role == ui.RoleScroll && n.Bounds.W > viewport.W {
			viewport = n.Bounds
		}
	}
	if viewport.W < 400 {
		t.Fatalf("未找到设置滚动区 %v", viewport)
	}
	first, ok := h.tt.AccessByRole(ui.RoleRadio, "11")
	last, ok2 := h.tt.AccessByRole(ui.RoleRadio, "16")
	if !ok || !ok2 {
		t.Fatal("字号选项未保留单选语义")
	}
	h.tt.MoveTo(viewport.Center())
	h.tt.Frame()
	track := (ui.ScrollbarStyle{}).Resolve(design.Theme(false)).TrackWidth
	group, ok := h.tt.AccessByRole(ui.RoleRadioGroup, "终端字号")
	if !ok || group.Bounds.W == 0 {
		t.Fatal("未找到字号分组")
	}
	// 左侧是字段名，分段按钮应紧贴自身分组的两端。
	if left, right := first.Bounds.X-group.Bounds.X, group.Bounds.X+group.Bounds.W-last.Bounds.X-last.Bounds.W; left > 4 || right > 4 {
		t.Errorf("分段控件两端留白过大，左 %.1f，右 %.1f", left, right)
	}
	if gap := viewport.X + viewport.W - group.Bounds.X - group.Bounds.W; gap < track {
		t.Errorf("滚动条会遮挡控件，右侧留白 %.1f，小于轨道宽 %.1f", gap, track)
	}
	h.click("16")
	h.tt.Key(0, ui.KeyLeft)
	h.tt.Frame()
	if h.a.settings.TerminalFontSize != 15 {
		t.Fatal("方向键应切换字号并保存")
	}
}

func TestSettingsDisclosureRevealsContent(t *testing.T) {
	h := newHarness(t)
	h.click("设置")
	h.tt.Frame()
	h.click("AI")
	h.tt.Frame()
	h.click("MCP 集成（内置 Server 与外部 MCP）")
	h.tt.Frame()
	port, ok := h.tt.AccessByRole(ui.RoleButton, "应用端口")
	if !ok || port.Offscreen || port.Bounds.H < 20 {
		t.Fatalf("展开后应用端口按钮不可见 %v", port.Bounds)
	}
}

func TestKnownHostFilterAndScrollGutter(t *testing.T) {
	h := newHarness(t)
	var changes []vault.Change
	for i := range 9 {
		host := fmt.Sprintf("[node-%02d.example]:2222", i)
		ch, err := vault.JSONChange(kindKnownHost, knownHostID(host), knownHost{Host: host, Added: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		changes = append(changes, ch)
	}
	if err := h.a.apply(changes...); err != nil {
		t.Fatal(err)
	}
	h.a.emitKnownHosts()
	h.click("设置")
	h.tt.Frame()
	h.click("安全")
	h.tt.Advance(300 * time.Millisecond)
	h.tt.Frame()
	var initView ui.Rect
	for _, n := range h.tt.AccessAll() {
		if n.Role == ui.RoleScroll && n.Bounds.W > initView.W {
			initView = n.Bounds
		}
	}
	h.tt.MoveTo(initView.Center())
	h.tt.Scroll(initView.Center(), 0, 180)
	h.tt.Frame()
	h.click("筛选已知主机")
	h.tt.Type("NODE-07")
	h.tt.Frame()
	if !h.tt.HasText("[node-07.example]:2222") || h.tt.HasText("[node-08.example]:2222") {
		t.Fatal("按地址过滤应只显示匹配主机")
	}
	h.tt.Type("-missing")
	h.tt.Frame()
	if !h.tt.HasText("没有匹配的已知主机") {
		t.Fatal("未显示无匹配提示")
	}
	h.click("终端")
	h.tt.Frame()
	h.click("安全")
	h.tt.Frame()
	if !h.tt.HasText("[node-08.example]:2222") {
		t.Fatal("重新进入安全页应清除过滤")
	}
	var view ui.Rect
	for _, n := range h.tt.AccessAll() {
		if n.Role == ui.RoleScroll && n.Bounds.W > view.W {
			view = n.Bounds
		}
	}
	h.tt.MoveTo(view.Center())
	h.tt.Scroll(view.Center(), 0, 1000)
	h.tt.Frame()
	last, ok := h.tt.AccessNamed("[node-08.example]:2222")
	if !ok || last.Offscreen {
		t.Fatal("滚动后应能看到最后一台主机")
	}
	count := 0
	for _, n := range h.tt.AccessAll() {
		if n.Role == ui.RoleButton && n.Name == "删除" && !n.Offscreen {
			count++
			if gap := view.X + view.W - n.Bounds.X - n.Bounds.W; gap < design.ScrollGutter {
				t.Errorf("删除按钮侵入滚动条区域，留白 %.1f", gap)
			}
		}
	}
	if count == 0 {
		t.Fatal("缺少已知主机操作按钮")
	}
}

func TestConfigEditorsShortWindow(t *testing.T) {
	for _, tc := range []struct{ panel, add, save string }{
		{"代理", "添加代理", "添加"},
		{"片段", "新建片段", "保存片段"},
		{"端口转发", "添加转发", "保存转发"},
		{"密钥", "添加私钥", "添加"},
	} {
		t.Run(tc.panel, func(t *testing.T) {
			h := newHarness(t)
			h.tt.Resize(760, 420)
			h.click(tc.panel)
			h.tt.Frame()
			h.click(tc.add)
			h.tt.Advance(300 * time.Millisecond)
			h.tt.Frame()
			for _, label := range []string{"返回", tc.save} {
				b, ok := h.tt.AccessByRole(ui.RoleButton, label)
				if !ok || b.Offscreen || b.Bounds.H < 20 || b.Bounds.Y+b.Bounds.H > 420 {
					t.Fatalf("短窗口下 %s 不可见 %v", label, b.Bounds)
				}
			}
		})
	}
}

func TestConfigDisclosureKeepsDraftAndHeader(t *testing.T) {
	h := newHarness(t)
	h.a.openAISettings()
	h.tt.Frame()
	h.tt.Advance(300 * time.Millisecond)
	const rules = "安全策略与全局规则"
	const mcp = "MCP 集成（内置 Server 与外部 MCP）"
	p := &h.a.settingsPanel
	h.click(rules)
	h.tt.Frame()
	p.aiRulesDraft.Set("保留这段未保存输入")
	h.tt.Key(0, ui.KeySpace)
	h.tt.Frame()
	if p.aiShowRules.Peek() {
		t.Fatal("空格应收起规则")
	}
	h.tt.Key(0, ui.KeyEnter)
	h.tt.Frame()
	if !p.aiShowRules.Peek() || p.aiRulesDraft.Peek() != "保留这段未保存输入" || h.a.settings.AIRules != "" {
		t.Error("折叠后应保留草稿且不自动保存")
	}
	h.tt.Key(0, ui.KeySpace)
	h.tt.Frame()
	h.click(mcp)
	h.tt.Frame()
	p.aiMCPPortText.Set("24680")
	h.tt.Key(0, ui.KeySpace)
	h.tt.Frame()
	h.tt.Key(0, ui.KeyEnter)
	h.tt.Frame()
	if p.aiMCPPortText.Peek() != "24680" {
		t.Error("折叠后不应重置端口输入")
	}
	h.a.closeSettings()
	h.tt.Frame()
	h.a.openAISettings()
	h.tt.Frame()
	if p.aiRulesDraft.Peek() != "" || p.aiMCPPortText.Peek() == "24680" {
		t.Fatal("关闭设置后应丢弃未提交草稿")
	}
}

func shortAISettings(t *testing.T) (*harness, ui.Rect) {
	t.Helper()
	h := newHarness(t)
	h.tt.Resize(760, 420)
	h.a.openAISettings()
	h.tt.Frame()
	h.tt.Advance(300 * time.Millisecond)
	h.tt.Frame()
	var view ui.Rect
	for _, el := range h.tt.AccessAll() {
		if el.Role == ui.RoleScroll && el.Bounds.W > view.W {
			view = el.Bounds
		}
	}
	if view.W < 400 {
		t.Fatal("未找到 AI 设置滚动区")
	}
	h.tt.Scroll(view.Center(), 0, 800)
	h.tt.Frame()
	return h, view
}

// 最小窗口下，标题不能随着展开滚出视口。多组同时打开时键盘仍能沿标题导航。
func TestConfigDisclosureShortWindowNavigation(t *testing.T) {
	h, viewport := shortAISettings(t)
	const rules = "安全策略与全局规则"
	const mcp = "MCP 集成（内置 Server 与外部 MCP）"
	header := func(title string, expanded bool) ui.Rect {
		t.Helper()
		el, ok := h.tt.AccessByRole(ui.RoleDisclosure, title)
		if !ok || el.Expanded != expanded || el.Offscreen || el.Bounds.H < 39 || el.Bounds.W < viewport.W-32 {
			t.Fatalf("%s 应为完整可见的折叠标题，expanded=%v，bounds=%v，viewport=%v", title, el.Expanded, el.Bounds, viewport)
		}
		return el.Bounds
	}
	r := header(rules, false)
	h.tt.ClickAt(ui.Point{X: r.X + r.W - 12, Y: r.Y + r.H/2})
	h.tt.Frame()
	r = header(rules, true)
	first, ok := h.tt.Find("全局 Agent 规则（随保险库同步）")
	if !ok || first.Y < r.Y+r.H-1 || first.Y > r.Y+r.H+16 {
		t.Fatalf("标题和首项应连续显示，标题 %v，首项 %v", r, first)
	}
	h.tt.Key(0, ui.KeyDown)
	h.tt.Frame()
	if !h.tt.Focused(mcp) {
		t.Fatal("下方向键应切到下一组标题")
	}
	h.tt.Key(0, ui.KeyEnter)
	h.tt.Frame()
	header(mcp, true)
	if !h.a.settingsPanel.aiShowRules.Peek() {
		t.Fatal("展开第二组不应收起第一组")
	}
	h.tt.Key(0, ui.KeySpace)
	h.tt.Frame()
	header(mcp, false)
	if !h.tt.Focused(mcp) || h.tt.HasText("应用端口") {
		t.Fatal("折叠后应移除正文并保留标题焦点")
	}
	h.tt.Key(0, ui.KeyUp)
	h.tt.Frame()
	header(rules, true)
	if !h.tt.Focused(rules) {
		t.Fatal("上方向键应返回上一组标题")
	}
}

func TestDisclosureCanCollapseAfterScrolling(t *testing.T) {
	h, view := shortAISettings(t)
	const title = "安全策略与全局规则"
	h.click(title)
	h.tt.Frame()
	h.tt.Scroll(ui.Point{X: view.X + 5, Y: view.Y + 80}, 0, 150)
	h.tt.Frame()
	header, ok := h.tt.AccessByRole(ui.RoleDisclosure, title)
	if !ok || header.Offscreen || header.Bounds.H < 40 {
		t.Fatalf("向下滚动时应能直接收起当前组，标题 %v", header.Bounds)
	}
	h.tt.ClickAt(header.Bounds.Center())
	h.tt.Frame()
	header, ok = h.tt.AccessByRole(ui.RoleDisclosure, title)
	if !ok || header.Offscreen || header.Expanded || !header.Focused || h.tt.HasText("保存安全规则") {
		t.Fatal("收起后标题应可见并保留焦点，内容应卸载")
	}
}

func TestDisclosureKeyboardRevealsFirstField(t *testing.T) {
	h, view := shortAISettings(t)
	const title = "安全策略与全局规则"
	h.click(title)
	h.tt.Frame()
	h.tt.Scroll(ui.Point{X: view.X + 5, Y: view.Y + 80}, 0, 160)
	h.tt.Frame()
	h.tt.Key(0, ui.KeyTab)
	h.tt.Frame()
	h.tt.Frame()
	header, _ := h.tt.AccessByRole(ui.RoleDisclosure, title)
	for _, f := range h.tt.AccessAll() {
		if f.Focused && f.Multiline {
			if f.Offscreen || f.Bounds.Y < header.Bounds.Y+header.Bounds.H-1 {
				t.Fatalf("标题遮挡了键盘焦点，标题 %v 输入框 %v", header.Bounds, f.Bounds)
			}
			return
		}
	}
	t.Fatal("Tab 未进入第一项")
}

func TestSerialDisclosureControlSpacing(t *testing.T) {
	h := newHarness(t)
	h.a.openAdd()
	h.a.form.protoIdx.Set(2)
	h.tt.Advance(300 * time.Millisecond)
	h.tt.Frame()
	h.click("高级串口参数")
	h.tt.Frame()
	header, ok := h.tt.AccessByRole(ui.RoleDisclosure, "高级串口参数")
	if !ok || !header.Expanded {
		t.Fatal("串口分组未展开")
	}
	right := header.Bounds.X + header.Bounds.W
	var prev float32
	for _, name := range []string{"波特率", "数据位", "校验", "停止位"} {
		item, ok := h.tt.AccessByRole(ui.RolePopUpButton, name)
		if !ok || item.Offscreen || item.Bounds.W < 90 {
			t.Fatalf("%s 下拉框应完整可见 %v", name, item.Bounds)
		}
		end := item.Bounds.X + item.Bounds.W
		if end > right+1 {
			t.Errorf("%s 右缘 %.1f 越过分组右缘 %.1f", name, end, right)
		}
		if name != "波特率" {
			if gap := item.Bounds.X - prev; gap < 7.5 {
				t.Errorf("%s 与前一列间距不足，实际 %.1f", name, gap)
			}
			prev = end
		}
	}
}
