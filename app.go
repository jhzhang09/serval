package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"io"
	"maps"
	"math"
	"net"
	"net/http"
	"path"
	"serval/core/cast"
	"serval/core/engine"
	"serval/core/hosts"
	"serval/core/keys"
	"serval/core/serial"
	"serval/core/sshconn"
	"serval/core/telnet"
	"serval/core/vault"
	"serval/locales"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// knownHostsResult 缓存已信任主机记录解析结果，供 knownHostsMemo 使用。
type knownHostsResult struct {
	items []knownHost
	err   error
}

// app 是窗口显示的全部状态。所有字段与 Signal 只在主线程读写，后台 goroutine 必须通过 post 回到主线程。
type app struct {
	postFn        atomic.Pointer[func(func())]
	uiCtx         *ui.Context
	pendingToasts []ui.Toast

	// vault 是全部用户数据（主机、私钥、密码、代码片段、同步设置）的唯一来源，
	// hosts、keys、snippets、settings 是它解密后的副本，并通过单点 emit 通知界面。
	vault       *vault.Vault
	aiVault     *vault.Vault // 独立加密分片（aichat.vault.json），与主 vault 共享 VK，按需同步
	vaultCtxMu  sync.RWMutex
	vaultCtx    context.Context
	vaultCancel context.CancelFunc

	// 响应式数据与派生视图（由 MyGo 1.0 Memo 自动按依赖精确重算）。
	vaultLocked     *ui.Signal[bool]
	hostsSig        *ui.Signal[[]hosts.Host]
	keysSig         *ui.Signal[[]keys.Key]
	proxiesSig      *ui.Signal[[]hosts.Proxy]
	identitiesSig   *ui.Signal[[]hosts.Identity]
	snippetsSig     *ui.Signal[[]snippet]
	forwardsSig     *ui.Signal[[]hosts.Forward]
	workspacesSig   *ui.Signal[[]hosts.Workspace]
	settingsSig     *ui.Signal[settings]
	localSig        *ui.Signal[deviceSettings]
	customGroupsSig *ui.Signal[[]string]
	aiChatsSig      *ui.Signal[[]aiChatRecord]
	knownHostsRev   *ui.Signal[int]
	appearanceSig   *ui.Signal[string]
	collapsedGroups *ui.Set[string]

	allTagsMemo       *ui.Memo[[]string]
	groupsMemo        *ui.Memo[[]string]
	filteredHostsMemo *ui.Memo[map[string][]hosts.Host]
	knownHostsMemo    *ui.Memo[knownHostsResult]
	aiProfilesMemo    *ui.Memo[[]aiProfile]

	autoLockMinutes atomic.Int32
	vaultUnlocked   atomic.Bool
	disableAIRedact atomic.Bool
	aiAuditFile     atomic.Bool
	// aiApprovalTimeoutOverride / mcpApprovalTimeoutOverride / aiMCPIdleTimeoutOverride 仅在测试中覆盖超时时间。
	aiApprovalTimeoutOverride  time.Duration
	mcpApprovalTimeoutOverride time.Duration
	aiMCPIdleTimeoutOverride   time.Duration
	hosts                      []hosts.Host
	keys                       []keys.Key
	proxies                    []hosts.Proxy
	identities                 []hosts.Identity
	snippets                   []snippet
	forwards                   []hosts.Forward
	workspaces                 []hosts.Workspace
	settings                   settings
	hostsError                 *ui.Signal[string]
	// local 是只属于本机的设置（device.json），不进保险库、不参与同步。
	local      deviceSettings
	devicePath string
	// device 是系统安全存储，只用来“在这台设备上记住”保险库密钥。
	device            deviceStore
	deviceSupported   bool
	rememberedKnown   bool
	rememberedValue   bool
	rememberedVaultID string
	rememberedDev     deviceStore
	syncPassCached    bool
	syncPassValue     string
	syncPassDev       deviceStore
	knownHosts        []string
	// localUser 是本机用户名。主机和跳板机没写用户名时用它，和 OpenSSH 一致。
	localUser string

	// activeTag 是侧栏选中的标签过滤条件，空表示不过滤。
	activeTag *ui.Signal[string]
	// health 记录各主机最近的异步连通性探测状态；probeCancel 取消尚未完成的批量探测。
	health      map[string]hostHealth
	healthSigs  map[string]*ui.Signal[hostHealth]
	healthRev   *ui.Signal[int]
	probeCancel context.CancelFunc
	// 文件抽屉当前是否处于行内路径编辑模式，以及“仅打开 SFTP”连接完成后待展开的主机 ID。
	editingRemotePath  *ui.Signal[bool]
	remotePathDraft    *ui.Signal[string]
	remotePathFocused  bool
	editingLocalPath   *ui.Signal[bool]
	localPathDraft     *ui.Signal[string]
	localPathFocused   bool
	localQuickCacheKey string
	localQuickCached   []localQuickDir
	openFilesOnHostID  string

	// syncDelay、syncEvery 用于测试缩短去抖和周期，零值使用 3 秒和 5 分钟。
	// syncTimer、syncLoopStop、syncing 只在主线程读写；同步本身在后台做。
	syncDelay           time.Duration
	syncEvery           time.Duration
	syncTimer           *time.Timer
	syncLoopStop        context.CancelFunc
	syncCancel          context.CancelFunc
	syncGeneration      uint64
	autoLockStop        context.CancelFunc
	syncing             bool
	syncAgain           bool
	syncManual          bool
	syncErr             string
	syncDifferentVault  bool
	syncOverwriteAsk    bool
	syncOverwriteAskSig *ui.Signal[bool]
	lastSync            time.Time
	syncRev             *ui.Signal[int]
	// syncDirEvery 用于测试缩短同步文件夹的轮询间隔，零值是 5 秒。
	syncDirEvery     time.Duration
	syncDirStop      context.CancelFunc
	askConflicts     bool
	askConflictsSig  *ui.Signal[bool]
	pendingConflicts []syncConflict
	ignoredConflicts map[string]string

	// pingInterval、reconnectBaseDelay、openShellTimeout 用于测试调节保活、重连退避与终端打开超时，零值使用默认值。
	pingInterval time.Duration
	// restoreActive 是恢复会话时上次激活的标签位置（从 1 开始），见 insertRestoredTab。
	restoreActive      int
	reconnectBaseDelay time.Duration
	openShellTimeout   time.Duration

	sidebarOpen *ui.Signal[bool]
	// sidebarWidth 是左侧主机列表宽度（DIP），默认 240，范围 200~360。
	sidebarWidth     *ui.Signal[float32]
	sidebarResizing  *ui.Signal[bool]
	filesOpen        *ui.Signal[bool]
	filesActiveTabID int
	// filesWidth 是文件抽屉的宽度（DIP），filesSplit 是抽屉内本地栏所占百分比。
	filesWidth    *ui.Signal[float32]
	filesSplit    *ui.Signal[float32]
	filesResizing *ui.Signal[bool]
	// aiWidth 是右侧 AI Agent 侧栏的宽度（DIP）。
	aiWidth    *ui.Signal[float32]
	aiResizing *ui.Signal[bool]
	// lastDrawer 记录当前标签最近一次主动打开的右侧抽屉（"files" 或 "ai"），窄窗口两者放不下时保留它。
	lastDrawer *ui.Signal[string]
	// hostFilter 是侧栏过滤框的内容，只留在内存里，重启后清空。
	hostFilter *ui.Signal[string]

	tabs          []*tab
	active        int
	tabsSig       *ui.Signal[[]*tab]
	activeSig     *ui.Signal[int]
	activeTabMemo *ui.Memo[*tab]
	nextID        int

	// connecting 记录正在进行的连接和取消函数（键为连接标识，同一台主机已有会话后可并行发起多个新标签）。
	connecting          map[string]context.CancelFunc
	connectingPhase     map[string]string
	connectingHost      map[string]hosts.Host
	connectingKeys      *ui.Signal[[]string]
	connectingPhaseRev  *ui.Signal[int]
	nextConnSeq         int
	clickOpenedHostID   string
	clickOpenedAt       time.Time
	skipNextClickHostID string
	skipNextClickAt     time.Time
	lastScrolledTabID   int
	sidebarScroll       *ui.ScrollState
	customGroups        []string
	groupSheet          groupDialogState
	// notice 显示最近一次连接失败的原因。
	notice *ui.Signal[string]

	prompts        []*hostKeyPrompt
	promptsHead    *ui.Signal[*hostKeyPrompt]
	filesPromptRev *ui.Signal[int]

	fileOp     fileOpState
	fileDelete *ui.Signal[*fileDeleteState]
	fileDiff   fileDiffState
	fileProps  filePropsState
	// editor 是正在编辑的远端文本。锁定保险库时清空，避免内存里留下文件内容。
	editor editorState

	auth authSheet
	form hostForm
	// deleting 是等待确认删除的主机。
	deleting        *ui.Signal[*hosts.Host]
	keyPanel        keyPanel
	proxyPanel      proxyPanel
	identityPanel   identityPanel
	snippetPanel    snippetPanel
	forwardPanel    forwardPanel
	workspacePanel  workspacePanel
	batchExec       batchExecPanel
	monitorDetail   monitorDetailState
	tailscale       tailscaleState
	containers      containerPanelState
	castPlay        castPlayState
	cmdHistoryPanel cmdHistoryPanelState
	cmdHistory      []engine.CommandHistoryEntry
	cmdHistoryDirty bool
	cmdHistoryTimer *time.Timer
	// tunnels 是正在监听的转发，键是规则 ID。forwardErr 是最近一次启动失败的说明。
	tunnels           map[string]*liveTunnel
	pendingForwards   map[string]*pendingForward
	forwardErr        map[string]string
	forwardRev        *ui.Signal[int]
	dragReadyRev      *ui.Signal[int]
	settingsPanel     settingsPanel
	aiFetchSeq        uint64
	aiFetchTimer      *time.Timer
	ai                aiPanel
	aiInline          aiInlineState
	aiJobsOnce        sync.Once
	aiJobs            *aiJobRegistry
	aiAuditOnce       sync.Once
	aiAudit           *aiAuditLog
	aiMCPOnce         sync.Once
	aiMCP             *aiMCPState
	closingClients    map[*sshconn.Client]int
	lastReadOnlyToast time.Time
	sshAgent          *sshAgentState
	sshAgentRev       *ui.Signal[int]
	sshAgentAsks      []*sshAgentAsk
	sshAgentAsksHead  *ui.Signal[*sshAgentAsk]
	// sshAgentEndpoint / sshAgentUpstream 供测试覆写默认套接字与上游 agent 地址。
	sshAgentEndpoint string
	sshAgentUpstream string
	aiSessions       map[int]*aiPanel // 按标签页 id 隔离各自的 AI 对话与流式任务状态
	aiTabRedirects   map[int]int      // 空状态(0)迁移到首个标签页后的映射，保证运行中的后台回调能找到目标会话
	aiActiveTabID    int              // 当前绑定到 a.ai 的标签页 id（0 表示未连接终端标签页）
	aiChats          []aiChatRecord   // 保险库中持久化保存的 AI 历史会话
	aiActivityRev    *ui.Signal[int]
	aiMdOpts         *markdown.Options
	updateURL        string
	httpClient       *http.Client
	updater          appUpdater
	update           updateModel
	// lastCopiedText 记录最近一次从终端复制的文字，供 AI 报错分析直接引用。
	lastCopiedText   string
	lastCopiedAt     time.Time
	lastCopiedTabID  int
	lastCopiedPaneID int
	restore          restorePanel
	setup            setupSheet
	unlock           unlockState
	pal              palette
	askingLock       *ui.Signal[bool]
	// broadcastOn 为真时，当前焦点窗格的键盘输入会同时发到 broadcast 里的其他窗格。
	broadcastOn *ui.Signal[bool]
	// broadcast 是参与广播的窗格 id，只在主线程读写。
	broadcast *ui.Set[int]
	// broadcastAsk 是等待确认加入的生产环境窗格。
	broadcastAsk *ui.Signal[*broadcastAsk]
	// broadcastSource 是正在接收键盘的窗格 id。主线程写，终端输入 goroutine 只读。
	// 0 表示不镜像。被 Send 进去的窗格 id 不同，所以不会再转发出去。
	broadcastSource atomic.Int64
	// idleTime 返回用户多久没有使用键盘和鼠标（系统级，正式运行时是 mygo.Power.IdleTime）。
	// 自动锁定按它判断：不能用“界面最后一次重绘”的时间，终端输出、动画、定时器都会触发重绘。
	idleTime func() time.Duration
	// watchSyncDir 启动同步文件夹事件监听；返回 nil 或出错时回退到定时轮询。
	// 正式运行时在 WhenReady 中接线到 mygo.WatchFiles，测试里可注入假实现或留空。
	watchSyncDir func(ctx context.Context, dir string, onChange func()) error
	// keepAwake、keepRunning 与 setProgressBar 在正式运行时分别接线到 mygo.Power 与 win.SetProgressBar。
	keepAwake          func(reason string, display bool) (release func())
	keepAwakeRelease   func()
	keepRunning        func(reason string) (release func())
	keepRunningRelease func()
	setProgressBar     func(mygo.ProgressBar)
	lastProgressBar    mygo.ProgressBar
	// mobileMode 标识移动端界面模式；mobile 保存移动端底部栏与额外按键栏状态（按需初始化）。
	mobileMode      bool
	mobile          mobileState
	hapticLight     func()
	hapticSelection func()
	// terminalZoomOffset 记录当前会话内临时缩放相对设置的字号偏移（pt），显式修改设置或重置时归零。
	terminalZoomOffset float32
	// 系统文件选择框，返回选中的路径（取消时为空）。正式运行时由 installSystemDialogs 设置，测试里替换掉。
	// chooseKeyFile 选私钥（默认打开 ~/.ssh）；chooseUploadFile 选要上传的文件；chooseSavePath 选下载保存的位置。
	chooseKeyFile    func() (string, error)
	chooseCertFile   func() (string, error)
	chooseUploadFile func() (string, error)
	// chooseUploadFiles 选要用 rz 上传的文件（可多选）；chooseFolder 选 sz 收到的文件存放的文件夹。
	chooseUploadFiles func() ([]string, error)
	chooseFolder      func() (string, error)
	// chooseUploadFolder 选要上传的本地文件夹；chooseDownloadFolder 选文件夹下载到哪里。
	chooseUploadFolder   func() (string, error)
	chooseDownloadFolder func() (string, error)
	chooseSavePath       func(defaultName string) (string, error)
	chooseCastSavePath   func(defaultName string) (string, error)
	chooseCastOpenFile   func() (string, error)
	chooseKeySavePath    func(defaultName string) (string, error)
	// chooseLogDir 选会话日志存放的文件夹。和 sz 的选择框分开，标题不能混用。
	chooseLogDir func() (string, error)
	// chooseProfileDir 选本机终端 Profile 的默认工作目录。
	chooseProfileDir func() (string, error)
	// chooseBackupFile 选要恢复或合并的保险库备份文件。
	chooseBackupFile func() (string, error)
	// chooseAIImage 为 AI 提问选择截图图片附件。
	chooseAIImage func() (string, error)
	// openURL 打开外部链接。正式运行时由 installSystemDialogs 设置为 mygo.Shell.OpenExternal，测试里替换掉。
	openURL func(url string) error
	// sessionLogNoted 避免每个输出包都弹出同一次写入失败。
	sessionLogNoted bool
	// sessionLogPicking 表示文件夹选择框还开着，忽略重复点击。
	sessionLogPicking bool
	// dragRoot 是拖到桌面之前临时下载的目录。dragCopies 按标签和远程路径记下准备好的副本：
	// 同一路径在不同主机上是不同的文件。只在主线程读写。
	dragRoot   string
	dragCopies map[dragKey]*dragCopy
	// startFileDrag 与 pointerOutsideWindow 由 installWindowDragHooks 在正式运行时接线，
	// 测试可替换以模拟 macOS / Windows 的 FilePromise 原生文件承诺拖放。
	startFileDrag        func(ctx context.Context, files []transfer.FilePromise, opts mygo.FileDragOptions) error
	pointerOutsideWindow func() bool
	paneDrag             paneDragSession
	activeFileDrags      map[int]activeFileDrag
	// localDir 是文件抽屉左侧列出的本机目录。localGen 用来丢掉过期的列举结果。
	localDir        string
	localDirSig     *ui.Signal[string]
	localFailedDir  string
	localEntries    []localEntry
	localEntriesSig *ui.Signal[[]localEntry]
	localErr        string
	localErrSig     *ui.Signal[string]
	localGen        int
	localLoadingDir string
	localFilter     *ui.Signal[string]
	localSortBy     *ui.Signal[int]
	localSortDesc   *ui.Signal[bool]
	localHideHidden *ui.Signal[bool]
	localQuickRev   *ui.Signal[int]
	localSelected   *ui.Set[string]
	localAnchor     string
	// pendingUploads 是等待确认替换远端同名文件的上传，一次拖进多个文件时逐个询问。
	pendingUploads     []*pendingUpload
	pendingUploadsHead *ui.Signal[*pendingUpload]
	// pendingDownloads 是拖放下载到本地已有同名普通文件时等待确认替换的队列。
	pendingDownloads     []*pendingDownload
	pendingDownloadsHead *ui.Signal[*pendingDownload]
	// pendingRemoteCopies 是跨主机直传目标已存在同名普通文件时等待确认替换的队列。
	pendingRemoteCopies     []*pendingRemoteCopy
	pendingRemoteCopiesHead *ui.Signal[*pendingRemoteCopy]
	// pendingFolders 是等用户决定如何处理同名文件的文件夹上传。
	pendingFolders     []*folderPlan
	pendingFoldersHead *ui.Signal[*folderPlan]
	// challenges 是等待用户回答的多步验证（keyboard-interactive）询问，依次显示。
	// 经跳板机连接时，跳板机和目标主机可能先后都要求验证码。
	challenges     []*challengeSheet
	challengesHead *ui.Signal[*challengeSheet]
	// transferHideDelay 为传输全部完成后的浮层自动收起延迟（测试可覆盖；<=0 时使用默认值）。
	transferHideDelay time.Duration
	// secretClipTimer / secretClipValue 控制复制私钥或口令后定时自动清空剪贴板；
	// secretClipTTL 与 secretRevealTTL 供测试覆盖默认 30s / 60s 定时器时长。
	secretClipTimer *time.Timer
	secretClipValue string
	secretClipGen   uint64
	secretClipTTL   time.Duration
	secretRevealTTL time.Duration
	// resolveUserHome 已被替换为 resolveUserInfo：查询远程指定用户的主目录与 UID/GID（测试可覆盖；为 nil 时走 resolveRemoteUserInfo）。
	resolveUserInfo func(ctx context.Context, client *sshconn.Client, files *sshconn.Files, user string) (remoteUserInfo, error)

	// 桌面通知、托盘、全局热键与窗口控制钩子（正式运行时由 installDesktopIntegration 设置，测试可替换）。
	sendNotification   func(desktopNotification) error
	clearNotifications func()
	windowActive       func() bool
	focusWindow        func()
	hideWindow         func()
	quitApp            func()
	tray               trayHost
	hotkeys            hotkeyHost
	activeHotkey       string
	nowFn              func() time.Time
	runTailscaleStatus func(context.Context) ([]byte, error)
}

// hostKeyPrompt 是等待用户回答的未知主机询问。
type hostKeyPrompt struct {
	info   sshconn.HostKeyInfo
	answer chan bool
}

// credential 是链路上某一台机器的密码和私钥口令，只在一次连接尝试中有效。
// 内容可能是用户刚输入的，也可能是保险库里保存的（stored 为 true）。
type credential struct {
	password, passphrase string
	// storedPassword、storedPassphrase 表示内容来自保险库，失败时要告诉用户“保存的密码已失效”。
	storedPassword, storedPassphrase bool
	// savePassword、savePassphrase 表示用户勾选了记住，连接成功后再存进保险库。
	// 不在输入时就存：输错的密码不该留下来。
	savePassword, savePassphrase bool
}

// authSheet 是向用户询问密码或私钥口令的面板。
//
// 经跳板机连接时，链路上每台机器的密码可能都不同，所以要记住是在为哪一跳询问（hop），
// 以及前面几跳已经输入过的内容（creds），重试时不必让用户再输一遍。
type authSheet struct {
	open *ui.Signal[bool]
	// target 是要连接的主机，host 是这次询问的对象（目标主机本身，或者途中的跳板机）。
	target hosts.Host
	host   hosts.Host
	// hop 是 host 在链路中的位置：跳板机按顺序为 0、1、…，目标主机等于跳板机数量。
	hop    int
	via    bool
	creds  map[int]credential
	secret *ui.Signal[string]
	// showSecret 控制当前是否明文显示输入的密码或口令。
	showSecret *ui.Signal[bool]
	// passphrase 为 true 时询问的是私钥口令，否则是登录密码。
	// 两者不能混用：把私钥口令当密码发给服务器会造成泄露。
	passphrase bool
	message    string
	// remember 对应“记住密码”勾选框，默认勾选。
	remember *ui.Signal[bool]
}

func (s *authSheet) init() {
	if s.open != nil {
		return
	}
	s.open = ui.NewSignal(false)
	s.secret = ui.NewSignal("")
	s.showSecret = ui.NewSignal(false)
	s.remember = ui.NewSignal(true)
}

func (s *authSheet) reset() {
	s.init()
	s.open.Set(false)
	s.target = hosts.Host{}
	s.host = hosts.Host{}
	s.hop = 0
	s.via = false
	s.creds = nil
	s.secret.Set("")
	s.showSecret.Set(false)
	s.passphrase = false
	s.message = ""
	s.remember.Set(true)
}

// challengeSheet 是服务器要求多步验证时的弹窗状态。
type challengeSheet struct {
	host        hosts.Host
	name        string
	instruction string
	questions   []sshconn.Question
	answers     []string
	showAnswers []bool
	answerSigs  []*ui.Signal[string]
	showSigs    []*ui.Signal[bool]
	answerChan  chan challengeResult
}

func (c *challengeSheet) ensureSignals() {
	if len(c.answerSigs) == len(c.questions) && len(c.showSigs) == len(c.questions) {
		return
	}
	c.answerSigs = make([]*ui.Signal[string], len(c.questions))
	c.showSigs = make([]*ui.Signal[bool], len(c.questions))
	for i := range c.questions {
		initVal := ""
		if i < len(c.answers) {
			initVal = c.answers[i]
		}
		showVal := false
		if i < len(c.showAnswers) {
			showVal = c.showAnswers[i]
		}
		c.answerSigs[i] = ui.NewSignal(initVal)
		c.showSigs[i] = ui.NewSignal(showVal)
	}
}

type challengeResult struct {
	answers []string
	err     error
}

// tab 是一个会话标签：一条 SSH 连接，加上其上的终端窗格和文件抽屉。
type tab struct {
	id     int
	host   hosts.Host
	client *sshconn.Client
	root   *pane
	focus  *pane
	stop   context.CancelFunc
	// splitting 表示有一个拆分请求正在打开新的 shell。
	splitting bool

	// latency 是最近一次保活的往返时间；stalled 表示服务器长时间没有响应。
	latency time.Duration
	stalled bool
	// local 为真表示运行在本机伪终端的本地 shell。
	local bool
	// localProfile 记录创建本机终端标签时使用的 Profile 深拷贝，用于拆分、复制与重连。
	localProfile *localProfile

	// restoreSlot 是恢复会话时这个标签在上次会话里的位置（从 1 开始），普通标签为 0。
	restoreSlot   int
	containerExec string
	containerName string

	filesOpen  *ui.Signal[bool]
	lastDrawer string

	reconnecting     bool
	reconnectAttempt int
	reconnectCtx     context.Context
	reconnectCancel  context.CancelFunc
	reconnectTimer   *time.Timer
	pingNudge        chan struct{}
	onTransfers      func()

	files          *sshconn.Files
	filesBusy      bool
	filesError     string
	filesFailedDir string
	// filesWaiting 是等文件通道打开后再执行的操作（例如通道还没打开时拖进来的文件）。
	filesWaiting    []func()
	scanningFolders int
	dir             string
	entries         []sshconn.Entry
	followed        string
	// listGen 用来丢弃过期的目录结果：用户连续切换目录时，只有最后一次请求生效。
	listGen         int
	loadingDir      string
	filesFilter     *ui.Signal[string]
	filesSortBy     *ui.Signal[int]
	filesSortDesc   *ui.Signal[bool]
	filesHideHidden *ui.Signal[bool]
	filesPinned     *ui.Signal[bool]
	remoteSelected  *ui.Set[string]
	remoteAnchor    string
	leftPeerTabID   *ui.Signal[int]

	transfers         []*fileTransfer
	remoteHome        string
	userInfos         map[string]remoteUserInfo
	floatingQueue     *ui.Signal[bool]
	transferHideTimer *time.Timer
	transferHideGen   int

	monitorOpen        *ui.Signal[bool]
	containerBadge     *ui.Signal[string]
	containerNext      time.Time
	containerSeq       uint64
	monitorPopoverOpen *ui.Signal[bool]
	monitorStop        chan struct{}
	stats              ServerStats

	// conn 是非 SSH（如 Telnet、串口）连接的底层资源，关闭标签时释放。
	conn io.Closer

	// 响应式 Signal（由 initSignals 初始化，ui 绑定只读这些 Signal）。
	hostSig             *ui.Signal[hosts.Host]
	rootSig             *ui.Signal[*pane]
	focusSig            *ui.Signal[*pane]
	splittingSig        *ui.Signal[bool]
	latencySig          *ui.Signal[time.Duration]
	stalledSig          *ui.Signal[bool]
	reconnectingSig     *ui.Signal[bool]
	reconnectAttemptSig *ui.Signal[int]
	filesBusySig        *ui.Signal[bool]
	filesErrorSig       *ui.Signal[string]
	filesFailedDirSig   *ui.Signal[string]
	scanningFoldersSig  *ui.Signal[int]
	dirSig              *ui.Signal[string]
	entriesSig          *ui.Signal[[]sshconn.Entry]
	transfersSig        *ui.Signal[[]*fileTransfer]
	transferRev         *ui.Signal[int]
	statsSig            *ui.Signal[ServerStats]
	unreadBadge         *ui.Signal[string]
	compareMode         *ui.Signal[bool]
	compareOnlyDiff     *ui.Signal[bool]
}

func (t *tab) initSignals() {
	if t == nil {
		return
	}
	if t.pingNudge == nil {
		t.pingNudge = make(chan struct{}, 1)
	}
	if t.hostSig != nil {
		return
	}
	t.filesOpen = ui.NewSignal(false)
	t.filesFilter = ui.NewSignal("")
	t.filesSortBy = ui.NewSignal(0)
	t.filesSortDesc = ui.NewSignal(false)
	t.filesHideHidden = ui.NewSignal(false)
	t.filesPinned = ui.NewSignal(false)
	t.remoteSelected = ui.NewSet[string]()
	t.leftPeerTabID = ui.NewSignal(0)
	t.floatingQueue = ui.NewSignal(false)
	t.monitorOpen = ui.NewSignal(false)
	t.containerBadge = ui.NewSignal("")
	t.monitorPopoverOpen = ui.NewSignal(false)
	t.unreadBadge = ui.NewSignal("")
	t.compareMode = ui.NewSignal(false)
	t.compareOnlyDiff = ui.NewSignal(false)

	t.hostSig = ui.NewSignalFunc(t.host, nil)
	t.rootSig = ui.NewSignalFunc[*pane](t.root, nil)
	t.focusSig = ui.NewSignalFunc(t.focus, func(a, b *pane) bool { return a == b })
	t.splittingSig = ui.NewSignal(t.splitting)
	t.latencySig = ui.NewSignal(t.latency)
	t.stalledSig = ui.NewSignal(t.stalled)
	t.reconnectingSig = ui.NewSignal(t.reconnecting)
	t.reconnectAttemptSig = ui.NewSignal(t.reconnectAttempt)
	t.filesBusySig = ui.NewSignal(t.filesBusy)
	t.filesErrorSig = ui.NewSignal(t.filesError)
	t.filesFailedDirSig = ui.NewSignal(t.filesFailedDir)
	t.scanningFoldersSig = ui.NewSignal(t.scanningFolders)
	t.dirSig = ui.NewSignal(t.dir)
	t.entriesSig = ui.NewSignalFunc(slices.Clone(t.entries), nil)
	t.transfersSig = ui.NewSignalFunc(slices.Clone(t.transfers), nil)
	t.transferRev = ui.NewSignal(0)
	t.statsSig = ui.NewSignalFunc(t.stats, nil)
}

func (t *tab) emitTree() {
	t.initSignals()
	t.rootSig.Set(t.root)
}

func (t *tab) setFocus(p *pane) {
	t.initSignals()
	t.focus = p
	t.focusSig.Set(p)
}

func (t *tab) setHost(h hosts.Host) {
	t.initSignals()
	t.host = h
	t.hostSig.Set(h)
}

func (t *tab) emitReconnect() {
	t.initSignals()
	t.reconnectingSig.Set(t.reconnecting)
	t.reconnectAttemptSig.Set(t.reconnectAttempt)
}

func (t *tab) emitFilesState() {
	t.initSignals()
	t.filesBusySig.Set(t.filesBusy)
	t.filesErrorSig.Set(t.filesError)
	t.filesFailedDirSig.Set(t.filesFailedDir)
	t.scanningFoldersSig.Set(t.scanningFolders)
	t.dirSig.Set(t.dir)
	t.entriesSig.Set(slices.Clone(t.entries))
}

func (t *tab) emitTransfers() {
	t.initSignals()
	t.transfersSig.Set(slices.Clone(t.transfers))
	t.transferRev.Update(func(n int) int { return n + 1 })
	if t.onTransfers != nil {
		t.onTransfers()
	}
}

func (t *tab) emitStats() {
	t.initSignals()
	t.statsSig.Set(t.stats)
}

// pane 是窗格树的节点：叶子节点持有一个终端，内部节点持有两个子窗格。
type pane struct {
	id    int
	term  *terminal.Terminal
	ended bool
	// shell 是这个窗格的远程 shell（本地终端为 nil），用来在终端结束时判断是断线还是远端自己退出。
	shell *sshconn.Shell
	// conn 是窗格实际对接的字符流（可能是 *sshconn.Shell、*telnet.Conn 或 *serial.Port）。
	conn shellConn
	// zconn 位于 shell 和终端之间，处理 rz/sz；zmodem 是正在进行的 rz/sz 传输，界面显示进度。
	zconn  *zmodemConn
	zmodem *zmodemTransfer
	// log 记录这个窗格的远程输出。本地窗格没有字节流，文件保持关闭。
	log *sessionLog

	monitorPopoverOpen *ui.Signal[bool]

	searchOpen  *ui.Signal[bool]
	searchQuery *ui.Signal[string]
	// searchInput / termEl 持有已挂载元素引用，打开查找或关闭查找/取消重连时请求焦点并全选。
	searchInput  *ui.TextInputElement
	termEl       ui.Element
	searchStatus *ui.Signal[terminal.SearchStatus]
	// fileDrag 表示有文件从其他程序拖到这个窗格上方。
	fileDrag *ui.Signal[bool]

	endedSig      *ui.Signal[bool]
	termRev       *ui.Signal[int]
	zmodemNext    int
	zmodemSeq     *ui.Signal[int]
	zmodemRev     *ui.Signal[int]
	promptUserSig *ui.Signal[string]
	promptDirSig  *ui.Signal[string]

	lastCols, lastRows int
	sizeChangedAt      time.Time

	promptUser    string
	promptDir     string
	lastTermDir   string
	lastTermTitle string
	prompt        *promptTracker

	// OSC 133 提示符跳转、上一条命令输出提取与通知冷却状态（仅主线程读写）。
	promptRows        []int
	cmdRunning        bool
	cmdStartedAt      time.Time
	cmdStartLineCount int
	cmdStartAnchor    string
	lastCmdOutput     string
	lastCmdExitCode   int
	hasLastCmdOutput  bool
	lastBellNotifyAt  time.Time

	readOnly          *ui.Signal[bool]
	lastReadOnlyToast time.Time

	castRec    atomic.Pointer[cast.Recorder]
	recording  *ui.Signal[bool]
	recordPath string

	cmdLineMu  sync.Mutex
	cmdLineBuf []byte
	cmdInEsc   bool
	cmdEscMode int

	first, second *pane
	vertical      bool
	percent       *ui.Signal[float32]
}

func (p *pane) initSignals() {
	if p == nil || p.endedSig != nil {
		return
	}
	p.monitorPopoverOpen = ui.NewSignal(false)
	p.searchOpen = ui.NewSignal(false)
	p.searchQuery = ui.NewSignal("")
	p.searchStatus = ui.NewSignal(terminal.SearchStatus{})
	p.fileDrag = ui.NewSignal(false)
	p.endedSig = ui.NewSignal(p.ended)
	p.termRev = ui.NewSignal(0)
	initZmodemSeq := 0
	if p.zmodem != nil {
		p.zmodemNext++
		initZmodemSeq = p.zmodemNext
	}
	p.zmodemSeq = ui.NewSignal(initZmodemSeq)
	p.zmodemRev = ui.NewSignal(0)
	p.promptUserSig = ui.NewSignal(p.promptUser)
	p.promptDirSig = ui.NewSignal(p.promptDir)
	p.readOnly = ui.NewSignal(false)
	p.recording = ui.NewSignal(false)
	p.percent = ui.NewSignal[float32](50)
}

func (p *pane) setTerm(term *terminal.Terminal) {
	p.initSignals()
	if p.term == term {
		return
	}
	p.term = term
	p.termRev.Update(func(n int) int { return n + 1 })
}

func (p *pane) setEnded(v bool) {
	p.initSignals()
	p.ended = v
	p.endedSig.Set(v)
}

func (p *pane) setZmodem(tr *zmodemTransfer) {
	p.initSignals()
	if p.zmodem == tr {
		p.zmodemRev.Update(func(n int) int { return n + 1 })
		return
	}
	p.zmodem = tr
	if tr == nil {
		p.zmodemSeq.Set(0)
	} else {
		p.zmodemNext++
		p.zmodemSeq.Set(p.zmodemNext)
	}
	p.zmodemRev.Update(func(n int) int { return n + 1 })
}

func (p *pane) setPrompt(user, dir string) {
	p.initSignals()
	p.promptUser = user
	p.promptDir = dir
	p.promptUserSig.Set(user)
	p.promptDirSig.Set(dir)
}

func newApp() *app {
	vctx, vcancel := context.WithCancel(context.Background())
	a := &app{
		vaultCtx:        vctx,
		vaultCancel:     vcancel,
		deviceSupported: true,
		health:          map[string]hostHealth{},
		healthSigs:      map[string]*ui.Signal[hostHealth]{},
		connecting:      map[string]context.CancelFunc{},
		connectingPhase: map[string]string{},
		connectingHost:  map[string]hosts.Host{},
		tunnels:         map[string]*liveTunnel{},
		forwardErr:      map[string]string{},
		updateURL:       defaultUpdateURL,

		vaultLocked:             ui.NewSignal(false),
		hostsSig:                ui.NewSignalFunc[[]hosts.Host](nil, nil),
		aiMCP:                   &aiMCPState{},
		aiJobs:                  &aiJobRegistry{jobs: map[string]*aiBackgroundJob{}},
		aiAudit:                 &aiAuditLog{},
		closingClients:          map[*sshconn.Client]int{},
		keysSig:                 ui.NewSignalFunc[[]keys.Key](nil, nil),
		proxiesSig:              ui.NewSignalFunc[[]hosts.Proxy](nil, nil),
		identitiesSig:           ui.NewSignalFunc[[]hosts.Identity](nil, nil),
		snippetsSig:             ui.NewSignalFunc[[]snippet](nil, nil),
		forwardsSig:             ui.NewSignalFunc[[]hosts.Forward](nil, nil),
		workspacesSig:           ui.NewSignalFunc[[]hosts.Workspace](nil, nil),
		settingsSig:             ui.NewSignalFunc(settings{}, nil),
		localSig:                ui.NewSignalFunc(deviceSettings{}, nil),
		customGroupsSig:         ui.NewSignalFunc[[]string](nil, slices.Equal),
		aiChatsSig:              ui.NewSignalFunc[[]aiChatRecord](nil, nil),
		knownHostsRev:           ui.NewSignal(0),
		appearanceSig:           ui.NewSignal(""),
		collapsedGroups:         ui.NewSet[string](),
		hostsError:              ui.NewSignal(""),
		activeTag:               ui.NewSignal(""),
		healthRev:               ui.NewSignal(0),
		editingRemotePath:       ui.NewSignal(false),
		remotePathDraft:         ui.NewSignal(""),
		editingLocalPath:        ui.NewSignal(false),
		localPathDraft:          ui.NewSignal(""),
		syncOverwriteAskSig:     ui.NewSignal(false),
		syncRev:                 ui.NewSignal(0),
		askConflictsSig:         ui.NewSignal(false),
		sidebarOpen:             ui.NewSignal(true),
		sidebarWidth:            ui.NewSignal[float32](240),
		sidebarResizing:         ui.NewSignal(false),
		filesOpen:               ui.NewSignal(false),
		filesWidth:              ui.NewSignal[float32](560),
		filesSplit:              ui.NewSignal[float32](50),
		filesResizing:           ui.NewSignal(false),
		aiWidth:                 ui.NewSignal[float32](460),
		aiResizing:              ui.NewSignal(false),
		lastDrawer:              ui.NewSignal(""),
		hostFilter:              ui.NewSignal(""),
		tabsSig:                 ui.NewSignalFunc[[]*tab](nil, slices.Equal),
		activeSig:               ui.NewSignal(0),
		connectingKeys:          ui.NewSignalFunc[[]string](nil, slices.Equal),
		connectingPhaseRev:      ui.NewSignal(0),
		sidebarScroll:           ui.NewScrollState(),
		notice:                  ui.NewSignal(""),
		promptsHead:             ui.NewSignalFunc[*hostKeyPrompt](nil, func(x, y *hostKeyPrompt) bool { return x == y }),
		filesPromptRev:          ui.NewSignal(0),
		fileDelete:              ui.NewSignalFunc[*fileDeleteState](nil, func(x, y *fileDeleteState) bool { return x == y }),
		deleting:                ui.NewSignalFunc[*hosts.Host](nil, func(x, y *hosts.Host) bool { return x == y }),
		forwardRev:              ui.NewSignal(0),
		dragReadyRev:            ui.NewSignal(0),
		aiActivityRev:           ui.NewSignal(0),
		askingLock:              ui.NewSignal(false),
		broadcastOn:             ui.NewSignal(false),
		broadcast:               ui.NewSet[int](),
		broadcastAsk:            ui.NewSignalFunc[*broadcastAsk](nil, func(x, y *broadcastAsk) bool { return x == y }),
		localDirSig:             ui.NewSignal(""),
		localEntriesSig:         ui.NewSignalFunc[[]localEntry](nil, nil),
		localErrSig:             ui.NewSignal(""),
		localFilter:             ui.NewSignal(""),
		localSortBy:             ui.NewSignal(0),
		localSortDesc:           ui.NewSignal(false),
		localHideHidden:         ui.NewSignal(false),
		localQuickRev:           ui.NewSignal(0),
		localSelected:           ui.NewSet[string](),
		pendingUploadsHead:      ui.NewSignalFunc[*pendingUpload](nil, func(x, y *pendingUpload) bool { return x == y }),
		pendingDownloadsHead:    ui.NewSignalFunc[*pendingDownload](nil, func(x, y *pendingDownload) bool { return x == y }),
		pendingRemoteCopiesHead: ui.NewSignalFunc[*pendingRemoteCopy](nil, func(x, y *pendingRemoteCopy) bool { return x == y }),
		pendingFoldersHead:      ui.NewSignalFunc[*folderPlan](nil, func(x, y *folderPlan) bool { return x == y }),
		challengesHead:          ui.NewSignalFunc[*challengeSheet](nil, func(x, y *challengeSheet) bool { return x == y }),
		sshAgentRev:             ui.NewSignal(0),
		sshAgentAsksHead:        ui.NewSignalFunc[*sshAgentAsk](nil, func(x, y *sshAgentAsk) bool { return x == y }),
	}
	a.allTagsMemo = ui.NewMemoFunc(func() []string {
		return computeAllTags(a.hostsSig.Get())
	}, slices.Equal)
	a.groupsMemo = ui.NewMemoFunc(func() []string {
		return computeGroups(a.hostsSig.Get(), a.customGroupsSig.Get())
	}, slices.Equal)
	a.filteredHostsMemo = ui.NewMemoFunc(func() map[string][]hosts.Host {
		return computeFilteredHostsWithIdentities(a.hostsSig.Get(), a.identitiesSig.Get(), a.hostFilter.Get(), a.activeTag.Get())
	}, nil)
	a.knownHostsMemo = ui.NewMemoFunc(func() knownHostsResult {
		_ = a.knownHostsRev.Get()
		list, err := a.loadKnownHosts()
		return knownHostsResult{items: list, err: err}
	}, nil)
	a.aiProfilesMemo = ui.NewMemoFunc(func() []aiProfile {
		return computeConfiguredAIProfiles(a.settingsSig.Get())
	}, nil)
	a.activeTabMemo = ui.NewMemoFunc(func() *tab {
		tabs := a.tabsSig.Get()
		idx := a.activeSig.Get()
		if idx < 0 || idx >= len(tabs) {
			return nil
		}
		return tabs[idx]
	}, func(x, y *tab) bool { return x == y })
	a.initPanels()
	return a
}

func (a *app) initPanels() {
	a.auth.init()
	a.setup.init()
	a.unlock.init()
	a.groupSheet.init()
	a.fileOp.init()
	a.fileDiff.init()
	a.fileProps.init()
	a.monitorDetail.init()
	a.tailscale.init()
	a.containers.init()
	a.castPlay.init()
	a.cmdHistoryPanel.init()
	a.editor.init()
	a.form.init()
	a.keyPanel.init()
	a.proxyPanel.init()
	a.identityPanel.init()
	a.snippetPanel.init()
	a.forwardPanel.init()
	a.workspacePanel.init()
	a.batchExec.init()
	a.settingsPanel.init()
	a.restore.init()
	a.pal.init()
	a.update.init()
	a.ai.init()
	a.aiInline.init()
}

func (a *app) now() time.Time {
	if a.nowFn != nil {
		return a.nowFn()
	}
	if a.uiCtx != nil {
		return a.uiCtx.Now()
	}
	return time.Now()
}

func (a *app) currentTab() *tab {
	return a.activeTabMemo.Get()
}

func (a *app) emitVaultData() {
	a.vaultLocked.Set(a.vault != nil && a.vault.State() == vault.Locked)
	a.hostsSig.Set(slices.Clone(a.hosts))
	a.keysSig.Set(slices.Clone(a.keys))
	a.proxiesSig.Set(slices.Clone(a.proxies))
	a.identitiesSig.Set(slices.Clone(a.identities))
	a.snippetsSig.Set(slices.Clone(a.snippets))
	a.forwardsSig.Set(slices.Clone(a.forwards))
	a.workspacesSig.Set(slices.Clone(a.workspaces))
	a.settingsSig.Set(a.settings)
	a.customGroupsSig.Set(slices.Clone(a.customGroups))
	a.aiChatsSig.Set(slices.Clone(a.aiChats))
	a.appearanceSig.Set(a.settings.Appearance)
	a.knownHostsRev.Update(func(n int) int { return n + 1 })
}

func (a *app) emitLocalData() {
	a.localSig.Set(a.local)
	a.collapsedGroups.Replace(a.local.CollapsedGroups...)
}

func (a *app) emitCustomGroups() {
	a.customGroupsSig.Set(slices.Clone(a.customGroups))
}

func (a *app) emitAIChats() {
	a.aiChatsSig.Set(slices.Clone(a.aiChats))
}

func (a *app) emitKnownHosts() {
	a.knownHostsRev.Update(func(n int) int { return n + 1 })
}

func (a *app) emitTabs() {
	a.tabsSig.Set(slices.Clone(a.tabs))
	a.activeSig.Set(a.active)
	a.syncTabDrawers()
	a.syncBroadcastSource()
}

func (a *app) setTabs(tabs []*tab, active int) {
	prevLen := len(a.tabs)
	for _, t := range tabs {
		if t != nil && t.onTransfers == nil {
			t.onTransfers = a.syncActivityIndicators
		}
	}
	a.tabs = tabs
	if len(a.tabs) == 0 {
		a.active = 0
	} else {
		a.active = min(max(active, 0), len(a.tabs)-1)
	}
	if a.mobileMode && len(a.tabs) > prevLen && a.mobile.tab != nil {
		a.mobile.tab.Set(mobileTabTerminal)
	}
	a.emitTabs()
	a.refreshTrayMenu()
	a.syncActivityIndicators()
}

func (a *app) setActiveTab(idx int) {
	if len(a.tabs) == 0 {
		a.active = 0
	} else {
		a.active = min(max(idx, 0), len(a.tabs)-1)
	}
	a.activeSig.Set(a.active)
	a.syncTabDrawers()
	a.syncBroadcastSource()
}

func (a *app) emitPrompts() {
	var head *hostKeyPrompt
	if len(a.prompts) > 0 {
		head = a.prompts[0]
	}
	a.promptsHead.Set(head)
}

func (a *app) emitChallenges() {
	var head *challengeSheet
	if len(a.challenges) > 0 {
		head = a.challenges[0]
		head.ensureSignals()
	}
	a.challengesHead.Set(head)
}

func (a *app) emitPendingUploads() {
	var head *pendingUpload
	if len(a.pendingUploads) > 0 {
		head = a.pendingUploads[0]
	}
	a.pendingUploadsHead.Set(head)
}

func (a *app) emitPendingDownloads() {
	var head *pendingDownload
	if len(a.pendingDownloads) > 0 {
		head = a.pendingDownloads[0]
	}
	a.pendingDownloadsHead.Set(head)
}

func (a *app) emitPendingRemoteCopies() {
	var head *pendingRemoteCopy
	if len(a.pendingRemoteCopies) > 0 {
		head = a.pendingRemoteCopies[0]
	}
	a.pendingRemoteCopiesHead.Set(head)
}

func (a *app) emitPendingFolders() {
	var head *folderPlan
	if len(a.pendingFolders) > 0 {
		head = a.pendingFolders[0]
	}
	a.pendingFoldersHead.Set(head)
}

func (a *app) emitConnecting() {
	keys := slices.Sorted(maps.Keys(a.connecting))
	a.connectingKeys.Set(keys)
	a.connectingPhaseRev.Update(func(n int) int { return n + 1 })
}

func (a *app) emitSync() {
	a.syncOverwriteAskSig.Set(a.syncOverwriteAsk)
	a.askConflictsSig.Set(a.askConflicts)
	a.syncRev.Update(func(n int) int { return n + 1 })
	if a.mobile.syncing != nil {
		a.mobile.syncing.Set(a.syncing)
	}
	a.syncActivityIndicators()
}

func (a *app) emitForward() {
	a.forwardRev.Update(func(n int) int { return n + 1 })
	a.refreshTrayMenu()
}

func (a *app) emitDragReady() {
	a.dragReadyRev.Update(func(n int) int { return n + 1 })
}

func (a *app) emitAIActivity() {
	a.aiActivityRev.Update(func(n int) int { return n + 1 })
}

func (a *app) emitLocalFiles() {
	a.localDirSig.Set(a.localDir)
	a.localEntriesSig.Set(slices.Clone(a.localEntries))
	a.localErrSig.Set(a.localErr)
}

func (a *app) healthSig(id string) *ui.Signal[hostHealth] {
	if sig, ok := a.healthSigs[id]; ok {
		return sig
	}
	sig := ui.NewSignal(a.health[id])
	a.healthSigs[id] = sig
	return sig
}

func (a *app) setHostHealth(id string, h hostHealth) {
	if a.health == nil {
		a.health = map[string]hostHealth{}
	}
	a.health[id] = h
	a.healthSig(id).Set(h)
	a.healthRev.Update(func(n int) int { return n + 1 })
}

func (a *app) clearHealth() {
	a.health = map[string]hostHealth{}
	for _, sig := range a.healthSigs {
		sig.Set(hostHealth{})
	}
	a.healthRev.Update(func(n int) int { return n + 1 })
}

func (a *app) vaultContext() context.Context {
	a.vaultCtxMu.RLock()
	ctx := a.vaultCtx
	a.vaultCtxMu.RUnlock()
	if ctx != nil {
		return ctx
	}
	a.vaultCtxMu.Lock()
	defer a.vaultCtxMu.Unlock()
	if a.vaultCtx == nil {
		a.vaultCtx, a.vaultCancel = context.WithCancel(context.Background())
	}
	return a.vaultCtx
}

func (a *app) resetVaultContext() {
	a.vaultCtxMu.Lock()
	prev := a.vaultCancel
	a.vaultCtx, a.vaultCancel = context.WithCancel(context.Background())
	a.vaultCtxMu.Unlock()
	if prev != nil {
		prev()
	}
}

// checkAutoLock 在用户闲置超过设定时间后锁定保险库。由 startAutoLock 定时调用。
func (a *app) checkAutoLock() {
	if a.local.AutoLockMinutes <= 0 || a.idleTime == nil || a.vault == nil || a.vault.State() != vault.Unlocked {
		return
	}
	if a.idleTime() >= time.Duration(a.local.AutoLockMinutes)*time.Minute {
		a.lockVault()
	}
}

// handleSystemLockOrSuspend 在系统锁屏或进入休眠时，若开启了本机偏好则立即锁定已解锁的保险库。
func (a *app) handleSystemLockOrSuspend() {
	if !a.local.LockOnSleep || a.vault == nil || a.vault.State() != vault.Unlocked {
		return
	}
	a.lockVault()
}

// handleNetworkOrResume 在系统唤醒或网络恢复在线时，立即触发等待退避中的自动重连与保活探测，并按需重试同步。
func (a *app) handleNetworkOrResume() {
	if !a.vaultOpen() {
		return
	}
	for _, t := range a.tabs {
		if t.local || t.containerExec != "" {
			continue
		}
		if t.reconnecting {
			if t.reconnectTimer != nil && t.reconnectTimer.Stop() {
				t.reconnectTimer = nil
				if t.reconnectCtx != nil && t.reconnectCtx.Err() == nil {
					a.retryReconnect(t.reconnectCtx, t, 1)
				}
			}
			continue
		}
		if t.client != nil && t.pingNudge != nil {
			select {
			case t.pingNudge <- struct{}{}:
			default:
			}
		}
	}
	if a.syncConfigured() && !a.syncing && a.syncErr != "" {
		a.syncNow(false)
	}
}

func (a *app) releaseKeepAwake() {
	if a.keepAwakeRelease != nil {
		rel := a.keepAwakeRelease
		a.keepAwakeRelease = nil
		rel()
	}
}

func (a *app) releaseKeepRunning() {
	if a.keepRunningRelease != nil {
		rel := a.keepRunningRelease
		a.keepRunningRelease = nil
		rel()
	}
}

func (a *app) clearProgressBar() {
	if a.setProgressBar != nil && (a.lastProgressBar.State != mygo.ProgressNone || a.lastProgressBar.Value != 0) {
		a.lastProgressBar = mygo.ProgressBar{}
		a.setProgressBar(mygo.ProgressBar{})
	}
}

func (a *app) computeActivityProgress() (busy bool, pb mygo.ProgressBar) {
	var (
		activeCount int
		doneBytes   int64
		totalBytes  int64
		doneFiles   int64
		totalFiles  int64
		pausedCount int
		pausedDone  int64
		pausedTotal int64
	)
	for _, t := range a.tabs {
		if t == nil {
			continue
		}
		for _, tr := range t.transfers {
			if tr == nil {
				continue
			}
			if tr.paused.Load() {
				pausedCount++
				if tot := tr.total.Load(); tot > 0 {
					pausedDone += min(max(tr.transferred.Load(), 0), tot)
					pausedTotal += tot
				}
				continue
			}
			if tr.done.Load() {
				continue
			}
			activeCount++
			if tot := tr.total.Load(); tot > 0 {
				doneBytes += min(max(tr.transferred.Load(), 0), tot)
				totalBytes += tot
			} else if ft := tr.filesTotal.Load(); ft > 0 {
				doneFiles += min(max(tr.filesDone.Load(), 0), ft)
				totalFiles += ft
			}
		}
	}
	updateBusy := a.update.installing != nil && a.update.installing.Peek()
	batchBusy := a.batchExec.running != nil && a.batchExec.running.Peek()
	busy = activeCount > 0 || updateBusy || batchBusy

	switch {
	case activeCount > 0:
		switch {
		case totalBytes > 0:
			pb = mygo.ProgressBar{State: mygo.ProgressNormal, Value: float64(doneBytes) / float64(totalBytes)}
		case totalFiles > 0:
			pb = mygo.ProgressBar{State: mygo.ProgressNormal, Value: float64(doneFiles) / float64(totalFiles)}
		default:
			pb = mygo.ProgressBar{State: mygo.ProgressIndeterminate}
		}
	case updateBusy:
		var dl, tot int64
		if a.update.downloaded != nil {
			dl = a.update.downloaded.Peek()
		}
		if a.update.total != nil {
			tot = a.update.total.Peek()
		}
		if tot > 0 {
			pb = mygo.ProgressBar{State: mygo.ProgressNormal, Value: min(max(float64(dl)/float64(tot), 0), 1)}
		} else {
			pb = mygo.ProgressBar{State: mygo.ProgressIndeterminate}
		}
	case batchBusy:
		var items []batchExecItem
		if a.batchExec.items != nil {
			items = a.batchExec.items.Peek()
		}
		finished := 0
		for _, it := range items {
			if it.State != batchExecQueued && it.State != batchExecRunning {
				finished++
			}
		}
		if len(items) > 0 && finished > 0 {
			pb = mygo.ProgressBar{State: mygo.ProgressNormal, Value: float64(finished) / float64(len(items))}
		} else {
			pb = mygo.ProgressBar{State: mygo.ProgressIndeterminate}
		}
	case pausedCount > 0:
		val := 0.0
		if pausedTotal > 0 {
			val = float64(pausedDone) / float64(pausedTotal)
		}
		pb = mygo.ProgressBar{State: mygo.ProgressPaused, Value: val}
	default:
		pb = mygo.ProgressBar{}
	}
	return busy, pb
}

func (a *app) syncActivityIndicators() {
	busy, pb := a.computeActivityProgress()
	if busy {
		if a.keepAwakeRelease == nil && a.keepAwake != nil {
			a.keepAwakeRelease = a.keepAwake(locales.KeepAwakeReason(), false)
		}
	} else if a.keepAwakeRelease != nil {
		a.releaseKeepAwake()
	}
	if busy || len(a.tabs) > 0 || a.syncing {
		if a.keepRunningRelease == nil && a.keepRunning != nil {
			a.keepRunningRelease = a.keepRunning(locales.MobileKeepRunningReason())
		}
	} else if a.keepRunningRelease != nil {
		a.releaseKeepRunning()
	}
	if a.setProgressBar != nil {
		prev := a.lastProgressBar
		if pb.State != prev.State ||
			math.Abs(pb.Value-prev.Value) >= 0.005 ||
			(pb.Value == 0) != (prev.Value == 0) ||
			(pb.Value == 1) != (prev.Value == 1) {
			a.lastProgressBar = pb
			a.setProgressBar(pb)
		}
	}
}

func (a *app) askLockVault() {
	if a.vault == nil || a.vault.State() != vault.Unlocked {
		return
	}
	if len(a.tabs) > 0 {
		a.askingLock.Set(true)
		return
	}
	a.lockVault()
}

// lockVault 关闭全部会话并锁定保险库。内存里不留下任何秘密和主机信息：
// 包括还没提交的密码询问（a.auth 里可能有用户刚输入的密码）、表单、待确认的操作。
func (a *app) lockVault() {
	a.resetVaultContext()
	if a.uiCtx != nil {
		a.uiCtx.CloseToast(hostOrderToast)
	}
	a.vaultUnlocked.Store(false)
	remembered := a.isRememberedOnDevice()
	a.syncPassCached = false
	a.syncPassValue = ""
	a.syncPassDev = nil
	a.stopSyncLoop()
	a.stopSyncDir()
	a.syncErr = ""
	a.syncDifferentVault = false
	a.syncOverwriteAsk = false
	a.askConflicts = false
	a.ignoredConflicts = nil
	a.stopAllAISessions()
	a.stopAIMCPServer()
	a.clearAIMCPState()
	a.stopSSHAgent()
	a.clearSSHAgentAudit()
	if a.aiFetchTimer != nil {
		a.aiFetchTimer.Stop()
		a.aiFetchTimer = nil
	}
	if a.update.installCancel != nil {
		a.cancelInstallUpdate()
	}
	a.update.resetSheet()
	a.filesOpen.Set(false)
	a.filesActiveTabID = 0
	a.lastDrawer.Set("")
	a.lastCopiedText = ""
	a.lastCopiedAt = time.Time{}
	a.lastCopiedTabID = 0
	a.lastCopiedPaneID = 0
	a.clearSecretClipboardNow()
	if a.probeCancel != nil {
		a.probeCancel()
		a.probeCancel = nil
	}
	a.closeAll()
	a.flushCmdHistory(false)
	if a.vault != nil {
		a.vault.Lock()
	}
	if a.aiVault != nil {
		a.aiVault.Lock()
		a.aiVault = nil
	}
	a.hosts = nil
	a.keys = nil
	// a.knownHosts 仅存只读 ~/.ssh/known_hosts 文件路径（无秘密），锁库不得清空，否则解锁后将跳过 OpenSSH 校验。
	a.stopAllTunnels()
	a.proxies = nil
	a.identities = nil
	a.snippets = nil
	a.forwards = nil
	a.workspaces = nil
	a.aiChats = nil
	a.proxyPanel.reset()
	a.identityPanel.reset()
	a.snippetPanel.reset()
	a.forwardPanel.reset()
	a.workspacePanel.reset()
	a.fileDiff.reset()
	a.fileProps.reset()
	a.monitorDetail.reset()
	a.tailscale.reset()
	a.containers.reset()
	a.stopAllRecordings()
	a.castPlay.reset()
	a.clearCmdHistoryMemory()
	if a.clearNotifications != nil {
		a.clearNotifications()
	}
	a.cancelBatchExec()
	a.batchExec.reset()
	a.releaseKeepAwake()
	a.releaseKeepRunning()
	a.clearProgressBar()
	a.mobile.resetOnLock()
	a.forwardErr = map[string]string{}
	a.emitForward()
	a.refreshTrayMenu()
	a.settings = settings{}
	a.hostsError.Set("")
	a.notice.Set("")
	a.hostFilter.Set("")
	a.activeTag.Set("")
	a.clearHealth()
	a.editingRemotePath.Set(false)
	a.remotePathDraft.Set("")
	a.editingLocalPath.Set(false)
	a.localPathDraft.Set("")
	a.openFilesOnHostID = ""
	a.auth.reset()
	if a.form.testCancel != nil {
		a.form.testCancel()
	}
	a.form.reset()
	a.deleting.Set(nil)
	a.prompts = nil
	a.emitPrompts()
	// 验证码对话框里可能有用户输了一半的答案；逐个取消，让等待的连接 goroutine 立即结束。
	for _, ch := range a.challenges {
		ch.answerChan <- challengeResult{err: errChallengeCancelled} // channel 有 1 个缓冲，每个询问只发送一次
	}
	a.challenges = nil
	a.emitChallenges()
	a.keyPanel.reset()
	a.setup.reset()
	a.clearBackupState()
	a.settingsPanel.reset()
	a.restore.reset()
	a.pal.reset()
	a.groupSheet.reset()
	a.customGroups = nil
	a.connecting = map[string]context.CancelFunc{}
	a.connectingPhase = map[string]string{}
	a.connectingHost = map[string]hosts.Host{}
	a.emitConnecting()
	a.clickOpenedHostID = ""
	a.clickOpenedAt = time.Time{}
	a.skipNextClickHostID = ""
	a.skipNextClickAt = time.Time{}
	a.lastScrolledTabID = 0
	a.clearBroadcast()
	a.unlock.reset(remembered)
	a.askingLock.Set(false)
	a.editor.reset()
	a.fileOp.reset()
	a.fileDelete.Set(nil)
	a.pendingUploads = nil
	a.emitPendingUploads()
	a.pendingDownloads = nil
	a.emitPendingDownloads()
	a.pendingRemoteCopies = nil
	a.emitPendingRemoteCopies()
	a.pendingFolders = nil
	a.emitPendingFolders()
	a.localSelected.Clear()
	a.localAnchor = ""
	a.localGen = 0
	a.localLoadingDir = ""
	a.localFailedDir = ""
	a.localDir = ""
	a.localEntries = nil
	a.localErr = ""
	a.emitLocalFiles()
	a.localFilter.Set("")
	a.sidebarResizing.Set(false)
	a.filesResizing.Set(false)
	a.aiResizing.Set(false)
	a.emitSync()
	a.emitVaultData()
	a.pendingToasts = nil
	a.toast(ui.Toast{Title: locales.AppVaultLocked()})
}

// setPost 并发安全地设置主线程派发函数；传入 nil 表示窗口尚未就绪或已关闭。
func (a *app) setPost(fn func(func())) {
	if a == nil {
		return
	}
	if fn == nil {
		a.postFn.Store(nil)
		return
	}
	a.postFn.Store(&fn)
}

// hasPost 并发安全地返回主线程派发函数是否已就绪。
func (a *app) hasPost() bool {
	return a != nil && a.postFn.Load() != nil
}

// post 并发安全地将回调派发到主线程执行。若派发器尚未就绪或已关闭，静默忽略并返回 false。
func (a *app) post(fn func()) bool {
	if a == nil || fn == nil {
		return false
	}
	p := a.postFn.Load()
	if p == nil || *p == nil {
		return false
	}
	(*p)(fn)
	return true
}

func (a *app) stopAutoLock() {
	if a.autoLockStop != nil {
		a.autoLockStop()
		a.autoLockStop = nil
	}
}

func (a *app) startAutoLock() {
	a.stopAutoLock()
	ctx, cancel := context.WithCancel(context.Background())
	a.autoLockStop = cancel
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if a.autoLockMinutes.Load() <= 0 || !a.vaultUnlocked.Load() {
					continue
				}
				a.post(func() {
					a.checkAutoLock()
				})
			}
		}
	}()
}

func (a *app) current() *tab {
	if a.active < 0 || a.active >= len(a.tabs) {
		return nil
	}
	return a.tabs[a.active]
}

func (a *app) isDark(systemDark bool) bool {
	switch a.settings.Appearance {
	case appearanceLight:
		return false
	case appearanceDark:
		return true
	}
	return systemDark
}

// isSavedHost 判断主机是否已保存在保险库中。临时快速连接的主机不在保险库里。
func (a *app) isSavedHost(id string) bool {
	_, ok := a.hostByID(id)
	return ok
}

func (a *app) hasTabForHost(hostID string) bool {
	return slices.ContainsFunc(a.tabs, func(t *tab) bool { return t.host.ID == hostID })
}

func (a *app) isHostConnecting(hostID string) bool {
	for id, ch := range a.connectingHost {
		if ch.ID == hostID {
			if _, ok := a.connecting[id]; ok {
				return true
			}
		}
	}
	_, ok := a.connecting[hostID]
	return ok
}

func (a *app) beginConnect(h hosts.Host, ctx context.Context, cancel context.CancelFunc, phase string) string {
	connKey := h.ID
	if _, exists := a.connecting[connKey]; exists || connKey == "" {
		a.nextConnSeq++
		connKey = fmt.Sprintf("%s#%d", h.ID, a.nextConnSeq)
	}
	if a.connecting == nil {
		a.connecting = make(map[string]context.CancelFunc)
	}
	if a.connectingPhase == nil {
		a.connectingPhase = make(map[string]string)
	}
	if a.connectingHost == nil {
		a.connectingHost = make(map[string]hosts.Host)
	}
	a.connecting[connKey] = cancel
	a.connectingHost[connKey] = h
	a.connectingPhase[connKey] = phase
	a.emitConnecting()
	return connKey
}

func (a *app) endConnect(connKey string) {
	delete(a.connecting, connKey)
	delete(a.connectingPhase, connKey)
	delete(a.connectingHost, connKey)
	a.emitConnecting()
}

// activateTab 在点击标签、从主机返回或搜索定位时统一恢复焦点，不重建终端。
func (a *app) activateTab(t *tab) {
	if idx := slices.Index(a.tabs, t); idx >= 0 {
		a.clearUnreadForTab(t)
		if a.active != idx {
			a.setActiveTab(idx)
		}
		if a.mobileMode && a.mobile.tab != nil {
			a.mobile.tab.Set(mobileTabTerminal)
		}
		if t.focus != nil {
			t.focus.termEl.Focus()
		}
		a.saveSessionLayout()
	}
}

// clickHost 处理侧栏主机行的单击：未打开时发起连接，已打开时切换到对应标签；
// 并配合 doubleClickHost，避免首次双击的第一下与第二下重复打开两个标签。
func (a *app) clickHost(h hosts.Host) {
	now := a.now()
	if a.skipNextClickHostID == h.ID && now.Sub(a.skipNextClickAt) < 500*time.Millisecond {
		a.skipNextClickHostID = ""
		return
	}
	a.skipNextClickHostID = ""
	hadTabOrConnecting := a.hasTabForHost(h.ID) || a.isHostConnecting(h.ID)
	a.open(h)
	if !hadTabOrConnecting && a.isHostConnecting(h.ID) {
		a.clickOpenedHostID = h.ID
		a.clickOpenedAt = now
	} else {
		a.clickOpenedHostID = ""
	}
}

// doubleClickHost 处理侧栏主机行的双击：若主机已打开（或正在后续连接），每次双击都新建一个标签。
func (a *app) doubleClickHost(h hosts.Host) {
	now := a.now()
	a.skipNextClickHostID = h.ID
	a.skipNextClickAt = now
	if a.clickOpenedHostID == h.ID && now.Sub(a.clickOpenedAt) < 600*time.Millisecond {
		// 首次双击的第一下点击刚刚发起了首个连接，第二下不重复打开第二个标签。
		a.clickOpenedHostID = ""
		return
	}
	a.clickOpenedHostID = ""
	a.connect(h, nil)
}

// probeDistroAsync 在后台探测目标主机的系统/发行版，并在识别到之后静默更新保险库记录与标签。
func (a *app) probeDistroAsync(h hosts.Host, client *sshconn.Client) {
	if client == nil || h.ID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		res, err := client.ExecContext(ctx, "cat /etc/os-release 2>/dev/null; echo '---SERV-OS---'; uname -s 2>/dev/null", 16<<10)
		if err != nil || len(res.Stdout) == 0 {
			return
		}
		raw := res.Stdout
		osRelease, unameStr, _ := strings.Cut(raw, "---SERV-OS---")
		distro := hosts.DetectDistro(strings.TrimSpace(osRelease), strings.TrimSpace(unameStr))
		if distro == "" {
			return
		}
		a.post(func() {
			cur, ok := a.hostByID(h.ID)
			if !ok || cur.Distro != "" {
				return
			}
			cur.Distro = distro
			_ = a.apply(hostChange(cur))
			for _, tb := range a.tabs {
				if tb.host.ID == cur.ID {
					upd := tb.host
					upd.Distro = distro
					tb.setHost(upd)
				}
			}
		})
	}()
}

// countTunnelsForTab 返回指定标签页上当前正在运行的端口转发数量。
func (a *app) countTunnelsForTab(tabID int) int {
	n := 0
	for _, live := range a.tunnels {
		if live.tabID == tabID {
			n++
		}
	}
	return n
}

// duplicateTab 复制标签页：若为本地终端则新建本地终端，若为远程主机则开启新的连接会话。
func (a *app) duplicateTab(t *tab) {
	if t == nil {
		return
	}
	if t.local {
		a.openLocalTerminalWithProfile(t.localProfile)
		return
	}
	a.connect(t.host, nil)
}

// closeOtherTabs 关闭除了指定标签页之外的所有标签页。
func (a *app) closeOtherTabs(keep *tab) {
	if keep == nil {
		return
	}
	// 倒序关闭其他标签页
	for i := len(a.tabs) - 1; i >= 0; i-- {
		t := a.tabs[i]
		if t != keep {
			a.closeTab(t)
		}
	}
}

// closeTabsToRight 关闭指定标签页右侧的所有标签页。
func (a *app) closeTabsToRight(from *tab) {
	idx := slices.Index(a.tabs, from)
	if idx < 0 || idx >= len(a.tabs)-1 {
		return
	}
	for i := len(a.tabs) - 1; i > idx; i-- {
		a.closeTab(a.tabs[i])
	}
}

// closeAllTabs 关闭所有标签页；若某标签下编辑器存在未保存修改触发放弃确认，则暂停并返回 false。
func (a *app) closeAllTabs() bool {
	snapshot := slices.Clone(a.tabs)
	for i := len(snapshot) - 1; i >= 0; i-- {
		target := snapshot[i]
		before := len(a.tabs)
		a.closeTab(target)
		if len(a.tabs) == before && slices.Contains(a.tabs, target) {
			return false
		}
	}
	return len(a.tabs) == 0
}

func (a *app) closeTab(t *tab) {
	i := slices.Index(a.tabs, t)
	if i < 0 {
		return
	}
	// 这个标签下还开着有未保存修改的文件时，先确认放弃修改，确认后再关标签；
	// 直接关会把编辑器里没保存的内容悄悄丢掉。确认框开着期间不再重复触发。
	if a.editor.open.Peek() && a.editor.tab == t && a.editor.dirty.Peek() {
		if a.editor.askDiscard.Peek() {
			return
		}
		a.editor.askDiscard.Set(true)
		a.editor.closeAfterDiscard = t
		return
	}
	a.closeInspectionPanels(t)
	a.dropTabBroadcast(t)
	a.stopTabMonitor(t)
	a.closeAISessionForTab(t.id)
	a.clearTabDragOut(t.id)
	a.cancelFloatingQueueTimer(t)
	if t.id == a.filesActiveTabID {
		a.filesOpen.Set(false)
		a.lastDrawer.Set("")
		a.filesActiveTabID = 0
	}
	for _, other := range a.tabs {
		if other != t && other.leftPeerTabID != nil && other.leftPeerTabID.Peek() == t.id {
			other.leftPeerTabID.Set(0)
		}
	}
	if len(a.pendingRemoteCopies) > 0 {
		a.pendingRemoteCopies = slices.DeleteFunc(a.pendingRemoteCopies, func(c *pendingRemoteCopy) bool {
			return c.queueTab == t || c.srcTab == t || c.dstTab == t
		})
		a.emitPendingRemoteCopies()
	}
	localParts, remoteParts, peerCleanups := collectPausedCleanups(t)
	hostID := t.host.ID
	lives := a.takeTunnels("", t.id)
	snap := t.prepareClose()
	if snap.client != nil {
		if a.closingClients == nil {
			a.closingClients = map[*sshconn.Client]int{}
		}
		a.closingClients[snap.client]++
	}
	nextTabs := slices.Delete(slices.Clone(a.tabs), i, i+1)
	nextActive := a.active
	if nextActive >= len(nextTabs) {
		nextActive = max(0, len(nextTabs)-1)
	}
	a.setTabs(nextTabs, nextActive)
	a.saveSessionLayout()
	// 主线程已同步取消任务/重连/定时器并快照资源句柄；后台协程仅操作快照，绝不回读 *tab 字段。
	go func() {
		cleanupPausedSnapshots(snap.files, localParts, remoteParts, peerCleanups)
		closeLiveTunnels(lives)
		snap.closeResources(false)
		client := snap.client
		if !a.post(func() {
			if client != nil {
				if a.closingClients != nil {
					if a.closingClients[client] <= 1 {
						delete(a.closingClients, client)
					} else {
						a.closingClients[client]--
					}
				}
				stillShared := a.closingClients[client] > 0 || slices.ContainsFunc(a.tabs, func(other *tab) bool {
					return other != nil && other.client == client
				})
				if !stillShared {
					go client.Close()
				}
			}
			if hostID != "" && a.vaultOpen() {
				a.syncHostForwards(hostID)
			}
		}) {
			// 应用退出中（post==nil）无法回到主线程，直接关闭不再被引用的连接。
			if client != nil {
				_ = client.Close()
			}
		}
	}()
}

// tabCloseSnapshot 在主线程同步摘除并取消标签页的活动资源，供后台协程无竞态关闭。
type tabCloseSnapshot struct {
	terms  []*terminal.Terminal
	logs   []*sessionLog
	recs   []*cast.Recorder
	files  *sshconn.Files
	client *sshconn.Client
	conn   io.Closer
}

func (t *tab) prepareClose() tabCloseSnapshot {
	if t == nil {
		return tabCloseSnapshot{}
	}
	for _, tr := range t.transfers {
		if tr != nil && tr.cancel != nil {
			tr.cancel()
		}
	}
	if t.reconnectTimer != nil {
		t.reconnectTimer.Stop()
		t.reconnectTimer = nil
	}
	if t.reconnectCancel != nil {
		t.reconnectCancel()
		t.reconnectCancel = nil
	}
	t.reconnecting = false
	if t.stop != nil {
		t.stop()
		t.stop = nil
	}
	snap := tabCloseSnapshot{
		files:  t.files,
		client: t.client,
		conn:   t.conn,
	}
	t.files = nil
	t.client = nil
	t.conn = nil
	if t.root != nil {
		t.root.each(func(p *pane) {
			if p == nil {
				return
			}
			if p.log != nil {
				snap.logs = append(snap.logs, p.log)
				p.log = nil
			}
			if rec := p.castRec.Swap(nil); rec != nil {
				snap.recs = append(snap.recs, rec)
			}
			if p.term != nil {
				snap.terms = append(snap.terms, p.term)
			}
		})
	}
	return snap
}

func (s tabCloseSnapshot) closeResources(closeClient bool) {
	for _, lg := range s.logs {
		if lg != nil {
			lg.close()
		}
	}
	for _, rec := range s.recs {
		if rec != nil {
			_ = rec.Close()
		}
	}
	for _, tm := range s.terms {
		if tm != nil {
			tm.Close()
		}
	}
	if s.files != nil {
		s.files.Close()
	}
	if closeClient && s.client != nil {
		s.client.Close()
	}
	if s.conn != nil {
		s.conn.Close()
	}
}

func (t *tab) close() {
	t.closeWithClient(true)
}

func (t *tab) closeWithClient(closeClient bool) {
	t.prepareClose().closeResources(closeClient)
}

// closeAll 在窗口关闭或锁库时取消进行中的连接并断开所有会话。
func (a *app) closeAll() {
	a.closeAllNotify()
}

// closeAllNotify 与 closeAll 相同，但返回在全部终端对象 Close 返回后关闭的通道，
// 供退出收尾阶段先等待终端完成注销，再调用 terminal.WaitClosed 等待子进程退出。
func (a *app) closeAllNotify() <-chan struct{} {
	if a.probeCancel != nil {
		a.probeCancel()
		a.probeCancel = nil
	}
	a.clearSecretClipboardNow()
	a.keyPanel.stopTimers()
	a.clearDragOut()
	for _, t := range a.tabs {
		a.cancelFloatingQueueTimer(t)
	}
	a.stopAllAISessions()
	a.stopAIMCPServer()
	a.filesOpen.Set(false)
	a.filesActiveTabID = 0
	a.lastDrawer.Set("")
	a.saveSessionLayout()
	byTab := map[int][]*liveTunnel{}
	tabIDs := map[int]bool{}
	for _, t := range a.tabs {
		tabIDs[t.id] = true
	}
	var orphans []*liveTunnel
	for _, live := range a.takeTunnels("", 0) {
		if tabIDs[live.tabID] {
			byTab[live.tabID] = append(byTab[live.tabID], live)
		} else {
			orphans = append(orphans, live)
		}
	}
	for _, cancel := range a.connecting {
		cancel()
	}
	var wg, termWG sync.WaitGroup
	if len(orphans) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			closeLiveTunnels(orphans)
		}()
	}
	seenClients := map[*sshconn.Client]bool{}
	var uniqueClients []*sshconn.Client
	for _, t := range a.tabs {
		a.stopTabMonitor(t)
		lives := byTab[t.id]
		localParts, remoteParts, peerCleanups := collectPausedCleanups(t)
		snap := t.prepareClose()
		if snap.client != nil && !seenClients[snap.client] {
			seenClients[snap.client] = true
			uniqueClients = append(uniqueClients, snap.client)
		}
		terms := snap.terms
		snap.terms = nil
		for _, tm := range terms {
			if tm == nil {
				continue
			}
			termWG.Add(1)
			go func(tm *terminal.Terminal) {
				defer termWG.Done()
				tm.Close()
			}(tm)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			cleanupPausedSnapshots(snap.files, localParts, remoteParts, peerCleanups)
			closeLiveTunnels(lives)
			snap.closeResources(false)
		}()
	}
	termsClosed := make(chan struct{})
	go func() {
		termWG.Wait()
		close(termsClosed)
	}()
	a.setTabs(nil, 0)
	a.clearBroadcast()
	a.syncActivityIndicators()
	if len(uniqueClients) > 0 {
		go func() {
			wg.Wait()
			<-termsClosed
			for _, cl := range uniqueClients {
				_ = cl.Close()
			}
		}()
	}
	return termsClosed
}

func (a *app) floatingQueueHideDelay() time.Duration {
	if a.transferHideDelay > 0 {
		return a.transferHideDelay
	}
	return 1800 * time.Millisecond
}

// setFilesOpen 切换标签页的文件抽屉开关，并在收起时仅在仍有活跃传输时交接给右下角浮层。
func (a *app) setFilesOpen(t *tab, open bool) {
	if t == nil {
		a.filesOpen.Set(false)
		return
	}
	t.initSignals()
	t.filesOpen.Set(open)
	if a.current() == t {
		a.filesOpen.Set(open)
	}
	if open {
		t.floatingQueue.Set(false)
		a.cancelFloatingQueueTimer(t)
		a.ensureFiles(t)
		a.ensureLocalList()
		a.followCwd(t)
		return
	}
	if hasActiveTransfer(t) {
		t.floatingQueue.Set(true)
		return
	}
	t.floatingQueue.Set(false)
	a.cancelFloatingQueueTimer(t)
}

// toggleFiles 打开或收起当前标签页的文件抽屉（按标签页隔离）。SFTP 通道到需要时才打开，不用文件的会话不占这份资源。
func (a *app) toggleFiles() {
	a.syncTabDrawers()
	t := a.current()
	if t == nil || t.local || t.client == nil {
		a.filesOpen.Set(false)
		if t != nil {
			t.initSignals()
			t.filesOpen.Set(false)
		}
		return
	}
	t.initSignals()
	open := !t.filesOpen.Peek()
	if open {
		t.lastDrawer = "files"
		a.lastDrawer.Set("files")
	}
	a.setFilesOpen(t, open)
	if !open {
		a.focusWorkspace()
	}
}

// toggleSidebar 切换左侧主机侧栏的展开与收起，并持久化到本机设置。
func (a *app) toggleSidebar() {
	a.setSidebarOpen(!a.sidebarOpen.Peek())
}

func (a *app) setSidebarOpen(open bool) {
	if a.sidebarOpen.Peek() == open {
		return
	}
	if !open {
		a.sidebarResizing.Set(false)
	}
	a.sidebarOpen.Set(open)
	if a.devicePath != "" && a.local.SidebarCollapsed != !open {
		next := a.local
		next.SidebarCollapsed = !open
		_ = a.saveLocal(next)
	}
	if !open {
		a.focusWorkspace()
	}
}

// 只在用户主动收起抽屉时恢复焦点，窄窗自动切换抽屉时不从新抽屉抢走输入。
func (a *app) focusWorkspace() {
	if t := a.current(); t != nil && t.focus != nil && !a.hasModalOpenPeek() {
		t.focus.termEl.Focus()
	}
}

// syncFilesTab 按当前活动标签页隔离 SFTP 文件抽屉的展开状态。
func (a *app) syncFilesTab() {
	curID := a.currentAITabID()
	if curID == a.filesActiveTabID {
		if cur := a.current(); cur != nil && cur.id > 0 {
			cur.initSignals()
			cur.filesOpen.Set(a.filesOpen.Peek())
			cur.lastDrawer = a.lastDrawer.Peek()
		}
		return
	}
	if prev := a.tabByID(a.filesActiveTabID); prev != nil {
		prev.initSignals()
		prev.filesOpen.Set(a.filesOpen.Peek())
		prev.lastDrawer = a.lastDrawer.Peek()
	}
	if cur := a.current(); cur != nil && cur.id > 0 {
		cur.initSignals()
		a.lastDrawer.Set(cur.lastDrawer)
		a.filesOpen.Set(cur.filesOpen.Peek())
	} else {
		a.filesOpen.Set(false)
		a.lastDrawer.Set("")
	}
	a.filesActiveTabID = curID
}

// syncTabDrawers 同步当前活动标签页的 AI 会话与 SFTP 抽屉隔离状态。
func (a *app) syncTabDrawers() {
	a.syncAITab()
	a.syncFilesTab()
}

// wakeUI 在后台传输进度更新时按最小间隔节流唤醒主线程刷新绑定。
func (a *app) wakeUI(lastNano *atomic.Int64, interval time.Duration, onWake ...func()) {
	if a == nil || !a.hasPost() || lastNano == nil {
		return
	}
	now := time.Now().UnixNano()
	prev := lastNano.Load()
	if now-prev >= int64(interval) && lastNano.CompareAndSwap(prev, now) {
		a.post(func() {
			for _, fn := range onWake {
				if fn != nil {
					fn()
				}
			}
		})
	}
}

func (a *app) ensureFiles(t *tab) {
	t.initSignals()
	if t.local || t.client == nil || t.files != nil || t.filesBusy || t.filesError != "" {
		return
	}
	client := t.client
	t.filesBusy = true
	t.emitFilesState()
	go func() {
		files, err := client.OpenFiles()
		home := ""
		if err == nil {
			home, err = files.Home()
			if err != nil {
				files.Close()
				files = nil
			}
		}
		a.post(func() {
			t.filesBusy = false
			waiting := t.filesWaiting
			t.filesWaiting = nil
			if !a.vaultOpen() || !slices.Contains(a.tabs, t) || t.client != client {
				t.emitFilesState()
				if files != nil {
					go files.Close()
				}
				return
			}
			if err != nil {
				reason := transferReason(err)
				t.filesError = locales.AppTransferChannelFailed(reason)
				t.emitFilesState()
				if len(waiting) > 0 {
					a.toast(ui.Toast{Title: locales.AppUploadFailed(), Description: t.filesError, Type: "error"})
				}
				return
			}
			t.files = files
			t.remoteHome = home
			t.emitFilesState()
			if loginUser := strings.TrimSpace(t.host.User); loginUser != "" && home != "" {
				if t.userInfos == nil {
					t.userInfos = map[string]remoteUserInfo{}
				}
				info := t.userInfos[loginUser]
				info.Home = home
				t.userInfos[loginUser] = info
			}
			if !t.filesPinned.Peek() && t.focus != nil && t.focus.term != nil {
				if cwd := t.focus.term.Dir(); cwd != "" && path.IsAbs(cwd) {
					a.followCwd(t)
				} else {
					a.openDir(t, home)
				}
			} else {
				a.openDir(t, home)
			}
			for _, fn := range waiting {
				fn()
			}
		})
	}()
}

// openDir 在后台读取目录，主线程只应用最后一次请求的结果。
func (a *app) openDir(t *tab, dir string) {
	if t.files == nil {
		return
	}
	t.initSignals()
	t.listGen++
	gen := t.listGen
	t.loadingDir = dir
	files := t.files
	go func() {
		entries, err := files.List(dir)
		a.post(func() {
			if gen != t.listGen || !a.vaultOpen() || !slices.Contains(a.tabs, t) || t.files != files {
				return
			}
			t.loadingDir = ""
			if err != nil {
				t.filesFailedDir = dir
				t.filesError = transferReason(err)
				t.emitFilesState()
				return
			}
			if t.dir != "" && dir != t.dir {
				t.filesFilter.Set("")
				t.remoteSelected.Clear()
				t.remoteAnchor = ""
			} else {
				pruneRemoteSelection(t.remoteSelected, entries, &t.remoteAnchor)
			}
			t.dir, t.entries, t.filesError, t.filesFailedDir = dir, entries, "", ""
			t.emitFilesState()
		})
	}()
}

// refreshRemoteDir 在删除、上传、新建、重命名或保存完成后刷新当前目标目录：
// 若此时已有切换到另一目录的请求在途（loadingDir），改刷新 loadingDir 而非旧的 t.dir，
// 避免后台旧操作回流覆盖用户或终端跟随触发的新目录导航。
func (a *app) refreshRemoteDir(t *tab) {
	if t == nil || t.files == nil {
		return
	}
	target := t.loadingDir
	if target == "" {
		target = t.dir
	}
	if target == "" {
		return
	}
	a.openDir(t, target)
}

// followCwd 让文件抽屉跟随终端的工作目录（远端 shell 通过 OSC 7 上报）。
func (a *app) followCwd(t *tab) {
	t.initSignals()
	if t.filesPinned.Peek() || t.files == nil || t.focus == nil || t.focus.term == nil {
		return
	}
	cwd := t.focus.term.Dir()
	if cwd == "" || cwd == t.followed || !path.IsAbs(cwd) {
		return
	}
	t.followed = cwd
	a.openDir(t, cwd)
}

// groups 按主机出现的顺序返回分组（包含新建的空分组）。按 dataRev 缓存。
func computeAllTags(hostList []hosts.Host) []string {
	var tags []string
	seen := make(map[string]struct{})
	for _, h := range hostList {
		for _, tag := range h.Tags {
			if tag != "" {
				if _, ok := seen[tag]; !ok {
					seen[tag] = struct{}{}
					tags = append(tags, tag)
				}
			}
		}
	}
	slices.SortFunc(tags, func(x, y string) int {
		if c := strings.Compare(strings.ToLower(x), strings.ToLower(y)); c != 0 {
			return c
		}
		return strings.Compare(x, y)
	})
	return tags
}

func computeGroups(hostList []hosts.Host, customGroups []string) []string {
	var names []string
	seen := make(map[string]struct{}, len(hostList)+len(customGroups))
	for _, h := range hostList {
		if _, ok := seen[h.Group]; !ok {
			seen[h.Group] = struct{}{}
			names = append(names, h.Group)
		}
	}
	for _, g := range customGroups {
		if g != "" {
			if _, ok := seen[g]; !ok {
				seen[g] = struct{}{}
				names = append(names, g)
			}
		}
	}
	return names
}

// groups 按主机出现的顺序返回分组（包含新建的空分组），由 groupsMemo 按依赖自动维护。
func (a *app) groups() []string {
	return a.groupsMemo.Get()
}

// groupCollapsed 报告这个分组在本机侧栏里是否折叠。正在过滤时不折叠，否则匹配的主机会被藏起来。
func (a *app) groupCollapsed(name string) bool {
	return strings.TrimSpace(a.hostFilter.Get()) == "" && a.activeTag.Get() == "" && a.collapsedGroups.Has(name)
}

// toggleGroup 折叠或展开一个分组，并把结果写入本机设置。
func (a *app) toggleGroup(name string) {
	next := a.local
	if slices.Contains(a.local.CollapsedGroups, name) {
		next.CollapsedGroups = slices.DeleteFunc(slices.Clone(a.local.CollapsedGroups), func(g string) bool { return g == name })
	} else {
		next.CollapsedGroups = append(slices.Clone(a.local.CollapsedGroups), name)
	}
	if err := a.saveLocal(next); err != nil {
		a.notice.Set(locales.AppSaveGroupFoldFailed(err.Error()))
	}
}

// 空格分隔的条件可以命中不同字段，#标签要求完整匹配，避免同时命中 prod 和 preprod。
func matchesHostTerms(h hosts.Host, terms []string) bool {
	if len(terms) == 0 {
		return true
	}
	fields := strings.ToLower(h.Name + " " + h.Target() + " " + h.Group + " " + strings.Join(h.Tags, " "))
	for _, term := range terms {
		if tag, ok := strings.CutPrefix(term, "#"); ok && tag != "" {
			if !slices.ContainsFunc(h.Tags, func(t string) bool { return strings.EqualFold(t, tag) }) {
				return false
			}
		} else if !strings.Contains(fields, term) {
			return false
		}
	}
	return true
}

func computeFilteredHosts(hostList []hosts.Host, filter, activeTag string) map[string][]hosts.Host {
	return computeFilteredHostsWithIdentities(hostList, nil, filter, activeTag)
}

func computeFilteredHostsWithIdentities(hostList []hosts.Host, identities []hosts.Identity, filter, activeTag string) map[string][]hosts.Host {
	var idMap map[string]hosts.Identity
	if len(identities) > 0 {
		idMap = make(map[string]hosts.Identity, len(identities))
		for _, ident := range identities {
			idMap[ident.ID] = ident
		}
	}
	grouped := make(map[string][]hosts.Host)
	terms := strings.Fields(strings.ToLower(filter))
	for _, h := range hostList {
		eff := h
		if h.IdentityID != "" {
			if ident, ok := idMap[h.IdentityID]; ok {
				eff = hosts.ApplyIdentity(h, ident)
			}
		}
		if !matchesHostTerms(eff, terms) {
			continue
		}
		if activeTag != "" && !slices.Contains(h.Tags, activeTag) {
			continue
		}
		grouped[h.Group] = append(grouped[h.Group], h)
	}
	for g, list := range grouped {
		sortHosts(list)
		grouped[g] = list
	}
	return grouped
}

// hostsInGroup 返回这个分组里通过过滤的主机（由 filteredHostsMemo 自动按依赖重算）。
// 优先按 SortOrder 升序；未排序（0）排在后面；相同权重按名称不区分大小写排序。
func (a *app) hostsInGroup(group string) []hosts.Host {
	return a.filteredHostsMemo.Get()[group]
}

func (t *tab) title() string { return t.host.Name }

// shortPath 把远程路径缩短到适合状态栏显示的长度（始终使用 POSIX 正斜杠）。
func shortPath(p string) string {
	const limit = 3
	norm := strings.ReplaceAll(p, "\\", "/")
	parts := strings.Split(strings.Trim(norm, "/"), "/")
	if len(parts) <= limit {
		return p
	}
	return "…/" + path.Join(parts[len(parts)-limit:]...)
}

func formatLatency(d time.Duration) string {
	if d < time.Millisecond {
		return "<1 ms"
	}
	return fmt.Sprintf("%d ms", d.Milliseconds())
}

func formatSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value, suffix := float64(n), "KMGTPE"
	i := -1
	for value >= unit && i < len(suffix)-1 {
		value /= unit
		i++
	}
	return fmt.Sprintf("%.1f %cB", value, suffix[i])
}

// toast 立即通过窗口 Context 显示提示；视图尚未挂载时先暂存，首帧挂载时一次性发出。
func (a *app) toast(t ui.Toast) {
	if a.uiCtx != nil {
		a.uiCtx.AddToast(t)
		return
	}
	if c := ui.Current(); c != nil {
		c.AddToast(t)
		return
	}
	a.pendingToasts = append(a.pendingToasts, t)
}

func (a *app) shouldAutoMonitor(hostID string) bool {
	if hostID != "" && a.local.HostMonitor != nil {
		if v, ok := a.local.HostMonitor[hostID]; ok {
			return v
		}
	}
	return !a.local.DisableDefaultMonitor
}

func friendlyTelnetError(err error) string {
	switch {
	case errors.Is(err, telnet.ErrRefused):
		return locales.AppTelnetRefused()
	case errors.Is(err, telnet.ErrTimeout):
		return locales.AppTelnetTimeout()
	case errors.Is(err, telnet.ErrUnreachable):
		return locales.AppTelnetUnreachable()
	default:
		return locales.AppTelnetFailed()
	}
}

func friendlySerialError(err error, dev string) string {
	switch {
	case errors.Is(err, serial.ErrPermission):
		return locales.AppSerialPermission(dev)
	case errors.Is(err, serial.ErrNotFound):
		return locales.AppSerialNotFound(dev)
	case errors.Is(err, serial.ErrBusy):
		return locales.AppSerialBusy(dev)
	case errors.Is(err, serial.ErrUnsupportedBaudRate):
		return locales.AppSerialUnsupportedBaud()
	default:
		return locales.AppSerialOpenFailed(dev)
	}
}

func friendlyTerminalError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	s := strings.TrimPrefix(msg, "terminal: ")
	s = strings.TrimPrefix(s, "ffi: ")
	if before, _, ok := strings.Cut(s, " is missing from the app"); ok && strings.TrimSpace(before) != "" {
		return locales.AppTerminalMissingLibrary(strings.TrimSpace(before))
	}
	return msg
}

func (a *app) isProbingHosts() bool {
	_ = a.healthRev.Get()
	for _, h := range a.health {
		if h.state == probeChecking {
			return true
		}
	}
	return false
}

// friendlySSHConnectReason 返回去掉“连接失败：”前缀后的排查原因，供其他错误提示直接拼接。
func friendlySSHConnectReason(err error) string {
	if err == nil {
		return ""
	}
	raw := err.Error()
	low := strings.ToLower(raw)

	var dnsErr *net.DNSError
	switch {
	case errors.Is(err, sshconn.ErrInvalidCertificate):
		return locales.AppSSHReasonCert()
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), strings.Contains(low, "handshake failed: eof"), strings.HasSuffix(low, ": eof"):
		return locales.AppSSHReasonEOF()
	case errors.Is(err, syscall.ECONNREFUSED), strings.Contains(low, "connection refused"):
		return locales.AppSSHReasonRefused()
	case errors.Is(err, context.DeadlineExceeded), strings.Contains(low, "i/o timeout"), strings.Contains(low, "timed out"):
		return locales.AppSSHReasonTimeout()
	case errors.As(err, &dnsErr), strings.Contains(low, "no such host"):
		return locales.AppSSHReasonDNS()
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH), strings.Contains(low, "no route to host"), strings.Contains(low, "network is unreachable"):
		return locales.AppSSHReasonUnreachable()
	case errors.Is(err, syscall.ECONNRESET), strings.Contains(low, "connection reset by peer"):
		return locales.AppSSHReasonReset()
	case strings.Contains(low, "proxy"), strings.Contains(low, "socks"):
		return locales.AppSSHReasonProxy()
	case strings.Contains(low, "handshake failed"), strings.Contains(low, "unable to authenticate"), strings.Contains(low, "ssh:"):
		return locales.AppSSHReasonHandshake()
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return locales.AppSSHReasonTimeout()
	}
	return raw
}

// friendlySSHConnectError 将底层 SSH/TCP/DNS/代理握手错误转换为清晰的本地化提示与排查建议，
// 避免直接暴露 "handshake failed: EOF" 等底层英文细节。
func friendlySSHConnectError(hostName string, err error) string {
	if err == nil {
		return ""
	}
	reason := friendlySSHConnectReason(err)
	if target := strings.TrimSpace(hostName); target != "" {
		return locales.AppConnectFailedHostWithReason(target, reason)
	}
	return locales.AppConnectFailedWithReason(reason)
}
