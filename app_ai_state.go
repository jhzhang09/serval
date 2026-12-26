package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"github.com/egoist/mygo/ui"
	"net"
	"net/http"
	"serval/core/ai"
	"serval/core/vault"
	"serval/locales"
	"slices"
	"strings"
	"syscall"
	"time"
)

func (a *app) effectiveSecretClipTTL() time.Duration {
	if a.secretClipTTL > 0 {
		return a.secretClipTTL
	}
	return 30 * time.Second
}

func (a *app) effectiveSecretRevealTTL() time.Duration {
	if a.secretRevealTTL > 0 {
		return a.secretRevealTTL
	}
	return 60 * time.Second
}

// copySecretToClipboard 把私钥或口令写入系统剪贴板，并在到期后自动清空（仅当剪贴板内容未被用户覆盖时）。
// 任何通知文案均不携带秘密本身。
func (a *app) copySecretToClipboard(secret, toastTitle string) {
	if secret == "" {
		return
	}
	if a.uiCtx != nil {
		a.uiCtx.WriteClipboard(secret)
	}
	if a.secretClipTimer != nil {
		a.secretClipTimer.Stop()
		a.secretClipTimer = nil
	}
	a.secretClipGen++
	gen := a.secretClipGen
	a.secretClipValue = secret
	ttl := a.effectiveSecretClipTTL()
	if a.hasPost() {
		a.secretClipTimer = time.AfterFunc(ttl, func() {
			a.post(func() {
				a.clearSecretClipboardIfMatch(gen, secret)
			})
		})
	}
	desc := locales.AppClipboardClearSoon()
	if ttl >= time.Second {
		sec := max(int(ttl.Round(time.Second).Seconds()), 1)
		desc = locales.AppClipboardClearIn(sec)
	}
	a.toast(ui.Toast{ID: "copy", Title: toastTitle, Description: desc})
}

func (a *app) clearSecretClipboardIfMatch(gen uint64, expected string) {
	if a.secretClipGen != gen {
		return
	}
	if a.secretClipTimer != nil {
		a.secretClipTimer.Stop()
		a.secretClipTimer = nil
	}
	if a.secretClipValue == expected {
		a.secretClipValue = ""
	}
	if expected == "" || a.uiCtx == nil {
		return
	}
	if a.uiCtx.Clipboard().Text() == expected {
		a.uiCtx.Clipboard().SetText("")
	}
}

func (a *app) clearSecretClipboardNow() {
	a.secretClipGen++
	if a.secretClipTimer != nil {
		a.secretClipTimer.Stop()
		a.secretClipTimer = nil
	}
	val := a.secretClipValue
	a.secretClipValue = ""
	if val != "" && a.uiCtx != nil && a.uiCtx.Clipboard().Text() == val {
		a.uiCtx.Clipboard().SetText("")
	}
}

func (a *app) getAIKey() string {
	return a.activeAIConfig().APIKey
}

func (a *app) activeAIConfig() aiProfile {
	return activeAIConfigFrom(a.settings)
}

func activeAIConfigFrom(s settings) aiProfile {
	profiles, activeID := dedupAIProfiles(s.AIProfiles, s.ActiveAIProfile)
	if len(profiles) > 0 {
		if activeID != "" {
			for _, prof := range profiles {
				if prof.ID == activeID && isAIProfileActive(prof) {
					norm := normalizeAIProfile(prof)
					if norm.Model == "" && len(norm.Models) > 0 {
						norm.Model = ai.ChoosePreferredModel(norm.Models)
					}
					return norm
				}
			}
		}
		for _, prof := range profiles {
			if isAIProfileActive(prof) {
				norm := normalizeAIProfile(prof)
				if norm.Model == "" && len(norm.Models) > 0 {
					norm.Model = ai.ChoosePreferredModel(norm.Models)
				}
				return norm
			}
		}
		return aiProfile{}
	}
	baseURL := strings.TrimSpace(s.AIBaseURL)
	model := strings.TrimSpace(s.AIModel)
	key := strings.TrimSpace(s.AIKey)
	if baseURL == "" && model == "" && key == "" {
		return aiProfile{}
	}
	if baseURL == "" {
		baseURL = ai.DefaultBaseURL
	}
	name := inferAIProviderName(baseURL)
	return aiProfile{
		ID:      providerIDFor(name, baseURL),
		Name:    name,
		BaseURL: baseURL,
		Model:   model,
		APIKey:  key,
	}
}

func (a *app) switchAIProfile(id string) error {
	profiles, _ := dedupAIProfiles(a.settings.AIProfiles, a.settings.ActiveAIProfile)
	if id == "" {
		next := a.settings
		next.AIProfiles = profiles
		next.ActiveAIProfile = ""
		next.AIBaseURL = ""
		next.AIModel = ""
		next.AIKey = ""
		return a.saveSettings(next)
	}
	for i, prof := range profiles {
		if prof.ID != id {
			continue
		}
		norm := normalizeAIProfile(prof)
		norm.Disabled = false
		if norm.Model == "" && len(norm.Models) > 0 {
			norm.Model = ai.ChoosePreferredModel(norm.Models)
		}
		profiles[i] = norm
		next := a.settings
		next.AIProfiles = profiles
		next.ActiveAIProfile = norm.ID
		next.AIBaseURL = norm.BaseURL
		next.AIModel = norm.Model
		next.AIKey = norm.APIKey
		return a.saveSettings(next)
	}
	return nil
}

func (a *app) switchAIProviderModel(providerID, modelName string) error {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		return nil
	}
	profiles, _ := dedupAIProfiles(a.settings.AIProfiles, a.settings.ActiveAIProfile)
	oldProviderID := a.activeAIConfig().ID
	for i, prof := range profiles {
		if prof.ID != providerID {
			continue
		}
		norm := normalizeAIProfile(prof)
		norm.Model = modelName
		norm.Disabled = false
		profiles[i] = norm
		next := a.settings
		next.AIProfiles = profiles
		next.ActiveAIProfile = norm.ID
		next.AIBaseURL = norm.BaseURL
		next.AIModel = norm.Model
		next.AIKey = norm.APIKey
		if err := a.saveSettings(next); err != nil {
			return err
		}
		if a.settingsPanel.open.Peek() && a.settingsPanel.editingProfileID.Peek() == norm.ID {
			a.settingsPanel.aiModel.Set(modelName)
		}
		a.isolateConversationOnProviderChange(oldProviderID, norm.ID)
		return nil
	}
	cfg := a.activeAIConfig()
	if cfg.ID == providerID || providerID == "" {
		next := a.settings
		next.AIModel = modelName
		if err := a.saveSettings(next); err != nil {
			return err
		}
		if a.settingsPanel.open.Peek() {
			a.settingsPanel.aiModel.Set(modelName)
		}
	}
	return nil
}

func (a *app) modelsForProfile(_ string, cachedModels []string, currentModel string) []string {
	list := mergeModelLists(cachedModels)
	if m := strings.TrimSpace(currentModel); m != "" && !slices.Contains(list, m) {
		list = append([]string{m}, list...)
	}
	return list
}

func computeConfiguredAIProfiles(s settings) []aiProfile {
	profiles, _ := dedupAIProfiles(s.AIProfiles, s.ActiveAIProfile)
	if len(profiles) > 0 {
		var out []aiProfile
		for _, prof := range profiles {
			norm := normalizeAIProfile(prof)
			if isAIProfileActive(norm) {
				out = append(out, norm)
			}
		}
		return out
	}
	if cfg := activeAIConfigFrom(s); cfg.BaseURL != "" || cfg.Model != "" || cfg.APIKey != "" {
		return []aiProfile{cfg}
	}
	return nil
}

func (a *app) configuredAIProfiles() []aiProfile {
	return a.aiProfilesMemo.Peek()
}

func (a *app) openAISettings() {
	a.openSettingsAt(settingsTabAI, false)
}

func (a *app) setAIKey(k string) {
	k = strings.TrimSpace(k)
	if k == a.settings.AIKey && a.settings.ActiveAIProfile == "" {
		return
	}
	if k != "" && a.vault != nil && a.vault.State() == vault.Unprotected {
		a.requireProtection(func() { a.setAIKey(k) })
		return
	}
	next := a.settings
	next.AIKey = k
	if next.ActiveAIProfile != "" && len(next.AIProfiles) > 0 {
		profiles := append([]aiProfile(nil), next.AIProfiles...)
		for i := range profiles {
			if profiles[i].ID == next.ActiveAIProfile {
				profiles[i].APIKey = k
				break
			}
		}
		next.AIProfiles = profiles
	}
	if err := a.saveSettings(next); err != nil {
		a.notice.Set(locales.AppSaveAIKeyFailed(err.Error()))
		return
	}
	if a.settingsPanel.open.Peek() {
		a.settingsPanel.aiKey.Set(k)
	}
}

// migrateAIKey 将旧版本明文保存在 device.json 或系统安全存储里的 AI Key 迁移到加密保险库并清理旧副本。
func (a *app) migrateAIKey() {
	if a.vault == nil || a.vault.State() != vault.Unlocked || a.local.AIKeyMigrated {
		return
	}
	legacy := strings.TrimSpace(a.local.LegacyAIKey)
	if legacy == "" && a.settings.AIKey == "" && a.device != nil {
		if b, err := a.device.Get("ai-api-key"); err == nil && len(b) > 0 {
			legacy = strings.TrimSpace(string(b))
		}
	}
	if legacy != "" && a.settings.AIKey == "" {
		next := a.settings
		next.AIKey = legacy
		if err := a.saveSettings(next); err != nil {
			return
		}
	}
	if a.device != nil && (legacy != "" || a.settings.AIKey != "") {
		_ = a.device.Delete("ai-api-key")
	}
	if a.local.LegacyAIKey != "" || !a.local.AIKeyMigrated {
		d := a.local
		d.LegacyAIKey = ""
		d.AIKeyMigrated = true
		_ = a.saveLocal(d)
	}
}

func (a *app) newAIRedactSession() *ai.RedactSession {
	_, _, redactRx := a.compiledAIRegexes()
	cidrs, _, _, _ := ai.ParseCIDRLines(a.settings.AIRedactCIDRs)
	return ai.NewRedactSession(ai.RedactSessionOptions{
		CustomPatterns:   redactRx,
		RedactPrivateIPs: a.settings.AIRedactPrivateIPs,
		ExtraCIDRs:       cidrs,
	})
}

func (a *app) aiClient() *ai.Client {
	return a.aiClientWithRedactor(nil)
}

func (a *app) aiClientWithRedactor(redactor *ai.RedactSession) *ai.Client {
	cfg := a.activeAIConfig()
	var redactFn func(string) (string, int)
	if !a.disableAIRedact.Load() {
		if redactor != nil {
			redactFn = redactor.Redact
		} else {
			_, _, redactRx := a.compiledAIRegexes()
			redactFn = func(s string) (string, int) {
				return ai.RedactSecretsWithCustom(s, redactRx)
			}
		}
	}
	return ai.NewClient(ai.Config{
		BaseURL:         cfg.BaseURL,
		APIKey:          cfg.APIKey,
		Model:           cfg.Model,
		ProxyURL:        a.aiProxyURLForProfile(cfg),
		Headers:         cfg.Headers,
		ReasoningEffort: cfg.ReasoningEffort,
		RedactFunc:      redactFn,
	})
}

func friendlyAIError(err error) string {
	switch {
	case errors.Is(err, ai.ErrNoAPIKey):
		return locales.AppAINoAPIKey()
	case errors.Is(err, ai.ErrInvalidEndpoint):
		return locales.AppAIInvalidEndpoint()
	case errors.Is(err, ai.ErrUnauthorized):
		return locales.AppAIUnauthorized()
	case errors.Is(err, ai.ErrRateLimited):
		return locales.AppAIRateLimited()
	case errors.Is(err, ai.ErrBadGateway):
		return locales.AppAIBadGateway()
	case errors.Is(err, ai.ErrTimeout) || errors.Is(err, context.DeadlineExceeded):
		return locales.AppAITimeout()
	case errors.Is(err, ai.ErrStreamInterrupted):
		return locales.AppAIStreamInterrupted()
	case errors.Is(err, ai.ErrInvalidResponse):
		return locales.AppAIInvalidResponse()
	case errors.Is(err, ai.ErrEmptyResponse):
		return locales.AppAIEmptyResponse()
	}
	var apiErr *ai.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusNotFound:
			if apiErr.Message != "" {
				return locales.AppAIModelNotFoundMsg(apiErr.Message)
			}
			return locales.AppAIModelNotFound()
		case http.StatusBadRequest, http.StatusUnprocessableEntity:
			if apiErr.Message != "" {
				return locales.AppAIRequestRejectedMsg(apiErr.Message)
			}
			return locales.AppAIRequestRejected()
		default:
			if apiErr.Message != "" {
				return locales.AppAIErrorHTTPMsg(apiErr.StatusCode, apiErr.Message)
			}
			return locales.AppAIErrorHTTP(apiErr.StatusCode)
		}
	}
	var (
		unknownCA x509.UnknownAuthorityError
		hostErr   x509.HostnameError
		certInv   x509.CertificateInvalidError
		recErr    tls.RecordHeaderError
		dnsErr    *net.DNSError
	)
	switch {
	case errors.As(err, &unknownCA), errors.As(err, &hostErr), errors.As(err, &certInv), errors.As(err, &recErr):
		return locales.AppAITLSError()
	case errors.As(err, &dnsErr):
		return locales.AppAIDNSError()
	case errors.Is(err, syscall.ECONNREFUSED):
		return locales.AppAIConnRefused()
	}
	if err != nil && strings.HasPrefix(err.Error(), "AI 服务返回错误") {
		return err.Error()
	}
	return locales.AppAIConnFailed()
}

func (a *app) hasRunningAI() bool {
	if a.ai.loading {
		return true
	}
	for _, s := range a.aiSessions {
		if s != nil && s.loading {
			return true
		}
	}
	return false
}
