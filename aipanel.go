package main

import (
	"cmp"
	"context"
	"fmt"
	"github.com/egoist/mygo/ui"
	"io/fs"
	"math"
	"serval/core/ai"
	"serval/core/vault"
	"serval/locales"
	"slices"
	"strings"
	"time"
)

type aiToolStatus uint8

const (
	toolRunning aiToolStatus = iota
	toolWaitingApproval
	toolDone
	toolError
	toolDenied
	toolUnknown
	toolSoftGuarded
)

type aiFileRollback struct {
	Path       string
	Existed    bool
	Before     string
	IsLocal    bool
	TabID      int
	Mode       fs.FileMode
	RolledBack bool
}

type aiToolRecord struct {
	ID            string
	Name          string
	Summary       string
	Args          string
	Output        string
	Status        aiToolStatus
	Expanded      bool
	RedactedCount int
	DecisionTag   string // "", "readonly", "session", "grant", "user", "soft_guard", "timeout", "blocked"
	StepNum       int
	PaneLabel     string
	Rollback      *aiFileRollback
	StartedAt     time.Time

	expandedSig *ui.Signal[bool]
	revSig      *ui.Signal[int]
}

func (r *aiToolRecord) init() {
	if r == nil {
		return
	}
	if r.expandedSig == nil {
		r.expandedSig = ui.NewSignal(r.Expanded)
	}
	if r.revSig == nil {
		r.revSig = ui.NewSignal(0)
	}
}

func (r *aiToolRecord) syncUI() {
	if r == nil {
		return
	}
	r.init()
	r.expandedSig.Set(r.Expanded)
	r.revSig.Update(func(n int) int { return n + 1 })
}

type aiStepRecord struct {
	Step            int
	Thinking        string
	ThinkingSeconds int
	ThinkExpanded   bool
	Content         string
	Tools           []*aiToolRecord

	thinkExpandedSig *ui.Signal[bool]
	contentSig       *ui.Signal[string]
	doneSig          *ui.Signal[bool]
	thinkRevSig      *ui.Signal[int]
	toolsRevSig      *ui.Signal[int]
}

func (s *aiStepRecord) init(done bool) {
	if s == nil {
		return
	}
	if s.thinkExpandedSig == nil {
		s.thinkExpandedSig = ui.NewSignal(s.ThinkExpanded)
	}
	if s.contentSig == nil {
		s.contentSig = ui.NewSignal(s.Content)
	}
	if s.doneSig == nil {
		s.doneSig = ui.NewSignal(done)
	}
	if s.thinkRevSig == nil {
		s.thinkRevSig = ui.NewSignal(0)
	}
	if s.toolsRevSig == nil {
		s.toolsRevSig = ui.NewSignal(0)
	}
	for _, tl := range s.Tools {
		tl.init()
	}
}

func (s *aiStepRecord) syncContent(done bool) {
	if s == nil {
		return
	}
	s.init(done)
	s.contentSig.Set(s.Content)
	s.doneSig.Set(done)
}

func (s *aiStepRecord) syncThinking() {
	if s == nil {
		return
	}
	s.init(false)
	s.thinkExpandedSig.Set(s.ThinkExpanded)
	s.thinkRevSig.Update(func(n int) int { return n + 1 })
}

func (s *aiStepRecord) syncTools() {
	if s == nil {
		return
	}
	s.init(false)
	for _, tl := range s.Tools {
		tl.init()
	}
	s.toolsRevSig.Update(func(n int) int { return n + 1 })
}

type aiTurn struct {
	query             string
	prompt            string
	attachedIDs       []string
	extraErr          string
	contextTags       []string
	steps             []*aiStepRecord
	usage             ai.Usage
	running           bool
	startedAt         time.Time
	modelName         string
	err               string
	historyStart      int
	reachedMax        bool
	compactedNotice   string
	retryNotice       string
	hadMutatingTool   bool
	hasUnknownOutcome bool

	// 兼容字段：从最终回答同步提取的主解释与可执行命令块
	explanation string
	commands    []string

	statusRevSig *ui.Signal[int]
	stepsRevSig  *ui.Signal[int]
}

func (t *aiTurn) init() {
	if t == nil {
		return
	}
	if t.statusRevSig == nil {
		t.statusRevSig = ui.NewSignal(0)
	}
	if t.stepsRevSig == nil {
		t.stepsRevSig = ui.NewSignal(0)
	}
	for _, s := range t.steps {
		s.init(!t.running)
	}
}

func (t *aiTurn) syncStatus() {
	if t == nil {
		return
	}
	t.init()
	t.statusRevSig.Update(func(n int) int { return n + 1 })
}

func (t *aiTurn) syncSteps() {
	if t == nil {
		return
	}
	t.init()
	t.stepsRevSig.Update(func(n int) int { return n + 1 })
}

type aiApprovalKind uint8

const (
	approvalExec aiApprovalKind = iota
	approvalFileWrite
	approvalInsert
)

type aiApprovalDecision struct {
	approved     bool
	editedCmd    string
	allowSession bool
	allowHost    bool
	timedOut     bool
	feedback     string
}

type aiApproval struct {
	seq             uint64
	tool            *aiToolRecord
	kind            aiApprovalKind
	command         string
	reason          string
	target          string
	cwd             string
	hostScope       string
	hostLabel       string
	diff            string
	filePath        string
	baseProg        string
	timeoutSec      int
	deadline        time.Time
	isMCP           bool
	editing         bool
	dangerous       bool
	production      bool
	riskReasons     []string
	suspiciousChars bool
	showDenyInput   bool
	denyFeedback    string
	answer          chan aiApprovalDecision
	scroll          *ui.ScrollState

	commandSig       *ui.Signal[string]
	editingSig       *ui.Signal[bool]
	showDenyInputSig *ui.Signal[bool]
	denyFeedbackSig  *ui.Signal[string]
}

func (ap *aiApproval) init() {
	if ap == nil {
		return
	}
	if ap.scroll == nil {
		ap.scroll = ui.NewScrollState()
	}
	if ap.commandSig == nil {
		ap.commandSig = ui.NewSignal(ap.command)
	}
	if ap.editingSig == nil {
		ap.editingSig = ui.NewSignal(ap.editing)
	}
	if ap.showDenyInputSig == nil {
		ap.showDenyInputSig = ui.NewSignal(ap.showDenyInput)
	}
	if ap.denyFeedbackSig == nil {
		ap.denyFeedbackSig = ui.NewSignal(ap.denyFeedback)
	}
}

func (ap *aiApproval) commandText() string {
	if ap == nil {
		return ""
	}
	if ap.commandSig != nil {
		return ap.commandSig.Peek()
	}
	return ap.command
}

func (ap *aiApproval) denyText() string {
	if ap == nil {
		return ""
	}
	if ap.denyFeedbackSig != nil {
		return ap.denyFeedbackSig.Peek()
	}
	return ap.denyFeedback
}

type aiPlanStatus string

const (
	planPending    aiPlanStatus = "pending"
	planInProgress aiPlanStatus = "in_progress"
	planCompleted  aiPlanStatus = "completed"
	planFailed     aiPlanStatus = "failed"
)

type aiPlanStep struct {
	Title  string       `json:"title"`
	Status aiPlanStatus `json:"status"`
	Note   string       `json:"note,omitempty"`
}

// aiConversation 表示某个终端标签页内的一条独立历史/当前 AI 对话会话。
type aiConversation struct {
	ID                  string
	Title               string
	Pinned              bool
	CreatedAt           time.Time
	UpdatedAt           time.Time
	Turns               []aiTurn
	ChatHistory         []ai.Message
	Plan                []aiPlanStep
	PlanExpanded        bool
	PlanMode            bool
	PlanAwaitingReview  bool
	PlanApproved        bool
	PlanApprovedAt      time.Time
	Explanation         string
	Command             string
	Commands            []string
	Loading             bool
	Cancel              context.CancelFunc
	ReqSeq              uint64
	Err                 string
	ContextError        string
	Attached            []string
	QueuedPrompts       []string
	InputHistory        []string
	PendingApproval     *aiApproval
	PendingApprovals    []*aiApproval
	OutputStore         *ai.ToolOutputStore
	Redactor            *ai.RedactSession
	SessionAllowedProgs map[string]bool
	ProviderID          string
	Takeover            bool
	ScrollY             float32
}

type aiSavedTool struct {
	ID      string `json:"id,omitempty"`
	Name    string `json:"name,omitempty"`
	Summary string `json:"summary,omitempty"`
	Args    string `json:"args,omitempty"`
	Output  string `json:"output,omitempty"`
	Status  uint8  `json:"status,omitempty"`
}

type aiSavedStep struct {
	Step            int           `json:"step"`
	Thinking        string        `json:"thinking,omitempty"`
	ThinkingSeconds int           `json:"thinkingSeconds,omitempty"`
	Content         string        `json:"content,omitempty"`
	Tools           []aiSavedTool `json:"tools,omitempty"`
}

type aiSavedTurn struct {
	Query       string        `json:"query,omitempty"`
	Prompt      string        `json:"prompt,omitempty"`
	AttachedIDs []string      `json:"attachedIds,omitempty"`
	ExtraErr    string        `json:"extraErr,omitempty"`
	ContextTags []string      `json:"contextTags,omitempty"`
	Steps       []aiSavedStep `json:"steps,omitempty"`
	Usage       ai.Usage      `json:"usage,omitempty"`
	Err         string        `json:"err,omitempty"`
	Explanation string        `json:"explanation,omitempty"`
	Commands    []string      `json:"commands,omitempty"`
}

// aiChatRecord 是持久化到加密保险库中的 AI 历史会话记录。
type aiChatRecord struct {
	ID          string        `json:"id"`
	Scope       string        `json:"scope"`
	Title       string        `json:"title"`
	Pinned      bool          `json:"pinned,omitempty"`
	CreatedAt   time.Time     `json:"createdAt"`
	UpdatedAt   time.Time     `json:"updatedAt"`
	Turns       []aiSavedTurn `json:"turns,omitempty"`
	ChatHistory []ai.Message  `json:"chatHistory,omitempty"`
	Plan        []aiPlanStep  `json:"plan,omitempty"`
	Explanation string        `json:"explanation,omitempty"`
	Command     string        `json:"command,omitempty"`
	Commands    []string      `json:"commands,omitempty"`
}

// aiPanel 是右侧停靠的 AI Agent 侧栏状态（每个标签页各自拥有独立的一份）。
type aiPanel struct {
	open         *ui.Signal[bool]
	query        *ui.Signal[string]
	loading      bool
	loadingSig   *ui.Signal[bool]
	cancel       context.CancelFunc
	reqSeq       uint64
	mode         *ui.Signal[aiPermissionMode]
	explanation  string
	command      string
	commands     []string
	turns        []aiTurn
	chatHistory  []ai.Message
	err          string
	contextError string
	targetOS     string

	// 会话管理：每个终端可保存多条历史对话并自由新开或切换
	convID        string
	convTitle     string
	convPinned    bool
	convCreated   time.Time
	convs         []*aiConversation
	showHistory   *ui.Signal[bool]
	historySearch *ui.Signal[string]
	convSeq       int

	// @ 上下文引用、/ 快捷命令、队列与输入历史
	attachedContexts   []string // "terminal", "host", "sftp", "clipboard", "snippets", "monitor"
	queuedPrompts      []string
	inputHistory       []string
	inputHistIdx       int
	showMentions       *ui.Signal[bool]
	showSlash          *ui.Signal[bool]
	popupIdx           *ui.Signal[int]
	providerID         string
	takeover           *ui.Signal[bool]
	contextSource      string
	showSendPreview    *ui.Signal[bool]
	prevConvSummary    string
	providerSwitchFrom string

	// 历史会话行内重命名状态
	renamingConvID  *ui.Signal[string]
	renameConvDraft *ui.Signal[string]

	// 等待人工审批的工具执行请求（FIFO 队列；pendingApproval 始终指向队首以兼容现有代码）
	pendingApproval  *aiApproval
	pendingApprovals []*aiApproval

	// 结构化执行计划（Plan / Todo）与 Plan Review 审核状态
	plan               []aiPlanStep
	planExpanded       *ui.Signal[bool]
	planMode           *ui.Signal[bool]
	planAwaitingReview bool
	planApproved       bool
	planApprovedAt     time.Time
	redactor           *ai.RedactSession

	// 工具组折叠、完整输出弹窗、Diff 放大弹窗、审计日志与回滚确认
	expandedToolGroups map[string]bool
	fullOutputOpen     *ui.Signal[bool]
	fullOutputTitle    *ui.Signal[string]
	fullOutputText     *ui.Signal[string]
	fullOutputScroll   *ui.ScrollState
	diffModalOpen      *ui.Signal[bool]
	diffModalTitle     *ui.Signal[string]
	diffModalText      *ui.Signal[string]
	diffModalScroll    *ui.ScrollState
	rollbackTool       *aiToolRecord
	rollbackOpen       *ui.Signal[bool]
	auditOpen          *ui.Signal[bool]
	auditFilter        *ui.Signal[string]
	auditRev           *ui.Signal[int]
	auditScroll        *ui.ScrollState
	attachedImages     []ai.ImageAttachment

	// 滚动状态
	scroll       *ui.ScrollState
	savedScrollY float32

	// confirmDanger 用于代码块点击“填入终端”触发高危命令时的二次确认框
	confirmDanger *ui.Signal[bool]
	pendingCmd    string
	pendingCmdSig *ui.Signal[string]

	// 细粒度视图刷新信号
	streamRev   *ui.Signal[int]
	headerRev   *ui.Signal[int]
	planRev     *ui.Signal[int]
	historyRev  *ui.Signal[int]
	approvalRev *ui.Signal[int]
	composerRev *ui.Signal[int]
	clockTick   *ui.Signal[int]
}

func (s *aiPanel) init() {
	if s == nil {
		return
	}
	if s.open == nil {
		s.open = ui.NewSignal(false)
	}
	if s.query == nil {
		s.query = ui.NewSignal("")
	}
	if s.loadingSig == nil {
		s.loadingSig = ui.NewSignal(s.loading)
	}
	if s.mode == nil {
		s.mode = ui.NewSignal(aiModeConfirm)
	}
	if s.showHistory == nil {
		s.showHistory = ui.NewSignal(false)
	}
	if s.historySearch == nil {
		s.historySearch = ui.NewSignal("")
	}
	if s.showMentions == nil {
		s.showMentions = ui.NewSignal(false)
	}
	if s.showSlash == nil {
		s.showSlash = ui.NewSignal(false)
	}
	if s.popupIdx == nil {
		s.popupIdx = ui.NewSignal(0)
	}
	if s.takeover == nil {
		s.takeover = ui.NewSignal(false)
	}
	if s.showSendPreview == nil {
		s.showSendPreview = ui.NewSignal(false)
	}
	if s.renamingConvID == nil {
		s.renamingConvID = ui.NewSignal("")
	}
	if s.renameConvDraft == nil {
		s.renameConvDraft = ui.NewSignal("")
	}
	if s.planExpanded == nil {
		s.planExpanded = ui.NewSignal(false)
	}
	if s.planMode == nil {
		s.planMode = ui.NewSignal(false)
	}
	if s.fullOutputOpen == nil {
		s.fullOutputOpen = ui.NewSignal(false)
	}
	if s.fullOutputTitle == nil {
		s.fullOutputTitle = ui.NewSignal("")
	}
	if s.fullOutputText == nil {
		s.fullOutputText = ui.NewSignal("")
	}
	if s.fullOutputScroll == nil {
		s.fullOutputScroll = ui.NewScrollState()
	}
	if s.diffModalOpen == nil {
		s.diffModalOpen = ui.NewSignal(false)
	}
	if s.diffModalTitle == nil {
		s.diffModalTitle = ui.NewSignal("")
	}
	if s.diffModalText == nil {
		s.diffModalText = ui.NewSignal("")
	}
	if s.diffModalScroll == nil {
		s.diffModalScroll = ui.NewScrollState()
	}
	if s.rollbackOpen == nil {
		s.rollbackOpen = ui.NewSignal(false)
	}
	if s.auditOpen == nil {
		s.auditOpen = ui.NewSignal(false)
	}
	if s.auditFilter == nil {
		s.auditFilter = ui.NewSignal("all")
	}
	if s.auditRev == nil {
		s.auditRev = ui.NewSignal(0)
	}
	if s.auditScroll == nil {
		s.auditScroll = ui.NewScrollState()
	}
	if s.scroll == nil {
		s.scroll = ui.NewScrollState()
	}
	if s.confirmDanger == nil {
		s.confirmDanger = ui.NewSignal(false)
	}
	if s.pendingCmdSig == nil {
		s.pendingCmdSig = ui.NewSignal(s.pendingCmd)
	}
	if s.streamRev == nil {
		s.streamRev = ui.NewSignal(0)
	}
	if s.headerRev == nil {
		s.headerRev = ui.NewSignal(0)
	}
	if s.planRev == nil {
		s.planRev = ui.NewSignal(0)
	}
	if s.historyRev == nil {
		s.historyRev = ui.NewSignal(0)
	}
	if s.approvalRev == nil {
		s.approvalRev = ui.NewSignal(0)
	}
	if s.composerRev == nil {
		s.composerRev = ui.NewSignal(0)
	}
	if s.clockTick == nil {
		s.clockTick = ui.NewSignal(0)
	}
}

func (s *aiPanel) touchHeader() {
	if s != nil {
		s.init()
		s.headerRev.Update(func(n int) int { return n + 1 })
	}
}

func (s *aiPanel) touchStream() {
	if s != nil {
		s.init()
		s.streamRev.Update(func(n int) int { return n + 1 })
	}
}

func (s *aiPanel) touchHistory() {
	if s != nil {
		s.init()
		s.historyRev.Update(func(n int) int { return n + 1 })
	}
}

func (s *aiPanel) touchPlan() {
	if s != nil {
		s.init()
		s.planRev.Update(func(n int) int { return n + 1 })
	}
}

func (s *aiPanel) touchApproval() {
	if s != nil {
		s.init()
		s.approvalRev.Update(func(n int) int { return n + 1 })
	}
}

func (s *aiPanel) touchComposer() {
	if s != nil {
		s.init()
		s.composerRev.Update(func(n int) int { return n + 1 })
	}
}

func (s *aiPanel) touch() {
	if s == nil {
		return
	}
	s.touchHeader()
	s.touchStream()
	s.touchHistory()
	s.touchPlan()
	s.touchApproval()
	s.touchComposer()
}

func (s *aiPanel) setLoading(v bool) {
	if s == nil {
		return
	}
	s.init()
	changed := s.loading != v || s.loadingSig.Peek() != v
	s.loading = v
	s.loadingSig.Set(v)
	if changed {
		s.touchHeader()
		if s.showHistory.Peek() {
			s.touchHistory()
		}
	}
}

func (s *aiPanel) syncLastTurnStatus() {
	if s == nil || len(s.turns) == 0 {
		return
	}
	s.turns[len(s.turns)-1].syncStatus()
}

func (c *aiConversation) enqueueApproval(ap *aiApproval) {
	if c == nil || ap == nil {
		return
	}
	ap.init()
	if !slices.Contains(c.PendingApprovals, ap) {
		c.PendingApprovals = append(c.PendingApprovals, ap)
	}
	c.PendingApproval = c.PendingApprovals[0]
}

func (c *aiConversation) removeApproval(ap *aiApproval) bool {
	if c == nil || ap == nil {
		return false
	}
	idx := slices.Index(c.PendingApprovals, ap)
	if idx < 0 {
		if c.PendingApproval == ap {
			c.PendingApproval = nil
			return true
		}
		return false
	}
	c.PendingApprovals = slices.Delete(c.PendingApprovals, idx, idx+1)
	if len(c.PendingApprovals) > 0 {
		c.PendingApproval = c.PendingApprovals[0]
	} else {
		c.PendingApproval = nil
	}
	return true
}

func (c *aiConversation) drainApprovals(dec aiApprovalDecision) {
	if c == nil {
		return
	}
	queue := c.PendingApprovals
	if len(queue) == 0 && c.PendingApproval != nil {
		queue = []*aiApproval{c.PendingApproval}
	}
	c.PendingApprovals = nil
	c.PendingApproval = nil
	for _, ap := range queue {
		if ap == nil {
			continue
		}
		if ap.tool != nil && ap.tool.Status == toolWaitingApproval {
			ap.tool.Status = toolDenied
			ap.tool.syncUI()
		}
		select {
		case ap.answer <- dec:
		default:
		}
	}
}

func (s *aiPanel) setPendingApproval(ap *aiApproval) {
	if s == nil {
		return
	}
	s.init()
	if ap == nil {
		changed := s.pendingApproval != nil || len(s.pendingApprovals) > 0
		s.pendingApprovals = nil
		s.pendingApproval = nil
		if changed {
			s.syncLastTurnStatus()
			s.touchApproval()
			s.touchHeader()
		}
		return
	}
	ap.init()
	if len(s.pendingApprovals) == 1 && s.pendingApprovals[0] == ap && s.pendingApproval == ap {
		return
	}
	s.pendingApprovals = []*aiApproval{ap}
	s.pendingApproval = ap
	s.syncLastTurnStatus()
	s.touchApproval()
	s.touchHeader()
}

func (s *aiPanel) enqueueApproval(ap *aiApproval) {
	if s == nil || ap == nil {
		return
	}
	s.init()
	ap.init()
	if !slices.Contains(s.pendingApprovals, ap) {
		s.pendingApprovals = append(s.pendingApprovals, ap)
	}
	s.pendingApproval = s.pendingApprovals[0]
	s.syncLastTurnStatus()
	s.touchApproval()
	s.touchHeader()
}

func (s *aiPanel) removeApproval(ap *aiApproval) bool {
	if s == nil || ap == nil {
		return false
	}
	s.init()
	idx := slices.Index(s.pendingApprovals, ap)
	if idx < 0 {
		if s.pendingApproval == ap {
			s.pendingApproval = nil
			s.syncLastTurnStatus()
			s.touchApproval()
			s.touchHeader()
			return true
		}
		return false
	}
	s.pendingApprovals = slices.Delete(s.pendingApprovals, idx, idx+1)
	if len(s.pendingApprovals) > 0 {
		s.pendingApproval = s.pendingApprovals[0]
	} else {
		s.pendingApproval = nil
	}
	s.syncLastTurnStatus()
	s.touchApproval()
	s.touchHeader()
	return true
}

func (s *aiPanel) drainApprovals(dec aiApprovalDecision) {
	if s == nil {
		return
	}
	s.init()
	queue := s.pendingApprovals
	if len(queue) == 0 && s.pendingApproval != nil {
		queue = []*aiApproval{s.pendingApproval}
	}
	s.pendingApprovals = nil
	s.pendingApproval = nil
	for _, ap := range queue {
		if ap == nil {
			continue
		}
		if ap.tool != nil && ap.tool.Status == toolWaitingApproval {
			ap.tool.Status = toolDenied
			ap.tool.syncUI()
		}
		select {
		case ap.answer <- dec:
		default:
		}
	}
	s.syncLastTurnStatus()
	s.touchApproval()
	s.touchHeader()
}

const aiPlanApprovalTTL = 30 * time.Minute

func seedRedactorFromConversation(rs *ai.RedactSession, c *aiConversation) {
	if rs == nil || c == nil {
		return
	}
	var texts []string
	for _, m := range c.ChatHistory {
		texts = append(texts, m.Content, m.ReasoningContent)
		for _, tc := range m.ToolCalls {
			texts = append(texts, tc.Function.Arguments)
		}
	}
	for _, t := range c.Turns {
		texts = append(texts, t.query, t.prompt, t.explanation)
		texts = append(texts, t.commands...)
		for _, st := range t.steps {
			if st == nil {
				continue
			}
			texts = append(texts, st.Content, st.Thinking)
			for _, tr := range st.Tools {
				if tr == nil {
					continue
				}
				texts = append(texts, tr.Summary, tr.Args, tr.Output)
			}
		}
	}
	rs.ReserveFromText(texts...)
}

func (s *aiPanel) syncApprovalsFromConv(c *aiConversation) {
	if s == nil || c == nil {
		return
	}
	s.init()
	var queue []*aiApproval
	if len(c.PendingApprovals) > 0 {
		queue = slices.Clone(c.PendingApprovals)
	} else if c.PendingApproval != nil {
		queue = []*aiApproval{c.PendingApproval}
	}
	// 保留直接挂在面板上的外部 MCP 待批卡，防止内置 Agent 流式输出同步将其覆写吞掉。
	for _, ap := range s.pendingApprovals {
		if ap != nil && ap.isMCP && !slices.Contains(queue, ap) {
			queue = append(queue, ap)
		}
	}
	if s.pendingApproval != nil && s.pendingApproval.isMCP && !slices.Contains(queue, s.pendingApproval) {
		queue = append(queue, s.pendingApproval)
	}
	if len(queue) == 0 && len(s.pendingApprovals) == 0 && s.pendingApproval == nil {
		return
	}
	same := len(queue) == len(s.pendingApprovals)
	if same {
		for i := range queue {
			if queue[i] != s.pendingApprovals[i] {
				same = false
				break
			}
		}
	}
	if same && (len(queue) == 0 || s.pendingApproval == queue[0]) {
		return
	}
	s.pendingApprovals = queue
	if len(queue) > 0 {
		s.pendingApproval = queue[0]
	} else {
		s.pendingApproval = nil
	}
	s.syncLastTurnStatus()
	s.touchApproval()
	s.touchHeader()
}

func (s *aiPanel) scrollToBottom() {
	if s == nil {
		return
	}
	s.init()
	s.scroll.ScrollTo(0, math.MaxFloat32)
}

func snapshotAIPanel(src *aiPanel) *aiPanel {
	if src == nil {
		return nil
	}
	src.init()
	cp := &aiPanel{
		loading:            src.loading,
		cancel:             src.cancel,
		reqSeq:             src.reqSeq,
		explanation:        src.explanation,
		command:            src.command,
		commands:           src.commands,
		turns:              src.turns,
		chatHistory:        src.chatHistory,
		err:                src.err,
		contextError:       src.contextError,
		targetOS:           src.targetOS,
		convID:             src.convID,
		convTitle:          src.convTitle,
		convPinned:         src.convPinned,
		convCreated:        src.convCreated,
		convs:              src.convs,
		convSeq:            src.convSeq,
		attachedContexts:   src.attachedContexts,
		queuedPrompts:      src.queuedPrompts,
		inputHistory:       src.inputHistory,
		inputHistIdx:       src.inputHistIdx,
		providerID:         src.providerID,
		contextSource:      src.contextSource,
		prevConvSummary:    src.prevConvSummary,
		providerSwitchFrom: src.providerSwitchFrom,
		pendingApproval:    src.pendingApproval,
		pendingApprovals:   slices.Clone(src.pendingApprovals),
		plan:               src.plan,
		planAwaitingReview: src.planAwaitingReview,
		planApproved:       src.planApproved,
		planApprovedAt:     src.planApprovedAt,
		redactor:           src.redactor,
		expandedToolGroups: src.expandedToolGroups,
		rollbackTool:       src.rollbackTool,
		attachedImages:     src.attachedImages,
		savedScrollY:       src.scroll.Y(),
		pendingCmd:         src.pendingCmd,
	}
	cp.init()
	cp.open.Set(src.open.Peek())
	cp.query.Set(src.query.Peek())
	cp.loadingSig.Set(src.loading)
	cp.mode.Set(src.mode.Peek())
	cp.showHistory.Set(src.showHistory.Peek())
	cp.historySearch.Set(src.historySearch.Peek())
	cp.showMentions.Set(src.showMentions.Peek())
	cp.showSlash.Set(src.showSlash.Peek())
	cp.popupIdx.Set(src.popupIdx.Peek())
	cp.takeover.Set(src.takeover.Peek())
	cp.showSendPreview.Set(src.showSendPreview.Peek())
	cp.renamingConvID.Set(src.renamingConvID.Peek())
	cp.renameConvDraft.Set(src.renameConvDraft.Peek())
	cp.planExpanded.Set(src.planExpanded.Peek())
	cp.planMode.Set(src.planMode.Peek())
	cp.fullOutputOpen.Set(src.fullOutputOpen.Peek())
	cp.fullOutputTitle.Set(src.fullOutputTitle.Peek())
	cp.fullOutputText.Set(src.fullOutputText.Peek())
	cp.diffModalOpen.Set(src.diffModalOpen.Peek())
	cp.diffModalTitle.Set(src.diffModalTitle.Peek())
	cp.diffModalText.Set(src.diffModalText.Peek())
	cp.rollbackOpen.Set(src.rollbackOpen.Peek())
	cp.auditOpen.Set(src.auditOpen.Peek())
	cp.auditFilter.Set(src.auditFilter.Peek())
	cp.confirmDanger.Set(src.confirmDanger.Peek())
	cp.pendingCmdSig.Set(src.pendingCmd)
	return cp
}

// restoreFrom 将另一个会话快照的值写回 dst，但始终保持 dst 上各 *ui.Signal / *ui.ScrollState 的指针身份不变，
// 避免保留式视图树中的绑定在切换标签页或新开会话时失效。
func (dst *aiPanel) restoreFrom(src *aiPanel) {
	if dst == nil {
		return
	}
	dst.init()
	if src == nil {
		blank := &aiPanel{}
		blank.init()
		src = blank
	} else {
		src.init()
	}
	dst.loading = src.loading
	dst.cancel = src.cancel
	dst.reqSeq = src.reqSeq
	dst.explanation = src.explanation
	dst.command = src.command
	dst.commands = src.commands
	dst.turns = src.turns
	dst.chatHistory = src.chatHistory
	dst.err = src.err
	dst.contextError = src.contextError
	dst.targetOS = src.targetOS
	dst.convID = src.convID
	dst.convTitle = src.convTitle
	dst.convPinned = src.convPinned
	dst.convCreated = src.convCreated
	dst.convs = src.convs
	dst.convSeq = src.convSeq
	dst.attachedContexts = src.attachedContexts
	dst.queuedPrompts = src.queuedPrompts
	dst.inputHistory = src.inputHistory
	dst.inputHistIdx = src.inputHistIdx
	dst.providerID = src.providerID
	dst.contextSource = src.contextSource
	dst.prevConvSummary = src.prevConvSummary
	dst.providerSwitchFrom = src.providerSwitchFrom
	dst.pendingApproval = src.pendingApproval
	dst.pendingApprovals = slices.Clone(src.pendingApprovals)
	dst.plan = src.plan
	dst.planAwaitingReview = src.planAwaitingReview
	dst.planApproved = src.planApproved
	dst.planApprovedAt = src.planApprovedAt
	dst.redactor = src.redactor
	dst.expandedToolGroups = src.expandedToolGroups
	dst.rollbackTool = src.rollbackTool
	dst.attachedImages = src.attachedImages
	dst.savedScrollY = src.savedScrollY
	dst.pendingCmd = src.pendingCmd

	dst.open.Set(src.open.Peek())
	dst.query.Set(src.query.Peek())
	dst.loadingSig.Set(src.loading)
	dst.mode.Set(src.mode.Peek())
	dst.showHistory.Set(src.showHistory.Peek())
	dst.historySearch.Set(src.historySearch.Peek())
	dst.showMentions.Set(src.showMentions.Peek())
	dst.showSlash.Set(src.showSlash.Peek())
	dst.popupIdx.Set(src.popupIdx.Peek())
	dst.takeover.Set(src.takeover.Peek())
	dst.showSendPreview.Set(src.showSendPreview.Peek())
	dst.renamingConvID.Set(src.renamingConvID.Peek())
	dst.renameConvDraft.Set(src.renameConvDraft.Peek())
	dst.planExpanded.Set(src.planExpanded.Peek())
	dst.planMode.Set(src.planMode.Peek())
	dst.fullOutputOpen.Set(src.fullOutputOpen.Peek())
	dst.fullOutputTitle.Set(src.fullOutputTitle.Peek())
	dst.fullOutputText.Set(src.fullOutputText.Peek())
	dst.diffModalOpen.Set(src.diffModalOpen.Peek())
	dst.diffModalTitle.Set(src.diffModalTitle.Peek())
	dst.diffModalText.Set(src.diffModalText.Peek())
	dst.rollbackOpen.Set(src.rollbackOpen.Peek())
	dst.auditOpen.Set(src.auditOpen.Peek())
	dst.auditFilter.Set(src.auditFilter.Peek())
	dst.confirmDanger.Set(src.confirmDanger.Peek())
	dst.pendingCmdSig.Set(src.pendingCmd)
	dst.scroll.ScrollTo(0, src.savedScrollY)
	dst.touch()
}

func (s *aiPanel) convByID(id string) *aiConversation {
	if s == nil || id == "" {
		return nil
	}
	for _, c := range s.convs {
		if c != nil && c.ID == id {
			return c
		}
	}
	return nil
}

type aiSlashCommand struct {
	Cmd       string
	Title     string
	Desc      string
	Prompt    string
	Attach    []string
	IsClear   bool
	IsNew     bool
	IsCompact bool
	IsPlan    bool
}

var aiSlashCommands = []aiSlashCommand{
	{
		Cmd:    "/inspect",
		Title:  "服务器配置体检",
		Desc:   "全面检查系统、CPU、内存、磁盘、网络与监听端口",
		Prompt: "这台服务器配置和当前运行状态如何？请主动检查系统内核、CPU、内存、磁盘、网络接口、关键进程与监听端口并汇总成表格。",
		Attach: []string{"host"},
	},
	{
		Cmd:    "/diagnose",
		Title:  "终端报错诊断",
		Desc:   "结合终端最近输出分析报错根因与排查修复方案",
		Prompt: "请读取当前终端最近的输出和报错信息，分析根因并给出排查与修复建议。",
		Attach: []string{"terminal", "host"},
	},
	{
		Cmd:    "/ports",
		Title:  "端口与进程排查",
		Desc:   "查看监听端口、对应服务进程与网络连接状态",
		Prompt: "请检查当前服务器正在监听的端口和主要进程占用情况，列出端口、协议与对应服务。",
		Attach: []string{"host"},
	},
	{
		Cmd:    "/logs",
		Title:  "排查近期异常日志",
		Desc:   "检查系统日志与常见服务异常记录",
		Prompt: "请检查这台主机最近的系统与服务错误日志，定位是否有明显异常或告警。",
		Attach: []string{"host"},
	},
	{
		Cmd:    "/diff-hosts",
		Title:  "对比多机差异",
		Desc:   "只读对比已打开终端会话的系统配置或目录差异",
		Prompt: "请调用 sessions_list 与 session_read / 只读检查，对比当前已打开的多个主机终端会话的关键配置或状态差异，并在表格中注明每条差异来自哪台主机。",
	},
	{
		Cmd:       "/compact",
		Title:     "压缩上下文历史",
		Desc:      "浓缩较早轮次对话为摘要，释放上下文窗口空间",
		IsCompact: true,
	},
	{
		Cmd:    "/plan",
		Title:  "规划先行（先审方案）",
		Desc:   "仅只读调研并输出完整方案，批准后再实施变更",
		IsPlan: true,
	},
	{
		Cmd:   "/new",
		Title: "新开会话",
		Desc:  "保存当前对话到历史并开启新会话",
		IsNew: true,
	},
	{
		Cmd:     "/clear",
		Title:   "清空当前对话",
		Desc:    "重置当前 AI Agent 会话历史与上下文",
		IsClear: true,
	},
}

type aiMentionOption struct {
	ID    string
	Label string
	Desc  string
}

var aiMentionOptions = []aiMentionOption{
	{ID: "terminal", Label: "终端输出", Desc: "附加当前活动终端最近 80 行内容"},
	{ID: "host", Label: "主机信息", Desc: "附加当前主机名、系统、登录用户与工作目录"},
	{ID: "sftp", Label: "SFTP目录", Desc: "附加当前 SFTP 浏览目录与远端路径"},
	{ID: "clipboard", Label: "最近复制", Desc: "附加最近一次复制的终端文本"},
	{ID: "snippets", Label: "代码片段", Desc: "附加已保存的运维代码片段供参考"},
	{ID: "monitor", Label: "监控指标", Desc: "附加当前实时 CPU、内存、磁盘与负载"},
}

func (sc aiSlashCommand) displayTitle() string {
	switch sc.Cmd {
	case "/inspect":
		return locales.AiSlashInspectTitle()
	case "/diagnose":
		return locales.AiSlashDiagnoseTitle()
	case "/ports":
		return locales.AiSlashPortsTitle()
	case "/logs":
		return locales.AiSlashLogsTitle()
	case "/diff-hosts":
		return locales.AiSlashDiffHostsTitle()
	case "/compact":
		return locales.AiSlashCompactTitle()
	case "/plan":
		return locales.AiSlashPlanTitle()
	case "/new":
		return locales.AiSlashNewTitle()
	case "/clear":
		return locales.AiSlashClearTitle()
	default:
		return sc.Title
	}
}

func (sc aiSlashCommand) displayDesc() string {
	switch sc.Cmd {
	case "/inspect":
		return locales.AiSlashInspectDesc()
	case "/diagnose":
		return locales.AiSlashDiagnoseDesc()
	case "/ports":
		return locales.AiSlashPortsDesc()
	case "/logs":
		return locales.AiSlashLogsDesc()
	case "/diff-hosts":
		return locales.AiSlashDiffHostsDesc()
	case "/compact":
		return locales.AiSlashCompactDesc()
	case "/plan":
		return locales.AiSlashPlanDesc()
	case "/new":
		return locales.AiSlashNewDesc()
	case "/clear":
		return locales.AiSlashClearDesc()
	default:
		return sc.Desc
	}
}

func (mo aiMentionOption) displayLabel() string {
	switch mo.ID {
	case "terminal":
		return locales.AiMentionTerminal()
	case "host":
		return locales.AiMentionHost()
	case "sftp":
		return locales.AiMentionSftp()
	case "clipboard":
		return locales.AiMentionClipboard()
	case "snippets":
		return locales.AiMentionSnippets()
	case "monitor":
		return locales.AiMentionMonitor()
	default:
		return mo.Label
	}
}

func (mo aiMentionOption) displayDesc() string {
	switch mo.ID {
	case "terminal":
		return locales.AiMentionTerminalDesc()
	case "host":
		return locales.AiMentionHostDesc()
	case "sftp":
		return locales.AiMentionSftpDesc()
	case "clipboard":
		return locales.AiMentionClipboardDesc()
	case "snippets":
		return locales.AiMentionSnippetsDesc()
	case "monitor":
		return locales.AiMentionMonitorDesc()
	default:
		return mo.Desc
	}
}

func (a *app) activeTargetOS() string {
	t := a.current()
	if t == nil {
		return ""
	}
	if t.local {
		return localOSName()
	}
	return t.host.Distro
}

func (a *app) currentAITabID() int {
	if t := a.current(); t != nil && t.id > 0 {
		return t.id
	}
	return 0
}

// syncAITab 在切换标签页后把当前 a.ai 状态保存回旧标签，并切出新标签独立的 AI 会话与抽屉开关状态。
func (a *app) syncAITab() {
	a.ai.init()
	curID := a.currentAITabID()
	if curID == a.aiActiveTabID {
		return
	}
	if a.aiSessions == nil {
		a.aiSessions = map[int]*aiPanel{}
	}
	saveActiveConversation(&a.ai)

	// 若从空状态（0）打开了第一个真实标签页，且空状态里已有对话或已展开面板，则迁移到新标签页避免会话丢失。
	if a.aiActiveTabID == 0 && curID > 0 {
		hasContent := a.ai.open.Peek() || len(a.ai.turns) > 0 || a.ai.loading || strings.TrimSpace(a.ai.query.Peek()) != ""
		next, exists := a.aiSessions[curID]
		nextEmpty := !exists || next == nil || (!next.open.Peek() && len(next.turns) == 0 && !next.loading)
		if hasContent && nextEmpty {
			a.ai.targetOS = a.activeTargetOS()
			if a.aiTabRedirects == nil {
				a.aiTabRedirects = map[int]int{}
			}
			a.aiTabRedirects[0] = curID
			delete(a.aiSessions, 0)
			a.aiActiveTabID = curID
			a.mergePersistedConvsInto(&a.ai, a.aiScopeKeyForTabID(curID))
			if c := a.ai.convByID(a.ai.convID); c != nil && len(c.Turns) > 0 {
				a.persistAIConversation(curID, c)
			}
			a.ai.touch()
			a.emitAIActivity()
			return
		}
	}

	prev := snapshotAIPanel(&a.ai)
	a.aiSessions[a.aiActiveTabID] = prev

	mode := a.ai.mode.Peek()
	if next, ok := a.aiSessions[curID]; ok && next != nil {
		a.ai.restoreFrom(next)
	} else {
		blank := &aiPanel{
			targetOS: a.activeTargetOS(),
		}
		blank.init()
		blank.mode.Set(mode)
		a.mergePersistedConvsInto(blank, a.aiScopeKeyForTabID(curID))
		a.ai.restoreFrom(blank)
	}
	a.aiActiveTabID = curID
	a.emitAIActivity()
}

// aiSessionForTab 返回指定标签页对应的 AI 会话状态指针，后台协程更新仅作用于发起该轮对话的标签页。
func (a *app) aiSessionForTab(tabID int) *aiPanel {
	a.syncAITab()
	if tabID == 0 {
		if redir, ok := a.aiTabRedirects[0]; ok && redir > 0 {
			tabID = redir
		} else {
			// 无重定向时 0 表示“当前活动标签的 AI 会话”（如外部 MCP 打开新会话的审批归属）；
			// 落到键 0 的孤儿会话上，审批卡片将无处渲染、调用方无限等待。
			tabID = a.aiActiveTabID
		}
	}
	if tabID == a.aiActiveTabID {
		a.ai.init()
		return &a.ai
	}
	if a.aiSessions == nil {
		a.aiSessions = map[int]*aiPanel{}
	}
	if s, ok := a.aiSessions[tabID]; ok && s != nil {
		s.init()
		return s
	}
	s := &aiPanel{}
	s.init()
	a.aiSessions[tabID] = s
	return s
}

func markPendingToolsStopped(turns []aiTurn) {
	for i := range turns {
		turns[i].running = false
		for j := range turns[i].steps {
			for k := range turns[i].steps[j].Tools {
				tl := turns[i].steps[j].Tools[k]
				if tl.Status == toolRunning {
					tl.Status = toolError
					if strings.TrimSpace(tl.Output) == "" {
						tl.Output = locales.AiToolAborted()
					}
					tl.syncUI()
				} else if tl.Status == toolWaitingApproval {
					tl.Status = toolDenied
					tl.syncUI()
				}
			}
			turns[i].steps[j].init(true)
			turns[i].steps[j].syncContent(true)
			turns[i].steps[j].syncTools()
		}
		turns[i].syncStatus()
	}
}

func cancelAIConversation(c *aiConversation) {
	if c == nil {
		return
	}
	c.ReqSeq++
	if c.Cancel != nil {
		c.Cancel()
		c.Cancel = nil
	}
	c.drainApprovals(aiApprovalDecision{})
	c.PlanApproved = false
	c.PlanApprovedAt = time.Time{}
	c.Loading = false
	markPendingToolsStopped(c.Turns)
}

func stopAIConversation(c *aiConversation) {
	if c == nil {
		return
	}
	cancelAIConversation(c)
	if c.Redactor != nil {
		c.Redactor.Reset()
	}
}

func stopActiveAIConversation(s *aiPanel) {
	if s == nil {
		return
	}
	s.init()
	s.reqSeq++
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.drainApprovals(aiApprovalDecision{})
	s.planApproved = false
	s.planApprovedAt = time.Time{}
	if s.redactor != nil {
		s.redactor.Reset()
	}
	s.setLoading(false)
	markPendingToolsStopped(s.turns)
}

func stopAISession(s *aiPanel) {
	if s == nil {
		return
	}
	stopActiveAIConversation(s)
	for _, c := range s.convs {
		stopAIConversation(c)
	}
}

func (a *app) closeAISessionForTab(tabID int) {
	if tabID <= 0 {
		return
	}
	a.stopBackgroundJobsForTab(tabID)
	if a.aiMCP != nil {
		a.aiMCP.mu.Lock()
		if a.aiMCP.outputStore != nil {
			a.aiMCP.outputStore.DeleteForTab(tabID)
		}
		a.aiMCP.mu.Unlock()
	}
	if a.aiTabRedirects != nil && a.aiTabRedirects[0] == tabID {
		delete(a.aiTabRedirects, 0)
	}
	if tabID == a.aiActiveTabID {
		stopAISession(&a.ai)
		mode := a.ai.mode.Peek()
		blank := &aiPanel{}
		blank.init()
		blank.mode.Set(mode)
		a.ai.restoreFrom(blank)
		a.aiActiveTabID = 0
	}
	if s, ok := a.aiSessions[tabID]; ok {
		stopAISession(s)
		delete(a.aiSessions, tabID)
	}
	a.emitAIActivity()
}

func (a *app) stopAllAISessions() {
	a.stopAllBackgroundJobs()
	a.clearAIAudit()
	stopAISession(&a.ai)
	for id, s := range a.aiSessions {
		stopAISession(s)
		delete(a.aiSessions, id)
	}
	a.aiSessions = nil
	a.aiTabRedirects = nil
	a.aiActiveTabID = 0
	blank := &aiPanel{}
	blank.init()
	a.ai.restoreFrom(blank)
	a.emitAIActivity()
	a.closeInlineAI()
}

func convTitleFromTurns(turns []aiTurn) string {
	for _, t := range turns {
		q := strings.TrimSpace(strings.ReplaceAll(t.query, "\n", " "))
		if q == "" {
			continue
		}
		r := []rune(q)
		if len(r) > 36 {
			return string(r[:36]) + "…"
		}
		return q
	}
	return locales.AiNewConvTitle()
}

func (c *aiConversation) syncFromPanel(s *aiPanel) {
	s.init()
	c.Pinned = s.convPinned
	c.Turns = s.turns
	c.ChatHistory = s.chatHistory
	c.Plan = s.plan
	c.PlanExpanded = s.planExpanded.Peek()
	c.PlanMode = s.planMode.Peek()
	c.PlanAwaitingReview = s.planAwaitingReview
	c.PlanApproved = s.planApproved
	c.PlanApprovedAt = s.planApprovedAt
	c.Redactor = s.redactor
	c.Explanation = s.explanation
	c.Command = s.command
	c.Commands = s.commands
	c.Loading = s.loading
	c.Cancel = s.cancel
	c.ReqSeq = s.reqSeq
	c.Err = s.err
	c.ContextError = s.contextError
	c.Attached = s.attachedContexts
	c.QueuedPrompts = s.queuedPrompts
	c.InputHistory = s.inputHistory
	var nonMCP []*aiApproval
	for _, ap := range s.pendingApprovals {
		if ap != nil && !ap.isMCP {
			nonMCP = append(nonMCP, ap)
		}
	}
	c.PendingApprovals = nonMCP
	if len(nonMCP) > 0 {
		c.PendingApproval = nonMCP[0]
	} else {
		c.PendingApproval = nil
	}
	c.ProviderID = s.providerID
	c.Takeover = s.takeover.Peek()
	c.ScrollY = s.scroll.Y()
}

func (s *aiPanel) syncFromConv(c *aiConversation) {
	s.init()
	s.convPinned = c.Pinned
	s.turns = c.Turns
	s.chatHistory = c.ChatHistory
	s.plan = c.Plan
	s.planExpanded.Set(c.PlanExpanded)
	s.planMode.Set(c.PlanMode)
	s.planAwaitingReview = c.PlanAwaitingReview
	s.planApproved = c.PlanApproved
	s.planApprovedAt = c.PlanApprovedAt
	s.redactor = c.Redactor
	s.explanation = c.Explanation
	s.command = c.Command
	s.commands = c.Commands
	s.setLoading(c.Loading)
	s.cancel = c.Cancel
	s.reqSeq = c.ReqSeq
	s.err = c.Err
	s.contextError = c.ContextError
	s.attachedContexts = c.Attached
	s.queuedPrompts = c.QueuedPrompts
	s.inputHistory = c.InputHistory
	s.syncApprovalsFromConv(c)
	s.providerID = c.ProviderID
	s.takeover.Set(c.Takeover)
}

func saveActiveConversation(s *aiPanel) {
	if s == nil {
		return
	}
	s.init()
	if len(s.turns) == 0 && !s.loading && s.convID == "" {
		return
	}
	now := time.Now()
	if s.convID == "" {
		s.convSeq++
		s.convID = vault.NewID()
		s.convCreated = now
	}
	if s.convTitle == "" && len(s.turns) > 0 {
		s.convTitle = convTitleFromTurns(s.turns)
	}
	title := s.convTitle
	if title == "" {
		title = locales.AiNewConvTitle()
	}
	created := s.convCreated
	if created.IsZero() {
		created = now
	}
	c := s.convByID(s.convID)
	if c == nil {
		c = &aiConversation{ID: s.convID, CreatedAt: created}
		s.convs = append([]*aiConversation{c}, s.convs...)
	}
	c.Title = title
	c.UpdatedAt = now
	c.syncFromPanel(s)
}

func loadConversationInto(s *aiPanel, c *aiConversation) {
	if s == nil || c == nil {
		return
	}
	s.init()
	for i := range c.Turns {
		c.Turns[i].init()
	}
	s.convID = c.ID
	s.convTitle = c.Title
	s.convPinned = c.Pinned
	s.convCreated = c.CreatedAt
	s.syncFromConv(c)
	s.savedScrollY = c.ScrollY
	s.scroll.ScrollTo(0, c.ScrollY)
	s.showHistory.Set(false)
	s.showMentions.Set(false)
	s.showSlash.Set(false)
	s.confirmDanger.Set(false)
	s.pendingCmd = ""
	s.pendingCmdSig.Set("")
	s.inputHistIdx = len(s.inputHistory)
	s.touch()
}

func resetActiveConversationDraft(s *aiPanel, targetOS string) {
	if s == nil {
		return
	}
	s.init()
	open, mode, convs, seq := s.open.Peek(), s.mode.Peek(), s.convs, s.convSeq
	blank := &aiPanel{
		targetOS: targetOS,
		convs:    convs,
		convSeq:  seq,
	}
	blank.init()
	blank.open.Set(open)
	blank.mode.Set(mode)
	s.restoreFrom(blank)
}

// newAIConversation 保存当前会话到本终端历史记录并开启一个新的空白会话。
func (a *app) newAIConversation() {
	a.syncAITab()
	saveActiveConversation(&a.ai)
	resetActiveConversationDraft(&a.ai, a.activeTargetOS())
	a.emitAIActivity()
}

// selectAIConversation 在当前终端内切换到指定历史会话。
func (a *app) selectAIConversation(id string) {
	a.syncAITab()
	if id == a.ai.convID {
		a.ai.showHistory.Set(false)
		return
	}
	saveActiveConversation(&a.ai)
	c := a.ai.convByID(id)
	if c == nil {
		return
	}
	loadConversationInto(&a.ai, c)
}

// deleteAIConversation 删除当前终端内的一条历史会话（若为当前会话则切换回新空白页）。
func (a *app) deleteAIConversation(id string) {
	a.syncAITab()
	idx := slices.IndexFunc(a.ai.convs, func(c *aiConversation) bool { return c != nil && c.ID == id })
	if idx >= 0 {
		stopAIConversation(a.ai.convs[idx])
		a.ai.convs = slices.Delete(a.ai.convs, idx, idx+1)
	}
	if a.ai.convID == id {
		showHist := a.ai.showHistory.Peek()
		stopActiveAIConversation(&a.ai)
		resetActiveConversationDraft(&a.ai, a.activeTargetOS())
		a.ai.showHistory.Set(showHist)
	}
	a.ai.touchHistory()
	a.ai.touchStream()
	a.deletePersistedAIConversation(id)
	a.emitAIActivity()
}

// openAI 打开 AI Agent 侧栏并定位到当前活动环境（保留该标签页自己的对话记录与权限模式）。
func (a *app) openAI() {
	a.syncTabDrawers()
	a.syncAITab()
	a.mergePersistedConvsInto(&a.ai, a.aiScopeKeyForTabID(a.aiActiveTabID))
	a.lastDrawer.Set("ai")
	if cur := a.current(); cur != nil {
		cur.lastDrawer = "ai"
	}
	a.ai.open.Set(true)
	a.ai.targetOS = a.activeTargetOS()
	a.ai.touchHeader()
}

func aiScopeKeyForTab(t *tab) string {
	if t == nil {
		return "global"
	}
	if t.local {
		return "local"
	}
	if id := strings.TrimSpace(t.host.ID); id != "" {
		return "host:" + id
	}
	port := t.host.Port
	if port == 0 {
		port = 22
	}
	return fmt.Sprintf("addr:%s@%s:%d", t.host.User, t.host.Address, port)
}

func (a *app) aiScopeKeyForTabID(tabID int) string {
	if tabID <= 0 {
		return "global"
	}
	return aiScopeKeyForTab(a.tabByID(tabID))
}

func sortAIConversations(convs []*aiConversation) {
	slices.SortStableFunc(convs, func(x, y *aiConversation) int {
		if x == nil && y == nil {
			return 0
		}
		if x == nil {
			return 1
		}
		if y == nil {
			return -1
		}
		if x.Pinned != y.Pinned {
			if x.Pinned {
				return -1
			}
			return 1
		}
		if c := y.UpdatedAt.Compare(x.UpdatedAt); c != 0 {
			return c
		}
		if c := y.CreatedAt.Compare(x.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(x.ID, y.ID)
	})
}

func conversationToRecord(scope string, c *aiConversation) aiChatRecord {
	turns := make([]aiSavedTurn, 0, len(c.Turns))
	for _, t := range c.Turns {
		steps := make([]aiSavedStep, 0, len(t.steps))
		for _, s := range t.steps {
			if s == nil {
				continue
			}
			th, thTrunc := sanitizeToolText(s.Thinking, 2048)
			if thTrunc {
				th += locales.AiTruncatedThinking()
			}
			tools := make([]aiSavedTool, 0, len(s.Tools))
			for _, tl := range s.Tools {
				if tl == nil {
					continue
				}
				st := tl.Status
				if st == toolRunning {
					st = toolError
				} else if st == toolWaitingApproval {
					st = toolDenied
				}
				out, outTrunc := sanitizeToolText(tl.Output, 3072)
				if outTrunc {
					out += locales.AiTruncatedHistory()
				}
				tools = append(tools, aiSavedTool{
					ID:      tl.ID,
					Name:    tl.Name,
					Summary: tl.Summary,
					Args:    tl.Args,
					Output:  out,
					Status:  uint8(st),
				})
			}
			steps = append(steps, aiSavedStep{
				Step:            s.Step,
				Thinking:        th,
				ThinkingSeconds: s.ThinkingSeconds,
				Content:         s.Content,
				Tools:           tools,
			})
		}
		turns = append(turns, aiSavedTurn{
			Query:       t.query,
			Prompt:      t.prompt,
			AttachedIDs: slices.Clone(t.attachedIDs),
			ExtraErr:    t.extraErr,
			ContextTags: slices.Clone(t.contextTags),
			Steps:       steps,
			Usage:       t.usage,
			Err:         t.err,
			Explanation: t.explanation,
			Commands:    slices.Clone(t.commands),
		})
	}
	hist := ai.SanitizeMessageSequence(compressChatHistory(c.ChatHistory))
	if len(hist) > 24 {
		hist = ai.SanitizeMessageSequence(hist[len(hist)-24:])
	}
	cleanHist := make([]ai.Message, len(hist))
	for i, m := range hist {
		m.ReasoningContent = ""
		m.ReasoningDetails = nil
		m.Images = nil
		cleanHist[i] = m
	}
	return aiChatRecord{
		ID:          c.ID,
		Scope:       scope,
		Title:       c.Title,
		Pinned:      c.Pinned,
		CreatedAt:   c.CreatedAt,
		UpdatedAt:   c.UpdatedAt,
		Turns:       turns,
		ChatHistory: cleanHist,
		Plan:        slices.Clone(c.Plan),
		Explanation: c.Explanation,
		Command:     c.Command,
		Commands:    slices.Clone(c.Commands),
	}
}

func recordToConversation(rec aiChatRecord) *aiConversation {
	turns := make([]aiTurn, 0, len(rec.Turns))
	for _, st := range rec.Turns {
		steps := make([]*aiStepRecord, 0, len(st.Steps))
		for _, ss := range st.Steps {
			tools := make([]*aiToolRecord, 0, len(ss.Tools))
			for _, tl := range ss.Tools {
				tr := &aiToolRecord{
					ID:      tl.ID,
					Name:    tl.Name,
					Summary: tl.Summary,
					Args:    tl.Args,
					Output:  tl.Output,
					Status:  aiToolStatus(tl.Status),
				}
				tr.init()
				tools = append(tools, tr)
			}
			sr := &aiStepRecord{
				Step:            ss.Step,
				Thinking:        ss.Thinking,
				ThinkingSeconds: ss.ThinkingSeconds,
				Content:         ss.Content,
				Tools:           tools,
			}
			sr.init(true)
			steps = append(steps, sr)
		}
		tr := aiTurn{
			query:       st.Query,
			prompt:      st.Prompt,
			attachedIDs: slices.Clone(st.AttachedIDs),
			extraErr:    st.ExtraErr,
			contextTags: slices.Clone(st.ContextTags),
			steps:       steps,
			usage:       st.Usage,
			err:         st.Err,
			explanation: st.Explanation,
			commands:    slices.Clone(st.Commands),
		}
		tr.init()
		turns = append(turns, tr)
	}
	return &aiConversation{
		ID:           rec.ID,
		Title:        rec.Title,
		Pinned:       rec.Pinned,
		CreatedAt:    rec.CreatedAt,
		UpdatedAt:    rec.UpdatedAt,
		Turns:        turns,
		ChatHistory:  slices.Clone(rec.ChatHistory),
		Plan:         slices.Clone(rec.Plan),
		PlanExpanded: len(rec.Plan) > 0,
		Explanation:  rec.Explanation,
		Command:      rec.Command,
		Commands:     slices.Clone(rec.Commands),
	}
}

func (a *app) persistAIConversation(tabID int, c *aiConversation) {
	a.syncAIVaultState()
	if c == nil || c.ID == "" || len(c.Turns) == 0 || a.aiVault == nil || a.aiVault.State() != vault.Unlocked {
		return
	}
	scope := a.aiScopeKeyForTabID(tabID)
	rec := conversationToRecord(scope, c)
	if err := a.aiVault.Apply([]vault.Change{aiChatChange(rec)}); err != nil {
		return
	}
	if idx := slices.IndexFunc(a.aiChats, func(x aiChatRecord) bool { return x.ID == rec.ID }); idx >= 0 {
		a.aiChats[idx] = rec
	} else {
		a.aiChats = append(a.aiChats, rec)
	}
	slices.SortStableFunc(a.aiChats, func(x, y aiChatRecord) int {
		if cmpRes := y.UpdatedAt.Compare(x.UpdatedAt); cmpRes != 0 {
			return cmpRes
		}
		if cmpRes := y.CreatedAt.Compare(x.CreatedAt); cmpRes != 0 {
			return cmpRes
		}
		return cmp.Compare(x.ID, y.ID)
	})
	a.prunePersistedAIChats()
	a.emitAIChats()
	a.noteAIVaultChanged()

	syncTarget := func(s *aiPanel, sTabID int) {
		if s == nil || sTabID == tabID || a.aiScopeKeyForTabID(sTabID) != scope {
			return
		}
		s.init()
		existing := s.convByID(rec.ID)
		if existing == nil {
			s.convs = append(s.convs, recordToConversation(rec))
			sortAIConversations(s.convs)
			s.touchHistory()
			s.touchStream()
			return
		}
		if existing.Loading {
			return
		}
		prevRedactor := existing.Redactor
		cp := recordToConversation(rec)
		*existing = *cp
		existing.Redactor = prevRedactor
		sortAIConversations(s.convs)
		if s.convID == rec.ID {
			loadConversationInto(s, existing)
		} else {
			s.touchHistory()
		}
	}
	syncTarget(&a.ai, a.aiActiveTabID)
	for tid, s := range a.aiSessions {
		if tid != a.aiActiveTabID {
			syncTarget(s, tid)
		}
	}
	if s := a.aiSessionForTab(tabID); s != nil {
		s.touchHistory()
	}
}

func (a *app) deletePersistedAIConversation(id string) {
	a.syncAIVaultState()
	if id == "" || a.aiVault == nil || a.aiVault.State() != vault.Unlocked {
		return
	}
	inMem := slices.ContainsFunc(a.aiChats, func(x aiChatRecord) bool { return x.ID == id })
	_, inVault, _ := a.aiVault.Get(id)
	if !inMem && !inVault {
		return
	}
	if err := a.aiVault.Apply([]vault.Change{{Kind: kindAIChat, ID: id, Delete: true}}); err != nil {
		return
	}
	a.aiChats = slices.DeleteFunc(a.aiChats, func(x aiChatRecord) bool { return x.ID == id })
	a.emitAIChats()
	a.noteAIVaultChanged()

	dropFrom := func(s *aiPanel) {
		if s == nil {
			return
		}
		s.init()
		if idx := slices.IndexFunc(s.convs, func(c *aiConversation) bool { return c != nil && c.ID == id }); idx >= 0 {
			stopAIConversation(s.convs[idx])
			s.convs = slices.Delete(s.convs, idx, idx+1)
			s.touchHistory()
			s.touchStream()
		}
		if s.convID == id {
			stopActiveAIConversation(s)
			resetActiveConversationDraft(s, s.targetOS)
		}
	}
	for tid, s := range a.aiSessions {
		if tid != a.aiActiveTabID {
			dropFrom(s)
		}
	}
	a.emitAIActivity()
}

// prunePersistedAIChats 限制独立 AI 分片中会话历史的数量上限（单作用域最多 15 条、全局最多 60 条），避免分片体积无限膨胀。
// 已置顶的会话豁免自动淘汰。
func (a *app) prunePersistedAIChats() {
	const (
		maxPerScope = 15
		maxTotal    = 60
	)
	if a.aiVault == nil || a.aiVault.State() != vault.Unlocked || len(a.aiChats) <= maxPerScope {
		return
	}
	scopeCount := make(map[string]int)
	var changes []vault.Change
	dropIDs := make(map[string]bool)
	kept := 0
	for _, rec := range a.aiChats {
		if rec.Pinned {
			continue
		}
		scopeCount[rec.Scope]++
		if scopeCount[rec.Scope] > maxPerScope || kept >= maxTotal {
			dropIDs[rec.ID] = true
			changes = append(changes, vault.Change{Kind: kindAIChat, ID: rec.ID, Delete: true})
			continue
		}
		kept++
	}
	if len(changes) == 0 {
		return
	}
	if err := a.aiVault.Apply(changes); err != nil {
		return
	}
	a.aiChats = slices.DeleteFunc(a.aiChats, func(x aiChatRecord) bool { return dropIDs[x.ID] })
	dropFrom := func(s *aiPanel) {
		if s == nil {
			return
		}
		prev := len(s.convs)
		s.convs = slices.DeleteFunc(s.convs, func(c *aiConversation) bool {
			return c != nil && dropIDs[c.ID] && c.ID != s.convID && !c.Loading
		})
		if len(s.convs) != prev {
			s.touchHistory()
		}
	}
	dropFrom(&a.ai)
	for tid, s := range a.aiSessions {
		if tid != a.aiActiveTabID {
			dropFrom(s)
		}
	}
}

func (a *app) mergePersistedConvsInto(s *aiPanel, scope string) {
	if s == nil || len(a.aiChats) == 0 {
		return
	}
	s.init()
	seen := make(map[string]bool, len(s.convs))
	for _, c := range s.convs {
		if c != nil && c.ID != "" {
			seen[c.ID] = true
		}
	}
	added := false
	for _, rec := range a.aiChats {
		if rec.Scope != scope || rec.ID == "" || seen[rec.ID] {
			continue
		}
		s.convs = append(s.convs, recordToConversation(rec))
		seen[rec.ID] = true
		added = true
	}
	if added {
		sortAIConversations(s.convs)
		s.touchHistory()
		s.touchStream()
	}
}

func (a *app) hydrateAISessionsFromVault() {
	a.mergePersistedConvsInto(&a.ai, a.aiScopeKeyForTabID(a.aiActiveTabID))
	for tid, s := range a.aiSessions {
		if tid != a.aiActiveTabID {
			a.mergePersistedConvsInto(s, a.aiScopeKeyForTabID(tid))
		}
	}
}

func (a *app) flushAIConversationsOnExit() {
	saveActiveConversation(&a.ai)
	flushPanel := func(s *aiPanel, tabID int) {
		if s == nil {
			return
		}
		for _, c := range s.convs {
			if c != nil && c.Loading && len(c.Turns) > 0 {
				a.persistAIConversation(tabID, c)
			}
		}
	}
	flushPanel(&a.ai, a.aiActiveTabID)
	for tid, s := range a.aiSessions {
		if tid != a.aiActiveTabID {
			flushPanel(s, tid)
		}
	}
}

// toggleAI 切换 AI Agent 侧栏展开与收起，不丢失已有对话。
func (a *app) toggleAI() {
	a.syncTabDrawers()
	a.ai.init()
	if a.ai.open.Peek() {
		a.ai.open.Set(false)
		a.focusWorkspace()
		return
	}
	a.openAI()
}

// clearAIChat 清空当前正在查看的对话并停止该对话进行中的请求（保留其他历史会话）。
func (a *app) clearAIChat() {
	a.syncAITab()
	if a.ai.convID != "" {
		a.deleteAIConversation(a.ai.convID)
		a.ai.showHistory.Set(false)
		return
	}
	a.stopAIRequest()
	resetActiveConversationDraft(&a.ai, a.activeTargetOS())
	a.emitAIActivity()
}

// openAIExplain 打开 AI Agent 并立即分析传入的报错文本。
func (a *app) openAIExplain(errorText string) {
	a.openAI()
	a.ai.contextError = strings.TrimSpace(errorText)
	a.ai.touchStream()
	a.ai.touchComposer()
	if a.ai.contextError != "" {
		a.attachAIContext("terminal")
		a.runAIExplain()
	}
}

// openAIExplainFromActivePane 优先提取当前终端选区，其次为同窗格近期复制内容，最后回退到活动终端末尾 80 行并启动分析。
func (a *app) openAIExplainFromActivePane() {
	cur := a.current()
	tabID, paneID, paneIdx, paneTotal := 0, 0, 1, 1
	if cur != nil {
		tabID = cur.id
		if cur.focus != nil {
			paneID = cur.focus.id
		}
		if cur.root != nil && paneID > 0 {
			_, idx, total := paneLeafIndexAndFind(cur.root, paneID)
			if total > 0 {
				paneTotal = total
			}
			if idx > 0 {
				paneIdx = idx
			}
		}
	}
	paneName := locales.AiCurrentPane()
	if paneTotal > 1 {
		paneName = locales.AiPaneNumber(paneIdx)
	}

	var text, src string
	if cur != nil && cur.focus != nil && cur.focus.term != nil {
		if sel := cur.focus.term.Selection(); sel.Selected {
			if trimmed := strings.TrimSpace(sel.Text); trimmed != "" {
				text = trimmed
				src = locales.AiSrcSelection(paneName)
			}
		}
	}
	if text == "" {
		sameTab := a.lastCopiedTabID == 0 || (tabID > 0 && a.lastCopiedTabID == tabID)
		samePane := a.lastCopiedPaneID == 0 || (paneID > 0 && a.lastCopiedPaneID == paneID)
		if !a.lastCopiedAt.IsZero() && time.Since(a.lastCopiedAt) <= 15*time.Second && sameTab && samePane {
			text = strings.TrimSpace(a.lastCopiedText)
			if text != "" {
				src = locales.AiSrcClipboard(paneName)
			}
		}
	}
	if text == "" {
		text = a.captureActiveTerminalTail(80)
		if text != "" {
			src = locales.AiSrcTail(paneName)
		}
	}
	a.openAI()
	a.ai.contextSource = src
	a.openAIExplain(text)
}

func (a *app) captureActiveTerminalTail(maxLines int) string {
	t := a.current()
	if t == nil || t.focus == nil || t.focus.term == nil {
		return ""
	}
	return captureTermTail(t.focus.term.Text(), maxLines)
}

func (a *app) attachAIContext(id string) {
	a.ai.init()
	for _, existing := range a.ai.attachedContexts {
		if existing == id {
			return
		}
	}
	a.ai.attachedContexts = append(a.ai.attachedContexts, id)
	a.ai.touchComposer()
}

func (a *app) removeAIContext(id string) {
	a.ai.init()
	var out []string
	for _, existing := range a.ai.attachedContexts {
		if existing != id {
			out = append(out, existing)
		}
	}
	a.ai.attachedContexts = out
	a.ai.touchComposer()
}

func mentionLabel(id string) string {
	for _, opt := range aiMentionOptions {
		if opt.ID == id {
			return "@" + opt.displayLabel()
		}
	}
	return "@" + id
}

func (a *app) buildAttachedContextBlock(snap aiSessionSnapshot, attached []string, extraErr string) (tags []string, block string) {
	var parts []string
	seen := map[string]bool{}
	for _, id := range attached {
		if seen[id] {
			continue
		}
		seen[id] = true
		switch id {
		case "terminal":
			tags = append(tags, mentionLabel("terminal"))
			tail := strings.TrimSpace(extraErr)
			if tail == "" {
				if t := a.targetTabForSnapshot(snap); t != nil && t.focus != nil && t.focus.term != nil {
					tail = captureTermTail(t.focus.term.Text(), 80)
				}
			}
			if tail != "" {
				if !a.local.DisableAIRedact {
					tail, _ = ai.RedactSecrets(tail)
				}
				parts = append(parts, "[附加终端输出]\n"+tail)
			}
		case "host":
			tags = append(tags, mentionLabel("host"))
			if snap.hasTab {
				parts = append(parts, fmt.Sprintf("[附加主机信息]\n名称=%s 地址=%s:%d 用户=%s 目录=%s 系统=%s 生产环境=%v",
					snap.hostName, snap.hostAddr, snap.hostPort, snap.liveUser, snap.liveDir, snap.distro, snap.production))
			}
		case "sftp":
			tags = append(tags, mentionLabel("sftp"))
			if snap.sftpDir != "" {
				parts = append(parts, "[附加 SFTP 目录]\n当前 SFTP 路径="+snap.sftpDir)
			} else if snap.liveDir != "" {
				parts = append(parts, "[附加 SFTP 目录]\n当前工作目录="+snap.liveDir)
			}
		case "clipboard":
			tags = append(tags, mentionLabel("clipboard"))
			if clip := strings.TrimSpace(a.lastCopiedText); clip != "" {
				if !a.local.DisableAIRedact {
					clip, _ = ai.RedactSecrets(clip)
				}
				parts = append(parts, "[附加最近复制内容]\n"+clip)
			}
		case "snippets":
			tags = append(tags, mentionLabel("snippets"))
			if len(a.snippets) > 0 {
				var sb strings.Builder
				sb.WriteString("[附加已保存代码片段]\n")
				limit := min(len(a.snippets), 20)
				for i := 0; i < limit; i++ {
					sn := a.snippets[i]
					body := sn.Body
					if !a.local.DisableAIRedact {
						body, _ = ai.RedactSecrets(body)
					}
					sb.WriteString(fmt.Sprintf("- %s:\n%s\n", sn.Name, body))
				}
				parts = append(parts, strings.TrimSpace(sb.String()))
			}
		case "monitor":
			tags = append(tags, mentionLabel("monitor"))
			st := snap.monitorStats
			if st.HasCPU || st.MemTotalBytes > 0 || st.DiskTotalBytes > 0 {
				parts = append(parts, fmt.Sprintf("[附加实时监控指标]\nCPU=%.1f%% 内存=%s/%s 根分区=%s/%s Load1=%.2f 网络Rx=%s Tx=%s",
					st.CPUPercent, formatBytes(st.MemUsedBytes), formatBytes(st.MemTotalBytes),
					formatBytes(st.DiskUsedBytes), formatBytes(st.DiskTotalBytes),
					st.Load1, formatRate(st.NetRxBytesPerSec), formatRate(st.NetTxBytesPerSec)))
			}
		}
	}
	if extraErr != "" && !seen["terminal"] {
		if !a.local.DisableAIRedact {
			extraErr, _ = ai.RedactSecrets(extraErr)
		}
		parts = append(parts, "[终端报错输出]\n"+extraErr)
	}
	return tags, strings.Join(parts, "\n\n")
}

// compressChatHistory 对早期工具返回消息做摘要截断，避免长会话把大量 12~32KB 工具输出持续塞入上下文窗口。
func compressChatHistory(msgs []ai.Message) []ai.Message {
	if len(msgs) <= 6 {
		return msgs
	}
	cutoff := len(msgs) - 6
	out := make([]ai.Message, len(msgs))
	for i, m := range msgs {
		if i < cutoff && m.Role == "tool" && len(m.Content) > 600 {
			runes := []rune(m.Content)
			if len(runes) > 300 {
				m.Content = string(runes[:300]) + locales.AiCtxSummaryFolded()
			}
		}
		out[i] = m
	}
	return out
}
