package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/egoist/mygo/i18n"
)

var (
	localePlaceholderRe = regexp.MustCompile(`\{([a-zA-Z0-9_]+)(?:,[^}]+)?\}`)
	hanCharRe           = regexp.MustCompile(`[\p{Han}]`)
)

func loadLocaleJSON(t *testing.T, rel string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(rel)
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("parse %s: %v", rel, err)
	}
	return m
}

func localePlaceholders(s string) string {
	matches := localePlaceholderRe.FindAllStringSubmatch(s, -1)
	seen := map[string]bool{}
	var names []string
	for _, m := range matches {
		if !seen[m[1]] {
			seen[m[1]] = true
			names = append(names, m[1])
		}
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

// TestLocaleCatalogParity 验证中英文多语言目录的键集合、非空值、占位符与英文纯度一致。
func TestLocaleCatalogParity(t *testing.T) {
	zh := loadLocaleJSON(t, filepath.Join("locales", "zh-Hans.json"))
	en := loadLocaleJSON(t, filepath.Join("locales", "en.json"))

	if len(zh) == 0 {
		t.Fatal("zh-Hans.json is empty")
	}

	var onlyZh, onlyEn, emptyKeys, mismatchPH, hanInEn []string
	for k, zv := range zh {
		if strings.TrimSpace(zv) == "" {
			emptyKeys = append(emptyKeys, "zh-Hans:"+k)
		}
		ev, ok := en[k]
		if !ok {
			onlyZh = append(onlyZh, k)
			continue
		}
		if localePlaceholders(zv) != localePlaceholders(ev) {
			mismatchPH = append(mismatchPH, k+" ("+localePlaceholders(zv)+" vs "+localePlaceholders(ev)+")")
		}
	}
	for k, ev := range en {
		if strings.TrimSpace(ev) == "" {
			emptyKeys = append(emptyKeys, "en:"+k)
		}
		if _, ok := zh[k]; !ok {
			onlyEn = append(onlyEn, k)
		}
		if hanCharRe.MatchString(ev) {
			hanInEn = append(hanInEn, k+"="+ev)
		}
	}
	sort.Strings(onlyZh)
	sort.Strings(onlyEn)
	sort.Strings(emptyKeys)
	sort.Strings(mismatchPH)
	sort.Strings(hanInEn)

	if len(onlyZh) > 0 {
		t.Errorf("keys only in zh-Hans.json: %v", onlyZh)
	}
	if len(onlyEn) > 0 {
		t.Errorf("keys only in en.json: %v", onlyEn)
	}
	if len(emptyKeys) > 0 {
		t.Errorf("empty locale values: %v", emptyKeys)
	}
	if len(mismatchPH) > 0 {
		t.Errorf("placeholder mismatches: %v", mismatchPH)
	}
	if len(hanInEn) > 0 {
		t.Errorf("Chinese characters leaked into en.json: %v", hanInEn)
	}
}

func assertNoStrayHan(t *testing.T, page string, texts []string, allowedSubstrings ...string) {
	t.Helper()
	var stray []string
	for _, txt := range texts {
		if !hanCharRe.MatchString(txt) {
			continue
		}
		ok := false
		for _, allow := range allowedSubstrings {
			if allow != "" && strings.Contains(txt, allow) {
				ok = true
				break
			}
		}
		if !ok {
			stray = append(stray, txt)
		}
	}
	if len(stray) > 0 {
		t.Errorf("%s rendered unexpected Chinese UI text under en locale: %q", page, stray)
	}
}

func assertHasAllTexts(t *testing.T, page string, texts []string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		found := false
		for _, txt := range texts {
			if strings.Contains(txt, want) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("%s missing expected English text %q; got %q", page, want, texts)
		}
	}
}

// TestEnglishCatalogPagesRender 验证英文模式下主要界面与非 AI 设置页完整渲染英文且无遗漏中文 UI 文案。
func TestEnglishCatalogPagesRender(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	t.Cleanup(func() { i18n.SetLocaleFunc(func() string { return "zh-Hans" }) })

	h := newBareHarness(t)
	h.tt.Frame()

	// Welcome / sidebar
	texts := h.tt.Texts()
	assertHasAllTexts(t, "welcome", texts, "Connect to a host", "Add host", "Local terminal", "Identities", "Settings")
	assertNoStrayHan(t, "welcome", texts, defaultGroup)

	// Command palette
	h.a.openPalette()
	h.tt.Frame()
	texts = h.tt.Texts()
	assertHasAllTexts(t, "palette", texts, "Search")
	assertNoStrayHan(t, "palette", texts, defaultGroup)
	h.a.pal.open.Set(false)
	h.tt.Frame()

	// Add-host form
	h.a.openAdd()
	h.tt.Frame()
	texts = h.tt.Texts()
	assertHasAllTexts(t, "addHost", texts, "Add host", "Address", "Cancel")
	assertNoStrayHan(t, "addHost", texts, defaultGroup)
	h.a.form.open.Set(false)
	h.tt.Frame()

	// Identity panel
	h.a.openIdentities()
	h.tt.Frame()
	texts = h.tt.Texts()
	assertHasAllTexts(t, "identities", texts, "Identities")
	assertNoStrayHan(t, "identities", texts, defaultGroup)
	h.a.identityPanel.open.Set(false)
	h.tt.Frame()

	// Workspaces list and editor
	h.a.openWorkspaces()
	h.tt.Frame()
	texts = h.tt.Texts()
	assertHasAllTexts(t, "workspacesList", texts, "Workspaces", "New workspace")
	assertNoStrayHan(t, "workspacesList", texts, defaultGroup)
	h.a.startAddWorkspace()
	h.tt.Frame()
	texts = h.tt.Texts()
	assertHasAllTexts(t, "workspacesEdit", texts, "New workspace", "Tabs", "Add tab", "Save workspace")
	assertNoStrayHan(t, "workspacesEdit", texts, defaultGroup)
	h.a.workspacePanel.reset()
	h.tt.Frame()

	// Built-in editor on a temp JSON file
	tmpFile := filepath.Join(t.TempDir(), "sample.json")
	if err := os.WriteFile(tmpFile, []byte("{\"hello\": \"world\"}\n"), 0o600); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	h.a.openLocalEditor(tmpFile, "sample.json")
	h.pump("editor loaded", func() bool {
		return h.a.editor.open.Get() && !h.a.editor.loading
	})
	h.tt.Frame()
	texts = h.tt.Texts()
	assertHasAllTexts(t, "editor", texts, "sample.json", "Save")
	assertNoStrayHan(t, "editor", texts, defaultGroup, tmpFile)
	h.a.editor.open.Set(false)
	h.tt.Frame()

	// Settings non-AI tabs
	settingsChecks := []struct {
		name  string
		tab   settingsTab
		wants []string
	}{
		{"settingsGeneral", settingsTabGeneral, []string{"General", "Security", "Terminal", "Sync", "About", "Session log"}},
		{"settingsSecurity", settingsTabSecurity, []string{"Security"}},
		{"settingsTerminal", settingsTabTerminal, []string{"Terminal", "Selection", "Right-click action"}},
		{"settingsSync", settingsTabSync, []string{"Sync", "Sync backend", "Automatic sync", "Local sync folder"}},
		{"settingsAbout", settingsTabAbout, []string{"About"}},
	}
	for _, sc := range settingsChecks {
		h.a.openSettingsAt(sc.tab, false)
		h.tt.Frame()
		texts = h.tt.Texts()
		assertHasAllTexts(t, sc.name, texts, sc.wants...)
		assertNoStrayHan(t, sc.name, texts, defaultGroup)
		h.a.closeSettings()
		h.tt.Frame()
	}

	// Expanded Built-in SSH Agent section inside Settings -> Security
	h.a.openSSHAgentSettings()
	h.tt.Frame()
	texts = h.tt.Texts()
	assertHasAllTexts(t, "settingsSSHAgent", texts, "Built-in SSH Agent", "Enable built-in SSH Agent", "Ask before each signature", "Pass through system ssh-agent", "Recent signing activity")
	assertNoStrayHan(t, "settingsSSHAgent", texts, defaultGroup)
	h.a.closeSettings()
	h.tt.Frame()
}

// TestEnglishAICatalogPagesRender 验证英文模式下 AI 设置页、AI Agent 抽屉、审计弹窗与行内 AI 浮条完整渲染英文且无遗漏中文 UI 文案。
func TestEnglishAICatalogPagesRender(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	t.Cleanup(func() { i18n.SetLocaleFunc(func() string { return "zh-Hans" }) })

	h := newHarness(t)
	h.tt.Frame()

	// Settings -> AI tab (empty state + expanded rules + expanded MCP)
	h.a.openSettingsAt(settingsTabAI, false)
	h.tt.Frame()
	texts := h.tt.Texts()
	assertHasAllTexts(t, "settingsAI", texts, "Providers", "+ Add provider", "No AI providers configured", "Security policy & global rules", "MCP integration")
	assertNoStrayHan(t, "settingsAI", texts, defaultGroup)

	h.a.settingsPanel.aiShowRules.Set(true)
	h.a.settingsPanel.aiShowMCP.Set(true)
	h.tt.Frame()
	texts = h.tt.Texts()
	assertHasAllTexts(t, "settingsAIExpanded", texts, "Save security rules", "Capability tier", "Add")
	assertNoStrayHan(t, "settingsAIExpanded", texts, defaultGroup)

	// Provider editor + advanced disclosure
	h.a.addOrEditAIProvider(aiPresets[0]) // OpenAI
	h.a.settingsPanel.aiShowAdv.Set(true)
	h.tt.Frame()
	texts = h.tt.Texts()
	assertHasAllTexts(t, "settingsAIEditor", texts, "Display name", "Test connection", "Network proxy", "Reasoning effort", "Collapse")
	assertNoStrayHan(t, "settingsAIEditor", texts, defaultGroup)
	h.a.closeSettings()
	h.tt.Frame()

	// AI Agent drawer: welcome view, quick starters, composer, slash popup, mention popup, empty history
	h.a.toggleAI()
	h.tt.Frame()
	texts = h.tt.Texts()
	assertHasAllTexts(t, "aiDrawerWelcome", texts, "AI Ops Assistant", "Quick prompts:", "Use local Ollama", "Connect provider")
	assertNoStrayHan(t, "aiDrawerWelcome", texts, defaultGroup)

	h.a.ai.showSlash.Set(true)
	h.tt.Frame()
	texts = h.tt.Texts()
	assertHasAllTexts(t, "aiDrawerSlash", texts, "/inspect", "Server health check")
	assertNoStrayHan(t, "aiDrawerSlash", texts, defaultGroup)
	h.a.ai.showSlash.Set(false)

	h.a.ai.showMentions.Set(true)
	h.tt.Frame()
	texts = h.tt.Texts()
	assertHasAllTexts(t, "aiDrawerMentions", texts, "@Terminal", "@Host info")
	assertNoStrayHan(t, "aiDrawerMentions", texts, defaultGroup)
	h.a.ai.showMentions.Set(false)

	h.a.ai.showHistory.Set(true)
	h.tt.Frame()
	texts = h.tt.Texts()
	assertHasAllTexts(t, "aiDrawerHistory", texts, "Chat history", "New chat", "Back to chat")
	assertNoStrayHan(t, "aiDrawerHistory", texts, defaultGroup)
	h.a.ai.showHistory.Set(false)
	h.tt.Frame()

	// AI audit log modal
	h.a.ai.auditOpen.Set(true)
	h.tt.Frame()
	texts = h.tt.Texts()
	assertHasAllTexts(t, "aiAuditModal", texts, "AI audit log", "Copy JSONL")
	assertNoStrayHan(t, "aiAuditModal", texts, defaultGroup)
	h.a.ai.auditOpen.Set(false)
	h.tt.Frame()

	// Terminal inline AI bar on a connected session
	h.a.toggleAI()
	h.tt.Frame()
	before := len(h.a.tabs)
	h.click("dev")
	h.pump("password prompt", func() bool { return h.a.auth.open.Peek() })
	h.a.auth.secret.Set(testPassword)
	h.tt.Frame()
	h.click("Connect")
	h.pump("host key prompt", func() bool { return len(h.a.prompts) > 0 })
	h.click("Trust and connect")
	h.pump("session connected", func() bool { return len(h.a.tabs) == before+1 })
	h.a.openInlineAI()
	h.tt.Frame()
	texts = h.tt.Texts()
	assertHasAllTexts(t, "aiInlineBar", texts, "Generate")
	assertNoStrayHan(t, "aiInlineBar", texts, defaultGroup)
}

// TestEnglishDualPaneSFTPRender 验证英文模式下双栏 SFTP 选中态批量栏、已暂停传输项与来源切换菜单无遗漏中文。
func TestEnglishDualPaneSFTPRender(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	t.Cleanup(func() { i18n.SetLocaleFunc(func() string { return "zh-Hans" }) })

	h := newHarness(t)
	for name, body := range map[string]string{"one.txt": "1", "two.txt": "2"} {
		if err := os.WriteFile(filepath.Join(h.a.localDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	before := len(h.a.tabs)
	h.click("dev")
	h.pump("password prompt", func() bool { return h.a.auth.open.Peek() })
	h.a.auth.secret.Set(testPassword)
	h.tt.Frame()
	h.click("Connect")
	h.pump("host key prompt", func() bool { return len(h.a.prompts) > 0 })
	h.click("Trust and connect")
	h.pump("session connected", func() bool { return len(h.a.tabs) == before+1 })
	tb := h.a.tabs[before]
	h.a.toggleFiles()
	h.pump("dual pane loaded", func() bool {
		return tb.dir != "" && h.tt.HasText("Local one.txt") && h.tt.HasText("go.mod")
	})

	h.a.localSelected.Replace(
		filepath.Join(h.a.localDir, "one.txt"),
		filepath.Join(h.a.localDir, "two.txt"),
	)
	paused := &fileTransfer{
		id:       88001,
		kind:     transferDownload,
		fileName: "archive.tar.gz",
	}
	paused.transferred.Store(1024)
	paused.total.Store(4096)
	paused.paused.Store(true)
	paused.done.Store(true)
	tb.transfers = append(tb.transfers, paused)
	tb.emitTransfers()
	h.tt.Frame()

	texts := h.tt.Texts()
	assertHasAllTexts(t, "dualPaneEn", texts, "2 selected", "1 paused", "Paused", "archive.tar.gz")
	assertNoStrayHan(t, "dualPaneEn", texts, defaultGroup)

	h.click("Switch left pane source")
	h.tt.Frame()
	assertHasAllTexts(t, "dualPaneSourceMenuEn", h.menuItems(), "Local", "No other connected hosts")
	assertNoStrayHan(t, "dualPaneSourceMenuEn", h.menuItems(), defaultGroup)
}

// TestEnglishT8PagesRender 验证英文模式下单主机主题、本机终端 Profile 与分组批量执行页面完整渲染英文且无遗漏中文。
func TestEnglishT8PagesRender(t *testing.T) {
	i18n.SetLocaleFunc(func() string { return "en" })
	t.Cleanup(func() { i18n.SetLocaleFunc(func() string { return "zh-Hans" }) })

	h := newBareHarness(t)
	h.tt.Frame()

	// 1. Host form advanced disclosure with per-host terminal theme field
	h.a.openAdd()
	h.a.form.showSSHAdv.Set(true)
	h.tt.Frame()
	texts := h.tt.Texts()
	assertHasAllTexts(t, "hostThemeEn", texts, "Terminal theme", "Follow global setting")
	assertNoStrayHan(t, "hostThemeEn", texts, defaultGroup, "自动识别")
	h.a.closeHostForm()
	h.tt.Frame()

	// 2. Settings -> Terminal -> Local terminal profiles section and editor
	h.a.openSettingsAt(settingsTabTerminal, false)
	h.tt.Frame()
	texts = h.tt.Texts()
	assertHasAllTexts(t, "localProfilesEn", texts, "Local terminal profiles", "New profile")
	assertNoStrayHan(t, "localProfilesEn", texts, defaultGroup)
	h.a.startAddLocalProfile()
	h.tt.Frame()
	texts = h.tt.Texts()
	assertHasAllTexts(t, "localProfileEditorEn", texts, "New local terminal profile", "Profile name", "Save profile")
	assertNoStrayHan(t, "localProfileEditorEn", texts, defaultGroup)
	h.a.closeSettings()
	h.tt.Frame()

	// 3. Batch snippet execution config page, production confirmation dialog, and results page
	h.a.batchExec.open.Set(true)
	h.tt.Frame()
	texts = h.tt.Texts()
	assertHasAllTexts(t, "batchExecConfigEn", texts, "Batch run snippet", "Target hosts", "Run on selected hosts")
	assertNoStrayHan(t, "batchExecConfigEn", texts, defaultGroup)

	h.a.batchExec.confirmProdHosts = []string{"prod-web-1"}
	h.a.batchExec.confirmProd.Set(true)
	h.tt.Frame()
	texts = h.tt.Texts()
	assertHasAllTexts(t, "batchExecProdConfirmEn", texts, "Run on production hosts?", "Run on production", "Cancel")
	assertNoStrayHan(t, "batchExecProdConfirmEn", texts, defaultGroup)
	h.a.cancelBatchExecProd()
	h.tt.Frame()

	h.a.batchExec.lastSnippetName = "Health"
	h.a.batchExec.items.Set([]batchExecItem{
		{HostID: "h1", HostName: "web-1", State: batchExecOK, Stdout: "ok"},
	})
	h.a.batchExec.page.Set(1)
	h.tt.Frame()
	texts = h.tt.Texts()
	assertHasAllTexts(t, "batchExecResultsEn", texts, "Batch run: Health", "Copy report", "Exit 0")
	assertNoStrayHan(t, "batchExecResultsEn", texts, defaultGroup)
	h.a.closeBatchExec()
	h.tt.Frame()
}
