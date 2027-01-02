package main

import (
	"errors"
	"fmt"
	"github.com/egoist/mygo/plugins/loading"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"path"
	"serval/core/aimcp"
	"serval/core/syncer"
	"serval/core/vault"
	"serval/design"
	"serval/locales"
	"slices"
	"strconv"
	"strings"
)

// 外观设置。默认（空值）跟随系统。
const (
	appearanceSystem = ""
	appearanceLight  = "light"
	appearanceDark   = "dark"
)

var appearanceModes = []string{appearanceSystem, appearanceLight, appearanceDark}

var autoLockChoices = []int{0, 5, 15, 30, 60}

var fontSizes = []float32{11, 12, 13, 14, 15, 16}

var fontSizeLabels = []string{"11", "12", "13", "14", "15", "16"}

var lineHeights = []float32{1.0, 1.15, 1.3, 1.5}

var lineHeightLabels = []string{"1.0", "1.15", "1.3", "1.5"}

var cursorStyles = []string{"block", "bar", "underline"}

// cursorStyleLabels 在渲染时取文案，避免包初始化时钉死语言。
func cursorStyleLabels() []string {
	return []string{locales.SetCursorBlock(), locales.SetCursorBar(), locales.SetCursorUnderline()}
}

var rightClickModes = []string{"", "paste", "copy_or_paste"}

func rightClickModeLabels() []string {
	return []string{locales.SetRightClickMenu(), locales.SetRightClickPaste(), locales.SetRightClickCopyOrPaste()}
}

var minContrastChoices = []float32{0, 3.0, 4.5, 7.0}

func minContrastLabels() []string {
	return []string{
		locales.SetMinContrastOff(),
		locales.SetMinContrastMild(),
		locales.SetMinContrastStandard(),
		locales.SetMinContrastHigh(),
	}
}

// 回滚缓冲区按容量设置：终端插件的 Scrollback 单位是字节，一行占多少字节取决于内容，
// 按“行数”标注会误导。0 表示插件默认的 10 MB。
var scrollbackMB = []int{5, 10, 50, 100}

var scrollbackLabels = []string{"5 MB", "10 MB", "50 MB", "100 MB"}

// 预设配色必须是 terminal.GhosttyThemes() 里存在的名字（TestTerminalThemePresetsExist 保证），
// 找不到时终端会退回默认配色。空字符串表示 Serval 自己的默认配色。
var popularDarkThemes = []string{"", "Dracula", "Nord", "TokyoNight", "Catppuccin Mocha"}

// popularDarkThemeLabels 在渲染时取文案。主题专名不翻译。
func popularDarkThemeLabels() []string {
	return []string{locales.SetThemeDarkDefault(), "Dracula", "Nord", "Tokyo Night", "Catppuccin Mocha"}
}

var popularLightThemes = []string{"", "Catppuccin Latte", "GitHub Light Default", "Atom One Light"}

// popularLightThemeLabels 在渲染时取文案。主题专名不翻译。
func popularLightThemeLabels() []string {
	return []string{locales.SetThemeLightDefault(), "Catppuccin Latte", "GitHub", "One Light"}
}

// indexOr 返回 v 在 list 里的下标，找不到时返回 def。
// 不能写成 max(slices.Index(...), def)：那样会把排在默认项前面的选项也抬成默认项。
func indexOr[T comparable](list []T, v T, def int) int {
	if i := slices.Index(list, v); i >= 0 {
		return i
	}
	return def
}

// settings 是随保险库同步的偏好设置（记录类型 settings，固定 ID settings）。
//
// 外观以及终端字体与主题、代码片段默认值等跨设备一致的偏好都放在这里；
// 写入时通过 JSONChange 保留其他版本客户端增加的字段。
type settings struct {
	Appearance string `json:"appearance,omitempty"`

	// 终端设置（随同步）
	TerminalFontFamily string  `json:"terminalFontFamily,omitempty"`
	TerminalFontSize   float32 `json:"terminalFontSize,omitempty"`
	TerminalLineHeight float32 `json:"terminalLineHeight,omitempty"`
	TerminalCursor     string  `json:"terminalCursor,omitempty"`
	// TerminalScrollbackMB 是回滚缓冲区容量（MB），0 表示终端插件默认的 10 MB。
	TerminalScrollbackMB int     `json:"terminalScrollbackMB,omitempty"`
	TerminalThemeLight   string  `json:"terminalThemeLight,omitempty"`
	TerminalThemeDark    string  `json:"terminalThemeDark,omitempty"`
	TerminalMinContrast  float32 `json:"terminalMinContrast,omitempty"`
	TerminalCopyOnSelect bool    `json:"terminalCopyOnSelect,omitempty"`
	TerminalRightClick   string  `json:"terminalRightClick,omitempty"`
	// ProdReadOnlyOnConnect 为真时，所有标记为生产环境的主机在连接后默认开启终端只读锁定。
	ProdReadOnlyOnConnect bool `json:"prodReadOnlyOnConnect,omitempty"`

	// AI 助手设置（随加密保险库同步）
	AIBaseURL          string               `json:"aiBaseURL,omitempty"`
	AIModel            string               `json:"aiModel,omitempty"`
	AIKey              string               `json:"aiKey,omitempty"`
	AIProfiles         []aiProfile          `json:"aiProfiles,omitempty"`
	ActiveAIProfile    string               `json:"activeAIProfile,omitempty"`
	AIRules            string               `json:"aiRules,omitempty"`
	AIAllowRules       []string             `json:"aiAllowRules,omitempty"`
	AIDenyRules        []string             `json:"aiDenyRules,omitempty"`
	AIRedactRules      []string             `json:"aiRedactRules,omitempty"`
	AIRedactPrivateIPs bool                 `json:"aiRedactPrivateIPs,omitempty"`
	AIRedactCIDRs      []string             `json:"aiRedactCIDRs,omitempty"`
	AIPermissionGrants []aiPermissionGrant  `json:"aiPermissionGrants,omitempty"`
	AISlashPlaybooks   []aiCustomSlash      `json:"aiSlashPlaybooks,omitempty"`
	AIMCPServers       []aimcp.ServerConfig `json:"aiMCPServers,omitempty"`

	// 侧栏空自定义分组（随保险库同步）
	CustomGroups []string `json:"customGroups,omitempty"`
}

// aiPermissionGrant 记录用户在非生产主机上明确选择「此主机记住」的持久化命令放行规则（随保险库加密同步）。
// 仅存放经 ai.SessionAllowScope 校验过的安全作用域（不包含解释器、破坏性命令或生产环境）。
type aiPermissionGrant struct {
	ID          string `json:"id"`
	HostScope   string `json:"hostScope,omitempty"` // "" 表示全部非生产主机，"local" 或 "host:<id>"
	HostLabel   string `json:"hostLabel,omitempty"`
	CommandRule string `json:"commandRule"`
	Note        string `json:"note,omitempty"`
	CreatedAt   string `json:"createdAt,omitempty"`
}

// aiCustomSlash 保存用户自定义的 / 快捷运维剧本（随保险库加密同步）。
type aiCustomSlash struct {
	Cmd    string `json:"cmd"`
	Title  string `json:"title"`
	Prompt string `json:"prompt"`
}

// aiProfile 保存单个 AI 服务商与模型配置，密钥随保险库加密存储。
type aiProfile struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	BaseURL          string            `json:"baseURL"`
	Model            string            `json:"model"`
	APIKey           string            `json:"apiKey,omitempty"`
	Models           []string          `json:"models,omitempty"`
	Disabled         bool              `json:"disabled,omitempty"`
	ProxyID          string            `json:"proxyId,omitempty"`
	Headers          map[string]string `json:"headers,omitempty"`
	ContextWindow    int               `json:"contextWindow,omitempty"`
	MaxSteps         int               `json:"maxSteps,omitempty"`
	ReasoningEffort  string            `json:"reasoningEffort,omitempty"`
	ToolsUnsupported bool              `json:"toolsUnsupported,omitempty"`
}

// deviceSettings 是只属于当前这台设备的设置，保存在配置目录下的 device.json，
// 不写进 vault.json，也不随保险库同步。
type deviceSettings struct {
	// RecentHosts 是本机最近连接过的主机 ID，按时间从近到远排列。
	RecentHosts []string `json:"recentHosts,omitempty"`
	// AutoLockMinutes 是闲置指定分钟后自动锁定的时间，0 表示不自动锁定。
	AutoLockMinutes int `json:"autoLockMinutes,omitempty"`
	// LockOnSleep 为真时，系统锁屏或进入休眠时立即关闭会话并锁定保险库（仅本机生效）。
	LockOnSleep bool `json:"lockOnSleep,omitempty"`
	// DisableRestoreSession 为真时不在启动时恢复上次会话。
	DisableRestoreSession bool `json:"disableRestoreSession,omitempty"`
	// SessionLog 为真时把远程终端输出写到 SessionLogDir。默认关闭。路径只属于这台机器。
	SessionLog    bool   `json:"sessionLog,omitempty"`
	SessionLogDir string `json:"sessionLogDir,omitempty"`
	// SavedSession 是本机退出时保存的标签与窗格布局。
	SavedSession *savedSession `json:"savedSession,omitempty"`
	// CollapsedGroups 是侧栏里折叠起来的分组名。只记在本机，不随保险库同步。
	CollapsedGroups []string `json:"collapsedGroups,omitempty"`
	// SidebarWidth 是本机侧栏宽度（DIP），0 表示使用默认值 240。
	SidebarWidth float32 `json:"sidebarWidth,omitempty"`
	// SidebarCollapsed 记录本机左侧主机侧栏是否已收起，默认展开。
	SidebarCollapsed bool `json:"sidebarCollapsed,omitempty"`
	// FilesWidth 是本机文件抽屉宽度（DIP），0 表示使用默认值 560。
	FilesWidth float32 `json:"filesWidth,omitempty"`
	// AIWidth 是本机 AI 助理侧栏宽度（DIP），0 表示使用默认值 460。
	AIWidth float32 `json:"aiWidth,omitempty"`
	// AIMode 是本机记住的 AI Agent 权限模式（0 自动执行、1 确认执行、2 只读观察）。
	AIMode uint8 `json:"aiMode,omitempty"`
	// AIModeSet 区分新用户未设置（默认确认执行）与显式选择了 0（自动执行）。
	AIModeSet bool `json:"aiModeSet,omitempty"`
	// DisableAIRedact 为真时关闭发送给 AI 前的私钥/Token/密码自动脱敏。默认开启脱敏。
	DisableAIRedact bool `json:"disableAIRedact,omitempty"`
	// AIMinimalContext 为真时默认只发送最小主机上下文（隐藏 IP、跳板链路与端口转发拓扑）。
	AIMinimalContext bool `json:"aiMinimalContext,omitempty"`
	// AIAuditFile 为真时将 AI 操作审计记录追加写入本机配置目录下的 ai-audit.jsonl (0600)。
	AIAuditFile bool `json:"aiAuditFile,omitempty"`
	// AIMCPServerOn 为真时在本机 127.0.0.1 开启 Serval 内置 MCP Server。
	AIMCPServerOn bool `json:"aiMCPServerOn,omitempty"`
	// AIMCPTempMode 为真时启用临时模式：空闲超过 AIMCPIdleMinutes 分钟自动关闭，重启不自启。
	AIMCPTempMode bool `json:"aiMCPTempMode,omitempty"`
	// AIMCPIdleMinutes 指定临时模式空闲自动关闭时间（分钟，默认 30，范围 5–240）。
	AIMCPIdleMinutes int `json:"aiMCPIdleMinutes,omitempty"`
	// AIMCPPort 指定内置 MCP Server 监听端口，保存在本机设置里，重启应用仍生效。
	// 0 表示未设置，加载时规范化为默认固定端口（见 defaultAIMCPPort）；端口可在
	// 设置页 MCP 集成区修改，修改后即时重启监听。
	AIMCPPort int `json:"aiMCPPort,omitempty"`
	// AIMCPCapability 是内置 MCP Server 的能力档位："readonly"/"standard"/"full"。
	// 空值按 standard 处理（兼容旧配置）。完整档位才会开放 sessions_open 等建连工具。
	AIMCPCapability string `json:"aiMCPCapability,omitempty"`
	// TrustedMCPStdio 记录本机用户显式授权允许执行的外部 stdio MCP Server 指纹（SHA-256），不随保险库同步。
	TrustedMCPStdio []string `json:"trustedMCPStdio,omitempty"`
	// SyncAIChats 为真时将独立的 AI 会话加密分片（aichat.vault.json）纳入云同步与同步文件夹。默认关闭（仅本机加密保存）。
	SyncAIChats bool `json:"syncAIChats,omitempty"`
	// DisableDefaultMonitor 为真时，新建 SSH 会话不默认开启顶栏服务器监控。
	DisableDefaultMonitor bool `json:"disableDefaultMonitor,omitempty"`
	// HostMonitor 记录各台主机上次的监控开关状态。
	HostMonitor map[string]bool `json:"hostMonitor,omitempty"`
	// DisableDistroProbe 为真时，不在首次连接时执行发行版探测命令。
	DisableDistroProbe bool `json:"disableDistroProbe,omitempty"`
	// DisableNotifications 为真时，不发送后台长命令完成/响铃/AI 审批桌面通知。
	DisableNotifications bool `json:"disableNotifications,omitempty"`
	// NotifyMinSeconds 指定后台命令触发完成通知的最短耗时（秒），0 表示默认 10 秒。
	NotifyMinSeconds int `json:"notifyMinSeconds,omitempty"`
	// DisableTray 为真时关闭系统托盘 / 菜单栏快速连接图标（仅本机设置，默认开启）。
	DisableTray bool `json:"disableTray,omitempty"`
	// DisableCloseToTray 为真时点击窗口关闭按钮直接退出；默认关闭该项（即默认关窗最小化常驻后台，不断开会话与转发）。
	DisableCloseToTray bool `json:"disableCloseToTray,omitempty"`
	// GlobalHotkey 指定全局唤起 Serval 的系统热键（如 Alt+Shift+Space），为空表示关闭。
	GlobalHotkey string `json:"globalHotkey,omitempty"`
	// DisableCmdHistory 为真时，不记录跨主机脱敏命令历史。
	DisableCmdHistory bool `json:"disableCmdHistory,omitempty"`
	// SyncKind 为同步提供商类型："webdav"、"s3"、空（根据 SyncURL 自动识别）
	SyncKind string `json:"syncKind,omitempty"`
	// SyncURL 是 WebDAV 或 S3 上 vault.json 的统一地址。密码/私钥在系统安全存储。
	SyncURL string `json:"syncURL,omitempty"`
	// SyncUser 是 WebDAV 账号或 S3 的 AccessKeyId。密码在系统安全存储的 sync-password。
	SyncUser string `json:"syncUser,omitempty"`
	// 切换目标时若系统安全存储不可用，恢复访问后必须先清理旧凭据。
	SyncSecretPendingDelete bool `json:"syncSecretPendingDelete,omitempty"`
	// SyncSubDir 是远程根目录（如 serval、cc-switch-sync 等，默认为 serval）。
	SyncSubDir string `json:"syncSubDir,omitempty"`
	// SyncVendor 是预设服务商名称（如 "坚果云"、"AWS S3"、"Cloudflare R2" 等）。
	SyncVendor string `json:"syncVendor,omitempty"`
	// SyncOn 为真时，解锁后、本地修改后和每隔几分钟会同步。
	SyncOn bool `json:"syncOn,omitempty"`
	// SyncDir 是本机的同步文件夹（iCloud Drive、Dropbox、Syncthing）。只存路径，不存秘密。
	SyncDir string `json:"syncDir,omitempty"`
	// DisableAutoCheckUpdate 为真时启动时不自动检查更新。默认自动检查（值为 false）。
	DisableAutoCheckUpdate bool `json:"disableAutoCheckUpdate,omitempty"`
	// SkippedVersion 记录用户选择“跳过此版本”的更新版本号（不阻止手动检查更新）。
	SkippedVersion string `json:"skippedVersion,omitempty"`
	// LegacyAIKey 仅用于将旧版本明文保存在 device.json 的密钥迁移进加密保险库，迁移后即清空。
	LegacyAIKey string `json:"aiKey,omitempty"`
	// AIKeyMigrated 标记已完成一次性旧版 AI Key 迁移检查，避免每次启动都读取系统钥匙串。
	AIKeyMigrated bool `json:"aiKeyMigrated,omitempty"`
	// EditorNoWrap 为真时内置文本编辑器不自动折行，长行可横向滚动。
	EditorNoWrap bool `json:"editorNoWrap,omitempty"`
	// BiometricUnlock 为真时使用系统生物识别/用户验证保护本机记住的保险库密钥。
	BiometricUnlock bool `json:"biometricUnlock,omitempty"`
	// SSHAgentOn 为真时在保险库解锁期间启动内置 SSH Agent（仅本机设置，不同步）。
	SSHAgentOn bool `json:"sshAgentOn,omitempty"`
	// SSHAgentConfirm 为真时每次外部工具请求签名都会弹窗等待用户允许。
	SSHAgentConfirm bool `json:"sshAgentConfirm,omitempty"`
	// SSHAgentPassthrough 为真时将系统 ssh-agent 密钥（含 FIDO2 sk-*）一并透传。
	SSHAgentPassthrough bool `json:"sshAgentPassthrough,omitempty"`
	// LocalProfiles 保存仅属于本机的终端启动配置（Shell、参数、工作目录与环境变量）。
	LocalProfiles []localProfile `json:"localProfiles,omitempty"`
	// DefaultLocalProfileID 指定默认打开的本机终端 Profile ID；为空表示系统默认 Shell。
	DefaultLocalProfileID string `json:"defaultLocalProfileID,omitempty"`
}

// localProfile 定义一条本机终端启动配置，仅保存在 device.json，不进保险库。
type localProfile struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Command []string `json:"command,omitempty"`
	Dir     string   `json:"dir,omitempty"`
	Env     []string `json:"env,omitempty"`
}

// savedPane 保存一个窗格或窗格拆分。叶子窗格（终端）时 First 和 Second 为空。
type savedPane struct {
	Vertical bool       `json:"vertical,omitempty"`
	Percent  float32    `json:"percent,omitempty"`
	First    *savedPane `json:"first,omitempty"`
	Second   *savedPane `json:"second,omitempty"`
}

func (p *savedPane) leaves() int {
	if p == nil || (p.First == nil && p.Second == nil) {
		return 1
	}
	n := 0
	if p.First != nil {
		n += p.First.leaves()
	}
	if p.Second != nil {
		n += p.Second.leaves()
	}
	if n == 0 {
		return 1
	}
	return n
}

// savedTab 保存一个标签页的主机与窗格布局。
type savedTab struct {
	HostID string     `json:"hostID"`
	Root   *savedPane `json:"root,omitempty"`
}

// savedSession 保存退出时的全部标签和激活位置。只保存在本机设置 device.json。
type savedSession struct {
	Tabs   []savedTab `json:"tabs,omitempty"`
	Active int        `json:"active,omitempty"`
}

const maxRecentHosts = 20

type settingsTab int

const (
	settingsTabGeneral settingsTab = iota
	settingsTabSecurity
	settingsTabTerminal
	settingsTabSync
	settingsTabAI
	settingsTabAbout
)

// settingsPanel 是“设置”浮层面板的状态。
type settingsPanel struct {
	open        *ui.Signal[bool]
	active      bool
	revealKnown bool
	tab         *ui.Signal[settingsTab]
	err         *ui.Signal[string]

	rememberDevice    *ui.Signal[bool]
	biometricUnlock   *ui.Signal[bool]
	sessionLog        *ui.Signal[bool]
	securityShowAgent *ui.Signal[bool]

	// 修改主密码表单
	changePwOpen    *ui.Signal[bool]
	currentPassword *ui.Signal[string]
	newPassword     *ui.Signal[string]
	confirmPassword *ui.Signal[string]
	showCurrentPw   *ui.Signal[bool]
	showNewPw       *ui.Signal[bool]
	showConfirmPw   *ui.Signal[bool]
	changePwErr     *ui.Signal[string]
	// changePwBusy 表示正在后台派生密钥（两次 Argon2id），期间按钮禁用。
	changePwBusy   *ui.Signal[bool]
	restoreSession *ui.Signal[bool]

	// 同步页与恢复页共享的云同步草稿配置
	syncDraft
	syncOn           *ui.Signal[bool]
	probeBusy        *ui.Signal[bool]
	probeGen         int
	probeOK          *ui.Signal[bool]
	probeMsg         *ui.Signal[string]
	askSyncMerge     *ui.Signal[bool]
	allowMerge       bool
	showSyncPassword *ui.Signal[bool]
	showS3Secret     *ui.Signal[bool]

	// AI 助手页草稿
	editingProfileID   *ui.Signal[string]
	aiProfileName      *ui.Signal[string]
	aiBaseURL          *ui.Signal[string]
	aiModel            *ui.Signal[string]
	aiKey              *ui.Signal[string]
	aiProxyIdx         *ui.Signal[int]
	aiReasoningIdx     *ui.Signal[int]
	aiContextWinText   *ui.Signal[string]
	aiMaxStepsText     *ui.Signal[string]
	aiHeadersText      *ui.Signal[string]
	aiToolsUnsupported *ui.Signal[bool]
	aiShowAdv          *ui.Signal[bool]
	aiShowRules        *ui.Signal[bool]
	aiShowMCP          *ui.Signal[bool]
	aiRulesDraft       *ui.Signal[string]
	aiAllowDraft       *ui.Signal[string]
	aiDenyDraft        *ui.Signal[string]
	aiRedactDraft      *ui.Signal[string]
	aiRedactPrivateIPs *ui.Signal[bool]
	aiRedactCIDRsDraft *ui.Signal[string]
	aiRulesErr         *ui.Signal[string]
	aiRuleTestInput    *ui.Signal[string]
	aiRuleTestProd     *ui.Signal[bool]
	aiMCPNewName       *ui.Signal[string]
	aiMCPNewURL        *ui.Signal[string]
	aiMCPPortText      *ui.Signal[string]
	aiMCPIdleText      *ui.Signal[string]
	aiMCPClientKind    *ui.Signal[string]
	aiMCPStatusMsg     *ui.Signal[string]
	showAIKey          *ui.Signal[bool]
	aiModels           *ui.Signal[[]string]
	aiManualModel      *ui.Signal[bool]
	aiFetchBusy        *ui.Signal[bool]
	aiTestBusy         *ui.Signal[bool]
	aiTestOK           *ui.Signal[bool]
	aiTestMsg          *ui.Signal[string]

	// WebDAV 专用字段
	webdavServer   *ui.Signal[string]
	webdavUser     *ui.Signal[string]
	webdavPassword *ui.Signal[string]

	// S3 专用字段
	s3AccessID *ui.Signal[string]
	s3Secret   *ui.Signal[string]

	// 兼容老字段
	syncURL      *ui.Signal[string]
	syncUser     *ui.Signal[string]
	syncPassword *ui.Signal[string]

	// 加密备份与恢复（跨库解锁合并状态）
	backupPromptOpen *ui.Signal[bool]
	backupPassword   *ui.Signal[string]
	showBackupPw     *ui.Signal[bool]
	backupBusy       *ui.Signal[bool]
	backupErr        *ui.Signal[string]
	backupVault      *vault.Vault

	// 本机终端 Profile 行内编辑草稿
	lpEditing    *ui.Signal[bool]
	lpID         *ui.Signal[string]
	lpName       *ui.Signal[string]
	lpCmd        *ui.Signal[string]
	lpDir        *ui.Signal[string]
	lpEnv        *ui.Signal[string]
	lpErr        *ui.Signal[string]
	lpPickingDir bool
}

// syncDraft 是设置页与恢复页共享的云端同步配置草稿。
type syncDraft struct {
	syncKind       *ui.Signal[string] // "WebDAV" 或 "S3 兼容存储"
	syncVendor     *ui.Signal[string] // 厂商预设
	lastS3Vendor   string
	lastS3Endpoint string
	s3Region       *ui.Signal[string]
	s3Bucket       *ui.Signal[string]
	s3Endpoint     *ui.Signal[string]
	syncSubDir     *ui.Signal[string] // 远程根目录，如 serval
	showSyncGuide  *ui.Signal[bool]
}

func (d *syncDraft) init() {
	if d.syncKind != nil {
		return
	}
	d.syncKind = ui.NewSignal("")
	d.syncVendor = ui.NewSignal("")
	d.s3Region = ui.NewSignal("")
	d.s3Bucket = ui.NewSignal("")
	d.s3Endpoint = ui.NewSignal("")
	d.syncSubDir = ui.NewSignal("")
	d.showSyncGuide = ui.NewSignal(false)
}

func (d *syncDraft) reset() {
	d.init()
	d.syncKind.Set("")
	d.syncVendor.Set("")
	d.lastS3Vendor = ""
	d.lastS3Endpoint = ""
	d.s3Region.Set("")
	d.s3Bucket.Set("")
	d.s3Endpoint.Set("")
	d.syncSubDir.Set("")
	d.showSyncGuide.Set(false)
}

func (p *settingsPanel) init() {
	if p.open != nil {
		return
	}
	p.open = ui.NewSignal(false)
	p.tab = ui.NewSignal(settingsTabGeneral)
	p.err = ui.NewSignal("")
	p.rememberDevice = ui.NewSignal(false)
	p.biometricUnlock = ui.NewSignal(false)
	p.sessionLog = ui.NewSignal(false)
	p.securityShowAgent = ui.NewSignal(false)
	p.changePwOpen = ui.NewSignal(false)
	p.currentPassword = ui.NewSignal("")
	p.newPassword = ui.NewSignal("")
	p.confirmPassword = ui.NewSignal("")
	p.showCurrentPw = ui.NewSignal(false)
	p.showNewPw = ui.NewSignal(false)
	p.showConfirmPw = ui.NewSignal(false)
	p.changePwErr = ui.NewSignal("")
	p.changePwBusy = ui.NewSignal(false)
	p.restoreSession = ui.NewSignal(false)

	p.syncDraft.init()
	p.syncOn = ui.NewSignal(false)
	p.probeBusy = ui.NewSignal(false)
	p.probeOK = ui.NewSignal(false)
	p.probeMsg = ui.NewSignal("")
	p.askSyncMerge = ui.NewSignal(false)
	p.showSyncPassword = ui.NewSignal(false)
	p.showS3Secret = ui.NewSignal(false)

	p.editingProfileID = ui.NewSignal("")
	p.aiProfileName = ui.NewSignal("")
	p.aiBaseURL = ui.NewSignal("")
	p.aiModel = ui.NewSignal("")
	p.aiKey = ui.NewSignal("")
	p.aiProxyIdx = ui.NewSignal(0)
	p.aiReasoningIdx = ui.NewSignal(0)
	p.aiContextWinText = ui.NewSignal("")
	p.aiMaxStepsText = ui.NewSignal("")
	p.aiHeadersText = ui.NewSignal("")
	p.aiToolsUnsupported = ui.NewSignal(false)
	p.aiShowAdv = ui.NewSignal(false)
	p.aiShowRules = ui.NewSignal(false)
	p.aiShowMCP = ui.NewSignal(false)
	p.aiRulesDraft = ui.NewSignal("")
	p.aiAllowDraft = ui.NewSignal("")
	p.aiDenyDraft = ui.NewSignal("")
	p.aiRedactDraft = ui.NewSignal("")
	p.aiRedactPrivateIPs = ui.NewSignal(false)
	p.aiRedactCIDRsDraft = ui.NewSignal("")
	p.aiRulesErr = ui.NewSignal("")
	p.aiRuleTestInput = ui.NewSignal("")
	p.aiRuleTestProd = ui.NewSignal(false)
	p.aiMCPNewName = ui.NewSignal("")
	p.aiMCPNewURL = ui.NewSignal("")
	p.aiMCPPortText = ui.NewSignal(strconv.Itoa(defaultAIMCPPort))
	p.aiMCPIdleText = ui.NewSignal(strconv.Itoa(defaultAIMCPIdleMinutes))
	p.aiMCPClientKind = ui.NewSignal("claude")
	p.aiMCPStatusMsg = ui.NewSignal("")
	p.showAIKey = ui.NewSignal(false)
	p.aiModels = ui.NewSignalFunc[[]string](nil, slices.Equal)
	p.aiManualModel = ui.NewSignal(false)
	p.aiFetchBusy = ui.NewSignal(false)
	p.aiTestBusy = ui.NewSignal(false)
	p.aiTestOK = ui.NewSignal(false)
	p.aiTestMsg = ui.NewSignal("")

	p.webdavServer = ui.NewSignal("")
	p.webdavUser = ui.NewSignal("")
	p.webdavPassword = ui.NewSignal("")
	p.s3AccessID = ui.NewSignal("")
	p.s3Secret = ui.NewSignal("")
	p.syncURL = ui.NewSignal("")
	p.syncUser = ui.NewSignal("")
	p.syncPassword = ui.NewSignal("")

	p.backupPromptOpen = ui.NewSignal(false)
	p.backupPassword = ui.NewSignal("")
	p.showBackupPw = ui.NewSignal(false)
	p.backupBusy = ui.NewSignal(false)
	p.backupErr = ui.NewSignal("")

	p.lpEditing = ui.NewSignal(false)
	p.lpID = ui.NewSignal("")
	p.lpName = ui.NewSignal("")
	p.lpCmd = ui.NewSignal("")
	p.lpDir = ui.NewSignal("")
	p.lpEnv = ui.NewSignal("")
	p.lpErr = ui.NewSignal("")
}

func (p *settingsPanel) reset() {
	p.init()
	p.open.Set(false)
	p.active = false
	p.revealKnown = false
	p.tab.Set(settingsTabGeneral)
	p.err.Set("")
	p.rememberDevice.Set(false)
	p.biometricUnlock.Set(false)
	p.sessionLog.Set(false)
	p.securityShowAgent.Set(false)
	p.changePwOpen.Set(false)
	p.currentPassword.Set("")
	p.newPassword.Set("")
	p.confirmPassword.Set("")
	p.showCurrentPw.Set(false)
	p.showNewPw.Set(false)
	p.showConfirmPw.Set(false)
	p.changePwErr.Set("")
	p.changePwBusy.Set(false)
	p.restoreSession.Set(false)

	p.syncDraft.reset()
	p.syncOn.Set(false)
	p.probeBusy.Set(false)
	p.probeOK.Set(false)
	p.probeMsg.Set("")
	p.askSyncMerge.Set(false)
	p.allowMerge = false
	p.showSyncPassword.Set(false)
	p.showS3Secret.Set(false)

	p.editingProfileID.Set("")
	p.aiProfileName.Set("")
	p.aiBaseURL.Set("")
	p.aiModel.Set("")
	p.aiKey.Set("")
	p.aiProxyIdx.Set(0)
	p.aiReasoningIdx.Set(0)
	p.aiContextWinText.Set("")
	p.aiMaxStepsText.Set("")
	p.aiHeadersText.Set("")
	p.aiToolsUnsupported.Set(false)
	p.aiShowAdv.Set(false)
	p.aiShowRules.Set(false)
	p.aiShowMCP.Set(false)
	p.aiRulesDraft.Set("")
	p.aiAllowDraft.Set("")
	p.aiDenyDraft.Set("")
	p.aiRedactDraft.Set("")
	p.aiRedactPrivateIPs.Set(false)
	p.aiRedactCIDRsDraft.Set("")
	p.aiRulesErr.Set("")
	p.aiRuleTestInput.Set("")
	p.aiRuleTestProd.Set(false)
	p.aiMCPNewName.Set("")
	p.aiMCPNewURL.Set("")
	p.aiMCPPortText.Set(strconv.Itoa(defaultAIMCPPort))
	p.aiMCPIdleText.Set(strconv.Itoa(defaultAIMCPIdleMinutes))
	p.aiMCPClientKind.Set("claude")
	p.aiMCPStatusMsg.Set("")
	p.showAIKey.Set(false)
	p.aiModels.Set(nil)
	p.aiManualModel.Set(false)
	p.aiFetchBusy.Set(false)
	p.aiTestBusy.Set(false)
	p.aiTestOK.Set(false)
	p.aiTestMsg.Set("")

	p.webdavServer.Set("")
	p.webdavUser.Set("")
	p.webdavPassword.Set("")
	p.s3AccessID.Set("")
	p.s3Secret.Set("")
	p.syncURL.Set("")
	p.syncUser.Set("")
	p.syncPassword.Set("")

	p.backupPromptOpen.Set(false)
	p.backupPassword.Set("")
	p.showBackupPw.Set(false)
	p.backupBusy.Set(false)
	p.probeGen++
	p.probeBusy.Set(false)
	p.backupErr.Set("")
	if p.backupVault != nil {
		p.backupVault.Lock()
		p.backupVault = nil
	}

	p.lpEditing.Set(false)
	p.lpID.Set("")
	p.lpName.Set("")
	p.lpCmd.Set("")
	p.lpDir.Set("")
	p.lpEnv.Set("")
	p.lpErr.Set("")
}

// restorePanel 是空设备“从同步恢复”的面板。
type restorePanel struct {
	open *ui.Signal[bool]
	syncDraft
	url          *ui.Signal[string]
	user         *ui.Signal[string]
	password     *ui.Signal[string]
	showPassword *ui.Signal[bool]
	busy         *ui.Signal[bool]
	err          *ui.Signal[string]
}

func (p *restorePanel) init() {
	if p.open != nil {
		return
	}
	p.open = ui.NewSignal(false)
	p.syncDraft.init()
	p.url = ui.NewSignal("")
	p.user = ui.NewSignal("")
	p.password = ui.NewSignal("")
	p.showPassword = ui.NewSignal(false)
	p.busy = ui.NewSignal(false)
	p.err = ui.NewSignal("")
}

func (p *restorePanel) reset() {
	p.init()
	p.open.Set(false)
	p.syncDraft.reset()
	p.url.Set("")
	p.user.Set("")
	p.password.Set("")
	p.showPassword.Set(false)
	p.busy.Set(false)
	p.err.Set("")
}

// openSettings 打开设置面板。
func (a *app) openSettings() {
	a.openSettingsAt(settingsTabGeneral, false)
}

// populateSyncSettingsPanel 根据当前本机配置初始化同步表单信号，供桌面设置页与移动端同步弹窗共用。
func (a *app) populateSyncSettingsPanel() {
	p := &a.settingsPanel
	p.init()
	p.err.Set("")
	p.probeMsg.Set("")
	p.probeOK.Set(false)
	p.syncURL.Set(a.local.SyncURL)
	p.syncUser.Set(a.local.SyncUser)
	p.syncOn.Set(a.local.SyncOn)

	subDir := a.local.SyncSubDir
	if subDir == "" {
		subDir = "serval"
	}
	vendor := a.local.SyncVendor
	if syncer.IsS3URL(a.local.SyncURL) {
		p.syncKind.Set(locales.SyncKindS3())
		target, err := syncer.ParseS3URL(a.local.SyncURL)
		if err == nil {
			p.s3Bucket.Set(target.Bucket)
			p.s3Region.Set(target.Region)
			p.s3Endpoint.Set(target.Endpoint)
			p.lastS3Endpoint = target.Endpoint
			p.s3AccessID.Set(a.local.SyncUser)
			keyDir := path.Dir(target.Key)
			if keyDir != "." && keyDir != "/" && keyDir != "" {
				subDir = keyDir
			}
		}
		if vendor == "" {
			vendor = "AWS S3"
		}
	} else {
		p.syncKind.Set("WebDAV")
		if a.local.SyncURL != "" {
			if a.local.SyncSubDir != "" {
				subDir = a.local.SyncSubDir
				server := strings.TrimSuffix(a.local.SyncURL, "/"+subDir+"/vault.json")
				p.webdavServer.Set(strings.TrimSuffix(server, "/vault.json"))
			} else {
				subDir = ""
				p.webdavServer.Set(strings.TrimSuffix(a.local.SyncURL, "/vault.json"))
			}
		}
		p.webdavUser.Set(a.local.SyncUser)
		if vendor == "" {
			vendor = syncVendorCustomCanonical
		}
	}
	p.syncSubDir.Set(subDir)
	if isS3SyncKind(p.syncKind.Peek()) {
		p.syncVendor.Set(s3VendorDisplay(vendor))
		p.lastS3Vendor = s3VendorCanonical(vendor)
	} else {
		p.syncVendor.Set(webdavVendorDisplay(vendor))
		p.lastS3Vendor = s3VendorAWSCanonical
	}
}

// 先确定目标页再挂载面板，避免从命令面板直达其他页时键盘焦点还留在“通用”。
func (a *app) openSettingsAt(tab settingsTab, revealKnown bool) {
	p := &a.settingsPanel
	p.reset()
	p.rememberDevice.Set(a.isRememberedOnDevice())
	p.biometricUnlock.Set(a.local.BiometricUnlock)
	p.restoreSession.Set(!a.local.DisableRestoreSession)
	p.sessionLog.Set(a.local.SessionLog)
	a.populateSyncSettingsPanel()

	profiles, activeID := dedupAIProfiles(a.settings.AIProfiles, a.settings.ActiveAIProfile)
	if len(profiles) > 0 {
		for _, prof := range profiles {
			if prof.ID == activeID {
				norm := normalizeAIProfile(prof)
				if !isAIProfileConfigured(norm) || (len(norm.Models) == 0 && norm.Model == "") {
					models := mergeModelLists(norm.Models)
					p.editingProfileID.Set(norm.ID)
					p.aiProfileName.Set(norm.Name)
					p.aiBaseURL.Set(norm.BaseURL)
					p.aiModel.Set(norm.Model)
					p.aiKey.Set(norm.APIKey)
					p.aiModels.Set(models)
					p.aiManualModel.Set(len(models) == 0)
				}
				break
			}
		}
	} else if a.settings.AIBaseURL != "" || a.settings.AIModel != "" || a.settings.AIKey != "" {
		cfg := a.activeAIConfig()
		models := mergeModelLists(cfg.Models)
		p.editingProfileID.Set(cfg.ID)
		p.aiProfileName.Set(cfg.Name)
		p.aiBaseURL.Set(cfg.BaseURL)
		p.aiModel.Set(cfg.Model)
		p.aiKey.Set(cfg.APIKey)
		p.aiModels.Set(models)
		p.aiManualModel.Set(len(models) == 0)
	}
	// 草稿只在打开设置时初始化，折叠和切换分页不等于放弃编辑。
	p.aiRulesDraft.Set(a.settings.AIRules)
	p.aiAllowDraft.Set(strings.Join(a.settings.AIAllowRules, "\n"))
	p.aiDenyDraft.Set(strings.Join(a.settings.AIDenyRules, "\n"))
	p.aiRedactDraft.Set(strings.Join(a.settings.AIRedactRules, "\n"))
	p.aiRedactPrivateIPs.Set(a.settings.AIRedactPrivateIPs)
	p.aiRedactCIDRsDraft.Set(strings.Join(a.settings.AIRedactCIDRs, "\n"))
	p.aiMCPPortText.Set(strconv.Itoa(effectiveAIMCPPort(a.local.AIMCPPort)))
	p.aiMCPIdleText.Set(strconv.Itoa(effectiveAIMCPIdleMinutes(a.local.AIMCPIdleMinutes)))
	p.tab.Set(tab)
	p.revealKnown = revealKnown
	p.active = true
	p.open.Set(true)
	if tab == settingsTabAI && p.editingProfileID.Peek() != "" && len(p.aiModels.Peek()) == 0 {
		a.fetchAIModels(false)
	}
}

// setAppearance 切换外观并写入保险库，让所有已打开的终端立即跟着更新。
func (a *app) setAppearance(mode string) {
	a.updateSettings(true, func(s *settings) bool {
		if s.Appearance == mode {
			return false
		}
		s.Appearance = mode
		return true
	})
}

func (a *app) setTerminalFontSize(size float32) {
	hadOffset := a.terminalZoomOffset != 0
	a.terminalZoomOffset = 0
	changed := false
	a.updateSettings(false, func(s *settings) bool {
		if s.TerminalFontSize == size {
			return false
		}
		s.TerminalFontSize = size
		changed = true
		return true
	})
	if hadOffset && !changed {
		a.refreshTerminals()
	}
}

func (a *app) setTerminalMinContrast(ratio float32) {
	a.updateSettings(false, func(s *settings) bool {
		if s.TerminalMinContrast == ratio {
			return false
		}
		s.TerminalMinContrast = ratio
		return true
	})
}

func (a *app) setTerminalLineHeight(lh float32) {
	a.updateSettings(false, func(s *settings) bool {
		if s.TerminalLineHeight == lh {
			return false
		}
		s.TerminalLineHeight = lh
		return true
	})
}

func (a *app) setTerminalCursor(cursor string) {
	a.updateSettings(false, func(s *settings) bool {
		if s.TerminalCursor == cursor {
			return false
		}
		s.TerminalCursor = cursor
		return true
	})
}

func (a *app) setTerminalScrollbackMB(mb int) {
	a.updateSettings(false, func(s *settings) bool {
		if s.TerminalScrollbackMB == mb {
			return false
		}
		s.TerminalScrollbackMB = mb
		return true
	})
}

func (a *app) setTerminalThemeDark(theme string) {
	a.updateSettings(false, func(s *settings) bool {
		if s.TerminalThemeDark == theme {
			return false
		}
		s.TerminalThemeDark = theme
		return true
	})
}

func (a *app) setTerminalThemeLight(theme string) {
	a.updateSettings(false, func(s *settings) bool {
		if s.TerminalThemeLight == theme {
			return false
		}
		s.TerminalThemeLight = theme
		return true
	})
}

func (a *app) setTerminalCopyOnSelect(enabled bool) {
	a.updateSettings(false, func(s *settings) bool {
		if s.TerminalCopyOnSelect == enabled {
			return false
		}
		s.TerminalCopyOnSelect = enabled
		return true
	})
}

func (a *app) setTerminalRightClick(mode string) {
	a.updateSettings(false, func(s *settings) bool {
		if s.TerminalRightClick == mode {
			return false
		}
		s.TerminalRightClick = mode
		return true
	})
}

func syncedSignal[T comparable](compute func() T) *ui.Signal[T] {
	sig := ui.NewSignal(ui.Untrack(compute))
	ui.Watch(compute, func(v, _ T) {
		sig.Set(v)
	})
	return sig
}

// recordRecentHost 在本机设置里记下最近打开的主机。
func (a *app) recordRecentHost(id string) {
	if id == "" {
		return
	}
	recent := slices.DeleteFunc(slices.Clone(a.local.RecentHosts), func(x string) bool { return x == id })
	recent = append([]string{id}, recent...)
	if len(recent) > maxRecentHosts {
		recent = recent[:maxRecentHosts]
	}
	if slices.Equal(recent, a.local.RecentHosts) {
		return
	}
	next := a.local
	next.RecentHosts = recent
	if err := a.saveLocal(next); err != nil {
		a.notice.Set(locales.SetRecentSaveFailed(err.Error()))
	}
}

// removeRecentHost 从本机最近使用列表里移除已删除的主机。
func (a *app) removeRecentHost(id string) {
	if !slices.Contains(a.local.RecentHosts, id) {
		return
	}
	next := a.local
	next.RecentHosts = slices.DeleteFunc(slices.Clone(a.local.RecentHosts), func(x string) bool { return x == id })
	if err := a.saveLocal(next); err != nil {
		a.notice.Set(locales.SetRecentSaveFailed(err.Error()))
	}
}

// submitChangePassword 在后台修改主密码：要做两次 Argon2id，不能在主线程上执行。
func (a *app) submitChangePassword() {
	p := &a.settingsPanel
	if p.changePwBusy.Peek() {
		return
	}
	if p.newPassword.Peek() != p.confirmPassword.Peek() {
		p.changePwErr.Set(locales.SetPasswordMismatch())
		return
	}
	current, next := p.currentPassword.Peek(), p.newPassword.Peek()
	p.changePwBusy.Set(true)
	p.changePwErr.Set("")
	vctx := a.vaultContext()
	go func() {
		err := a.vault.ChangePassword(current, next)
		a.post(func() {
			p := &a.settingsPanel
			p.changePwBusy.Set(false)
			if !a.vaultOpen() || vctx.Err() != nil || !p.open.Peek() {
				return
			}
			switch {
			case errors.Is(err, vault.ErrWrongPassword):
				p.changePwErr.Set(locales.SetPasswordWrong())
			case err != nil:
				p.changePwErr.Set(err.Error())
			default:
				p.changePwOpen.Set(false)
				p.currentPassword.Set("")
				p.newPassword.Set("")
				p.confirmPassword.Set("")
				p.changePwErr.Set("")
				p.showCurrentPw.Set(false)
				p.showNewPw.Set(false)
				p.showConfirmPw.Set(false)
				a.noteVaultChanged()
				a.toast(ui.Toast{Title: locales.SetPasswordChanged()})
			}
		})
	}()
}

func (a *app) switchSettingsTab(nextTab settingsTab) {
	p := &a.settingsPanel
	prevTab := p.tab.Peek()
	if prevTab == nextTab {
		return
	}
	if prevTab == settingsTabAI {
		a.commitAISettings()
	}
	if prevTab == settingsTabSync {
		a.commitSyncDraft()
	}
	p.tab.Set(nextTab)
	if nextTab == settingsTabAI && p.editingProfileID.Peek() != "" && len(p.aiModels.Peek()) == 0 {
		a.fetchAIModels(false)
	}
}

// settingsDialog 是设置面板。设置主密码面板打开时让位。
func (a *app) settingsDialog() {
	c := ui.Current()
	p := &a.settingsPanel
	size := c.Size()
	maxH := func() float32 {
		if h := size.Get().Height; h > 0 {
			return max(min(h-170, 480), 120)
		}
		return 420
	}

	ui.Watch(p.open.Get, func(cur, prev bool) {
		if cur {
			p.active = true
			return
		}
		if prev && p.active {
			if a.setup.open.Peek() {
				p.open.Set(true)
				p.active = true
				return
			}
			a.closeSettings()
		}
	})

	ui.Show(func() bool {
		return !a.setup.open.Get() && !a.restore.open.Get() && !a.update.sheetOpen.Get()
	}, func() {
		showSheetBase(p.open, []style.Attr{style.Width(688), style.Padding(22)}, func() {
			tabIdx := syncedSignal(func() int { return int(p.tab.Get()) })
			ui.Column().Style(style.Gap(14)).Children(func() {
				ui.Row().Style(style.Align(style.Center), style.Gap(12)).Children(func() {
					panelTitle("settings", locales.Settings)
					ui.Spacer()
					tabs := configChoice(tabIdx, locales.SetGeneral(), locales.SetTabSecurity(), locales.SetTerminal(), locales.SetTabSync(), "AI", locales.SetTabAbout())
					tabs.Choice(tabIdx.Peek()).AutoFocus()
					tabs.Key("settingsTab").Style(style.Width(426)).
						OnChange(func() {
							a.switchSettingsTab(settingsTab(tabIdx.Peek()))
						})
				})
				ui.DynamicOn(p.tab.Get, func(tab settingsTab) {
					panelScroll().Key(fmt.Sprintf("settingsScroll:%d", tab)).Style(style.Height(maxH), style.MinHeight(0)).Children(func() {
						ui.Column().Style(style.Gap(11)).Children(func() {
							switch tab {
							case settingsTabGeneral:
								a.settingsGeneralSection()
							case settingsTabSecurity:
								a.settingsSecuritySection()
							case settingsTabSync:
								a.syncSettingsSection()
							case settingsTabAI:
								a.aiSettingsSection()
							case settingsTabAbout:
								a.settingsAboutSection()
							default:
								a.settingsTerminalSection()
							}
						})
					})
				})
				ui.Show(func() bool { return p.err.Get() != "" }, func() {
					ui.Text(p.err).Key("settingsError").Style(style.TextColor(style.Palette.Danger))
				})
				ui.Row().Style(style.Justify(style.End)).Children(func() {
					design.PrimaryButton(locales.Done).Key("settingsClose").Style(style.MinWidth(76)).OnClick(a.closeSettings)
				})
			})
		})
	})
}

func (a *app) settingsGeneralSection() {
	p := &a.settingsPanel
	ui.Form(func() {
		ui.Column().Style(design.ConfigGroup).Children(func() {
			mode := syncedSignal(func() int {
				return max(slices.Index(appearanceModes, a.settingsSig.Get().Appearance), 0)
			})
			ui.Field(locales.SetAppearance(), func() {
				configChoice(mode, locales.FollowSystem(), locales.AppearanceLight(), locales.AppearanceDark()).
					Key("settingsAppearance").
					OnChange(func() {
						p.err.Set("")
						a.setAppearance(appearanceModes[mode.Peek()])
					})
			}).Description(locales.SetAppearanceHint())
		})
		ui.Column().Style(design.ConfigGroup).Children(func() {
			ui.Field(locales.SetSessionRestore(), func() {
				ui.Checkbox(p.restoreSession, locales.SetRestoreOnLaunch()).
					Key("settingsRestoreSession").
					OnChange(func() {
						on := p.restoreSession.Peek()
						next := a.local
						next.DisableRestoreSession = !on
						if next.DisableRestoreSession {
							next.SavedSession = nil
						}
						if err := a.saveLocal(next); err != nil {
							p.err.Set(err.Error())
						}
					})
			}).Description(locales.SetRestoreHint())

			ui.Field(locales.SetSessionLogField(), func() {
				ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
					ui.Checkbox(p.sessionLog, locales.SetSessionLogToggle()).
						Key("settingsSessionLog").
						OnChange(func() {
							a.setSessionLog(p.sessionLog.Peek())
						})
					design.Button(locales.SetSessionLogChooseDir()).Key("settingsLogDir").OnClick(func() {
						a.pickSessionLogDir(false)
					})
					ui.Text(func() string {
						if d := a.localSig.Get().SessionLogDir; d != "" {
							return d
						}
						return locales.SetSessionLogNoDir()
					}).Style(style.TextColor(style.Palette.TextMuted), style.FontSize(design.TextSmall), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0)).
						TruncateStart().TooltipTruncated()
				})
			}).Description(locales.SetSessionLogDesc())
		})
		ui.Column().Style(design.ConfigGroup).Children(func() {
			defMon := syncedSignal(func() bool { return !a.localSig.Get().DisableDefaultMonitor })
			ui.Field(locales.SetMonitorField(), func() {
				ui.Checkbox(defMon, locales.SetMonitorToggle()).
					Key("settingsDefaultMonitor").
					OnChange(func() {
						next := a.local
						next.DisableDefaultMonitor = !defMon.Peek()
						if err := a.saveLocal(next); err != nil {
							p.err.Set(err.Error())
						}
					})
			}).Description(locales.SetMonitorDesc())

			probeOn := syncedSignal(func() bool { return !a.localSig.Get().DisableDistroProbe })
			ui.Field(locales.SetDistroField(), func() {
				ui.Checkbox(probeOn, locales.SetDistroToggle()).
					Key("settingsDistroProbe").
					OnChange(func() {
						next := a.local
						next.DisableDistroProbe = !probeOn.Peek()
						if err := a.saveLocal(next); err != nil {
							p.err.Set(err.Error())
						}
					})
			}).Description(locales.SetDistroDesc())

			notifyOn := syncedSignal(func() bool { return !a.localSig.Get().DisableNotifications })
			ui.Field(locales.SetNotifyField(), func() {
				ui.Checkbox(notifyOn, locales.SetNotifyToggle()).
					Key("settingsNotifications").
					OnChange(func() {
						next := a.local
						next.DisableNotifications = !notifyOn.Peek()
						if err := a.saveLocal(next); err != nil {
							p.err.Set(err.Error())
						}
					})
			}).Description(locales.SetNotifyDesc())

			notifyMinIdx := syncedSignal(func() int {
				sec := a.localSig.Get().NotifyMinSeconds
				if sec <= 0 {
					sec = defaultNotifyMinSeconds
				}
				return indexOr(notifyMinChoices, sec, 1)
			})
			ui.Field(locales.SetNotifyMinField(), func() {
				configChoice(notifyMinIdx, notifyMinLabels()...).
					Key("settingsNotifyMin").
					OnChange(func() {
						next := a.local
						next.NotifyMinSeconds = notifyMinChoices[notifyMinIdx.Peek()]
						if err := a.saveLocal(next); err != nil {
							p.err.Set(err.Error())
						}
					})
			}).Description(locales.SetNotifyMinDesc())

			cmdHistOn := syncedSignal(func() bool { return !a.localSig.Get().DisableCmdHistory })
			ui.Field(locales.SetCmdHistoryField(), func() {
				ui.Checkbox(cmdHistOn, locales.SetCmdHistoryToggle()).
					Key("settingsCmdHistory").
					OnChange(func() {
						next := a.local
						next.DisableCmdHistory = !cmdHistOn.Peek()
						if err := a.saveLocal(next); err != nil {
							p.err.Set(err.Error())
						}
					})
			}).Description(locales.SetCmdHistoryDesc())
		})
		ui.Column().Style(design.ConfigGroup).Children(func() {
			trayOn := syncedSignal(func() bool { return !a.localSig.Get().DisableTray })
			ui.Field(locales.SetTrayField(), func() {
				ui.Checkbox(trayOn, locales.SetTrayToggle()).
					Key("settingsTrayEnabled").
					OnChange(func() {
						p.err.Set("")
						prev := a.local
						next := prev
						next.DisableTray = !trayOn.Peek()
						if next.DisableTray {
							next.DisableCloseToTray = true
						}
						if err := a.saveLocal(next); err != nil {
							p.err.Set(err.Error())
							return
						}
						if err := a.syncTray(); err != nil {
							_ = a.saveLocal(prev)
							p.err.Set(locales.SetTrayError(err.Error()))
						}
					})
			}).Description(locales.SetTrayDesc())

			closeToTray := syncedSignal(func() bool { return !a.localSig.Get().DisableTray && !a.localSig.Get().DisableCloseToTray })
			ui.Field(locales.SetCloseToTrayField(), func() {
				ui.Checkbox(closeToTray, locales.SetCloseToTrayToggle()).
					Key("settingsCloseToTray").
					OnChange(func() {
						p.err.Set("")
						prev := a.local
						next := prev
						wantCloseToTray := closeToTray.Peek()
						next.DisableCloseToTray = !wantCloseToTray
						if wantCloseToTray {
							next.DisableTray = false
						}
						if err := a.saveLocal(next); err != nil {
							p.err.Set(err.Error())
							return
						}
						if err := a.syncTray(); err != nil {
							_ = a.saveLocal(prev)
							p.err.Set(locales.SetTrayError(err.Error()))
						}
					})
			}).Description(locales.SetCloseToTrayDesc())

			hotkeyIdx := syncedSignal(func() int {
				return indexOr(globalHotkeyChoices, a.localSig.Get().GlobalHotkey, 0)
			})
			ui.Field(locales.SetHotkeyField(), func() {
				configChoice(hotkeyIdx, globalHotkeyLabels()...).
					Key("settingsGlobalHotkey").
					OnChange(func() {
						p.err.Set("")
						prev := a.local
						next := prev
						next.GlobalHotkey = globalHotkeyChoices[hotkeyIdx.Peek()]
						if err := a.saveLocal(next); err != nil {
							p.err.Set(err.Error())
							return
						}
						if err := a.syncHotkey(); err != nil {
							_ = a.saveLocal(prev)
							_ = a.syncHotkey()
							p.err.Set(locales.SetHotkeyError(next.GlobalHotkey))
						}
					})
			}).Description(locales.SetHotkeyDesc())
		})
	})
}

func (a *app) settingsTerminalSection() {
	p := &a.settingsPanel
	ui.Form(func() {
		ui.Column().Style(design.ConfigGroup).Children(func() {
			sizeIdx := syncedSignal(func() int {
				curSize := a.settingsSig.Get().TerminalFontSize
				if curSize <= 0 {
					curSize = 13
				}
				return indexOr(fontSizes, curSize, 2)
			})
			ui.Field(locales.SetFontSize(), func() {
				configChoice(sizeIdx, fontSizeLabels...).
					Key("settingsFontSize").
					OnChange(func() {
						p.err.Set("")
						a.setTerminalFontSize(fontSizes[sizeIdx.Peek()])
					})
			})

			lhIdx := syncedSignal(func() int {
				curLH := a.settingsSig.Get().TerminalLineHeight
				if curLH <= 0 {
					curLH = 1.15
				}
				return indexOr(lineHeights, curLH, 1)
			})
			ui.Field(locales.SetLineHeight(), func() {
				configChoice(lhIdx, lineHeightLabels...).
					Key("settingsLineHeight").
					OnChange(func() {
						p.err.Set("")
						a.setTerminalLineHeight(lineHeights[lhIdx.Peek()])
					})
			})

			cursorIdx := syncedSignal(func() int {
				return indexOr(cursorStyles, a.settingsSig.Get().TerminalCursor, 0)
			})
			ui.Field(locales.SetCursor(), func() {
				configChoice(cursorIdx, cursorStyleLabels()...).
					Key("settingsCursor").
					OnChange(func() {
						p.err.Set("")
						a.setTerminalCursor(cursorStyles[cursorIdx.Peek()])
					})
			})

			scrollIdx := syncedSignal(func() int {
				curScroll := a.settingsSig.Get().TerminalScrollbackMB
				if curScroll <= 0 {
					curScroll = 10
				}
				return indexOr(scrollbackMB, curScroll, 1)
			})
			ui.Field(locales.SetScrollback(), func() {
				configChoice(scrollIdx, scrollbackLabels...).
					Key("settingsScrollback").
					OnChange(func() {
						p.err.Set("")
						a.setTerminalScrollbackMB(scrollbackMB[scrollIdx.Peek()])
					})
			}).Description(locales.SetScrollbackHint())
		})
		ui.Column().Style(design.ConfigGroup).Children(func() {
			copyOnSelect := syncedSignal(func() bool { return a.settingsSig.Get().TerminalCopyOnSelect })
			ui.Field(locales.SetCopyOnSelectField(), func() {
				ui.Checkbox(copyOnSelect, locales.SetCopyOnSelectToggle()).
					Key("settingsCopyOnSelect").
					OnChange(func() {
						p.err.Set("")
						a.setTerminalCopyOnSelect(copyOnSelect.Peek())
					})
			}).Description(locales.SetCopyOnSelectDesc())

			rightClickIdx := syncedSignal(func() int {
				return indexOr(rightClickModes, a.settingsSig.Get().TerminalRightClick, 0)
			})
			ui.Field(locales.SetRightClickField(), func() {
				configChoice(rightClickIdx, rightClickModeLabels()...).
					Key("settingsRightClick").
					OnChange(func() {
						p.err.Set("")
						a.setTerminalRightClick(rightClickModes[rightClickIdx.Peek()])
					})
			}).Description(locales.SetRightClickDesc())

			prodRO := syncedSignal(func() bool { return a.settingsSig.Get().ProdReadOnlyOnConnect })
			ui.Field(locales.SetProdReadOnlyField(), func() {
				ui.Checkbox(prodRO, locales.SetProdReadOnlyToggle()).
					Key("settingsProdReadOnly").
					OnChange(func() {
						p.err.Set("")
						a.saveProdReadOnlyOnConnect(prodRO.Peek())
					})
			}).Description(locales.SetProdReadOnlyDesc())
		})
		ui.Column().Style(design.ConfigGroup).Children(func() {
			darkThemeIdx := syncedSignal(func() int {
				return indexOr(popularDarkThemes, a.settingsSig.Get().TerminalThemeDark, 0)
			})
			ui.Field(locales.SetDarkTheme(), func() {
				configChoice(darkThemeIdx, popularDarkThemeLabels()...).
					Key("settingsDarkTheme").
					OnChange(func() {
						p.err.Set("")
						a.setTerminalThemeDark(popularDarkThemes[darkThemeIdx.Peek()])
					})
			}).Description(func() string { return themeNote(a.settingsSig.Get().TerminalThemeDark) })

			lightThemeIdx := syncedSignal(func() int {
				return indexOr(popularLightThemes, a.settingsSig.Get().TerminalThemeLight, 0)
			})
			ui.Field(locales.SetLightTheme(), func() {
				configChoice(lightThemeIdx, popularLightThemeLabels()...).
					Key("settingsLightTheme").
					OnChange(func() {
						p.err.Set("")
						a.setTerminalThemeLight(popularLightThemes[lightThemeIdx.Peek()])
					})
			}).Description(func() string { return themeNote(a.settingsSig.Get().TerminalThemeLight) })

			minContrastIdx := syncedSignal(func() int {
				return indexOr(minContrastChoices, a.settingsSig.Get().TerminalMinContrast, 0)
			})
			ui.Field(locales.SetMinContrastField(), func() {
				configChoice(minContrastIdx, minContrastLabels()...).
					Key("settingsMinContrast").
					OnChange(func() {
						p.err.Set("")
						a.setTerminalMinContrast(minContrastChoices[minContrastIdx.Peek()])
					})
			}).Description(locales.SetMinContrastDesc())
		})
	})
	a.settingsLocalProfilesSection()
}

func (a *app) closeSettings() {
	p := &a.settingsPanel
	if !p.active && !p.open.Peek() {
		return
	}
	if a.aiFetchTimer != nil {
		a.aiFetchTimer.Stop()
		a.aiFetchTimer = nil
	}
	a.commitAISettings()
	a.commitSyncDraft()
	if a.setup.open.Peek() {
		p.open.Set(true)
		p.active = true
		prevThen := a.setup.then
		a.setup.then = func() {
			if prevThen != nil {
				prevThen()
			}
			if a.settingsPanel.err.Peek() == "" {
				a.aiFetchSeq++
				a.clearBackupState()
				a.settingsPanel.reset()
			}
		}
		return
	}
	a.aiFetchSeq++
	a.clearBackupState()
	p.active = false
	p.reset()
}

// settingsSecuritySection 是设置里的“安全”页：自动锁定、设备记住密钥、修改主密码、已知主机、加密备份与恢复。
func (a *app) settingsSecuritySection() {
	p := &a.settingsPanel
	autoLockIdx := syncedSignal(func() int {
		idx := slices.Index(autoLockChoices, a.localSig.Get().AutoLockMinutes)
		if idx < 0 {
			return 0
		}
		return idx
	})
	ui.Column().Style(design.ConfigGroup).Children(func() {
		ui.Field(locales.SetAutoLock(), func() {
			configChoice(autoLockIdx, locales.SetNever(), locales.SetLock5Min(), locales.SetLock15Min(), locales.SetLock30Min(), locales.SetLock1Hour()).
				Key("settingsAutoLock").
				OnChange(func() {
					next := a.local
					next.AutoLockMinutes = autoLockChoices[autoLockIdx.Peek()]
					if err := a.saveLocal(next); err != nil {
						p.err.Set(err.Error())
					}
				})
		}).Description(locales.SetAutoLockHint())

		lockOnSleep := syncedSignal(func() bool { return a.localSig.Get().LockOnSleep })
		ui.Field(locales.SetLockOnSleepField(), func() {
			ui.Checkbox(lockOnSleep, locales.SetLockOnSleepToggle()).
				Key("settingsLockOnSleep").
				OnChange(func() {
					next := a.local
					next.LockOnSleep = lockOnSleep.Peek()
					if err := a.saveLocal(next); err != nil {
						p.err.Set(err.Error())
					}
				})
		}).Description(locales.SetLockOnSleepDesc())

		ui.DynamicOn(func() bool {
			_ = a.vaultLocked.Get()
			return a.vault != nil && a.vault.State() != vault.Unprotected
		}, func(protected bool) {
			if !protected {
				return
			}
			if a.deviceAvailable() {
				ui.Field(locales.SetRememberMasterPassword(), func() {
					ui.Checkbox(p.rememberDevice, locales.SetRememberOnDevice()).
						Key("settingsRemember").
						OnChange(func() {
							rem := p.rememberDevice.Peek()
							a.rememberOnDevice(rem)
							if !rem {
								p.biometricUnlock.Set(false)
							}
							if rem {
								a.toast(ui.Toast{Title: locales.SetRemembered()})
							} else {
								a.toast(ui.Toast{Title: locales.SetRememberCleared()})
							}
						})
				}).Description(locales.SetRememberHint())
				ui.Show(func() bool {
					return p.rememberDevice.Get() && a.supportsPresenceUnlock()
				}, func() {
					ui.Column().Style(style.Gap(2)).Children(func() {
						ui.Checkbox(p.biometricUnlock, locales.SetBiometricUnlock()).
							Key("settingsBiometricUnlock").
							OnChange(func() {
								want := p.biometricUnlock.Peek()
								actual := a.setBiometricUnlock(want)
								if actual != want {
									p.biometricUnlock.Set(actual)
								}
							})
						ui.Text(locales.SetBiometricUnlockHint()).
							Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
					})
				})
			}

			ui.Show(func() bool { return !p.changePwOpen.Get() }, func() {
				ui.Row().Children(func() {
					design.Button(locales.SetChangeMasterPassword()).Key("settingsOpenChangePw").OnClick(func() {
						p.currentPassword.Set("")
						p.newPassword.Set("")
						p.confirmPassword.Set("")
						p.showCurrentPw.Set(false)
						p.showNewPw.Set(false)
						p.showConfirmPw.Set(false)
						p.changePwErr.Set("")
						p.changePwOpen.Set(true)
					})
				})
			}, func() {
				form := ui.Column().Key("settingsChangePwForm").Style(style.Gap(10), style.Padding(12), style.Radius(design.RadiusRow), style.Background(design.ColorHover))
				form.Children(func() {
					ui.Text(locales.SetChangeMasterPasswordTitle).Style(style.FontWeight(600))
					ui.Field(locales.SetCurrentMasterPassword(), func() {
						passwordInput("settingsCurrentPw", locales.SetCurrentMasterPassword(), p.currentPassword, p.showCurrentPw, func(el *ui.TextInputElement) {
							el.OnSubmit(a.submitChangePassword).AutoFocus()
						})
					})
					ui.Field(locales.SetNewMasterPassword(), func() {
						passwordInput("settingsNewPw", locales.SetNewMasterPassword(), p.newPassword, p.showNewPw, func(el *ui.TextInputElement) {
							el.OnSubmit(a.submitChangePassword)
						})
					}).Description(locales.PasswordMin(vault.MinPasswordLength))
					ui.Field(locales.SetConfirmMasterPassword(), func() {
						passwordInput("settingsConfirmPw", locales.SetConfirmMasterPassword(), p.confirmPassword, p.showConfirmPw, func(el *ui.TextInputElement) {
							el.OnSubmit(a.submitChangePassword)
						})
					})
					ui.Show(func() bool { return p.changePwErr.Get() != "" }, func() {
						ui.Text(p.changePwErr).Key("settingsChangePwError").Style(style.TextColor(design.ColorDanger), style.FontSize(design.TextSmall))
					})
					ui.Row().Style(style.Justify(style.End), style.Gap(8)).Children(func() {
						design.Button(locales.Cancel).Key("settingsCancelPw").OnClick(func() {
							p.changePwOpen.Set(false)
							p.currentPassword.Set("")
							p.newPassword.Set("")
							p.confirmPassword.Set("")
							p.showCurrentPw.Set(false)
							p.showNewPw.Set(false)
							p.showConfirmPw.Set(false)
							p.changePwErr.Set("")
						})
						loadingButton("settingsSavePw", func() string {
							if p.changePwBusy.Get() {
								return locales.SetSaving()
							}
							return locales.SetSaveNewPassword()
						}, true, p.changePwBusy, a.submitChangePassword)
					})
				})
				form.ScrollIntoView(ui.ScrollIntoViewOptions{})
			})
		})

	})
	ui.Column().Style(design.ConfigGroup).Children(a.vaultBackupSection)
	a.settingsSSHAgentSection()
	known := ui.Column().Style(design.ConfigGroup).Children(a.knownHostsSection)
	if p.revealKnown {
		p.revealKnown = false
		known.ScrollIntoView(ui.ScrollIntoViewOptions{Align: style.Start, NearestContainer: true})
	}
}

// syncSettingsSection 是设置里的“同步”页。
func (a *app) syncSettingsSection() {
	p := &a.settingsPanel
	clearProbe := func() {
		p.probeMsg.Set("")
		p.probeOK.Set(false)
	}

	ui.Form(func() {
		ui.Field(locales.SetSyncKindField(), func() {
			ui.Select(p.syncKind, syncKindOptions()).Key("syncKind").OnChange(func() {
				clearProbe()
			})
		})

		ui.DynamicOn(func() bool { return isS3SyncKind(p.syncKind.Get()) }, func(isS3 bool) {
			if isS3 {
				a.s3ConfigFields(s3FieldKeys{
					vendor:   "s3Vendor",
					region:   "s3Region",
					bucket:   "s3Bucket",
					accessID: "s3AccessID",
					secret:   "s3Secret",
					endpoint: "s3Endpoint",
					subDir:   "syncSubDir",
				}, p.syncVendor, &p.lastS3Vendor, &p.lastS3Endpoint,
					p.s3Region, p.s3Bucket, p.s3AccessID, p.s3Secret, p.showS3Secret, p.s3Endpoint, p.syncSubDir,
					p.showSyncGuide, locales.SetS3SecretKeepHint(), clearProbe)
			} else {
				a.webdavConfigFields(webdavFieldKeys{
					vendor:   "webdavVendor",
					server:   "webdavServer",
					user:     "webdavUser",
					password: "webdavPassword",
					subDir:   "syncSubDir",
				}, p.syncVendor, p.webdavServer, p.webdavUser, p.webdavPassword, p.showSyncPassword, p.syncSubDir,
					p.showSyncGuide, locales.SetWebdavPasswordPlaceholder(), locales.SetSubDirDefaultPlaceholder(), true, clearProbe)
			}
		})

	}).Style(design.ConfigGroup)
	ui.Column().Style(design.ConfigGroup).Children(func() {
		ui.Checkbox(p.syncOn, locales.SetSyncAutoToggle()).Key("syncEnabled")
		ui.Text(func() string {
			_ = a.hostsSig.Get()
			_ = a.keysSig.Get()
			_ = a.proxiesSig.Get()
			_ = a.forwardsSig.Get()
			_ = a.snippetsSig.Get()
			_ = a.settingsSig.Get()
			if a.vault != nil && a.vault.Empty() {
				return locales.SetSyncEmptyHint()
			}
			return locales.SetSyncAutoHint()
		}).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))

		ui.Row().Style(style.Gap(8)).Children(func() {
			loadingButton("syncTest", func() string {
				if p.probeBusy.Get() {
					return locales.SetSyncTesting()
				}
				return locales.SetSyncTest()
			}, false, p.probeBusy, a.testSyncFromPanel)
			design.PrimaryButton(locales.SetSyncSave()).Key("syncSave").OnClick(a.saveSyncSettings)
			ui.Show(func() bool {
				l := a.localSig.Get()
				return l.SyncOn || l.SyncURL != ""
			}, func() {
				design.Button(locales.SetSyncClear()).Key("syncClear").OnClick(func() {
					if err := a.configureSync("", "", "", false); err != nil {
						p.err.Set(err.Error())
						return
					}
					p.err.Set("")
					p.syncOn.Set(false)
					p.syncURL.Set("")
					p.syncUser.Set("")
					p.syncPassword.Set("")
					p.webdavServer.Set("")
					p.webdavUser.Set("")
					p.webdavPassword.Set("")
					p.s3Bucket.Set("")
					p.s3AccessID.Set("")
					p.s3Secret.Set("")
					p.s3Endpoint.Set("")
					p.showSyncPassword.Set(false)
					p.showS3Secret.Set(false)
					clearProbe()
					a.toast(ui.Toast{Title: locales.SetSyncCleared()})
				})
			})
		})

		ui.Show(func() bool { return p.probeMsg.Get() != "" }, func() {
			ui.Text(p.probeMsg).Key("syncProbe").Style(style.FontSize(design.TextSmall), style.TextColor(func() style.Color {
				if p.probeOK.Get() {
					return design.ColorLive
				}
				return design.ColorDanger
			})).Selectable()
		})
		ui.DynamicOn(func() int {
			_ = a.syncRev.Get()
			if a.syncing {
				return 1
			}
			if !a.lastSync.IsZero() {
				return 2
			}
			return 0
		}, func(st int) {
			switch st {
			case 1:
				ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
					loading.Arc(loading.Options{Size: 12, Color: style.Palette.Accent}).Label(locales.SetSyncing()).Style(style.NoShrink(true))
					ui.Text(locales.SetSyncingEllipsis()).Key("syncProgress").Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
				})
			case 2:
				ui.Text(func() string {
					_ = a.syncRev.Get()
					return locales.SetSyncLastAt(formatSyncTime(a.lastSync))
				}).Key("syncLast").Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
			}
		})
		ui.Show(func() bool {
			_ = a.syncRev.Get()
			return a.syncErr != ""
		}, func() {
			ui.Text(func() string {
				_ = a.syncRev.Get()
				return a.syncErr
			}).Key("syncError").Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorDanger)).Selectable()
			ui.Show(func() bool {
				_ = a.syncRev.Get()
				_ = a.hostsSig.Get()
				return a.syncDifferentVault && a.vault != nil && !a.vault.Empty()
			}, func() {
				design.Button(locales.SetSyncOverwriteBtn()).Key("syncOverwriteBtn").OnClick(func() {
					a.syncOverwriteAsk = true
					a.emitSync()
				})
			})
		})

		ui.Show(func() bool {
			l := a.localSig.Get()
			return l.SyncOn && strings.TrimSpace(l.SyncURL) != ""
		}, func() {
			ui.Row().Style(style.Gap(10), style.Align(style.Center)).Children(func() {
				design.PrimaryButton(locales.SetSyncNowBtn()).Key("syncNowBtn").Disabled(func() bool {
					_ = a.syncRev.Get()
					return a.syncing
				}).OnClick(func() {
					a.syncNow(true)
				})
				ui.Text(locales.SetSyncNowHint()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
			})
		})

	})
	ui.Column().Style(design.ConfigGroup, style.Gap(4)).Children(func() {
		syncAI := syncedSignal(func() bool { return a.localSig.Get().SyncAIChats })
		ui.Checkbox(syncAI, locales.SetSyncAIChatsToggle()).Key("syncAIChatsToggle").OnChange(func() {
			on := syncAI.Peek()
			next := a.local
			next.SyncAIChats = on
			if err := a.saveLocal(next); err != nil {
				p.err.Set(err.Error())
				return
			}
			a.stopSyncLoop()
			if a.vaultOpen() && a.syncConfigured() {
				a.startSyncLoop()
			}
			if on && a.vaultOpen() {
				a.exportSyncDir()
				if a.syncConfigured() {
					a.syncNow(false)
				}
			}
		})
		ui.Text(locales.SetSyncAIChatsHint()).
			Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
	})

	ui.Column().Style(design.ConfigGroup).Children(func() {
		// 本地同步文件夹（独立解耦，用于本地离线/云盘同步备份）
		ui.Field(locales.SetSyncDirField(), func() {
			ui.Text(func() string {
				if d := a.localSig.Get().SyncDir; d != "" {
					return d
				}
				return locales.SetSyncDirNone()
			}).Key("syncDirPath").Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…")).
				TruncateStart().TooltipTruncated()
		}).Description(locales.SetSyncDirHint())
		ui.Row().Style(style.Gap(8)).Children(func() {
			design.Button(locales.SetSyncDirChoose()).Key("syncDirChoose").OnClick(a.chooseSyncDir)
			ui.Show(func() bool { return a.localSig.Get().SyncDir != "" }, func() {
				design.Button(locales.SetSyncDirStop()).Key("syncDirStop").OnClick(func() {
					if err := a.setSyncDir(""); err != nil {
						p.err.Set(err.Error())
					}
				})
			})
		})
	})
}

func (a *app) knownHostsSection() {
	filter := ui.NewSignal("")
	ui.Field(locales.KnownHosts(), func() {
		ui.Show(func() bool {
			known, err := a.knownHostsList()
			return err == nil && (filter.Get() != "" || len(known) > 5)
		}, func() {
			ui.SearchField(filter).Placeholder(locales.SetKnownFilterPlaceholder()).Key("knownFilter").Label(locales.SetKnownFilterLabel())
		})
		ui.Dynamic(func() {
			known, err := a.knownHostsList()
			if err != nil {
				ui.Text(locales.SetKnownHostsLoadFailed(err.Error())).Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorDanger))
				return
			}
			if len(known) == 0 {
				ui.Text(locales.SetKnownHostsEmpty).
					Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
				return
			}
			matches := ui.NewMemoFunc(func() []knownHost {
				q := strings.ToLower(strings.TrimSpace(filter.Get()))
				if q == "" {
					return known
				}
				var rows []knownHost
				for _, k := range known {
					if strings.Contains(strings.ToLower(k.Host), q) {
						rows = append(rows, k)
					}
				}
				return rows
			}, nil)
			ui.Show(func() bool { return len(matches.Get()) == 0 }, func() {
				ui.Text(locales.SetKnownNoMatches()).Style(design.TextMutedStyle, design.TextSmallStyle)
			})
			ui.Column().Children(func() {
				ui.For(matches, func(k knownHost) string { return k.Host }, a.knownHostRow)
			})
		})
	}).Description(locales.SetKnownHostsHint())
}

func (a *app) knownHostRow(k knownHost) {
	host := k.Host
	ui.Row().Key("known:"+host).Style(style.Padding(9, 4), style.Gap(10), style.Align(style.Center), style.BorderWidth(0, 0, 1, 0), style.BorderColor(design.ColorHairline), style.Hover(style.Background(design.ColorHover))).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Text(host).Style(style.FontWeight(600), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0), style.Grow(1)).TooltipTruncated()
				if !k.Added.IsZero() {
					ui.Text(k.Added.Local().Format("2006-01-02 15:04")).
						Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorTextFaint), style.FontFeatures("tnum"), style.NoShrink(true))
				}
			})
			for _, sum := range k.KeySummaries() {
				ui.Text(sum).Style(style.Font(design.FontTerminal), style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…")).TooltipTruncated().Selectable()
			}
		})
		design.Button(locales.Delete).Key("knownDelete:"+host).Tooltip(locales.SetKnownDeleteTooltip(host)).Style(style.NoShrink(true), style.Height(26), style.Padding(0, 9), style.TextColor(design.ColorDanger), style.Background(style.Transparent), style.BorderWidth(0), style.Hover(style.Background(design.ColorDangerSoft))).OnClick(func() {
			a.deleteKnownHost(host)
		})
	})
}

// themeNote 是终端配色字段的说明。保存的配色在本机找不到时（例如另一台设备上的新版本选了
// 这个版本没有的主题）要说清楚正在用默认配色，而不是静默地没有效果。
func themeNote(name string) string {
	if name == "" {
		return ""
	}
	if _, err := terminal.GhosttyTheme(name); err != nil {
		return locales.SetThemeMissing(name)
	}
	return ""
}
