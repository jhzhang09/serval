package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"serval/core/engine"
	"serval/core/hosts"
	"serval/core/keys"
	"serval/core/vault"
	"serval/locales"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// 保险库里的记录类型。
const (
	kindHost      = "host"
	kindKey       = "key"
	kindSettings  = "settings"
	kindProxy     = "proxy"
	kindIdentity  = "identity"
	kindSnippet   = "snippet"
	kindForward   = "forward"
	kindWorkspace = "workspace"
	kindAIChat    = "aichat"

	// settingsID 是随同步设置记录的固定 ID，多台设备修改后按同一条记录的 rev 合并。
	settingsID = "settings"
)

// deviceStore 是系统安全存储（正式运行时是 mygo.Secrets，测试里是内存实现）。
// 它只用来“在这台设备上记住”保险库密钥，不存放任何用户数据：用户数据都在保险库里，才能同步。
type deviceStore interface {
	Get(key string) ([]byte, error)
	Set(key string, value []byte) error
	Delete(key string) error
}

// presenceDeviceStore 是支持用户生物识别/系统密码验证的扩展安全存储接口。
type presenceDeviceStore interface {
	deviceStore
	SetWithPresence(key string, value []byte) error
	GetWithPrompt(key, reason string) ([]byte, error)
}

func rememberedKeyName(vaultID string) string { return "vault-key/" + vaultID }

// syncAIVaultState 根据主保险库状态同步初始化、解锁或锁定独立 AI 会话分片库（aichat.vault.json），
// 并在首次迁移时自动把旧版留在 vault.json 内的 aichat 记录迁移到分片库并从主库清理。
func (a *app) syncAIVaultState() {
	if a.vault == nil || a.vault.State() != vault.Unlocked || a.vault.Path() == "" {
		if a.aiVault != nil {
			a.aiVault.Lock()
			a.aiVault = nil
		}
		return
	}
	shardPath := filepath.Join(filepath.Dir(a.vault.Path()), "aichat.vault.json")
	shardID := a.vault.ID() + ":aichat"
	if a.aiVault == nil || a.aiVault.Path() != shardPath || a.aiVault.ID() != shardID {
		if a.aiVault != nil {
			a.aiVault.Lock()
			a.aiVault = nil
		}
		av, err := vault.OpenWithID(shardPath, a.vault.Device(), shardID)
		if err != nil {
			return
		}
		a.aiVault = av
	}
	vk := a.vault.Key()
	defer clear(vk)
	switch a.aiVault.State() {
	case vault.Unprotected:
		_ = a.aiVault.ProtectWithKey(vk)
	case vault.Locked:
		_ = a.aiVault.UnlockWithKey(vk)
	}
	if a.aiVault.State() != vault.Unlocked {
		return
	}

	// 自动迁移旧版 vault.json 中的 aichat 记录到独立分片，减轻主保险库体积
	legacyRecs, err := a.vault.List(kindAIChat)
	if err != nil || len(legacyRecs) == 0 {
		return
	}
	var putChanges, delChanges []vault.Change
	for _, r := range legacyRecs {
		delChanges = append(delChanges, vault.Change{Kind: kindAIChat, ID: r.ID, Delete: true})
		if _, exists, _ := a.aiVault.Get(r.ID); !exists {
			putChanges = append(putChanges, vault.Change{
				Kind: kindAIChat,
				ID:   r.ID,
				Data: r.Data,
			})
		}
	}
	if len(putChanges) > 0 {
		if err := a.aiVault.Apply(putChanges); err != nil {
			return
		}
	}
	if len(delChanges) > 0 {
		_ = a.vault.Apply(delChanges)
	}
}

// reload 从保险库重新读出主机、私钥、代码片段和随同步设置。保险库是唯一的数据来源，界面上的状态只是它的副本。
func (a *app) reload() {
	a.syncAIVaultState()
	a.hosts, a.keys, a.proxies, a.identities, a.snippets, a.forwards, a.workspaces, a.aiChats, a.settings = nil, nil, nil, nil, nil, nil, nil, nil, settings{}
	hostsErr := ""
	if err := decodeAll(a.vault, kindHost, &a.hosts); err != nil {
		hostsErr = err.Error()
	}
	if err := decodeAll(a.vault, kindProxy, &a.proxies); err != nil && hostsErr == "" {
		hostsErr = err.Error()
	}
	if err := decodeAll(a.vault, kindIdentity, &a.identities); err != nil && hostsErr == "" {
		hostsErr = err.Error()
	}
	if err := decodeAll(a.vault, kindForward, &a.forwards); err != nil && hostsErr == "" {
		hostsErr = err.Error()
	}
	if err := decodeAll(a.vault, kindKey, &a.keys); err != nil && hostsErr == "" {
		hostsErr = err.Error()
	}
	if err := decodeAll(a.vault, kindSnippet, &a.snippets); err != nil && hostsErr == "" {
		hostsErr = err.Error()
	}
	if err := decodeAll(a.vault, kindWorkspace, &a.workspaces); err != nil && hostsErr == "" {
		hostsErr = err.Error()
	}
	if a.aiVault != nil && a.aiVault.State() == vault.Unlocked {
		if err := decodeAll(a.aiVault, kindAIChat, &a.aiChats); err != nil && hostsErr == "" {
			hostsErr = err.Error()
		}
	}
	slices.SortStableFunc(a.aiChats, func(x, y aiChatRecord) int {
		if c := y.UpdatedAt.Compare(x.UpdatedAt); c != 0 {
			return c
		}
		if c := y.CreatedAt.Compare(x.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(x.ID, y.ID)
	})
	if err := decodeSettings(a.vault, &a.settings); err != nil && hostsErr == "" {
		hostsErr = err.Error()
	}
	a.syncAIAuditLogPath()
	a.syncAIAuditRedactRegexes()
	a.cmdHistory = nil
	if rec, ok, err := a.vault.Get(cmdHistoryRecordID); err == nil && ok {
		var store engine.CommandHistoryStore
		if json.Unmarshal(rec.Data, &store) == nil {
			a.cmdHistory = store.Entries
		}
	}
	a.cmdHistoryPanel.init()
	a.cmdHistoryPanel.entriesSig.Set(append([]engine.CommandHistoryEntry(nil), a.cmdHistory...))
	a.hostsError.Set(hostsErr)
	a.customGroups = slices.Clone(a.settings.CustomGroups)
	a.vaultUnlocked.Store(a.vaultOpen())
	// 同步合并也会修改主机策略，已打开的会话不能继续沿用旧权限。
	for _, t := range a.tabs {
		if h, ok := a.hostByID(t.host.ID); ok && h.AIPolicy != t.host.AIPolicy {
			host := t.host
			host.AIPolicy = h.AIPolicy
			t.setHost(host)
		}
	}
	a.emitVaultData()
	a.dropStaleTunnels()
	a.refreshTerminals()
	a.hydrateAISessionsFromVault()
	if a.local.AIMCPServerOn {
		a.syncAIMCPServer()
	}
	a.syncSSHAgent()
	a.refreshExternalMCPTools()
	a.refreshTrayMenu()
}

func decodeAll[T any](v *vault.Vault, kind string, out *[]T) error {
	records, err := v.List(kind)
	if err != nil {
		return err
	}
	for _, r := range records {
		var item T
		if err := json.Unmarshal(r.Data, &item); err != nil {
			return fmt.Errorf("%s%w", locales.LibRecordUnreadable(r.ID), err)
		}
		*out = append(*out, item)
	}
	return nil
}

func decodeSettings(v *vault.Vault, out *settings) error {
	r, ok, err := v.Get(settingsID)
	if err != nil || !ok {
		return err
	}
	if err := json.Unmarshal(r.Data, out); err != nil {
		return fmt.Errorf("%s%w", locales.LibRecordUnreadable(r.ID), err)
	}
	return nil
}

// hostChange、keyChange、settingsChange 把主机、私钥或设置转成保险库的修改。用 JSONChange 写入：
// 只替换本版本认识的字段，其他设备上更新版本的 Serval 加的字段原样保留。
func hostChange(h hosts.Host) vault.Change { return mustJSONChange(kindHost, h.ID, h) }

func keyChange(k keys.Key) vault.Change { return mustJSONChange(kindKey, k.ID, k) }

func settingsChange(s settings) vault.Change { return mustJSONChange(kindSettings, settingsID, s) }

func proxyChange(p hosts.Proxy) vault.Change { return mustJSONChange(kindProxy, p.ID, p) }

func identityChange(id hosts.Identity) vault.Change { return mustJSONChange(kindIdentity, id.ID, id) }

func snippetChange(s snippet) vault.Change { return mustJSONChange(kindSnippet, s.ID, s) }

func forwardChange(f hosts.Forward) vault.Change { return mustJSONChange(kindForward, f.ID, f) }

func workspaceChange(w hosts.Workspace) vault.Change { return mustJSONChange(kindWorkspace, w.ID, w) }

func aiChatChange(rec aiChatRecord) vault.Change { return mustJSONChange(kindAIChat, rec.ID, rec) }

func (a *app) workspaceByID(id string) (hosts.Workspace, bool) {
	if id == "" {
		return hosts.Workspace{}, false
	}
	i := slices.IndexFunc(a.workspaces, func(w hosts.Workspace) bool { return w.ID == id })
	if i < 0 {
		return hosts.Workspace{}, false
	}
	return a.workspaces[i], true
}

func (a *app) proxyByID(id string) (hosts.Proxy, bool) {
	i := slices.IndexFunc(a.proxies, func(p hosts.Proxy) bool { return p.ID == id })
	if i < 0 || id == "" {
		return hosts.Proxy{}, false
	}
	return a.proxies[i], true
}

func (a *app) identityByID(id string) (hosts.Identity, bool) {
	if id == "" {
		return hosts.Identity{}, false
	}
	i := slices.IndexFunc(a.identities, func(ident hosts.Identity) bool { return ident.ID == id })
	if i < 0 {
		return hosts.Identity{}, false
	}
	return a.identities[i], true
}

// effectiveHost 返回应用了可复用身份凭据后的主机副本（用于展示与命令拼接）。
// 引用的身份已不存在时原样返回 h，连接阶段会显式报错而不静默回退。
func (a *app) effectiveHost(h hosts.Host) hosts.Host {
	if h.IdentityID == "" {
		return h
	}
	if ident, ok := a.identityByID(h.IdentityID); ok {
		return hosts.ApplyIdentity(h, ident)
	}
	return h
}

// saveSettings 把随同步的偏好设置写进保险库并刷新界面。
func (a *app) saveSettings(s settings) error {
	return a.apply(settingsChange(s))
}

// loadLocal 读取本机设置文件（device.json）。文件不存在时使用默认值。
func (a *app) loadLocal() {
	d, err := loadDeviceSettings(a.devicePath)
	if err != nil {
		if a.hostsError.Peek() == "" {
			a.hostsError.Set(err.Error())
		}
		return
	}
	if d.SyncSecretPendingDelete && a.deviceAvailable() {
		if err := a.writeSyncPassword(""); err != nil {
			a.syncErr = err.Error()
		} else {
			d.SyncSecretPendingDelete = false
			if err := saveDeviceSettings(a.devicePath, d); err != nil {
				a.syncErr = err.Error()
			}
		}
	}
	a.local = d
	a.emitLocalData()
	a.autoLockMinutes.Store(int32(d.AutoLockMinutes))
	a.disableAIRedact.Store(d.DisableAIRedact)
	a.aiAuditFile.Store(d.AIAuditFile)
	a.sidebarOpen.Set(!d.SidebarCollapsed)
	if d.SidebarWidth > 0 {
		a.sidebarWidth.Set(min(max(d.SidebarWidth, 200), 360))
	}
	if d.FilesWidth > 0 {
		a.filesWidth.Set(min(max(d.FilesWidth, 300), 1200))
	}
	if d.AIWidth > 0 {
		a.aiWidth.Set(min(max(d.AIWidth, 340), 1200))
	}
	if (d.AIModeSet || d.AIMode != 0) && d.AIMode <= uint8(aiModeObserver) {
		a.ai.mode.Set(aiPermissionMode(d.AIMode))
	} else {
		a.ai.mode.Set(aiModeConfirm)
	}
	a.migrateAIKey()
}

// saveLocal 保存只属于本机的设置到 device.json，不写进保险库。
func (a *app) saveLocal(d deviceSettings) error {
	if err := saveDeviceSettings(a.devicePath, d); err != nil {
		return err
	}
	a.local = d
	a.emitLocalData()
	a.autoLockMinutes.Store(int32(d.AutoLockMinutes))
	a.disableAIRedact.Store(d.DisableAIRedact)
	a.aiAuditFile.Store(d.AIAuditFile)
	return nil
}

func loadDeviceSettings(path string) (deviceSettings, error) {
	if path == "" {
		return deviceSettings{AIMCPPort: defaultAIMCPPort, AIMCPIdleMinutes: defaultAIMCPIdleMinutes}, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return deviceSettings{AIMCPPort: defaultAIMCPPort, AIMCPIdleMinutes: defaultAIMCPIdleMinutes}, nil
	}
	if err != nil {
		return deviceSettings{}, fmt.Errorf("%s%w", locales.LibReadDeviceSettingsFailed(), err)
	}
	var cfg struct {
		deviceSettings
		TrayEnabled        *bool `json:"trayEnabled"`
		CloseToTray        bool  `json:"closeToTray"`
		DisableTray        *bool `json:"disableTray"`
		DisableCloseToTray *bool `json:"disableCloseToTray"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return deviceSettings{}, fmt.Errorf("%s%w", locales.LibDeviceSettingsCorrupt(path), err)
	}
	d := cfg.deviceSettings
	// 旧版只开启托盘时会省略 closeToTray。两项均缺失无法区分旧默认值和新配置。
	if cfg.DisableTray != nil || cfg.DisableCloseToTray != nil {
		d.DisableTray = cfg.DisableTray != nil && *cfg.DisableTray
		d.DisableCloseToTray = cfg.DisableCloseToTray != nil && *cfg.DisableCloseToTray
	} else if cfg.TrayEnabled != nil {
		d.DisableTray = !*cfg.TrayEnabled
		d.DisableCloseToTray = d.DisableTray || !cfg.CloseToTray
	}
	// 存量配置没有端口（0）或被手改出界时规范化为默认固定端口，下次保存即落盘。
	d.AIMCPPort = effectiveAIMCPPort(d.AIMCPPort)
	d.AIMCPIdleMinutes = effectiveAIMCPIdleMinutes(d.AIMCPIdleMinutes)
	if d.AIMCPTempMode && d.AIMCPServerOn {
		d.AIMCPServerOn = false
	}
	return d, nil
}

func saveDeviceSettings(path string, d deviceSettings) error {
	if path == "" {
		return nil
	}
	data, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("%s%w", locales.LibSaveDeviceSettingsFailed(), err)
	}
	tmp, err := os.CreateTemp(dir, ".device-*")
	if err != nil {
		return fmt.Errorf("%s%w", locales.LibSaveDeviceSettingsFailed(), err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("%s%w", locales.LibSaveDeviceSettingsFailed(), err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("%s%w", locales.LibSaveDeviceSettingsFailed(), err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("%s%w", locales.LibSaveDeviceSettingsFailed(), err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("%s%w", locales.LibSaveDeviceSettingsFailed(), err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("%s%w", locales.LibSaveDeviceSettingsFailed(), err)
	}
	return nil
}

func mustJSONChange(kind, id string, v any) vault.Change {
	ch, err := vault.JSONChange(kind, id, v)
	if err != nil {
		panic(err) // 结构里只有基本类型，序列化不会失败；失败说明结构定义写错了
	}
	return ch
}

// apply 写入保险库并刷新列表。写入失败时列表保持原样。
func (a *app) apply(changes ...vault.Change) error {
	if err := a.vault.Apply(changes); err != nil {
		return err
	}
	a.reload()
	// 标签和卡片标题里的主机副本跟着更新（改名、改密码后重新连接要用新值）。
	for _, t := range a.tabs {
		if i := slices.IndexFunc(a.hosts, func(h hosts.Host) bool { return h.ID == t.host.ID }); i >= 0 {
			wasProd := t.host.Production
			t.setHost(a.hosts[i])
			if !wasProd && t.host.Production && t.root != nil {
				t.root.each(func(p *pane) {
					a.removeBroadcast(p.id)
				})
			}
		}
	}
	a.refreshTerminals()
	a.noteVaultChanged()
	return nil
}

func (a *app) keyByID(id string) (keys.Key, bool) {
	i := slices.IndexFunc(a.keys, func(k keys.Key) bool { return k.ID == id })
	if i < 0 {
		return keys.Key{}, false
	}
	return a.keys[i], true
}

func (a *app) hostByID(id string) (hosts.Host, bool) {
	i := slices.IndexFunc(a.hosts, func(h hosts.Host) bool { return h.ID == id })
	if i < 0 {
		return hosts.Host{}, false
	}
	return a.hosts[i], true
}

// setupSheet 是“设置主密码”面板。第一次保存密码或私钥时出现。
type setupSheet struct {
	open                      *ui.Signal[bool]
	password, confirm         *ui.Signal[string]
	showPassword, showConfirm *ui.Signal[bool]
	remember                  *ui.Signal[bool]
	busy                      *ui.Signal[bool]
	err                       *ui.Signal[string]
	// then 是设置成功后继续执行的操作（保存表单、添加私钥、带着“记住密码”重新连接）。
	then func()
}

func (s *setupSheet) init() {
	if s.open != nil {
		return
	}
	s.open = ui.NewSignal(false)
	s.password = ui.NewSignal("")
	s.confirm = ui.NewSignal("")
	s.showPassword = ui.NewSignal(false)
	s.showConfirm = ui.NewSignal(false)
	s.remember = ui.NewSignal(false)
	s.busy = ui.NewSignal(false)
	s.err = ui.NewSignal("")
}

func (s *setupSheet) reset() {
	s.init()
	s.open.Set(false)
	s.password.Set("")
	s.confirm.Set("")
	s.showPassword.Set(false)
	s.showConfirm.Set(false)
	s.remember.Set(false)
	s.busy.Set(false)
	s.err.Set("")
	s.then = nil
}

// deviceAvailable 报告系统安全存储当前是否可用（部分无 Secret Service 的 Linux 桌面会返回 ErrUnsupported）。
func (a *app) deviceAvailable() bool {
	return a.device != nil && a.deviceSupported
}

// probeDeviceSecrets 探测系统安全存储是否受当前桌面环境支持。
func (a *app) probeDeviceSecrets() {
	a.rememberedKnown = false
	a.rememberedValue = false
	a.rememberedVaultID = ""
	a.rememberedDev = nil
	a.syncPassCached = false
	a.syncPassValue = ""
	a.syncPassDev = nil
	if a.device == nil {
		a.deviceSupported = false
		return
	}
	_, err := a.device.Get("serval-secrets-probe")
	a.deviceSupported = !errors.Is(err, errors.ErrUnsupported)
}

// requireProtection 保证保险库已加密后再执行 then。还没设置主密码时先请用户设置，
// 取消则什么都不做，原来的面板保持打开，用户可以去掉要保存的秘密。
func (a *app) requireProtection(then func()) {
	if a.vault.State() != vault.Unprotected {
		then()
		return
	}
	a.setup.reset()
	a.setup.remember.Set(a.deviceAvailable())
	a.setup.then = then
	a.setup.open.Set(true)
}

// submitSetup 在后台派生主密码并加密保险库，避免 Argon2id 阻塞主线程。
func (a *app) submitSetup() {
	s := &a.setup
	s.init()
	if s.busy.Peek() {
		return
	}
	password := s.password.Peek()
	if password != s.confirm.Peek() {
		s.err.Set(locales.LibMasterPasswordMismatch())
		return
	}
	s.busy.Set(true)
	s.err.Set("")
	go func() {
		err := a.vault.Protect(password)
		a.post(func() {
			s := &a.setup
			s.busy.Set(false)
			if !s.open.Peek() {
				return
			}
			if err != nil {
				s.err.Set(err.Error())
				return
			}
			a.rememberOnDevice(s.remember.Peek())
			then := s.then
			a.setup.reset()
			a.syncAIVaultState()
			a.migrateAIKey()
			a.noteVaultChanged()
			a.toast(ui.Toast{Title: locales.LibMasterPasswordSet()})
			if then != nil {
				then()
			}
		})
	}()
}

// supportsPresenceUnlock 报告当前设备存储是否可用且实现了用户验证接口。
func (a *app) supportsPresenceUnlock() bool {
	if !a.deviceAvailable() {
		return false
	}
	_, ok := a.device.(presenceDeviceStore)
	return ok
}

// canBiometricUnlock 报告本机是否已开启生物识别解锁且存储实现支持用户验证。
func (a *app) canBiometricUnlock() bool {
	return a.local.BiometricUnlock && a.supportsPresenceUnlock()
}

func (a *app) persistBiometricFlag(on bool) {
	if a.local.BiometricUnlock == on {
		return
	}
	next := a.local
	next.BiometricUnlock = on
	if a.devicePath != "" {
		if err := a.saveLocal(next); err != nil {
			a.toast(ui.Toast{Title: locales.SetBiometricSaveFailed(), Description: err.Error(), Type: "error"})
			return
		}
		return
	}
	a.local = next
	a.emitLocalData()
}

// rememberOnDevice 按用户的选择在系统安全存储里保存或删除保险库密钥。
func (a *app) rememberOnDevice(remember bool) {
	if !a.deviceAvailable() {
		return
	}
	name := rememberedKeyName(a.vault.ID())
	if !remember {
		if err := a.device.Delete(name); errors.Is(err, errors.ErrUnsupported) {
			a.deviceSupported = false
			return
		}
		a.persistBiometricFlag(false)
		a.rememberedKnown = true
		a.rememberedValue = false
		a.rememberedVaultID = a.vault.ID()
		a.rememberedDev = a.device
		return
	}
	var err error
	vk := a.vault.Key()
	defer clear(vk)
	if a.local.BiometricUnlock {
		if ps, ok := a.device.(presenceDeviceStore); ok {
			err = ps.SetWithPresence(name, vk)
			if errors.Is(err, errors.ErrUnsupported) {
				a.persistBiometricFlag(false)
				err = a.device.Set(name, vk)
			}
		} else {
			a.persistBiometricFlag(false)
			err = a.device.Set(name, vk)
		}
	} else {
		err = a.device.Set(name, vk)
	}
	if err != nil {
		if errors.Is(err, errors.ErrUnsupported) {
			a.deviceSupported = false
			return
		}
		a.toast(ui.Toast{Title: locales.LibRememberMasterFailed(), Description: err.Error(), Type: "error"})
		return
	}
	a.rememberedKnown = true
	a.rememberedValue = true
	a.rememberedVaultID = a.vault.ID()
	a.rememberedDev = a.device
}

// setBiometricUnlock 切换“解锁时要求生物识别或系统验证”，返回切换后的实际状态。
func (a *app) setBiometricUnlock(enable bool) bool {
	if a.vault == nil || a.vault.State() != vault.Unlocked {
		return a.local.BiometricUnlock
	}
	name := rememberedKeyName(a.vault.ID())
	if enable {
		ps, ok := a.device.(presenceDeviceStore)
		if !ok || !a.deviceAvailable() {
			a.toast(ui.Toast{Title: locales.SetBiometricUnsupported(), Type: "error"})
			return false
		}
		vk := a.vault.Key()
		defer clear(vk)
		err := ps.SetWithPresence(name, vk)
		if errors.Is(err, errors.ErrUnsupported) {
			a.toast(ui.Toast{Title: locales.SetBiometricUnsupported(), Type: "error"})
			return false
		}
		if err != nil {
			a.toast(ui.Toast{Title: locales.SetBiometricSaveFailed(), Description: err.Error(), Type: "error"})
			return false
		}
		a.persistBiometricFlag(true)
		a.rememberedKnown = true
		a.rememberedValue = true
		a.rememberedVaultID = a.vault.ID()
		a.rememberedDev = a.device
		a.toast(ui.Toast{Title: locales.SetBiometricEnabled()})
		return true
	}
	if a.isRememberedOnDevice() {
		vk := a.vault.Key()
		defer clear(vk)
		if err := a.device.Set(name, vk); err != nil {
			a.toast(ui.Toast{Title: locales.SetBiometricSaveFailed(), Description: err.Error(), Type: "error"})
			return a.local.BiometricUnlock
		}
	}
	a.persistBiometricFlag(false)
	a.toast(ui.Toast{Title: locales.SetBiometricDisabled()})
	return false
}

// isRememberedOnDevice 检查这台设备的安全存储里是否记住了保险库密钥。
// 读取一次后在当前会话内缓存，避免每次打开设置或锁定保险库都重复触发系统钥匙串弹窗。
// 开启生物识别解锁时直接返回 true，绝不为了探测状态调用 Get 而误弹 Touch ID。
func (a *app) isRememberedOnDevice() bool {
	if !a.deviceAvailable() || a.vault == nil {
		return false
	}
	if a.local.BiometricUnlock {
		return true
	}
	vid := a.vault.ID()
	if a.rememberedKnown && a.rememberedVaultID == vid && a.rememberedDev == a.device {
		return a.rememberedValue
	}
	key, err := a.device.Get(rememberedKeyName(vid))
	if len(key) > 0 {
		defer clear(key)
	}
	if errors.Is(err, errors.ErrUnsupported) {
		a.deviceSupported = false
		return false
	}
	ok := err == nil && len(key) > 0
	a.rememberedKnown = true
	a.rememberedValue = ok
	a.rememberedVaultID = vid
	a.rememberedDev = a.device
	return ok
}

// unlockWithRemembered 启动时用本机记住的密钥自动解锁。启用生物识别解锁时不调用 Get，
// 避免在窗口就绪前阻塞或弹窗，由 lockScreen 与异步 unlockWithBiometric 处理。
func (a *app) unlockWithRemembered() bool {
	if a.vault.State() != vault.Locked || !a.deviceAvailable() {
		return false
	}
	if a.local.BiometricUnlock {
		a.rememberedKnown = true
		a.rememberedValue = true
		a.rememberedVaultID = a.vault.ID()
		a.rememberedDev = a.device
		return false
	}
	vid := a.vault.ID()
	key, err := a.device.Get(rememberedKeyName(vid))
	if len(key) > 0 {
		defer clear(key)
	}
	if errors.Is(err, errors.ErrUnsupported) {
		a.deviceSupported = false
		return false
	}
	a.rememberedKnown = true
	a.rememberedVaultID = vid
	a.rememberedDev = a.device
	if err != nil || len(key) == 0 {
		a.rememberedValue = false
		return false
	}
	if err := a.vault.UnlockWithKey(key); err != nil {
		// 主密码在另一台设备上改过不会导致这里失败（VK 不变）；失败说明存储的内容坏了，删掉重来。
		a.device.Delete(rememberedKeyName(vid))
		a.rememberedValue = false
		return false
	}
	a.rememberedValue = true
	a.reload()
	return true
}

// unlockWithBiometric 在后台调用系统生物识别/用户验证读取保险库密钥并解锁。
func (a *app) unlockWithBiometric() {
	if a.vault == nil || a.vault.State() != vault.Locked || !a.canBiometricUnlock() {
		return
	}
	ps, ok := a.device.(presenceDeviceStore)
	if !ok {
		return
	}
	u := &a.unlock
	u.init()
	if u.busy.Peek() {
		return
	}
	u.busy.Set(true)
	u.err.Set("")
	vid := a.vault.ID()
	reason := locales.BiometricUnlockReason()
	go func() {
		key, err := ps.GetWithPrompt(rememberedKeyName(vid), reason)
		posted := a.post(func() {
			if len(key) > 0 {
				defer clear(key)
			}
			u.busy.Set(false)
			if a.vault == nil || a.vault.State() != vault.Locked {
				return
			}
			switch {
			case errors.Is(err, mygo.ErrSecretCanceled):
				u.err.Set(locales.BiometricUnlockCanceled())
				return
			case errors.Is(err, mygo.ErrSecretInvalidated), errors.Is(err, mygo.ErrSecretNotFound):
				_ = a.device.Delete(rememberedKeyName(vid))
				a.persistBiometricFlag(false)
				a.rememberedKnown = true
				a.rememberedValue = false
				a.rememberedVaultID = vid
				a.rememberedDev = a.device
				u.err.Set(locales.BiometricUnlockInvalidated())
				return
			case errors.Is(err, errors.ErrUnsupported):
				a.persistBiometricFlag(false)
				u.err.Set(locales.SetBiometricUnsupported())
				return
			case err != nil:
				u.err.Set(locales.BiometricUnlockFailed(err.Error()))
				return
			}
			if err := a.vault.UnlockWithKey(key); err != nil {
				_ = a.device.Delete(rememberedKeyName(vid))
				a.persistBiometricFlag(false)
				a.rememberedKnown = true
				a.rememberedValue = false
				a.rememberedVaultID = vid
				a.rememberedDev = a.device
				u.err.Set(locales.BiometricUnlockInvalidated())
				return
			}
			a.rememberedKnown = true
			a.rememberedValue = true
			a.rememberedVaultID = vid
			a.rememberedDev = a.device
			a.unlock.reset(false)
			a.reload()
			a.migrateAIKey()
			a.restoreSession()
			a.onVaultReady()
		})
		if !posted && len(key) > 0 {
			clear(key)
		}
	}()
}

// unlockState 是锁定页面的输入。
type unlockState struct {
	password     *ui.Signal[string]
	showPassword *ui.Signal[bool]
	remember     *ui.Signal[bool]
	busy         *ui.Signal[bool]
	err          *ui.Signal[string]
}

func (u *unlockState) init() {
	if u.password != nil {
		return
	}
	u.password = ui.NewSignal("")
	u.showPassword = ui.NewSignal(false)
	u.remember = ui.NewSignal(false)
	u.busy = ui.NewSignal(false)
	u.err = ui.NewSignal("")
}

func (u *unlockState) reset(remember bool) {
	u.init()
	u.password.Set("")
	u.showPassword.Set(false)
	u.remember.Set(remember)
	u.busy.Set(false)
	u.err.Set("")
}

// submitUnlock 在后台派生主密码并解锁保险库，避免 Argon2id 阻塞主线程。
func (a *app) submitUnlock() {
	u := &a.unlock
	u.init()
	if u.busy.Peek() {
		return
	}
	password := u.password.Peek()
	u.password.Set("")
	u.showPassword.Set(false)
	u.busy.Set(true)
	u.err.Set("")
	go func() {
		err := a.vault.Unlock(password)
		a.post(func() {
			u := &a.unlock
			u.busy.Set(false)
			if errors.Is(err, vault.ErrWrongPassword) {
				u.err.Set(locales.LibMasterPasswordWrong())
				return
			}
			if err != nil {
				u.err.Set(err.Error())
				return
			}
			a.rememberOnDevice(u.remember.Peek())
			a.unlock.reset(false)
			a.reload()
			a.migrateAIKey()
			a.restoreSession()
			a.onVaultReady()
		})
	}()
}
