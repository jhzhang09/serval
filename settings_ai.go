package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"maps"
	"net"
	"net/url"
	"regexp"
	"serval/core/ai"
	"serval/core/aimcp"
	"serval/core/hosts"
	"serval/core/vault"
	"serval/design"
	"serval/locales"
	"slices"
	"strconv"
	"strings"
	"time"
)

type aiPreset struct {
	ID      string
	Name    string
	Short   string
	BaseURL string
}

var aiPresets = []aiPreset{
	{ID: "openai", Name: "OpenAI", Short: "OA", BaseURL: "https://api.openai.com/v1"},
	{ID: "anthropic", Name: "Claude (Anthropic)", Short: "CL", BaseURL: "https://api.anthropic.com/v1"},
	{ID: "deepseek", Name: "DeepSeek", Short: "DS", BaseURL: "https://api.deepseek.com/v1"},
	{ID: "qwen", Name: "通义千问", Short: "QW", BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1"},
	{ID: "kimi", Name: "Kimi", Short: "KM", BaseURL: "https://api.moonshot.cn/v1"},
	{ID: "google", Name: "Google", Short: "GG", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai"},
	{ID: "minimax", Name: "MiniMax", Short: "MM", BaseURL: "https://api.minimaxi.com/v1"},
	{ID: "ollama", Name: "Ollama", Short: "OL", BaseURL: "http://localhost:11434/v1"},
	{ID: "openrouter", Name: "OpenRouter", Short: "OR", BaseURL: "https://openrouter.ai/api/v1"},
	{ID: "zhipu", Name: "智谱 GLM", Short: "ZP", BaseURL: "https://open.bigmodel.cn/api/paas/v4"},
	{ID: "doubao", Name: "豆包", Short: "DB", BaseURL: "https://ark.cn-beijing.volces.com/api/v3"},
	{ID: "mimo", Name: "小米 MiMo", Short: "MI", BaseURL: "https://api.xiaomimimo.com/v1"},
	{ID: "custom", Name: "自定义", Short: "AI", BaseURL: ""},
}

func (pr aiPreset) displayName() string {
	switch pr.ID {
	case "qwen":
		return locales.AiPresetQwen()
	case "zhipu":
		return locales.AiPresetZhipu()
	case "doubao":
		return locales.AiPresetDoubao()
	case "mimo":
		return locales.AiPresetMimo()
	case "custom":
		return locales.AiPresetCustom()
	default:
		return pr.Name
	}
}

func aiPresetByID(id string) (aiPreset, bool) {
	for _, pr := range aiPresets {
		if pr.ID == id {
			return pr, true
		}
	}
	return aiPreset{}, false
}

func providerIDFor(name, baseURL string) string {
	lowURL := strings.ToLower(strings.TrimSpace(baseURL))
	switch {
	case strings.Contains(lowURL, "anthropic"):
		return "anthropic"
	case strings.Contains(lowURL, "deepseek"):
		return "deepseek"
	case strings.Contains(lowURL, "dashscope") || strings.Contains(lowURL, "aliyuncs"):
		return "qwen"
	case strings.Contains(lowURL, "moonshot"):
		return "kimi"
	case strings.Contains(lowURL, "generativelanguage.googleapis.com"):
		return "google"
	case strings.Contains(lowURL, "minimax"):
		return "minimax"
	case strings.Contains(lowURL, ":11434") || strings.Contains(lowURL, "ollama"):
		return "ollama"
	case strings.Contains(lowURL, "openrouter"):
		return "openrouter"
	case strings.Contains(lowURL, "bigmodel"):
		return "zhipu"
	case strings.Contains(lowURL, "volces"):
		return "doubao"
	case strings.Contains(lowURL, "xiaomimimo"):
		return "mimo"
	case strings.Contains(lowURL, "openai"):
		return "openai"
	}
	lowName := strings.ToLower(strings.TrimSpace(name))
	switch lowName {
	case "deepseek":
		return "deepseek"
	case "anthropic", "claude", "claude (anthropic)":
		return "anthropic"
	case "openai":
		return "openai"
	case "通义千问", "qwen":
		return "qwen"
	case "kimi", "moonshot":
		return "kimi"
	case "google", "google ai", "google gemini", "gemini":
		return "google"
	case "minimax":
		return "minimax"
	case "ollama":
		return "ollama"
	case "openrouter":
		return "openrouter"
	case "智谱 glm", "智谱", "zhipu":
		return "zhipu"
	case "豆包", "doubao":
		return "doubao"
	case "小米 mimo", "xiaomi mimo", "mimo":
		return "mimo"
	default:
		return "custom"
	}
}

func inferAIProviderName(baseURL string) string {
	if id := providerIDFor("", baseURL); id != "custom" {
		if pr, ok := aiPresetByID(id); ok {
			return pr.Name
		}
	}
	return "自定义"
}

func providerShortLabel(prof aiProfile) string {
	if pr, ok := aiPresetByID(prof.ID); ok && pr.Short != "" {
		return pr.Short
	}
	pid := providerIDFor(prof.Name, prof.BaseURL)
	if pr, ok := aiPresetByID(pid); ok && pr.Short != "" {
		return pr.Short
	}
	return "AI"
}

func mergeModelLists(lists ...[]string) []string {
	var out []string
	seen := map[string]bool{}
	for _, list := range lists {
		for _, item := range list {
			m := strings.TrimSpace(item)
			if m == "" || seen[m] {
				continue
			}
			seen[m] = true
			out = append(out, m)
		}
	}
	return out
}

func normalizeAIProfile(prof aiProfile) aiProfile {
	baseURL := strings.TrimSpace(prof.BaseURL)
	if baseURL == "" {
		if pr, ok := aiPresetByID(prof.ID); ok && pr.BaseURL != "" {
			baseURL = pr.BaseURL
		}
	}
	name := strings.TrimSpace(prof.Name)
	if name == "" {
		if pr, ok := aiPresetByID(prof.ID); ok && prof.ID != "custom" {
			name = pr.Name
		} else if baseURL != "" {
			name = inferAIProviderName(baseURL)
		} else {
			name = "自定义"
		}
	}
	id := strings.TrimSpace(prof.ID)
	if id == "" {
		id = providerIDFor(name, baseURL)
	} else if !strings.HasPrefix(id, "custom-") {
		if _, ok := aiPresetByID(id); !ok {
			if inferred := providerIDFor(name, baseURL); inferred != "custom" {
				id = inferred
			}
		}
	}
	return aiProfile{
		ID:               id,
		Name:             name,
		BaseURL:          baseURL,
		Model:            strings.TrimSpace(prof.Model),
		APIKey:           strings.TrimSpace(prof.APIKey),
		Models:           mergeModelLists(prof.Models),
		Disabled:         prof.Disabled,
		ProxyID:          prof.ProxyID,
		Headers:          prof.Headers,
		ContextWindow:    prof.ContextWindow,
		MaxSteps:         prof.MaxSteps,
		ReasoningEffort:  prof.ReasoningEffort,
		ToolsUnsupported: prof.ToolsUnsupported,
	}
}

func isAIProfileConfigured(prof aiProfile) bool {
	if strings.TrimSpace(prof.APIKey) != "" {
		return true
	}
	baseURL := strings.TrimSpace(prof.BaseURL)
	return baseURL != "" && ai.IsLocalEndpoint(baseURL)
}

func isAIProfileActive(prof aiProfile) bool {
	return !prof.Disabled && isAIProfileConfigured(prof)
}

func dedupAIProfiles(profiles []aiProfile, activeID string) ([]aiProfile, string) {
	if len(profiles) == 0 {
		return nil, ""
	}
	type slot struct {
		profile aiProfile
		active  bool
	}
	slots := make(map[string]*slot, len(profiles))
	var order []string
	var resolvedActive string

	for _, raw := range profiles {
		isActive := activeID != "" && raw.ID == activeID
		pid := strings.TrimSpace(raw.ID)
		if !strings.HasPrefix(pid, "custom-") {
			if _, ok := aiPresetByID(pid); !ok {
				if inferred := providerIDFor(raw.Name, raw.BaseURL); inferred != "custom" {
					pid = inferred
				} else if pid == "" {
					pid = "custom"
				}
			}
		}
		if isActive {
			resolvedActive = pid
		}
		cur, exists := slots[pid]
		if !exists {
			s := &slot{
				profile: aiProfile{
					ID:               pid,
					Name:             strings.TrimSpace(raw.Name),
					BaseURL:          strings.TrimSpace(raw.BaseURL),
					Model:            strings.TrimSpace(raw.Model),
					APIKey:           strings.TrimSpace(raw.APIKey),
					Models:           mergeModelLists(raw.Models),
					Disabled:         raw.Disabled,
					ProxyID:          raw.ProxyID,
					Headers:          raw.Headers,
					ContextWindow:    raw.ContextWindow,
					MaxSteps:         raw.MaxSteps,
					ReasoningEffort:  raw.ReasoningEffort,
					ToolsUnsupported: raw.ToolsUnsupported,
				},
				active: isActive,
			}
			if s.profile.Name == "" {
				if pr, ok := aiPresetByID(pid); ok && pid != "custom" {
					s.profile.Name = pr.Name
				} else {
					s.profile.Name = inferAIProviderName(s.profile.BaseURL)
				}
			}
			slots[pid] = s
			order = append(order, pid)
			continue
		}

		mergedModels := mergeModelLists(cur.profile.Models, raw.Models)
		newKey := strings.TrimSpace(raw.APIKey)
		replace := false
		switch {
		case isActive:
			replace = true
		case !cur.active && (newKey != "" || cur.profile.APIKey == ""):
			replace = true
		}
		if replace {
			fallbackKey := cur.profile.APIKey
			cur.profile = aiProfile{
				ID:               pid,
				Name:             strings.TrimSpace(raw.Name),
				BaseURL:          strings.TrimSpace(raw.BaseURL),
				Model:            strings.TrimSpace(raw.Model),
				APIKey:           newKey,
				Models:           mergedModels,
				Disabled:         raw.Disabled,
				ProxyID:          raw.ProxyID,
				Headers:          raw.Headers,
				ContextWindow:    raw.ContextWindow,
				MaxSteps:         raw.MaxSteps,
				ReasoningEffort:  raw.ReasoningEffort,
				ToolsUnsupported: raw.ToolsUnsupported,
			}
			if cur.profile.APIKey == "" {
				cur.profile.APIKey = fallbackKey
			}
			if cur.profile.Name == "" {
				if pr, ok := aiPresetByID(pid); ok && pid != "custom" {
					cur.profile.Name = pr.Name
				} else {
					cur.profile.Name = inferAIProviderName(cur.profile.BaseURL)
				}
			}
			if isActive {
				cur.active = true
			}
		} else {
			cur.profile.Models = mergedModels
			if cur.profile.APIKey == "" && newKey != "" {
				cur.profile.APIKey = newKey
			}
		}
	}

	out := make([]aiProfile, 0, len(order))
	for _, pid := range order {
		out = append(out, slots[pid].profile)
	}
	if resolvedActive == "" && activeID != "" {
		if _, ok := slots[activeID]; ok {
			resolvedActive = activeID
		}
	}
	return out, resolvedActive
}

func (a *app) startEditingAIProfile(prof aiProfile) {
	p := &a.settingsPanel
	norm := normalizeAIProfile(prof)
	a.aiFetchSeq++
	p.aiFetchBusy.Set(false)
	p.editingProfileID.Set(norm.ID)
	p.aiProfileName.Set(norm.Name)
	p.aiBaseURL.Set(norm.BaseURL)
	p.aiModel.Set(norm.Model)
	p.aiKey.Set(norm.APIKey)
	proxyIdx := 0
	if norm.ProxyID != "" {
		for i, pr := range a.proxies {
			if pr.ID == norm.ProxyID {
				proxyIdx = i + 1
				break
			}
		}
	}
	p.aiProxyIdx.Set(proxyIdx)
	reasonIdx := 0
	switch norm.ReasoningEffort {
	case "low":
		reasonIdx = 1
	case "medium":
		reasonIdx = 2
	case "high":
		reasonIdx = 3
	}
	p.aiReasoningIdx.Set(reasonIdx)
	if norm.ContextWindow > 0 {
		p.aiContextWinText.Set(strconv.Itoa(norm.ContextWindow))
	} else {
		p.aiContextWinText.Set("")
	}
	if norm.MaxSteps > 0 {
		p.aiMaxStepsText.Set(strconv.Itoa(norm.MaxSteps))
	} else {
		p.aiMaxStepsText.Set("")
	}
	p.aiHeadersText.Set(formatAIHeadersText(norm.Headers))
	p.aiToolsUnsupported.Set(norm.ToolsUnsupported)
	p.aiShowAdv.Set(norm.ProxyID != "" || norm.ReasoningEffort != "" || norm.ContextWindow > 0 || norm.MaxSteps > 0 || len(norm.Headers) > 0 || norm.ToolsUnsupported)
	models := mergeModelLists(norm.Models)
	p.aiModels.Set(models)
	p.aiManualModel.Set(len(models) == 0)
	p.aiTestMsg.Set("")
	if len(models) == 0 && (norm.APIKey != "" || (norm.BaseURL != "" && ai.IsLocalEndpoint(norm.BaseURL))) {
		a.fetchAIModels(false)
	}
}

func (a *app) toggleEditAIProfile(id string) {
	p := &a.settingsPanel
	if p.editingProfileID.Peek() == id {
		a.commitAISettings()
		p.editingProfileID.Set("")
		p.aiTestMsg.Set("")
		return
	}
	if p.editingProfileID.Peek() != "" {
		a.commitAISettings()
		if p.err.Peek() != "" {
			return
		}
	}
	profiles, _ := dedupAIProfiles(a.settings.AIProfiles, a.settings.ActiveAIProfile)
	for _, prof := range profiles {
		if prof.ID == id {
			a.startEditingAIProfile(prof)
			return
		}
	}
}

func (a *app) addOrEditAIProvider(preset aiPreset) {
	p := &a.settingsPanel
	if p.editingProfileID.Peek() != "" && strings.TrimSpace(p.aiKey.Peek()) != "" && a.vault != nil && a.vault.State() == vault.Unprotected {
		a.requireProtection(func() { a.addOrEditAIProvider(preset) })
		return
	}
	if p.editingProfileID.Peek() != "" {
		a.commitAISettings()
		if p.err.Peek() != "" {
			return
		}
	}

	profiles, activeID := dedupAIProfiles(a.settings.AIProfiles, a.settings.ActiveAIProfile)
	if preset.ID != "custom" {
		for _, prof := range profiles {
			if prof.ID == preset.ID {
				a.startEditingAIProfile(prof)
				return
			}
		}
	}

	id := preset.ID
	if id == "custom" {
		id = fmt.Sprintf("custom-%d", time.Now().UnixNano())
	}
	newProf := aiProfile{
		ID:      id,
		Name:    preset.displayName(),
		BaseURL: preset.BaseURL,
	}
	profiles = append(profiles, newProf)

	next := a.settings
	next.AIProfiles = profiles
	if activeID == "" && isAIProfileConfigured(newProf) {
		activeID = newProf.ID
		next.AIBaseURL = newProf.BaseURL
		next.AIModel = newProf.Model
		next.AIKey = newProf.APIKey
	}
	next.ActiveAIProfile = activeID
	if err := a.saveSettings(next); err != nil {
		p.err.Set(err.Error())
		return
	}
	a.startEditingAIProfile(newProf)
}

func (a *app) toggleAIProfileInSettings(id string, on bool) {
	p := &a.settingsPanel
	if p.editingProfileID.Peek() == id {
		a.commitAISettings()
		if p.err.Peek() != "" {
			return
		}
	}
	profiles, activeID := dedupAIProfiles(a.settings.AIProfiles, a.settings.ActiveAIProfile)
	idx := slices.IndexFunc(profiles, func(prof aiProfile) bool { return prof.ID == id })
	if idx < 0 {
		return
	}
	if on && !isAIProfileConfigured(profiles[idx]) {
		profiles[idx].Disabled = false
		next := a.settings
		next.AIProfiles = profiles
		_ = a.saveSettings(next)
		a.startEditingAIProfile(profiles[idx])
		p.aiTestOK.Set(false)
		p.aiTestMsg.Set(locales.AiSetNeedAPIKey())
		return
	}

	profiles[idx].Disabled = !on
	if !on && activeID == id {
		activeID = ""
		for _, pr := range profiles {
			if isAIProfileActive(pr) {
				activeID = pr.ID
				break
			}
		}
	} else if on {
		curActiveIdx := slices.IndexFunc(profiles, func(pr aiProfile) bool { return pr.ID == activeID })
		if activeID == "" || curActiveIdx < 0 || !isAIProfileActive(profiles[curActiveIdx]) {
			activeID = id
		}
	}

	next := a.settings
	next.AIProfiles = profiles
	next.ActiveAIProfile = activeID
	next.AIBaseURL = ""
	next.AIModel = ""
	next.AIKey = ""
	for _, pr := range profiles {
		if pr.ID == activeID {
			norm := normalizeAIProfile(pr)
			next.AIBaseURL = norm.BaseURL
			next.AIModel = norm.Model
			next.AIKey = norm.APIKey
			break
		}
	}
	if err := a.saveSettings(next); err != nil {
		p.err.Set(err.Error())
	}
}

func (a *app) deleteAIProfileInSettings(id string) {
	p := &a.settingsPanel
	profiles, activeID := dedupAIProfiles(a.settings.AIProfiles, a.settings.ActiveAIProfile)
	var kept []aiProfile
	deletedName := ""
	for _, prof := range profiles {
		if prof.ID != id {
			kept = append(kept, prof)
		} else {
			deletedName = normalizeAIProfile(prof).Name
		}
	}

	next := a.settings
	next.AIProfiles = kept
	if activeID == id {
		next.ActiveAIProfile = ""
		next.AIBaseURL = ""
		next.AIModel = ""
		next.AIKey = ""
		for _, prof := range kept {
			if isAIProfileActive(prof) {
				norm := normalizeAIProfile(prof)
				next.ActiveAIProfile = norm.ID
				next.AIBaseURL = norm.BaseURL
				next.AIModel = norm.Model
				next.AIKey = norm.APIKey
				break
			}
		}
	}
	if err := a.saveSettings(next); err != nil {
		p.err.Set(err.Error())
		return
	}
	if deletedName != "" {
		a.toast(ui.Toast{Title: locales.AiSetDeletedNamed(deletedName)})
	} else {
		a.toast(ui.Toast{Title: locales.AiSetDeleted()})
	}

	if p.editingProfileID.Peek() == id || len(kept) == 0 {
		if a.aiFetchTimer != nil {
			a.aiFetchTimer.Stop()
			a.aiFetchTimer = nil
		}
		a.aiFetchSeq++
		p.aiFetchBusy.Set(false)
		p.editingProfileID.Set("")
		p.aiProfileName.Set("")
		p.aiBaseURL.Set("")
		p.aiModel.Set("")
		p.aiKey.Set("")
		p.aiModels.Set(nil)
		p.aiManualModel.Set(false)
		p.aiTestMsg.Set("")
	}
}

func (a *app) commitAISettings() {
	p := &a.settingsPanel
	if !p.open.Peek() && !p.active {
		return
	}
	baseURL := strings.TrimSpace(p.aiBaseURL.Peek())
	model := strings.TrimSpace(p.aiModel.Peek())
	key := strings.TrimSpace(p.aiKey.Peek())
	name := strings.TrimSpace(p.aiProfileName.Peek())

	profiles, activeID := dedupAIProfiles(a.settings.AIProfiles, a.settings.ActiveAIProfile)

	// 若未展开任何卡片，仅当测试或外部直接向草稿字段写入了值时才落盘。
	if p.editingProfileID.Peek() == "" {
		if baseURL == "" && model == "" && key == "" && name == "" {
			return
		}
		if len(profiles) > 0 && activeID != "" {
			p.editingProfileID.Set(activeID)
		} else {
			if baseURL == "" {
				baseURL = ai.DefaultBaseURL
			}
			if name == "" {
				name = inferAIProviderName(baseURL)
			}
			p.editingProfileID.Set(providerIDFor(name, baseURL))
			p.aiProfileName.Set(name)
			p.aiBaseURL.Set(baseURL)
		}
	}

	editingID := p.editingProfileID.Peek()
	idx := slices.IndexFunc(profiles, func(prof aiProfile) bool { return prof.ID == editingID })
	if idx < 0 && baseURL == "" && model == "" && key == "" {
		return
	}

	hdrs := parseAIHeadersText(p.aiHeadersText.Peek())
	if (key != "" || len(hdrs) > 0) && a.vault != nil && a.vault.State() == vault.Unprotected {
		a.requireProtection(func() { a.commitAISettings() })
		return
	}

	if idx >= 0 {
		if baseURL == "" {
			baseURL = profiles[idx].BaseURL
		}
		if name == "" {
			name = profiles[idx].Name
		}
	}
	if baseURL == "" {
		if pr, ok := aiPresetByID(editingID); ok && pr.BaseURL != "" {
			baseURL = pr.BaseURL
		} else {
			baseURL = ai.DefaultBaseURL
		}
	}
	if name == "" {
		if pr, ok := aiPresetByID(editingID); ok && editingID != "custom" {
			name = pr.Name
		} else {
			name = inferAIProviderName(baseURL)
		}
	}

	disabled := false
	if idx >= 0 {
		disabled = profiles[idx].Disabled
	}
	var proxyID string
	proxyIdx := p.aiProxyIdx.Peek()
	if proxyIdx > 0 && proxyIdx-1 < len(a.proxies) {
		proxyID = a.proxies[proxyIdx-1].ID
	}
	var reasoning string
	switch p.aiReasoningIdx.Peek() {
	case 1:
		reasoning = "low"
	case 2:
		reasoning = "medium"
	case 3:
		reasoning = "high"
	}
	ctxWin, _ := strconv.Atoi(strings.TrimSpace(p.aiContextWinText.Peek()))
	maxSteps, _ := strconv.Atoi(strings.TrimSpace(p.aiMaxStepsText.Peek()))

	updated := aiProfile{
		ID:               editingID,
		Name:             name,
		BaseURL:          baseURL,
		Model:            model,
		APIKey:           key,
		Models:           mergeModelLists(p.aiModels.Peek()),
		Disabled:         disabled,
		ProxyID:          proxyID,
		Headers:          hdrs,
		ContextWindow:    ctxWin,
		MaxSteps:         maxSteps,
		ReasoningEffort:  reasoning,
		ToolsUnsupported: p.aiToolsUnsupported.Peek(),
	}

	wasActive := activeID == updated.ID
	if activeID == "" && isAIProfileActive(updated) {
		activeID = updated.ID
		wasActive = true
	}

	if idx >= 0 {
		old := profiles[idx]
		if old.Name == updated.Name &&
			old.BaseURL == updated.BaseURL &&
			old.Model == updated.Model &&
			old.APIKey == updated.APIKey &&
			old.Disabled == updated.Disabled &&
			old.ProxyID == updated.ProxyID &&
			old.ContextWindow == updated.ContextWindow &&
			old.MaxSteps == updated.MaxSteps &&
			old.ReasoningEffort == updated.ReasoningEffort &&
			old.ToolsUnsupported == updated.ToolsUnsupported &&
			maps.Equal(old.Headers, updated.Headers) &&
			slices.Equal(old.Models, updated.Models) &&
			a.settings.ActiveAIProfile == activeID &&
			len(profiles) == len(a.settings.AIProfiles) &&
			(!wasActive || (a.settings.AIBaseURL == updated.BaseURL && a.settings.AIModel == updated.Model && a.settings.AIKey == updated.APIKey)) {
			return
		}
		profiles[idx] = updated
	} else {
		profiles = append(profiles, updated)
	}

	next := a.settings
	next.AIProfiles = profiles
	next.ActiveAIProfile = activeID
	if wasActive {
		next.AIBaseURL = updated.BaseURL
		next.AIModel = updated.Model
		next.AIKey = updated.APIKey
	}
	if err := a.saveSettings(next); err != nil {
		p.err.Set(err.Error())
	}
}

func (a *app) scheduleAIKeyModelRefresh() {
	if a.aiFetchTimer != nil {
		a.aiFetchTimer.Stop()
	}
	a.aiFetchTimer = time.AfterFunc(450*time.Millisecond, func() {
		a.post(func() {
			p := &a.settingsPanel
			if !p.open.Peek() || p.editingProfileID.Peek() == "" || strings.TrimSpace(p.aiKey.Peek()) == "" {
				return
			}
			a.commitAISettings()
			a.fetchAIModels(false)
		})
	})
}

func (a *app) fetchAIModels(manual bool) {
	p := &a.settingsPanel
	editingID := p.editingProfileID.Peek()
	baseURL := strings.TrimSpace(p.aiBaseURL.Peek())
	if baseURL == "" && editingID != "" {
		if pr, ok := aiPresetByID(editingID); ok {
			baseURL = pr.BaseURL
		}
	}
	if baseURL == "" {
		if manual {
			p.aiTestOK.Set(false)
			p.aiTestMsg.Set(locales.AiSetNeedBaseURL())
		}
		return
	}
	key := strings.TrimSpace(p.aiKey.Peek())
	if key == "" && !ai.IsLocalEndpoint(baseURL) {
		if manual {
			p.aiTestOK.Set(false)
			p.aiTestMsg.Set(locales.AiSetNeedAPIKeyForModels())
		}
		return
	}

	a.aiFetchSeq++
	seq := a.aiFetchSeq
	targetID := editingID
	p.aiFetchBusy.Set(true)
	if manual {
		p.aiTestMsg.Set("")
	}

	proxyURL, headers := a.draftAIProxyAndHeaders()
	client := ai.NewClient(ai.Config{
		BaseURL:  baseURL,
		APIKey:   key,
		ProxyURL: proxyURL,
		Headers:  headers,
		Timeout:  8 * time.Second,
	})
	parentCtx := a.vaultContext()
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 8*time.Second)
		models, err := client.ListModels(ctx)
		cancel()
		a.post(func() {
			p := &a.settingsPanel
			if !p.open.Peek() || seq != a.aiFetchSeq {
				return
			}
			p.aiFetchBusy.Set(false)
			if err != nil {
				if manual {
					p.aiTestOK.Set(false)
					p.aiTestMsg.Set(locales.AiSetFetchModelsFailed(friendlyAIError(err)))
				}
				return
			}
			ordered := mergeModelLists(models)
			p.aiModels.Set(ordered)
			p.aiManualModel.Set(false)
			curModel := strings.TrimSpace(p.aiModel.Peek())
			if curModel == "" || !slices.Contains(ordered, curModel) {
				p.aiModel.Set(ai.ChoosePreferredModel(ordered))
			}
			if targetID != "" && p.editingProfileID.Peek() == targetID {
				a.commitAISettings()
			} else if targetID != "" {
				a.syncFetchedAIModels(targetID, ordered)
			}
			if manual {
				p.aiTestOK.Set(true)
				p.aiTestMsg.Set(locales.AiSetFetchedModelsCount(len(ordered)))
			}
		})
	}()
}

func (a *app) syncFetchedAIModels(providerID string, models []string) {
	if a.vault == nil || a.vault.State() == vault.Locked {
		return
	}
	profiles, activeID := dedupAIProfiles(a.settings.AIProfiles, a.settings.ActiveAIProfile)
	idx := slices.IndexFunc(profiles, func(prof aiProfile) bool { return prof.ID == providerID })
	if idx < 0 || slices.Equal(profiles[idx].Models, models) {
		return
	}
	profiles[idx].Models = append([]string(nil), models...)
	if (profiles[idx].Model == "" || !slices.Contains(models, profiles[idx].Model)) && len(models) > 0 {
		profiles[idx].Model = ai.ChoosePreferredModel(models)
	}
	next := a.settings
	next.AIProfiles = profiles
	if activeID != "" {
		next.ActiveAIProfile = activeID
		if activeID == providerID {
			next.AIModel = profiles[idx].Model
		}
	}
	_ = a.saveSettings(next)
}

func resolvedAIProfilesFrom(s settings) []aiProfile {
	profiles, _ := dedupAIProfiles(s.AIProfiles, s.ActiveAIProfile)
	if len(profiles) == 0 && (s.AIBaseURL != "" || s.AIModel != "" || s.AIKey != "") {
		cfg := activeAIConfigFrom(s)
		if cfg.BaseURL != "" || cfg.Model != "" || cfg.APIKey != "" {
			profiles = []aiProfile{cfg}
		}
	}
	return profiles
}

func aiProfilesEqual(x, y aiProfile) bool {
	return x.ID == y.ID &&
		x.Name == y.Name &&
		x.BaseURL == y.BaseURL &&
		x.Model == y.Model &&
		x.APIKey == y.APIKey &&
		x.Disabled == y.Disabled &&
		x.ProxyID == y.ProxyID &&
		x.ContextWindow == y.ContextWindow &&
		x.MaxSteps == y.MaxSteps &&
		x.ReasoningEffort == y.ReasoningEffort &&
		x.ToolsUnsupported == y.ToolsUnsupported &&
		maps.Equal(x.Headers, y.Headers) &&
		slices.Equal(x.Models, y.Models)
}

const (
	aiListEmpty = iota
	aiListDraftOnly
	aiListProfiles
)

var (
	aiCardBaseStyle = style.Of(
		style.Padding(12, 14), style.Gap(12), style.Radius(design.RadiusRow),
		style.Background(design.ColorHover), style.BorderWidth(1), style.BorderColor(design.ColorCardBorder),
	)
	aiCardActiveStyle = style.Of(
		style.Background(style.Palette.Accent.Alpha(0.08)),
		style.BorderColor(style.Palette.Accent.Alpha(0.35)),
	)
	aiBadgeBaseStyle = style.Of(
		style.Radius(8), style.Background(design.ColorChip),
		style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true),
	)
	aiBadgeActiveStyle = style.Of(
		style.Background(style.Palette.Accent.Alpha(0.18)),
	)
)

func (a *app) aiSettingsSection() {
	p := &a.settingsPanel

	// 顶栏：左“提供商”，右“+ 添加提供商”下拉菜单
	ui.Row().Style(style.Align(style.Center)).Children(func() {
		ui.Text(locales.AiSetProvidersHeading()).Style(style.FontSize(design.TextBody), style.FontWeight(600), style.Grow(1))
		ui.PopoverMenuButton(locales.AiSetAddProvider(), func(m *ui.Menu) {
			styleGlassMenu(m)
			for _, pr := range aiPresets {
				preset := pr
				m.Item(preset.displayName()).ID("addProvider:" + preset.ID).OnClick(func() {
					a.addOrEditAIProvider(preset)
				})
			}
		}, menuButtonOptions()).Key("aiAddProviderBtn").Style(style.Height(28), style.Padding(0, 12))
	})

	listMode := ui.NewMemo(func() int {
		profiles := resolvedAIProfilesFrom(a.settingsSig.Get())
		if len(profiles) > 0 {
			return aiListProfiles
		}
		if p.editingProfileID.Get() != "" ||
			strings.TrimSpace(p.aiBaseURL.Get()) != "" ||
			strings.TrimSpace(p.aiModel.Get()) != "" ||
			strings.TrimSpace(p.aiKey.Get()) != "" {
			return aiListDraftOnly
		}
		return aiListEmpty
	})

	ui.DynamicOn(listMode.Get, func(mode int) {
		switch mode {
		case aiListEmpty:
			ui.Column().Style(design.ConfigGroup).Children(func() {
				ui.Text(locales.AiSetNoProvidersTitle()).Style(style.FontWeight(600))
				ui.Text(locales.AiSetNoProvidersBody()).
					Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
			})
		case aiListDraftOnly:
			ui.Column().Style(design.ConfigGroup).Children(func() {
				a.renderAIProfileEditor()
			})
		case aiListProfiles:
			profileIDs := ui.NewMemoFunc(func() []string {
				profiles := resolvedAIProfilesFrom(a.settingsSig.Get())
				ids := make([]string, 0, len(profiles))
				for _, prof := range profiles {
					ids = append(ids, normalizeAIProfile(prof).ID)
				}
				return ids
			}, slices.Equal)

			ui.Column().Style(style.Gap(10)).Children(func() {
				ui.For(profileIDs, func(id string) string { return id }, func(id string) {
					isEditing := ui.NewMemo(func() bool { return p.editingProfileID.Get() == id })
					cardItem := ui.NewMemoFunc(func() aiProfile {
						profiles := resolvedAIProfilesFrom(a.settingsSig.Get())
						var item aiProfile
						for _, prof := range profiles {
							norm := normalizeAIProfile(prof)
							if norm.ID == id {
								item = norm
								break
							}
						}
						if isEditing.Get() {
							if nm := strings.TrimSpace(p.aiProfileName.Get()); nm != "" {
								item.Name = nm
							}
							item.BaseURL = strings.TrimSpace(p.aiBaseURL.Get())
							item.Model = strings.TrimSpace(p.aiModel.Get())
							item.APIKey = strings.TrimSpace(p.aiKey.Get())
							if ms := p.aiModels.Get(); len(ms) > 0 {
								item.Models = mergeModelLists(ms)
							}
						}
						return item
					}, aiProfilesEqual)
					isActive := ui.NewMemo(func() bool { return isAIProfileActive(cardItem.Get()) })
					keyKind := ui.NewMemo(func() int {
						it := cardItem.Get()
						if it.APIKey != "" {
							return 1
						}
						if it.BaseURL != "" && ai.IsLocalEndpoint(it.BaseURL) {
							return 2
						}
						return 0
					})

					ui.Column().Key("aiCard:"+id).
						Style(aiCardBaseStyle, style.When(isActive, aiCardActiveStyle)).
						Children(func() {
							// 卡片头：左侧图标与状态摘要，右侧编辑、删除、启用开关
							ui.Row().Style(style.Gap(10), style.Align(style.Center)).Children(func() {
								ui.Box().
									Style(style.Width(34), style.Height(34), aiBadgeBaseStyle, style.When(isActive, aiBadgeActiveStyle)).
									Children(func() {
										ui.Text(func() string { return providerShortLabel(cardItem.Get()) }).
											Style(style.FontSize(design.TextSmall), style.FontWeight(700), style.TextColor(func() style.Color {
												if isActive.Get() {
													return style.Palette.Accent
												}
												return style.Palette.TextMuted
											}))
									})

								ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
									ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
										ui.Text(func() string { return cardItem.Get().Name }).
											Style(style.FontSize(design.TextBody), style.FontWeight(600), style.SingleLine(true), style.Ellipsis("…"))
										ui.Show(isActive, func() {
											chip(locales.AiSetActiveChip(), style.Palette.Accent, style.Palette.Accent.Alpha(0.15))
										})
									})

									ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
										ui.Text(func() string {
											switch keyKind.Get() {
											case 1:
												return locales.AiSetKeyConfigured()
											case 2:
												return locales.AiSetLocalService()
											default:
												return locales.AiSetKeyUnset()
											}
										}).Style(style.FontSize(design.TextSmall), style.TextColor(func() style.Color {
											if keyKind.Get() != 0 {
												return design.ColorLive
											}
											return style.Palette.TextMuted
										}), style.NoShrink(true))

										ui.Dynamic(func() {
											it := cardItem.Get()
											switch {
											case len(it.Models) > 0:
												ui.Text(locales.AiSetModelsFetched(len(it.Models))).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
											case it.Model != "":
												ui.Text("|  "+it.Model).Style(style.FontSize(design.TextSmall), style.Font(design.FontTerminal), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
											case isAIProfileConfigured(it):
												ui.Text(locales.AiSetModelsPending()).Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorTextFaint), style.NoShrink(true))
											}
										})
									})
								})

								iconButton("pencil", func() string { return locales.AiSetEditProfile(cardItem.Get().Name) }, func() {
									a.toggleEditAIProfile(id)
								}).Key("aiProfileEdit:" + id)
								iconButton("trash-2", func() string { return locales.AiSetDeleteProfile(cardItem.Get().Name) }, func() {
									a.deleteAIProfileInSettings(id)
								}).Key("aiProfileDel:" + id)

								sw := syncedSignal(isActive.Get)
								initName := ui.Untrack(func() string { return cardItem.Get().Name })
								ui.Switch(sw, locales.AiSetEnableProfile(initName)).
									Label(func() string { return locales.AiSetEnableProfile(cardItem.Get().Name) }).
									Key("aiSwitch:" + id).
									OnChange(func() {
										a.toggleAIProfileInSettings(id, sw.Peek())
									})
							})

							ui.Show(isEditing, func() {
								ui.Divider()
								a.renderAIProfileEditor()
							})
						})
				})
			})
		}
	})

	ui.Column().Style(design.ConfigGroup).Children(func() {
		redactOn := syncedSignal(func() bool { return !a.localSig.Get().DisableAIRedact })
		ui.Checkbox(redactOn, locales.AiSetRedactToggle()).
			Key("aiRedactToggle").
			OnChange(func() {
				next := a.local
				next.DisableAIRedact = !redactOn.Peek()
				_ = a.saveLocal(next)
			})
		ui.Text(locales.AiSetRedactDesc()).
			Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))

		minCtx := syncedSignal(func() bool { return a.localSig.Get().AIMinimalContext })
		ui.Checkbox(minCtx, locales.AiSetMinContextToggle()).
			Key("aiMinimalCtxToggle").
			OnChange(func() {
				next := a.local
				next.AIMinimalContext = minCtx.Peek()
				_ = a.saveLocal(next)
			})

		auditFile := syncedSignal(func() bool { return a.localSig.Get().AIAuditFile })
		ui.Checkbox(auditFile, locales.AiSetAuditFileToggle()).
			Key("aiAuditFileToggle").
			OnChange(func() {
				next := a.local
				next.AIAuditFile = auditFile.Peek()
				_ = a.saveLocal(next)
			})
	})

	a.aiRulesAndMCPSection()
}

func (a *app) draftAIProxyAndHeaders() (proxyURL string, headers map[string]string) {
	p := &a.settingsPanel
	proxyIdx := p.aiProxyIdx.Peek()
	if proxyIdx > 0 && proxyIdx-1 < len(a.proxies) {
		proxyURL = a.aiProxyURLForProfile(aiProfile{ProxyID: a.proxies[proxyIdx-1].ID})
	}
	headers = parseAIHeadersText(p.aiHeadersText.Peek())
	return proxyURL, headers
}

func (a *app) aiProxyURLForProfile(prof aiProfile) string {
	if prof.ProxyID == "" {
		return ""
	}
	pr, ok := a.proxyByID(prof.ProxyID)
	if !ok || pr.Address == "" || pr.Port <= 0 {
		return ""
	}
	kind := pr.Kind
	if kind == "" {
		kind = hosts.ProxySOCKS5
	}
	u := &url.URL{
		Scheme: kind,
		Host:   net.JoinHostPort(pr.Address, strconv.Itoa(pr.Port)),
	}
	if pr.User != "" {
		if pr.Password != "" {
			u.User = url.UserPassword(pr.User, pr.Password)
		} else {
			u.User = url.User(pr.User)
		}
	}
	return u.String()
}

func compileLinesOrError(fieldLabel string, lines []string) ([]*regexp.Regexp, error) {
	var out []*regexp.Regexp
	for i, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		re, err := regexp.Compile(ln)
		if err != nil {
			return nil, fmt.Errorf("%s", locales.AiSetRuleInvalid(fieldLabel, i+1, err.Error()))
		}
		out = append(out, re)
	}
	return out, nil
}

func compileLinesLenient(lines []string) []*regexp.Regexp {
	var out []*regexp.Regexp
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		if re, err := regexp.Compile(ln); err == nil {
			out = append(out, re)
		}
	}
	return out
}

func (a *app) compiledAIRegexes() (allow, deny, redact []*regexp.Regexp) {
	return compileLinesLenient(a.settings.AIAllowRules), compileLinesLenient(a.settings.AIDenyRules), compileLinesLenient(a.settings.AIRedactRules)
}

func (a *app) effectiveAIContextWindow() int {
	cfg := a.activeAIConfig()
	if cfg.ContextWindow > 0 {
		return cfg.ContextWindow
	}
	return ai.ModelContextWindow(cfg.Model)
}

func (a *app) effectiveAIMaxSteps() int {
	cfg := a.activeAIConfig()
	if cfg.MaxSteps > 0 && cfg.MaxSteps <= 60 {
		return cfg.MaxSteps
	}
	return 20
}

func formatAIHeadersText(hdrs map[string]string) string {
	if len(hdrs) == 0 {
		return ""
	}
	keys := make([]string, 0, len(hdrs))
	for k := range hdrs {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, k+": "+hdrs[k])
	}
	return strings.Join(lines, "\n")
}

func parseAIHeadersText(raw string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" && v != "" {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func splitNonEmptyLines(raw string) []string {
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (a *app) aiRulesAndMCPSection() {
	p := &a.settingsPanel

	group := ui.AccordionBase()
	group.Root.Style(style.Gap(10)).Children(func() {
		configDisclosure(group, "aiRulesToggleBtn", "shield-check", locales.AiSetRulesTitle(), p.aiShowRules, a.aiRulesFields)
		configDisclosure(group, "aiMCPToggleBtn", "globe", locales.AiSetMCPTitle(), p.aiShowMCP, a.aiMCPFields)
	})
}

func (a *app) aiRulesFields() {
	p := &a.settingsPanel
	ui.Field(locales.AiSetGlobalRules(), func() {
		ui.TextArea(p.aiRulesDraft).
			Placeholder(locales.AiSetGlobalRulesPH()).
			Key("setAIRules").
			Style(style.Height(64), style.FontSize(design.TextSmall))
	})
	ui.Field(locales.AiSetAllowlist(), func() {
		ui.TextArea(p.aiAllowDraft).
			Placeholder("^systemctl status ").
			Key("setAIAllowRules").
			Style(style.Height(48), style.Font(design.FontTerminal), style.FontSize(design.TextSmall))
	})
	ui.Field(locales.AiSetDenylist(), func() {
		ui.TextArea(p.aiDenyDraft).
			Placeholder("\\bdrop\\s+database\\b").
			Key("setAIDenyRules").
			Style(style.Height(48), style.Font(design.FontTerminal), style.FontSize(design.TextSmall))
	})
	ui.Field(locales.AiSetCustomRedact(), func() {
		ui.TextArea(p.aiRedactDraft).
			Placeholder("internal-token-[A-Za-z0-9]+").
			Key("setAIRedactRules").
			Style(style.Height(48), style.Font(design.FontTerminal), style.FontSize(design.TextSmall))
	})
	ui.Checkbox(p.aiRedactPrivateIPs, locales.AiSetRedactPrivateIPs()).
		Key("setAIRedactPrivateIPs")
	ui.Text(locales.AiSetRedactPrivateIPsDesc()).
		Style(style.FontSize(design.TextSmall-0.5), style.TextColor(style.Palette.TextMuted))
	ui.Field(locales.AiSetRedactCIDRs(), func() {
		ui.TextArea(p.aiRedactCIDRsDraft).
			Placeholder("100.64.0.0/10").
			Key("setAIRedactCIDRs").
			Style(style.Height(42), style.Font(design.FontTerminal), style.FontSize(design.TextSmall))
	})
	ui.Show(func() bool { return p.aiRulesErr.Get() != "" }, func() {
		ui.Text(p.aiRulesErr).Key("setAIRulesErr").Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorDanger)).Selectable()
	})
	ui.Row().Style(style.Justify(style.End)).Children(func() {
		design.PrimaryButton(locales.AiSetSaveRules()).Key("saveAIRulesBtn").Style(style.Height(26), style.Padding(0, 12)).OnClick(func() {
			allowLines := splitNonEmptyLines(p.aiAllowDraft.Peek())
			denyLines := splitNonEmptyLines(p.aiDenyDraft.Peek())
			redactLines := splitNonEmptyLines(p.aiRedactDraft.Peek())
			cidrLines := splitNonEmptyLines(p.aiRedactCIDRsDraft.Peek())
			if _, err := compileLinesOrError(locales.AiSetAllowlist(), allowLines); err != nil {
				p.aiRulesErr.Set(err.Error())
				return
			}
			if _, err := compileLinesOrError(locales.AiSetDenylist(), denyLines); err != nil {
				p.aiRulesErr.Set(err.Error())
				return
			}
			if _, err := compileLinesOrError(locales.AiSetCustomRedact(), redactLines); err != nil {
				p.aiRulesErr.Set(err.Error())
				return
			}
			if _, line, _, err := ai.ParseCIDRLines(cidrLines); err != nil {
				p.aiRulesErr.Set(locales.AiSetRedactCIDRInvalid(line, err.Error()))
				return
			}
			p.aiRulesErr.Set("")
			next := a.settings
			next.AIRules = strings.TrimSpace(p.aiRulesDraft.Peek())
			next.AIAllowRules = allowLines
			next.AIDenyRules = denyLines
			next.AIRedactRules = redactLines
			next.AIRedactPrivateIPs = p.aiRedactPrivateIPs.Peek()
			next.AIRedactCIDRs = cidrLines
			if err := a.saveSettings(next); err != nil {
				p.err.Set(err.Error())
				return
			}
			// 隐私策略变化后置空现有对话映射（不原地 Reset 避免打断在途轮次），
			// 下轮新建时会扫描历史 [IP_N] 推进编号，同时为 MCP 保留单调递增编号。
			a.ai.redactor = nil
			for _, c := range a.ai.convs {
				if c != nil {
					c.Redactor = nil
				}
			}
			for _, s := range a.aiSessions {
				if s == nil {
					continue
				}
				s.redactor = nil
				for _, c := range s.convs {
					if c != nil {
						c.Redactor = nil
					}
				}
			}
			if a.aiMCP != nil {
				st := a.aiMCP
				nextRedactor := a.newAIRedactSession()
				st.mu.Lock()
				if st.server != nil || st.redactor != nil {
					if st.redactor != nil {
						nextRedactor.SeedMinIndex(st.redactor.NextIndex())
					}
					st.redactor = nextRedactor
				}
				st.mu.Unlock()
			}
			a.syncAIAuditRedactRegexes()
			a.toast(ui.Toast{Title: locales.AiSetRulesSaved()})
		})
	})

	ui.Divider()
	ui.Column().Style(style.Gap(6)).Children(func() {
		ui.Text(locales.AiSetRuleTestTitle()).Style(style.FontSize(design.TextSmall), style.FontWeight(600), style.TextColor(style.Palette.TextMuted))
		ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.TextInput(p.aiRuleTestInput).
				Placeholder(locales.AiSetRuleTestPH()).
				Key("setAIRuleTestInput").
				Style(style.Grow(1), style.MinWidth(0), style.Font(design.FontTerminal), style.FontSize(design.TextSmall))
			ui.Checkbox(p.aiRuleTestProd, locales.AiSetRuleTestProd()).Key("setAIRuleTestProd")
		})
		ui.Show(func() bool { return strings.TrimSpace(p.aiRuleTestInput.Get()) != "" }, func() {
			type ruleTestKey struct {
				cmd   string
				prod  bool
				allow string
				deny  string
				nGr   int
			}
			ui.DynamicOn(func() ruleTestKey {
				return ruleTestKey{
					cmd:   strings.TrimSpace(p.aiRuleTestInput.Get()),
					prod:  p.aiRuleTestProd.Get(),
					allow: p.aiAllowDraft.Get(),
					deny:  p.aiDenyDraft.Get(),
					nGr:   len(a.settingsSig.Get().AIPermissionGrants),
				}
			}, func(k ruleTestKey) {
				allowRx := compileLinesLenient(splitNonEmptyLines(k.allow))
				denyRx := compileLinesLenient(splitNonEmptyLines(k.deny))
				risk := ai.AnalyzeExecCommand(k.cmd, ai.SafetyOptions{
					Production: k.prod,
					AllowRegex: allowRx,
					DenyRegex:  denyRx,
				})
				badgeLabel := locales.AiSetRuleTestNormal()
				badgeFg, badgeBg := style.Palette.Accent, style.Palette.Accent.Alpha(0.12)
				switch risk.Level {
				case ai.RiskReadOnly:
					badgeLabel = locales.AiSetRuleTestReadOnly()
					badgeFg, badgeBg = design.ColorLive, design.ColorLive.Alpha(0.12)
				case ai.RiskDangerous:
					badgeLabel = locales.AiSetRuleTestDanger()
					badgeFg, badgeBg = design.ColorDanger, design.ColorDangerSoft
				case ai.RiskBlocked:
					badgeLabel = locales.AiSetRuleTestBlocked()
					badgeFg, badgeBg = design.ColorDanger, design.ColorDangerSoft
				}
				ui.Column().Key("aiRuleTestResult").Style(style.Padding(8, 10), style.Gap(5), style.Radius(6), style.Background(design.ColorHover), style.BorderWidth(1), style.BorderColor(design.ColorHairline)).Children(func() {
					ui.Row().Style(style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
						chip(badgeLabel, badgeFg, badgeBg)
						if risk.AllowScope != "" {
							ui.Text(locales.AiSetRuleTestScope(risk.AllowScope)).Style(style.FontSize(design.TextSmall-0.5), style.TextColor(style.Palette.TextMuted), style.Font(design.FontTerminal))
						} else {
							ui.Text(locales.AiSetRuleTestNoScope()).Style(style.FontSize(design.TextSmall-0.5), style.TextColor(design.ColorTextFaint))
						}
					})
					if !k.prod && risk.AllowScope != "" {
						if gr, ok := matchAIPermissionGrantAnyHost(a.settingsSig.Peek().AIPermissionGrants, risk.AllowScope); ok {
							ui.Text(locales.AiSetRuleTestMatchedGrant(gr.CommandRule)).Style(style.FontSize(design.TextSmall-0.5), style.TextColor(design.ColorLive))
						}
					}
					for _, rr := range risk.Reasons {
						ui.Text("• "+rr).Style(style.FontSize(design.TextSmall-0.5), style.TextColor(design.ColorDanger))
					}
					if risk.SoftGuardReason != "" {
						ui.Text(locales.AiSetRuleTestSoftGuard(risk.SoftGuardReason)).Style(style.FontSize(design.TextSmall-0.5), style.TextColor(style.Palette.Accent))
					}
				})
			})
		})
	})

	ui.Divider()
	ui.Column().Style(style.Gap(6)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
			ui.Text(locales.AiSetGrantsTitle()).Style(style.FontSize(design.TextSmall), style.FontWeight(600), style.TextColor(style.Palette.TextMuted), style.Grow(1))
			ui.Show(func() bool { return len(a.settingsSig.Get().AIPermissionGrants) > 0 }, func() {
				design.Button(locales.AiSetGrantsClearAll()).Key("aiGrantClearAllBtn").Style(style.Height(22), style.Padding(0, 8)).OnClick(func() {
					next := a.settings
					next.AIPermissionGrants = nil
					if err := a.saveSettings(next); err != nil {
						p.err.Set(err.Error())
						return
					}
					a.toast(ui.Toast{Title: locales.AiSetGrantsClearedToast()})
				})
			})
		})
		grantRows := ui.NewMemoFunc(func() []aiPermissionGrant {
			return slices.Clone(a.settingsSig.Get().AIPermissionGrants)
		}, slices.Equal)
		ui.Show(func() bool { return len(grantRows.Get()) == 0 }, func() {
			ui.Text(locales.AiSetGrantsEmpty()).Style(style.FontSize(design.TextSmall-0.5), style.TextColor(design.ColorTextFaint))
		})
		ui.For(grantRows, func(g aiPermissionGrant) string { return g.ID }, func(g aiPermissionGrant) {
			gr := g
			hostText := gr.HostLabel
			if hostText == "" {
				if gr.HostScope == "" {
					hostText = locales.AiSetGrantHostAll()
				} else {
					hostText = gr.HostScope
				}
			}
			ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Padding(4, 8), style.Radius(6), style.Background(design.ColorHover), style.BorderWidth(1), style.BorderColor(design.ColorHairline)).Children(func() {
				chip(hostText, style.Palette.Accent, style.Palette.Accent.Alpha(0.12))
				ui.Text(gr.CommandRule).Style(style.FontSize(design.TextSmall), style.Font(design.FontTerminal), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
				iconButton("trash-2", locales.AiSetGrantDelete(gr.CommandRule), func() {
					next := a.settings
					next.AIPermissionGrants = slices.DeleteFunc(slices.Clone(next.AIPermissionGrants), func(x aiPermissionGrant) bool { return x.ID == gr.ID })
					if err := a.saveSettings(next); err != nil {
						p.err.Set(err.Error())
					}
				}).Key("aiGrantDel:" + gr.ID)
			})
		})
	})
}

func (a *app) aiMCPFields() {
	c := ui.Current()
	p := &a.settingsPanel
	type mcpServerRow struct {
		idx  int
		id   string
		name string
		url  string
	}
	mcpRows := ui.NewMemoFunc(func() []mcpServerRow {
		srvs := a.settingsSig.Get().AIMCPServers
		rows := make([]mcpServerRow, 0, len(srvs))
		for idx, srv := range srvs {
			rows = append(rows, mcpServerRow{
				idx:  idx,
				id:   srv.ID,
				name: srv.Name,
				url:  srv.URL,
			})
		}
		return rows
	}, slices.Equal)

	mcpOn := syncedSignal(func() bool { return a.localSig.Get().AIMCPServerOn })
	ui.Checkbox(mcpOn, locales.AiSetMCPEnable()).
		Key("aiMCPServerSwitch").
		OnChange(func() {
			next := a.local
			next.AIMCPServerOn = mcpOn.Peek()
			_ = a.saveLocal(next)
			a.syncAIMCPServer()
		})
	mcpTemp := syncedSignal(func() bool { return a.localSig.Get().AIMCPTempMode })
	ui.Checkbox(mcpTemp, locales.AiMCPTempModeToggle()).
		Key("aiMCPTempModeSwitch").
		OnChange(func() {
			next := a.local
			next.AIMCPTempMode = mcpTemp.Peek()
			next.AIMCPIdleMinutes = effectiveAIMCPIdleMinutes(next.AIMCPIdleMinutes)
			_ = a.saveLocal(next)
			a.syncAIMCPServer()
		})
	ui.Show(func() bool { return a.localSig.Get().AIMCPTempMode }, func() {
		applyIdle := func() {
			mins, err := parseAIMCPIdleMinutes(p.aiMCPIdleText.Peek())
			if err != nil {
				a.toast(ui.Toast{Title: err.Error(), Type: "error"})
				p.aiMCPIdleText.Set(strconv.Itoa(effectiveAIMCPIdleMinutes(a.local.AIMCPIdleMinutes)))
				return
			}
			next := a.local
			next.AIMCPIdleMinutes = mins
			_ = a.saveLocal(next)
			p.aiMCPIdleText.Set(strconv.Itoa(mins))
			a.touchAIMCPActivity()
			a.toast(ui.Toast{Title: locales.AiMCPIdleUpdated(mins)})
		}
		ui.Field(locales.AiMCPIdleField(), func() {
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.TextInput(p.aiMCPIdleText).Keyboard(ui.KeyboardNumber).InputMethod(false).Placeholder(strconv.Itoa(defaultAIMCPIdleMinutes)).
					OnSubmit(applyIdle).
					Key("aiMCPIdleInput").
					Style(style.Width(90))
				design.Button(locales.AiMCPIdleApply()).Key("aiMCPIdleApplyBtn").Style(style.Height(24), style.Padding(0, 8)).OnClick(applyIdle)
			})
		})
	})
	tierOpts := []string{mcpTierReadOnly, mcpTierStandard, mcpTierFull}
	curTier := syncedSignal(func() string {
		return normalizeMCPCapabilityTier(a.localSig.Get().AIMCPCapability)
	})
	ui.Field(locales.AiSetMCPTier(), func() {
		ui.Select(curTier, tierOpts).Key("aiMCPCapabilitySelect").OnChange(func() {
			next := a.local
			next.AIMCPCapability = curTier.Peek()
			_ = a.saveLocal(next)
			a.syncAIMCPServer()
		})
	})
	ui.Text(locales.AiSetMCPTierDesc()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
	applyPort := func() {
		port, changed, err := a.applyAIMCPPort(p.aiMCPPortText.Peek())
		if err != nil {
			a.toast(ui.Toast{Title: err.Error()})
			p.aiMCPPortText.Set(strconv.Itoa(effectiveAIMCPPort(a.local.AIMCPPort)))
			return
		}
		p.aiMCPPortText.Set(strconv.Itoa(port))
		if !changed {
			a.toast(ui.Toast{Title: locales.AiSetMCPPortUnchanged()})
			return
		}
		a.toast(ui.Toast{Title: locales.AiSetMCPPortUpdated(port)})
	}
	ui.Field(locales.AiSetMCPPortField(), func() {
		ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
			ui.TextInput(p.aiMCPPortText).Keyboard(ui.KeyboardNumber).InputMethod(false).Placeholder(strconv.Itoa(defaultAIMCPPort)).
				OnSubmit(func() { applyPort() }).
				Key("aiMCPPortInput").
				Style(style.Width(120))
			design.Button(locales.AiSetMCPApplyPort()).Key("aiMCPPortApplyBtn").Style(style.Height(24), style.Padding(0, 8)).OnClick(func() { applyPort() })
		})
	})
	ui.Text(locales.AiSetMCPPortDesc()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
	ui.Show(func() bool {
		return a.localSig.Get().AIMCPServerOn && a.aiMCPServerAddr() == ""
	}, func() {
		ui.Text(func() string {
			_ = a.localSig.Get()
			if errText := a.aiMCPLastErr(); errText != "" {
				return locales.AiSetMCPNotStartedErr(errText)
			}
			return locales.AiSetMCPNotStartedLocked()
		}).Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorDanger))
	})
	ui.Show(func() bool {
		return a.localSig.Get().AIMCPServerOn && a.aiMCPServerAddr() != ""
	}, func() {
		ui.Column().Style(style.Gap(6)).Children(func() {
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Text(func() string {
					_ = a.localSig.Get()
					return locales.AiSetMCPAddr(a.aiMCPServerAddr())
				}).Style(style.FontSize(design.TextSmall), style.Font(design.FontTerminal), style.TextColor(design.ColorLive), style.Grow(1), style.MinWidth(0))
				design.Button(locales.AiSetMCPResetToken()).Key("aiMCPResetTokenBtn").Style(style.Height(24), style.Padding(0, 8)).OnClick(func() {
					a.resetAIMCPToken()
					a.toast(ui.Toast{Title: locales.AiSetMCPResetTokenDone()})
				})
			})
			clientLabel := func(kind string) string {
				switch kind {
				case "claude":
					return locales.AiMCPClientClaude()
				case "codex":
					return locales.AiMCPClientCodex()
				default:
					return locales.AiMCPClientJSON()
				}
			}
			ui.DynamicOn(p.aiMCPClientKind.Get, func(sel string) {
				ui.Row().Style(style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
					presets := []struct{ id, key string }{
						{"claude", "aiMCPClientClaude"},
						{"codex", "aiMCPClientCodex"},
						{"json", "aiMCPClientJSON"},
					}
					for _, pr := range presets {
						item := pr
						btn := design.Button(clientLabel(item.id)).Key(item.key).Style(style.Height(22), style.Padding(0, 8))
						if sel == item.id {
							btn.Style(style.Background(style.Palette.Accent.Alpha(0.14)), style.BorderColor(style.Palette.Accent.Alpha(0.45)))
						}
						btn.OnClick(func() { p.aiMCPClientKind.Set(item.id) })
					}
					lbl := clientLabel(sel)
					design.PrimaryButton(locales.AiMCPCopyClientCfg(lbl)).Key("aiMCPCopyCfgBtn").Style(style.Height(22), style.Padding(0, 10)).OnClick(func() {
						c.WriteClipboard(a.aiMCPClientConfigFor(sel))
						a.toast(ui.Toast{Title: locales.AiMCPCopyClientCfgDone(lbl)})
					})
				})
			})
		})
	})
	ui.Divider()
	ui.Text(func() string {
		return locales.AiSetMCPExternalCount(len(a.settingsSig.Get().AIMCPServers))
	}).Style(style.FontSize(design.TextSmall), style.FontWeight(600), style.TextColor(style.Palette.TextMuted))

	ui.For(mcpRows, func(r mcpServerRow) string { return r.id + ":" + r.name }, func(r mcpServerRow) {
		row := r
		ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
			ui.Text(row.name+" ("+row.url+")").Style(style.FontSize(design.TextSmall), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
			iconButton("trash-2", locales.AiSetMCPDelete(row.name), func() {
				next := a.settings
				next.AIMCPServers = slices.DeleteFunc(slices.Clone(a.settings.AIMCPServers), func(sv aimcp.ServerConfig) bool {
					return (row.id != "" && sv.ID == row.id) || (row.id == "" && sv.Name == row.name && sv.URL == row.url)
				})
				_ = a.saveSettings(next)
				a.refreshExternalMCPTools()
			}).Key("aiMCPDel:" + row.id)
		})
	})

	ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
		ui.TextInput(p.aiMCPNewName).Placeholder(locales.AiSetMCPNamePH()).Key("aiMCPNewName").Style(style.Width(100))
		ui.TextInput(p.aiMCPNewURL).Keyboard(ui.KeyboardURL).InputMethod(false).Placeholder(locales.AiSetMCPURLPH()).Key("aiMCPNewURL").Style(style.Grow(1), style.MinWidth(0))
		design.Button(locales.AiSetMCPAdd()).Key("aiMCPAddBtn").Style(style.Height(26), style.Padding(0, 10)).OnClick(func() {
			nm := strings.TrimSpace(p.aiMCPNewName.Peek())
			u := strings.TrimSpace(p.aiMCPNewURL.Peek())
			if nm == "" || u == "" {
				return
			}
			next := a.settings
			next.AIMCPServers = append(slices.Clone(a.settings.AIMCPServers), aimcp.ServerConfig{
				ID:      strings.ToLower(strings.ReplaceAll(nm, " ", "_")),
				Name:    nm,
				Kind:    "http",
				URL:     u,
				Enabled: true,
			})
			if err := a.saveSettings(next); err == nil {
				p.aiMCPNewName.Set("")
				p.aiMCPNewURL.Set("")
				a.refreshExternalMCPTools()
			}
		})
	})
}

func (a *app) renderAIProfileEditor() {
	p := &a.settingsPanel

	ui.Field(locales.AiSetDisplayName(), func() {
		ui.TextInput(p.aiProfileName).Placeholder(locales.AiSetDisplayNamePH()).OnSubmit(func() {
			a.commitAISettings()
		}).Key("setAIProfileName")
	})

	ui.Field("API Key", func() {
		passwordInput("setAIKey", "API Key", p.aiKey, p.showAIKey, func(el *ui.TextInputElement) {
			el.Placeholder(func() string {
				if p.editingProfileID.Get() == "ollama" || (p.aiBaseURL.Get() != "" && ai.IsLocalEndpoint(p.aiBaseURL.Get())) {
					return locales.AiSetKeyLocalPH()
				}
				return locales.AiSetKeyPH()
			}).OnSubmit(func() {
				a.commitAISettings()
				a.fetchAIModels(false)
			}).OnChange(a.scheduleAIKeyModelRefresh)
		})
	}).Description(locales.AiSetKeyDesc())

	ui.Field("Base URL", func() {
		ui.TextInput(p.aiBaseURL).Keyboard(ui.KeyboardURL).InputMethod(false).Placeholder(ai.DefaultBaseURL).OnSubmit(func() {
			a.commitAISettings()
		}).Key("setAIBaseURL")
	})

	fetchLabel := func() string {
		if p.aiFetchBusy.Get() {
			return locales.AiSetFetching()
		}
		if len(p.aiModels.Get()) > 0 {
			return locales.AiSetRefreshModels()
		}
		return locales.AiSetFetchModels()
	}

	ui.DynamicOn(func() bool {
		return len(p.aiModels.Get()) > 0 && !p.aiManualModel.Get()
	}, func(showAuto bool) {
		if showAuto {
			ui.Field(locales.AiSetAvailableModels(), func() {
				ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
					ui.Text(func() string {
						return locales.AiSetAvailableModelsDesc(len(p.aiModels.Get()))
					}).Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorLive), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
					loadingButton("aiFetchModelsBtn", fetchLabel, false, p.aiFetchBusy, func() {
						a.fetchAIModels(true)
					}).Style(style.NoShrink(true))
					design.Button(locales.AiSetManualInput()).Key("aiToggleManualModel").Style(style.NoShrink(true)).OnClick(func() {
						p.aiManualModel.Set(true)
					})
				})
			})
		} else {
			ui.Field(locales.AiSetModelOptional(), func() {
				ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
					ui.TextInput(p.aiModel).Keyboard(ui.KeyboardASCII).InputMethod(false).Placeholder(locales.AiSetModelManualPH()).OnSubmit(func() {
						a.commitAISettings()
					}).Key("setAIModel").Style(style.Grow(1), style.MinWidth(0))

					loadingButton("aiFetchModelsBtn", fetchLabel, false, p.aiFetchBusy, func() {
						a.fetchAIModels(true)
					}).Style(style.NoShrink(true))
					ui.Show(func() bool { return len(p.aiModels.Get()) > 0 }, func() {
						design.Button(locales.AiSetUseAutoList()).Key("aiToggleManualModel").Style(style.NoShrink(true)).OnClick(func() {
							p.aiManualModel.Set(false)
						})
					})
				})
			}).Description(locales.AiSetModelManualDesc())
		}
	})

	configDisclosure(nil, "aiProfileAdvToggle", "settings", locales.AiSetAdvToggle(), p.aiShowAdv, func() {
		proxyOpts := ui.NewMemoFunc(func() []string {
			proxies := a.proxiesSig.Get()
			opts := make([]string, 1, len(proxies)+1)
			opts[0] = locales.AiSetDirectNoProxy()
			for _, pr := range proxies {
				opts = append(opts, pr.Name+" ("+pr.Target()+")")
			}
			return opts
		}, slices.Equal)
		curProxy := syncedSignal(func() string {
			opts := proxyOpts.Get()
			idx := p.aiProxyIdx.Get()
			if idx >= 0 && idx < len(opts) {
				return opts[idx]
			}
			return opts[0]
		})
		ui.Field(locales.AiSetNetworkProxy(), func() {
			ui.Select(curProxy, proxyOpts).Key("setAIProxy").OnChange(func() {
				sel := curProxy.Peek()
				opts := proxyOpts.Peek()
				idx := 0
				for i, opt := range opts {
					if opt == sel {
						idx = i
						break
					}
				}
				p.aiProxyIdx.Set(idx)
				a.commitAISettings()
			})
		})

		reasonOpts := []string{locales.AiSetDefaultOption(), "low", "medium", "high"}
		curReason := syncedSignal(func() string {
			idx := p.aiReasoningIdx.Get()
			if idx >= 0 && idx < len(reasonOpts) {
				return reasonOpts[idx]
			}
			return reasonOpts[0]
		})
		ui.Row().Style(style.Gap(8)).Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
				ui.Field(locales.AiSetReasoningEffort(), func() {
					ui.Select(curReason, reasonOpts).Key("setAIReasoning").OnChange(func() {
						sel := curReason.Peek()
						idx := 0
						for i, opt := range reasonOpts {
							if opt == sel {
								idx = i
								break
							}
						}
						p.aiReasoningIdx.Set(idx)
						a.commitAISettings()
					})
				})
			})
			ui.Column().Style(style.Width(110)).Children(func() {
				ui.Field(locales.AiSetContextLimit(), func() {
					ui.TextInput(p.aiContextWinText).Keyboard(ui.KeyboardNumber).InputMethod(false).Placeholder(locales.AiSetContextLimitPH()).OnSubmit(a.commitAISettings).Key("setAIContextWin")
				})
			})
			ui.Column().Style(style.Width(90)).Children(func() {
				ui.Field(locales.AiSetMaxSteps(), func() {
					ui.TextInput(p.aiMaxStepsText).Keyboard(ui.KeyboardNumber).InputMethod(false).Placeholder("20").OnSubmit(a.commitAISettings).Key("setAIMaxSteps")
				})
			})
		})
		ui.Field(locales.AiSetCustomHeaders(), func() {
			ui.TextArea(p.aiHeadersText).
				Placeholder("X-Custom-Header: value").
				Key("setAIHeaders").
				Style(style.Height(48), style.Font(design.FontTerminal), style.FontSize(design.TextSmall))
		})
		ui.Checkbox(p.aiToolsUnsupported, locales.AiSetDisableTools()).
			Key("setAIToolsUnsupported").
			OnChange(a.commitAISettings)
	})

	ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
		loadingButton("aiTestBtn", func() string {
			if p.aiTestBusy.Get() {
				return locales.AiSetTestingConn()
			}
			return locales.AiSetTestConn()
		}, false, p.aiTestBusy, func() {
			a.commitAISettings()
			p.aiTestBusy.Set(true)
			p.aiTestMsg.Set("")
			targetID := p.editingProfileID.Peek()
			baseURL := p.aiBaseURL.Peek()
			model := p.aiModel.Peek()
			key := p.aiKey.Peek()
			manualModel := p.aiManualModel.Peek()
			cachedModels := append([]string(nil), p.aiModels.Peek()...)
			proxyURL, headers := a.draftAIProxyAndHeaders()
			parentCtx := a.vaultContext()
			go func() {
				ctx, cancel := context.WithTimeout(parentCtx, 15*time.Second)
				defer cancel()
				probeClient := ai.NewClient(ai.Config{
					BaseURL:  baseURL,
					Model:    model,
					APIKey:   key,
					ProxyURL: proxyURL,
					Headers:  headers,
					Timeout:  10 * time.Second,
				})
				var fetchedModels []string
				models, listErr := probeClient.ListModels(ctx)
				if listErr == nil && len(models) > 0 {
					fetchedModels = models
				}
				candidates := fetchedModels
				if len(candidates) == 0 {
					candidates = cachedModels
				}

				testModel := strings.TrimSpace(model)
				if !manualModel && len(candidates) > 0 {
					if testModel == "" || !slices.Contains(candidates, testModel) {
						testModel = ai.ChoosePreferredModel(candidates)
					}
				}

				var err error
				var capRep *ai.CapabilityReport
				if testModel != "" {
					chatClient := ai.NewClient(ai.Config{
						BaseURL:  baseURL,
						Model:    testModel,
						APIKey:   key,
						ProxyURL: proxyURL,
						Headers:  headers,
						Timeout:  12 * time.Second,
					})
					rep := chatClient.ProbeCapabilities(ctx)
					capRep = &rep
					err = rep.Err
					if err != nil && !manualModel && len(candidates) > 1 {
						var apiErr *ai.APIError
						if errors.As(err, &apiErr) && (apiErr.StatusCode == 400 || apiErr.StatusCode == 404 || apiErr.StatusCode == 422) {
							tries := 0
							for _, alt := range candidates {
								if alt == "" || alt == testModel {
									continue
								}
								tries++
								altClient := ai.NewClient(ai.Config{
									BaseURL:  baseURL,
									Model:    alt,
									APIKey:   key,
									ProxyURL: proxyURL,
									Headers:  headers,
									Timeout:  10 * time.Second,
								})
								altRep := altClient.ProbeCapabilities(ctx)
								if altRep.Err == nil {
									testModel = alt
									capRep = &altRep
									err = nil
									break
								}
								if tries >= 2 {
									break
								}
							}
						}
					}
				} else {
					err = probeClient.Probe(ctx)
				}

				a.post(func() {
					p := &a.settingsPanel
					p.aiTestBusy.Set(false)
					openAndEditing := p.open.Peek() && p.editingProfileID.Peek() == targetID
					if len(fetchedModels) > 0 && openAndEditing {
						p.aiModels.Set(mergeModelLists(fetchedModels))
					}
					if capRep != nil && capRep.Err == nil && openAndEditing {
						p.aiToolsUnsupported.Set(!capRep.ToolsOK)
					}
					if testModel != "" && openAndEditing && !p.aiManualModel.Peek() {
						p.aiModel.Set(testModel)
						a.commitAISettings()
					} else if len(fetchedModels) > 0 && targetID != "" {
						a.syncFetchedAIModels(targetID, mergeModelLists(fetchedModels))
					} else if capRep != nil && capRep.Err == nil && openAndEditing {
						a.commitAISettings()
					}
					if err != nil {
						p.aiTestOK.Set(false)
						p.aiTestMsg.Set(locales.AiSetTestFailed(friendlyAIError(err)))
					} else {
						p.aiTestOK.Set(true)
						if capRep != nil && testModel != "" {
							mark := func(ok bool) string {
								if ok {
									return "✓"
								}
								return "✗"
							}
							p.aiTestMsg.Set(locales.AiSetTestCapOK(testModel, mark(capRep.ChatOK), mark(capRep.StreamOK), mark(capRep.ToolsOK)))
						} else if testModel != "" {
							p.aiTestMsg.Set(locales.AiSetTestModelOK(testModel))
						} else {
							p.aiTestMsg.Set(locales.AiSetTestOK())
						}
					}
				})
			}()
		})
		ui.Show(func() bool { return p.editingProfileID.Get() != "" }, func() {
			design.Button(locales.AiSetCollapse()).Key("aiCollapseEditBtn").OnClick(func() {
				a.commitAISettings()
				p.editingProfileID.Set("")
				p.aiTestMsg.Set("")
			})
		})
	})

	ui.Show(func() bool { return p.aiTestMsg.Get() != "" }, func() {
		ui.Text(p.aiTestMsg).Key("aiTestResult").Style(style.FontSize(design.TextSmall), style.TextColor(func() style.Color {
			if p.aiTestOK.Get() {
				return style.Palette.Accent
			}
			return design.ColorDanger
		}))
	})
}
