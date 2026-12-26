package main

import (
	"errors"
	"fmt"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"os"
	"path/filepath"
	"serval/core/aimcp"
	"serval/core/hosts"
	"serval/core/keys"
	"serval/core/vault"
	"serval/design"
	"serval/locales"
	"slices"
	"time"
)

func (a *app) clearBackupState() {
	p := &a.settingsPanel
	p.backupPromptOpen.Set(false)
	p.backupPassword.Set("")
	p.showBackupPw.Set(false)
	p.backupBusy.Set(false)
	p.backupErr.Set("")
	if p.backupVault != nil {
		p.backupVault.Lock()
		p.backupVault = nil
	}
}

func (a *app) vaultBackupSection() {
	p := &a.settingsPanel

	ui.Field(locales.SetBackupTitle(), func() {
		ui.Row().Style(style.Gap(8)).Children(func() {
			design.Button(locales.SetBackupExport).Key("settingsBackupExport").Disabled(p.backupBusy).OnClick(a.exportVaultBackup)
			design.Button(locales.SetBackupRestore).Key("settingsBackupRestore").Disabled(p.backupBusy).OnClick(a.startRestoreBackup)
		})
	}).Description(locales.SetBackupDesc())

	ui.Show(p.backupPromptOpen, func() {
		form := ui.Column().Key("settingsBackupPrompt").Style(style.Gap(10), style.Padding(12), style.Radius(design.RadiusRow), style.Background(design.ColorHover))
		form.Children(func() {
			ui.Text(locales.SetBackupEnterPassword).Style(style.FontWeight(600))
			ui.Text(locales.SetBackupOtherVaultHint).
				Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
			ui.Field(locales.SetBackupPassword(), func() {
				passwordInput("settingsBackupPw", locales.SetBackupPassword(), p.backupPassword, p.showBackupPw, func(el *ui.TextInputElement) {
					el.OnSubmit(a.submitBackupPassword).AutoFocus()
				})
			})
			ui.Show(func() bool { return p.backupErr.Get() != "" }, func() {
				ui.Text(p.backupErr).Key("settingsBackupError").Style(style.TextColor(design.ColorDanger), style.FontSize(design.TextSmall))
			})
			ui.Row().Style(style.Justify(style.End), style.Gap(8)).Children(func() {
				design.Button(locales.Cancel).Key("settingsBackupCancel").Disabled(p.backupBusy).OnClick(a.clearBackupState)
				loadingButton("settingsBackupSubmit", func() string {
					if p.backupBusy.Get() {
						return locales.SheetUnlocking()
					}
					return locales.SetBackupUnlockMerge()
				}, true, p.backupBusy, a.submitBackupPassword)
			})
		})
		form.ScrollIntoView(ui.ScrollIntoViewOptions{})
		ui.Watch(p.backupErr.Get, func(err, _ string) {
			if err != "" {
				form.ScrollIntoView(ui.ScrollIntoViewOptions{})
			}
		})
	})
}

func (a *app) exportVaultBackup() {
	if a.vault == nil {
		return
	}
	if a.vault.State() == vault.Unprotected {
		a.requireProtection(a.exportVaultBackup)
		return
	}
	if a.vault.State() == vault.Locked || a.chooseSavePath == nil {
		return
	}
	p := &a.settingsPanel
	p.err.Set("")
	defaultName := fmt.Sprintf("serval-backup-%s.json", time.Now().Format("20060102"))
	savePath, err := a.chooseSavePath(defaultName)
	if err != nil {
		p.err.Set(locales.SetBackupSaveDialogErr(err.Error()))
		return
	}
	if savePath == "" {
		return
	}
	a.syncAIVaultState()
	if a.aiVault == nil || a.aiVault.ID() != a.vault.ID()+":aichat" || a.aiVault.State() != vault.Unlocked {
		p.err.Set(locales.SetBackupExportErr(locales.SetBackupAIChatReadErr()))
		return
	}
	chats, err := a.aiVault.List(kindAIChat)
	if err != nil {
		p.err.Set(locales.SetBackupExportErr(err.Error()))
		return
	}
	data, err := a.vault.BackupWithRecords(chats)
	if err != nil {
		p.err.Set(locales.SetBackupExportErr(err.Error()))
		return
	}
	if err := os.MkdirAll(filepath.Dir(savePath), 0o700); err != nil {
		p.err.Set(locales.SetBackupExportErr(err.Error()))
		return
	}
	if err := writePrivateFile(savePath, data); err != nil {
		p.err.Set(locales.SetBackupExportErr(err.Error()))
		return
	}
	a.toast(ui.Toast{Title: locales.SetBackupExported(), Description: filepath.Base(savePath)})
}

func (a *app) startRestoreBackup() {
	p := &a.settingsPanel
	if p.backupBusy.Peek() || a.vault == nil || a.chooseBackupFile == nil {
		return
	}
	p.err.Set("")
	backupPath, err := a.chooseBackupFile()
	if err != nil {
		p.err.Set(locales.SetBackupChooseErr(err.Error()))
		return
	}
	if backupPath == "" {
		return
	}
	raw, err := os.ReadFile(backupPath)
	if err != nil {
		p.err.Set(locales.SetBackupReadErr(err.Error()))
		return
	}
	bv, err := openVaultBytes(raw)
	if err != nil {
		p.err.Set(err.Error())
		return
	}

	if a.vault.Empty() {
		if err := a.vault.Adopt(raw); err != nil {
			p.err.Set(err.Error())
			return
		}
		a.clearBackupState()
		a.settingsPanel.reset()
		if a.vault.State() == vault.Locked {
			a.lockVault()
			a.unlock.reset(a.deviceAvailable())
			a.toast(ui.Toast{Title: locales.SetBackupImported(), Description: locales.SetBackupUnlockHint()})
			return
		}
		a.hosts, a.keys, a.proxies, a.snippets, a.forwards = nil, nil, nil, nil, nil
		a.settings = settings{}
		a.emitVaultData()
		a.reload()
		a.noteVaultChanged()
		a.toast(ui.Toast{Title: locales.SetBackupRestored()})
		return
	}

	if bv.ID() == a.vault.ID() {
		changed, err := a.vault.Merge(raw)
		if err == nil {
			a.clearBackupState()
			if changed {
				a.reload()
				a.noteVaultChanged()
				a.toast(ui.Toast{Title: locales.SetBackupMergedSame()})
			} else {
				a.toast(ui.Toast{Title: locales.SetBackupAlreadyUpToDate()})
			}
			return
		}
		if !errors.Is(err, vault.ErrKeyMismatch) {
			p.err.Set(err.Error())
			return
		}
	}

	if bv.State() == vault.Unlocked {
		a.applyBackupRecords(bv)
		return
	}

	p.backupPassword.Set("")
	p.showBackupPw.Set(false)
	p.backupBusy.Set(false)
	p.backupErr.Set("")
	p.backupVault = bv
	p.backupPromptOpen.Set(true)
}

// submitBackupPassword 在后台用 Argon2id 解锁另一个保险库的备份文件，避免阻塞主线程。
func (a *app) submitBackupPassword() {
	p := &a.settingsPanel
	if p.backupBusy.Peek() || p.backupVault == nil {
		return
	}
	pw := p.backupPassword.Peek()
	bv := p.backupVault
	p.backupBusy.Set(true)
	p.backupErr.Set("")
	go func() {
		err := bv.Unlock(pw)
		a.post(func() {
			p := &a.settingsPanel
			if !p.open.Peek() || !p.backupPromptOpen.Peek() || p.backupVault != bv {
				if err == nil {
					bv.Lock()
				}
				return
			}
			p.backupBusy.Set(false)
			if err != nil {
				if errors.Is(err, vault.ErrWrongPassword) {
					p.backupErr.Set(locales.SetBackupWrongPassword())
				} else {
					p.backupErr.Set(err.Error())
				}
				return
			}
			p.backupPassword.Set("")
			p.showBackupPw.Set(false)
			a.applyBackupRecords(bv)
		})
	}()
}

func (a *app) applyBackupRecords(bv *vault.Vault) {
	if bv == nil || a.vault == nil {
		return
	}
	var (
		bHosts      []hosts.Host
		bKeys       []keys.Key
		bProxies    []hosts.Proxy
		bIdentities []hosts.Identity
		bForwards   []hosts.Forward
		bSnippets   []snippet
		bWorkspaces []hosts.Workspace
		bKnownHosts []knownHost
		bAIChats    []aiChatRecord
	)
	for _, fn := range []func() error{
		func() error { return decodeAll(bv, kindHost, &bHosts) },
		func() error { return decodeAll(bv, kindKey, &bKeys) },
		func() error { return decodeAll(bv, kindProxy, &bProxies) },
		func() error { return decodeAll(bv, kindIdentity, &bIdentities) },
		func() error { return decodeAll(bv, kindForward, &bForwards) },
		func() error { return decodeAll(bv, kindSnippet, &bSnippets) },
		func() error { return decodeAll(bv, kindWorkspace, &bWorkspaces) },
		func() error { return decodeAll(bv, kindKnownHost, &bKnownHosts) },
		func() error { return decodeAll(bv, kindAIChat, &bAIChats) },
	} {
		if err := fn(); err != nil {
			a.settingsPanel.backupErr.Set(err.Error())
			a.settingsPanel.err.Set(err.Error())
			return
		}
	}

	var changes []vault.Change
	hasSecrets := false

	usedKeyNames := make(map[string]bool, len(a.keys))
	for _, k := range a.keys {
		usedKeyNames[k.Name] = true
	}
	for _, k := range bKeys {
		if _, exists := a.keyByID(k.ID); exists {
			continue
		}
		k.Name = uniqueImportedName(k.Name, usedKeyNames)
		if k.PrivateKey != "" || k.Passphrase != "" {
			hasSecrets = true
		}
		changes = append(changes, keyChange(k))
	}

	usedProxyNames := make(map[string]bool, len(a.proxies))
	for _, px := range a.proxies {
		usedProxyNames[px.Name] = true
	}
	for _, px := range bProxies {
		if _, exists := a.proxyByID(px.ID); exists {
			continue
		}
		px.Name = uniqueImportedName(px.Name, usedProxyNames)
		if px.Password != "" {
			hasSecrets = true
		}
		changes = append(changes, proxyChange(px))
	}

	usedIdentityNames := make(map[string]bool, len(a.identities))
	for _, ident := range a.identities {
		usedIdentityNames[ident.Name] = true
	}
	for _, ident := range bIdentities {
		if _, exists := a.identityByID(ident.ID); exists {
			continue
		}
		ident.Name = uniqueImportedName(ident.Name, usedIdentityNames)
		if ident.HasSecrets() {
			hasSecrets = true
		}
		changes = append(changes, identityChange(ident))
	}

	usedHostNames := make(map[string]bool, len(a.hosts))
	for _, h := range a.hosts {
		usedHostNames[h.Name] = true
	}
	for _, h := range bHosts {
		if _, exists := a.hostByID(h.ID); exists {
			continue
		}
		h.Name = uniqueImportedName(h.Name, usedHostNames)
		if h.Password != "" || h.TOTPSecret != "" {
			hasSecrets = true
		}
		changes = append(changes, hostChange(h))
	}

	for _, fw := range bForwards {
		if slices.ContainsFunc(a.forwards, func(x hosts.Forward) bool { return x.ID == fw.ID }) {
			continue
		}
		changes = append(changes, forwardChange(fw))
	}

	usedSnippetNames := make(map[string]bool, len(a.snippets))
	for _, sn := range a.snippets {
		usedSnippetNames[sn.Name] = true
	}
	for _, sn := range bSnippets {
		if _, exists := a.snippetByID(sn.ID); exists {
			continue
		}
		sn.Name = uniqueImportedName(sn.Name, usedSnippetNames)
		hasSecrets = true
		changes = append(changes, snippetChange(sn))
	}

	usedWorkspaceNames := make(map[string]bool, len(a.workspaces))
	for _, ws := range a.workspaces {
		usedWorkspaceNames[ws.Name] = true
	}
	for _, ws := range bWorkspaces {
		if _, exists := a.workspaceByID(ws.ID); exists {
			continue
		}
		ws.Name = uniqueImportedName(ws.Name, usedWorkspaceNames)
		changes = append(changes, workspaceChange(ws))
	}

	for _, kh := range bKnownHosts {
		id := knownHostID(kh.Host)
		if _, ok, _ := a.vault.Get(id); ok {
			continue
		}
		ch, err := vault.JSONChange(kindKnownHost, id, kh)
		if err != nil {
			a.settingsPanel.backupErr.Set(err.Error())
			a.settingsPanel.err.Set(err.Error())
			return
		}
		changes = append(changes, ch)
	}

	var aiChatChanges []vault.Change
	for _, ch := range bAIChats {
		if ch.ID == "" || slices.ContainsFunc(a.aiChats, func(x aiChatRecord) bool { return x.ID == ch.ID }) {
			continue
		}
		hasSecrets = true
		aiChatChanges = append(aiChatChanges, aiChatChange(ch))
	}

	if _, hasSettings, _ := a.vault.Get(settingsID); !hasSettings {
		var bs settings
		if err := decodeSettings(bv, &bs); err == nil && hasNonEmptySettings(bs) {
			if bs.AIKey != "" ||
				slices.ContainsFunc(bs.AIProfiles, func(pr aiProfile) bool { return pr.APIKey != "" || len(pr.Headers) > 0 }) ||
				slices.ContainsFunc(bs.AIMCPServers, func(srv aimcp.ServerConfig) bool { return len(srv.Headers) > 0 }) {
				hasSecrets = true
			}
			changes = append(changes, settingsChange(bs))
		}
	}

	totalNew := len(changes) + len(aiChatChanges)
	if totalNew == 0 {
		a.clearBackupState()
		a.toast(ui.Toast{Title: locales.SetBackupNothingToAdd()})
		return
	}

	if hasSecrets && a.vault.State() == vault.Unprotected {
		a.requireProtection(func() { a.applyBackupRecords(bv) })
		return
	}

	if len(aiChatChanges) > 0 {
		a.syncAIVaultState()
		if a.aiVault == nil || a.aiVault.State() != vault.Unlocked {
			a.settingsPanel.backupErr.Set(locales.SetBackupAIChatWriteErr())
			a.settingsPanel.err.Set(a.settingsPanel.backupErr.Peek())
			return
		}
		if err := a.aiVault.Apply(aiChatChanges); err != nil {
			a.settingsPanel.backupErr.Set(err.Error())
			a.settingsPanel.err.Set(err.Error())
			return
		}
		a.noteAIVaultChanged()
	}
	if len(changes) > 0 {
		if err := a.apply(changes...); err != nil {
			a.settingsPanel.backupErr.Set(err.Error())
			a.settingsPanel.err.Set(err.Error())
			return
		}
	} else {
		a.reload()
	}
	a.clearBackupState()
	a.toast(ui.Toast{Title: locales.SetBackupMergedCount(totalNew)})
}

func uniqueImportedName(name string, used map[string]bool) string {
	if name == "" || !used[name] {
		used[name] = true
		return name
	}
	candidate := locales.SetBackupSuffix(name)
	for i := 2; used[candidate]; i++ {
		candidate = locales.SetBackupSuffixN(name, i)
	}
	used[candidate] = true
	return candidate
}

func hasNonEmptySettings(s settings) bool {
	return s.Appearance != "" || s.TerminalFontFamily != "" || s.TerminalFontSize != 0 ||
		s.TerminalLineHeight != 0 || s.TerminalCursor != "" || s.TerminalScrollbackMB != 0 ||
		s.TerminalThemeLight != "" || s.TerminalThemeDark != "" || s.TerminalCopyOnSelect ||
		s.TerminalRightClick != "" || s.AIBaseURL != "" || s.AIModel != "" || s.AIKey != "" ||
		len(s.AIProfiles) > 0 || len(s.CustomGroups) > 0
}

func openVaultBytes(raw []byte) (*vault.Vault, error) {
	dir, err := os.MkdirTemp("", "serval-backup-*")
	if err != nil {
		return nil, fmt.Errorf("%s: %w", locales.SetBackupReadWrapErr(), err)
	}
	defer os.RemoveAll(dir)
	p := filepath.Join(dir, "vault.json")
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		return nil, fmt.Errorf("%s: %w", locales.SetBackupReadWrapErr(), err)
	}
	bv, err := vault.Open(p, "backup")
	if err != nil {
		return nil, err
	}
	if bv.ID() == "" {
		return nil, errors.New(locales.SetBackupInvalidFormat())
	}
	return bv, nil
}
