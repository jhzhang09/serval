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

// TestEnglishCatalogPagesRender 验证英文模式下主要界面与设置页（不含已延后的 AI 页）完整渲染英文且无遗漏中文 UI 文案。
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
}
