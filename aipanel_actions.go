package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"github.com/egoist/mygo/ui"
	"maps"
	"os"
	"path/filepath"
	"serval/core/ai"
	"serval/core/hosts"
	"serval/core/sshconn"
	"serval/core/vault"
	"serval/locales"
	"slices"
	"strings"
	"sync"
	"time"
)

// runAIGenerate 发起一轮多步流式 Agent 执行。
func (a *app) runAIGenerate() {
	a.syncAITab()
	query := strings.TrimSpace(a.ai.query.Peek())
	if query == "" {
		return
	}
	if len(a.ai.inputHistory) == 0 || a.ai.inputHistory[len(a.ai.inputHistory)-1] != query {
		a.ai.inputHistory = append(a.ai.inputHistory, query)
		if len(a.ai.inputHistory) > 50 {
			a.ai.inputHistory = a.ai.inputHistory[len(a.ai.inputHistory)-50:]
		}
	}
	a.ai.inputHistIdx = len(a.ai.inputHistory)
	// 新一轮用户提问自动失效上一轮的规划批准标记，防止审批永久有效。
	if a.ai.planApproved {
		a.ai.planApproved = false
		a.ai.planApprovedAt = time.Time{}
		if c := a.ai.convByID(a.ai.convID); c != nil {
			c.PlanApproved = false
			c.PlanApprovedAt = time.Time{}
		}
		a.ai.touchPlan()
	}
	a.startAgentRun(query, query, a.ai.attachedContexts, "")
	a.ai.query.Set("")
	a.ai.attachedContexts = nil
	a.ai.showMentions.Set(false)
	a.ai.showSlash.Set(false)
	a.ai.touchComposer()
}

// runAIExplain 异步调用 AI 分析终端报错。
func (a *app) runAIExplain() {
	a.syncAITab()
	errText := strings.TrimSpace(a.ai.contextError)
	if errText == "" {
		return
	}
	if a.ai.planApproved {
		a.ai.planApproved = false
		a.ai.planApprovedAt = time.Time{}
		if c := a.ai.convByID(a.ai.convID); c != nil {
			c.PlanApproved = false
			c.PlanApprovedAt = time.Time{}
		}
		a.ai.touchPlan()
	}
	a.startAgentRun(locales.AiExplainTitle(), "请分析以下终端报错输出的原因，如需要可继续检查主机状态并给出修复建议。", []string{"terminal"}, errText)
	a.ai.contextError = ""
	a.ai.touchStream()
	a.ai.touchComposer()
}

func (a *app) startAgentRun(displayQuery, promptText string, attached []string, extraErr string) {
	a.startAgentRunAt(displayQuery, promptText, attached, extraErr, -1)
}

func (a *app) startAgentRunAt(displayQuery, promptText string, attached []string, extraErr string, replaceTurnIdx int) {
	a.startAgentRunAtWithMode(displayQuery, promptText, attached, extraErr, replaceTurnIdx, nil)
}

func (a *app) startAgentRunAtWithMode(displayQuery, promptText string, attached []string, extraErr string, replaceTurnIdx int, overrideMode *aiPermissionMode) {
	a.syncAITab()
	targetTabID := a.currentAITabID()
	a.ai.showHistory.Set(false)

	if a.ai.cancel != nil {
		a.ai.cancel()
		a.ai.cancel = nil
	}
	a.ai.drainApprovals(aiApprovalDecision{})

	cfg := a.activeAIConfig()
	curConv := a.ai.convByID(a.ai.convID)
	if curConv != nil && curConv.ProviderID != "" && cfg.ID != "" && curConv.ProviderID != cfg.ID && len(a.ai.chatHistory) > 0 {
		a.isolateConversationOnProviderChange(curConv.ProviderID, cfg.ID)
		curConv = a.ai.convByID(a.ai.convID)
	}

	var redactor *ai.RedactSession
	if curConv != nil {
		if curConv.Redactor == nil {
			curConv.Redactor = a.newAIRedactSession()
			seedRedactorFromConversation(curConv.Redactor, curConv)
		}
		redactor = curConv.Redactor
		a.ai.redactor = redactor
	} else {
		if a.ai.redactor == nil {
			a.ai.redactor = a.newAIRedactSession()
		}
		redactor = a.ai.redactor
	}
	client := a.aiClientWithRedactor(redactor)
	parentCtx := a.vaultContext()
	ctx, cancel := context.WithCancel(parentCtx)

	a.ai.reqSeq++
	seq := a.ai.reqSeq
	a.ai.setLoading(true)
	a.ai.cancel = cancel
	a.ai.err = ""

	snap := a.captureAISessionSnapshot()
	if snap.hostAIPolicy == hosts.AIPolicyDisabled {
		cancel()
		a.ai.setLoading(false)
		a.ai.cancel = nil
		a.ai.err = locales.AiPolicyDisabledErr()
		a.ai.touchStream()
		a.emitAIActivity()
		return
	}
	if snap.hostAIPolicy == hosts.AIPolicyLocalOnly && !isLoopbackAIBaseURL(cfg.BaseURL) {
		cancel()
		a.ai.setLoading(false)
		a.ai.cancel = nil
		a.ai.err = locales.AiPolicyLocalOnlyErr()
		a.ai.touchStream()
		a.emitAIActivity()
		return
	}

	mode := a.ai.mode.Peek()
	if overrideMode != nil {
		mode = *overrideMode
	}
	if snap.hostAIPolicy == hosts.AIPolicyReadOnly {
		mode = aiModeObserver
	}
	redact := !a.local.DisableAIRedact
	allowRx, denyRx, redactRx := a.compiledAIRegexes()
	hostGrants := slices.Clone(a.settings.AIPermissionGrants)
	tags, ctxBlock := a.buildAttachedContextBlock(snap, attached, extraErr)
	if a.ai.contextSource != "" && extraErr != "" {
		tags = append([]string{a.ai.contextSource}, tags...)
	}
	imgs := slices.Clone(a.ai.attachedImages)
	a.ai.attachedImages = nil
	if len(imgs) > 0 {
		tags = append(tags, locales.AiImagesTag(len(imgs)))
	}

	userContent := promptText
	if ctxBlock != "" {
		userContent = ctxBlock + "\n\n用户请求：" + promptText
	}
	if redact {
		redactedUser, nRedacted := redactor.Redact(userContent)
		userContent = redactedUser
		if nRedacted > 0 {
			tags = append(tags, locales.AiRedactedTag(nRedacted))
		}
		displayQuery, _ = redactor.Redact(displayQuery)
	}
	a.ai.providerID = cfg.ID
	a.ai.prevConvSummary = ""
	a.ai.providerSwitchFrom = ""

	if replaceTurnIdx >= 0 && replaceTurnIdx < len(a.ai.turns) {
		hs := a.ai.turns[replaceTurnIdx].historyStart
		if hs >= 0 && hs <= len(a.ai.chatHistory) {
			a.ai.chatHistory = slices.Clone(a.ai.chatHistory[:hs])
		}
	}
	historyStart := len(a.ai.chatHistory)

	modelName := strings.TrimSpace(cfg.Model)
	if modelName == "" {
		modelName = strings.TrimSpace(cfg.Name)
	}

	newTurn := aiTurn{
		query:        displayQuery,
		prompt:       promptText,
		attachedIDs:  slices.Clone(attached),
		extraErr:     extraErr,
		contextTags:  tags,
		running:      true,
		startedAt:    time.Now(),
		modelName:    modelName,
		historyStart: historyStart,
	}
	newTurn.init()
	turnIdx := len(a.ai.turns)
	if replaceTurnIdx >= 0 && replaceTurnIdx < len(a.ai.turns) {
		turnIdx = replaceTurnIdx
		a.ai.turns[turnIdx] = newTurn
	} else {
		a.ai.turns = append(a.ai.turns, newTurn)
	}
	saveActiveConversation(&a.ai)
	a.ai.touchStream()
	a.ai.touchComposer()
	a.ai.touchHeader()
	a.ai.scrollToBottom()
	a.emitAIActivity()

	targetConvID := a.ai.convID
	curConv = a.ai.convByID(targetConvID)
	if curConv != nil && curConv.OutputStore == nil {
		curConv.OutputStore = ai.NewToolOutputStore()
	}
	var turnStore *ai.ToolOutputStore
	var allowedProgs map[string]bool
	if curConv != nil {
		turnStore = curConv.OutputStore
		allowedProgs = maps.Clone(curConv.SessionAllowedProgs)
	}
	if turnStore == nil {
		turnStore = ai.NewToolOutputStore()
	}

	sysMsg := ai.Message{Role: "system", Content: agentSystemPrompt(snap, mode)}
	compressed := compressChatHistory(a.ai.chatHistory)
	history := make([]ai.Message, 0, len(compressed)+2)
	history = append(history, sysMsg)
	history = append(history, compressed...)
	history = append(history, ai.Message{Role: "user", Content: userContent, Images: imgs})
	tools := append(agentToolDefinitions(), a.externalMCPToolDefinitions()...)
	if cfg.ToolsUnsupported {
		tools = nil
	}
	ctxWin := a.effectiveAIContextWindow()
	maxSteps := a.effectiveAIMaxSteps()

	updateConv := func(fn func(c *aiConversation)) {
		sess := a.aiSessionForTab(targetTabID)
		c := sess.convByID(targetConvID)
		if c == nil || seq != c.ReqSeq {
			return
		}
		fn(c)
		c.UpdatedAt = time.Now()
		if sess.convID == targetConvID {
			prevErr := sess.err
			prevTurns := len(sess.turns)
			sess.syncFromConv(c)
			if sess.err != prevErr || len(sess.turns) != prevTurns {
				sess.touchStream()
			}
		}
	}

	ensureStep := func(c *aiConversation, stepNum int) *aiStepRecord {
		if turnIdx >= len(c.Turns) {
			return nil
		}
		for _, s := range c.Turns[turnIdx].steps {
			if s.Step == stepNum {
				s.init(false)
				return s
			}
		}
		s := &aiStepRecord{Step: stepNum}
		s.init(false)
		c.Turns[turnIdx].steps = append(c.Turns[turnIdx].steps, s)
		c.Turns[turnIdx].syncSteps()
		return s
	}

	go func() {
		var mu sync.Mutex
		lastProgressPost := time.Time{}
		toolByID := map[string]*aiToolRecord{}
		turnState := &aiTurnExecState{
			localModel:     isLoopbackAIBaseURL(cfg.BaseURL),
			outputStore:    turnStore,
			sessionAllowed: allowedProgs,
			redact:         redact,
			allowRegex:     allowRx,
			denyRegex:      denyRx,
			customRedact:   redactRx,
			redactor:       redactor,
			hostGrants:     hostGrants,
		}
		defer turnState.close()

		hbDone := make(chan struct{})
		defer close(hbDone)
		if a.hasPost() {
			go func() {
				ticker := time.NewTicker(time.Second)
				defer ticker.Stop()
				for {
					select {
					case <-hbDone:
						return
					case <-ctx.Done():
						return
					case <-ticker.C:
						a.post(func() {
							a.ai.init()
							a.ai.clockTick.Update(func(n int) int { return n + 1 })
						})
					}
				}
			}()
		}

		res, err := ai.RunAgent(ctx, ai.AgentRunConfig{
			Client:           client,
			Messages:         history,
			Tools:            tools,
			MaxSteps:         maxSteps,
			ContextWindow:    ctxWin,
			EnableCompaction: true,
			IsReadOnlyTool:   isReadOnlyAgentTool,
			ExecuteToolStream: func(tctx context.Context, call ai.ToolCall, onProgress func(string)) (string, bool) {
				mu.Lock()
				rec := toolByID[call.ID]
				mu.Unlock()
				return a.executeAgentToolStream(tctx, targetConvID, seq, snap, mode, turnState, rec, call, onProgress)
			},
			OnEvent: func(ev ai.AgentEvent) {
				switch ev.Kind {
				case ai.EventCompacted:
					notice := ev.CompactedNotice
					a.post(func() {
						updateConv(func(c *aiConversation) {
							if turnIdx < len(c.Turns) {
								c.Turns[turnIdx].compactedNotice = notice
								c.Turns[turnIdx].syncStatus()
							}
						})
					})
				case ai.EventRetrying:
					notice := ev.RetryNotice
					a.post(func() {
						updateConv(func(c *aiConversation) {
							if turnIdx < len(c.Turns) {
								c.Turns[turnIdx].retryNotice = notice
								c.Turns[turnIdx].syncStatus()
							}
						})
					})
				case ai.EventStepStart:
					stepNum := ev.Step
					a.post(func() {
						updateConv(func(c *aiConversation) {
							if turnIdx < len(c.Turns) {
								c.Turns[turnIdx].retryNotice = ""
								_ = ensureStep(c, stepNum)
								c.Turns[turnIdx].syncStatus()
							}
						})
					})
				case ai.EventStepProgress:
					now := time.Now()
					mu.Lock()
					shouldPost := now.Sub(lastProgressPost) >= 45*time.Millisecond
					if shouldPost {
						lastProgressPost = now
					}
					mu.Unlock()
					if !shouldPost {
						return
					}
					stepNum := ev.Step
					th, thSec, ct, usage := ev.Thinking, ev.ThinkingSeconds, ev.Content, ev.TotalUsage
					a.post(func() {
						updateConv(func(c *aiConversation) {
							s := ensureStep(c, stepNum)
							if s == nil {
								return
							}
							prevPhase, prevKind := aiTurnActivityStatus(&c.Turns[turnIdx], c.PendingApproval)
							prevThink, prevSec := s.Thinking, s.ThinkingSeconds
							s.Thinking = th
							s.ThinkingSeconds = thSec
							s.Content = ct
							c.Turns[turnIdx].usage = usage
							s.syncContent(false)
							if th != prevThink || thSec != prevSec {
								s.syncThinking()
							}
							nextPhase, nextKind := aiTurnActivityStatus(&c.Turns[turnIdx], c.PendingApproval)
							if nextPhase != prevPhase || nextKind != prevKind {
								c.Turns[turnIdx].syncStatus()
							}
						})
					})
				case ai.EventToolStart:
					summary, args := summarizeToolCall(ev.ToolCall)
					paneLbl := locales.AiMainPane()
					if snap.paneCount > 1 && snap.paneIndex > 0 {
						paneLbl = locales.AiPaneNumber(snap.paneIndex)
					}
					mutating := !isReadOnlyAgentTool(ev.ToolCall)
					rec := &aiToolRecord{
						ID:        ev.ToolCall.ID,
						Name:      ev.ToolCall.Function.Name,
						Summary:   summary,
						Args:      args,
						Status:    toolRunning,
						StepNum:   ev.Step,
						PaneLabel: paneLbl,
						StartedAt: time.Now(),
					}
					mu.Lock()
					toolByID[ev.ToolCall.ID] = rec
					mu.Unlock()
					stepNum := ev.Step
					a.post(func() {
						updateConv(func(c *aiConversation) {
							s := ensureStep(c, stepNum)
							if s == nil {
								return
							}
							rec.init()
							s.Tools = append(s.Tools, rec)
							if mutating && turnIdx < len(c.Turns) {
								c.Turns[turnIdx].hadMutatingTool = true
							}
							s.syncTools()
							c.Turns[turnIdx].syncStatus()
						})
					})
				case ai.EventToolProgress:
					mu.Lock()
					rec := toolByID[ev.ToolCall.ID]
					mu.Unlock()
					partial := ev.ToolOutput
					a.post(func() {
						updateConv(func(c *aiConversation) {
							if rec == nil || rec.Status != toolRunning {
								return
							}
							rec.Output = partial
							rec.syncUI()
						})
					})
				case ai.EventToolDone:
					mu.Lock()
					rec := toolByID[ev.ToolCall.ID]
					mu.Unlock()
					out, isErr := ev.ToolOutput, ev.ToolError
					a.post(func() {
						updateConv(func(c *aiConversation) {
							if rec == nil {
								return
							}
							prevStatus := rec.Status
							rec.Output = out
							if rec.Status != toolDenied && rec.Status != toolUnknown && rec.Status != toolSoftGuarded {
								if isErr {
									rec.Status = toolError
								} else {
									rec.Status = toolDone
								}
							} else if rec.Status == toolUnknown && turnIdx < len(c.Turns) {
								c.Turns[turnIdx].hasUnknownOutcome = true
							}
							rec.syncUI()
							if rec.Status != prevStatus {
								if s := ensureStep(c, rec.StepNum); s != nil {
									s.syncTools()
								}
							}
							c.Turns[turnIdx].syncStatus()
						})
					})
				case ai.EventStepDone:
					stepNum := ev.Step
					th, thSec, ct, usage := ev.Thinking, ev.ThinkingSeconds, ev.Content, ev.TotalUsage
					a.post(func() {
						updateConv(func(c *aiConversation) {
							s := ensureStep(c, stepNum)
							if s == nil {
								return
							}
							s.Thinking = th
							s.ThinkingSeconds = thSec
							s.Content = ct
							c.Turns[turnIdx].usage = usage
							s.syncContent(true)
							s.syncThinking()
							c.Turns[turnIdx].syncStatus()
						})
					})
				}
			},
		})

		a.post(func() {
			canceled := ctx.Err() == context.Canceled
			cancel()
			if !a.vaultOpen() {
				return
			}
			if canceled {
				// 即使中途停止，也将已完成的工具调用与部分上下文保留并落盘，方便用户追问继续。
				// 校验 ReqSeq，避免旧请求取消回调覆写新发起重试的对话历史（stopAIConversation 会将 ReqSeq 递增 1）。
				sess := a.aiSessionForTab(targetTabID)
				if c := sess.convByID(targetConvID); c != nil && !c.Loading && (c.ReqSeq == seq || c.ReqSeq == seq+1) {
					if res != nil && len(res.Messages) > 1 {
						c.ChatHistory = ai.SanitizeMessageSequence(res.Messages[1:])
					} else {
						c.ChatHistory = append(c.ChatHistory,
							ai.Message{Role: "user", Content: userContent},
							ai.Message{Role: "assistant", Content: locales.AiTurnAborted()},
						)
					}
					if sess.convID == targetConvID {
						sess.chatHistory = c.ChatHistory
						sess.planApproved = false
						sess.planApprovedAt = time.Time{}
						sess.touchPlan()
						sess.touchHeader()
					}
					c.PlanApproved = false
					c.PlanApprovedAt = time.Time{}
					a.persistAIConversation(targetTabID, c)
					a.emitAIActivity()
				}
				return
			}
			updateConv(func(c *aiConversation) {
				c.Loading = false
				c.Cancel = nil
				c.PendingApproval = nil
				c.PendingApprovals = nil
				c.PlanApproved = false
				c.PlanApprovedAt = time.Time{}
				if turnIdx < len(c.Turns) {
					c.Turns[turnIdx].running = false
					for _, s := range c.Turns[turnIdx].steps {
						s.syncContent(true)
						s.syncThinking()
					}
				}
				if err != nil {
					msg := friendlyAIError(err)
					c.Err = msg
					if turnIdx < len(c.Turns) {
						c.Turns[turnIdx].err = msg
						c.Turns[turnIdx].syncStatus()
					}
					if sess := a.aiSessionForTab(targetTabID); sess != nil && sess.convID == targetConvID {
						sess.planApproved = false
						sess.planApprovedAt = time.Time{}
						sess.touchPlan()
					}
					a.persistAIConversation(targetTabID, c)
					a.emitAIActivity()
					return
				}
				finishConversationTurn(c, turnIdx, userContent, res)
				if turnIdx < len(c.Turns) {
					c.Turns[turnIdx].syncStatus()
				}
				a.persistAIConversation(targetTabID, c)
				if sess := a.aiSessionForTab(targetTabID); sess != nil {
					var nextPrompt string
					if len(c.QueuedPrompts) > 0 {
						nextPrompt = c.QueuedPrompts[0]
						c.QueuedPrompts = c.QueuedPrompts[1:]
						if sess.convID == targetConvID {
							sess.queuedPrompts = c.QueuedPrompts
							sess.touchComposer()
						}
					}
					if sess.convID == targetConvID {
						sess.syncFromConv(c)
						sess.touchHeader()
						if turnIdx < len(c.Turns) && len(c.Turns[turnIdx].steps) == 0 {
							sess.touchStream()
						}
					}
					a.emitAIActivity()
					if nextPrompt != "" && targetTabID == a.aiActiveTabID && sess.convID == targetConvID {
						a.startAgentRun(nextPrompt, nextPrompt, nil, "")
					}
				}
			})
		})
	}()
}

func finishConversationTurn(c *aiConversation, turnIdx int, userContent string, res *ai.AgentRunResult) {
	if c == nil || res == nil {
		return
	}
	parsed := ai.ParseMarkdown(res.FinalText)
	var cmds []string
	var explain string
	// 如果模型（或测试桩）返回经典 JSON {"explanation":..., "command":...}，转换为可渲染 Markdown
	if parsedResult := ai.ParseCommandText(res.FinalText); parsedResult != nil && (parsedResult.Command != "" || parsedResult.Explanation != "") {
		if strings.HasPrefix(strings.TrimSpace(res.FinalText), "{") {
			var md strings.Builder
			if parsedResult.Explanation != "" {
				md.WriteString(parsedResult.Explanation)
			}
			for _, cmd := range parsedResult.Commands {
				if md.Len() > 0 {
					md.WriteString("\n\n")
				}
				md.WriteString("```bash\n" + cmd + "\n```")
			}
			if turnIdx < len(c.Turns) {
				steps := c.Turns[turnIdx].steps
				if len(steps) > 0 {
					steps[len(steps)-1].Content = md.String()
					steps[len(steps)-1].syncContent(true)
				}
			}
			explain = parsedResult.Explanation
			cmds = parsedResult.Commands
		}
	}
	if len(cmds) == 0 {
		for _, blk := range parsed {
			if blk.Kind == ai.BlockCode && strings.TrimSpace(blk.Code) != "" {
				cmds = append(cmds, strings.TrimSpace(blk.Code))
			} else if blk.Kind == ai.BlockParagraph && explain == "" {
				explain = blk.Text
			}
		}
		if explain == "" {
			explain = res.FinalText
		}
	}

	c.Explanation = explain
	c.Commands = cmds
	if len(cmds) > 0 {
		c.Command = cmds[0]
	} else {
		c.Command = ""
	}
	if turnIdx < len(c.Turns) {
		c.Turns[turnIdx].explanation = explain
		c.Turns[turnIdx].commands = cmds
		c.Turns[turnIdx].usage = res.Usage
		c.Turns[turnIdx].reachedMax = res.ReachedMax
		if res.ReachedMax {
			c.Turns[turnIdx].err = locales.AiMaxStepsReached()
		}
		c.Turns[turnIdx].syncStatus()
	}

	// 将本轮消息写入上下文历史（保留多轮 tool/assistant 记录，剥离临时 system 提示）
	if len(res.Messages) > 1 {
		c.ChatHistory = append([]ai.Message(nil), res.Messages[1:]...)
	} else {
		c.ChatHistory = append(c.ChatHistory,
			ai.Message{Role: "user", Content: userContent},
			ai.Message{Role: "assistant", Content: res.FinalText},
		)
	}
}

func (a *app) stopAIRequest() {
	a.syncAITab()
	// 用户点停止只取消当轮请求与规划批准，不重置 Redactor 映射，避免续聊时 [IP_1] 碰撞。
	if c := a.ai.convByID(a.ai.convID); c != nil {
		cancelAIConversation(c)
	}
	a.ai.reqSeq++
	if a.ai.cancel != nil {
		a.ai.cancel()
		a.ai.cancel = nil
	}
	a.ai.planApproved = false
	a.ai.planApprovedAt = time.Time{}
	a.ai.touchPlan()
	a.ai.drainApprovals(aiApprovalDecision{})
	a.ai.setLoading(false)
	markPendingToolsStopped(a.ai.turns)
	a.emitAIActivity()
}

func hasDisallowedTerminalControlChar(s string) bool {
	for _, r := range s {
		if (r < 0x20 && r != '\t') || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return true
		}
	}
	return false
}

// insertCommandToTerminal 将单行命令安全填入当前激活窗格的终端，绝不自动执行（不发送回车换行）。
func (a *app) insertCommandToTerminal(cmd string) {
	a.ai.init()
	// 绝不复用已打开的 confirmDanger 状态，防止另一条高危命令跳过二次确认。
	a.insertCommandToTerminalWithConfirm(cmd, false)
}

func (a *app) insertCommandToTerminalWithConfirm(cmd string, confirmed bool) {
	a.ai.init()
	cmd = strings.TrimSpace(strings.TrimRight(cmd, "\r\n"))
	if cmd == "" {
		return
	}

	// 多行脚本或控制字符禁止直接填入终端（防止 bracketed paste 逃逸或换行直接触发执行）
	if strings.ContainsAny(cmd, "\r\n") || hasDisallowedTerminalControlChar(cmd) {
		a.toast(ui.Toast{Title: locales.AiMultilineInsertDenied()})
		return
	}

	// 高危单行命令二次拦截
	if ai.IsDangerousCommand(cmd) && !confirmed {
		a.ai.pendingCmd = cmd
		a.ai.pendingCmdSig.Set(cmd)
		a.ai.confirmDanger.Set(true)
		return
	}

	a.ai.confirmDanger.Set(false)
	a.ai.pendingCmd = ""
	a.ai.pendingCmdSig.Set("")

	t := a.current()
	if t == nil || t.focus == nil || t.focus.term == nil {
		a.toast(ui.Toast{Title: locales.AiNoActivePane()})
		return
	}
	if a.isPaneReadOnly(t.focus) {
		a.notifyReadOnlyBlocked(t.focus)
		return
	}

	// 兜底剥离所有换行符，保证绝不自动敲击回车
	safeCmd := strings.NewReplacer("\r", "", "\n", "").Replace(cmd)
	t.focus.term.Paste(safeCmd)
	a.recordCommandHistory(safeCmd, t.host.ID, tabLabel(t), "ai")
	a.toast(ui.Toast{Title: locales.AiInsertedToast()})
}

func (a *app) submitAIInput() {
	a.syncAITab()
	q := strings.TrimSpace(a.ai.query.Peek())
	if a.ai.loading {
		if q == "" {
			a.toast(ui.Toast{Title: locales.AiBusyWaitToast()})
			return
		}
		if len(a.ai.queuedPrompts) >= 5 {
			a.toast(ui.Toast{Title: locales.AiQueueFullToast()})
			return
		}
		a.ai.queuedPrompts = append(a.ai.queuedPrompts, q)
		if c := a.ai.convByID(a.ai.convID); c != nil {
			c.QueuedPrompts = a.ai.queuedPrompts
		}
		a.ai.query.Set("")
		a.ai.touchComposer()
		a.toast(ui.Toast{Title: locales.AiQueuedToast()})
		return
	}
	if strings.HasPrefix(q, "/") {
		for _, sc := range aiSlashCommands {
			if strings.EqualFold(q, sc.Cmd) {
				a.runSlashCommand(sc)
				return
			}
		}
	}
	if len(a.ai.turns) == 0 && a.ai.contextError != "" && q == "" {
		a.runAIExplain()
		return
	}
	a.runAIGenerate()
}

func (a *app) runSlashCommand(sc aiSlashCommand) {
	a.ai.init()
	a.ai.showSlash.Set(false)
	a.ai.query.Set("")
	a.ai.touchComposer()
	if sc.IsNew {
		a.newAIConversation()
		return
	}
	if sc.IsClear {
		a.clearAIChat()
		return
	}
	if sc.IsCompact {
		a.compactCurrentAIConversation()
		return
	}
	if sc.IsPlan {
		a.ai.planMode.Set(true)
		a.ai.planApproved = false
		a.ai.planAwaitingReview = false
		if c := a.ai.convByID(a.ai.convID); c != nil {
			c.PlanMode = true
			c.PlanApproved = false
			c.PlanAwaitingReview = false
		}
		a.ai.touchPlan()
		a.ai.touchComposer()
		return
	}
	for _, att := range sc.Attach {
		a.attachAIContext(att)
	}
	a.startAgentRun(sc.Cmd+" · "+sc.displayTitle(), sc.Prompt, a.ai.attachedContexts, "")
	a.ai.attachedContexts = nil
	a.ai.touchComposer()
}

func (a *app) aiTabActivity(tabID int) (running, waiting bool) {
	checkPanel := func(s *aiPanel) {
		if s == nil {
			return
		}
		if s.loading {
			running = true
		}
		if s.pendingApproval != nil {
			waiting = true
		}
		for _, c := range s.convs {
			if c == nil {
				continue
			}
			if c.Loading {
				running = true
			}
			if c.PendingApproval != nil {
				waiting = true
			}
		}
	}
	if tabID == a.aiActiveTabID {
		checkPanel(&a.ai)
		return
	}
	if s, ok := a.aiSessions[tabID]; ok {
		checkPanel(s)
	}
	return
}

func (a *app) aiGlobalPendingCount() (running, waiting, firstWaitingTabID int) {
	checkPanel := func(tid int, s *aiPanel) {
		r := false
		wCount := 0
		if s == nil {
			return
		}
		if s.loading {
			r = true
		}
		seenAp := map[*aiApproval]bool{}
		for _, ap := range s.pendingApprovals {
			if ap != nil && !seenAp[ap] {
				seenAp[ap] = true
				wCount++
			}
		}
		if s.pendingApproval != nil && !seenAp[s.pendingApproval] {
			seenAp[s.pendingApproval] = true
			wCount++
		}
		for _, c := range s.convs {
			if c == nil {
				continue
			}
			if c.Loading {
				r = true
			}
			for _, ap := range c.PendingApprovals {
				if ap != nil && !seenAp[ap] {
					seenAp[ap] = true
					wCount++
				}
			}
			if c.PendingApproval != nil && !seenAp[c.PendingApproval] {
				seenAp[c.PendingApproval] = true
				wCount++
			}
		}
		if r {
			running++
		}
		if wCount > 0 {
			waiting += wCount
			if firstWaitingTabID == 0 {
				firstWaitingTabID = tid
			}
		}
	}
	checkPanel(a.aiActiveTabID, &a.ai)
	for tid, s := range a.aiSessions {
		if tid != a.aiActiveTabID {
			checkPanel(tid, s)
		}
	}
	return
}

func (a *app) aiContextUsageInfo() (used, window, pct int) {
	window = a.effectiveAIContextWindow()
	if window <= 0 {
		window = 64000
	}
	used = ai.EstimateMessagesTokens(a.ai.chatHistory)
	if used > 0 {
		pct = min(100, max(1, used*100/window))
	}
	return
}

func (a *app) pickAIImageAttachment() {
	if len(a.ai.attachedImages) >= 3 {
		a.toast(ui.Toast{Title: locales.AiMaxImagesToast()})
		return
	}
	if a.chooseAIImage == nil {
		return
	}
	tabID := a.currentAITabID()
	go func() {
		p, err := a.chooseAIImage()
		if err != nil || strings.TrimSpace(p) == "" {
			return
		}
		ext := strings.ToLower(filepath.Ext(p))
		var mediaType string
		switch ext {
		case ".png":
			mediaType = "image/png"
		case ".jpg", ".jpeg":
			mediaType = "image/jpeg"
		case ".webp":
			mediaType = "image/webp"
		default:
			a.post(func() { a.toast(ui.Toast{Title: locales.AiImageTypeToast()}) })
			return
		}
		data, rErr := os.ReadFile(p)
		if rErr != nil {
			a.post(func() { a.toast(ui.Toast{Title: locales.AiImageReadFailed(rErr.Error())}) })
			return
		}
		if len(data) > 4<<20 {
			a.post(func() { a.toast(ui.Toast{Title: locales.AiImageTooLarge()}) })
			return
		}
		b64 := base64.StdEncoding.EncodeToString(data)
		a.post(func() {
			sess := a.aiSessionForTab(tabID)
			if len(sess.attachedImages) >= 3 {
				a.toast(ui.Toast{Title: locales.AiMaxImagesToast()})
				return
			}
			sess.attachedImages = append(sess.attachedImages, ai.ImageAttachment{
				Name:       filepath.Base(p),
				MediaType:  mediaType,
				DataBase64: b64,
			})
			sess.touchComposer()
		})
	}()
}

func (a *app) toggleAITakeover() {
	a.syncAITab()
	next := !a.ai.takeover.Peek()
	a.ai.takeover.Set(next)
	if c := a.ai.convByID(a.ai.convID); c != nil {
		c.Takeover = next
	}
	if next {
		if len(a.ai.pendingApprovals) > 0 || a.ai.pendingApproval != nil {
			a.ai.drainApprovals(aiApprovalDecision{
				approved: false,
				feedback: locales.AiTakeoverFeedback(),
			})
			if c := a.ai.convByID(a.ai.convID); c != nil {
				c.PendingApproval = nil
				c.PendingApprovals = nil
			}
		}
		if t := a.current(); t != nil && t.focus != nil {
			t.focus.termEl.Focus()
		}
		a.toast(ui.Toast{Title: locales.AiTakeoverOnToast()})
	} else {
		a.toast(ui.Toast{Title: locales.AiTakeoverOffToast()})
	}
}

func buildRedactedConversationSummary(turns []aiTurn, redactFn func(string) (string, int)) string {
	if len(turns) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(locales.AiSummaryHeader())
	start := max(0, len(turns)-4)
	for i := start; i < len(turns); i++ {
		tr := turns[i]
		q := strings.TrimSpace(tr.query)
		if redactFn != nil && q != "" {
			q, _ = redactFn(q)
		}
		ans := strings.TrimSpace(turnAnswerText(&tr))
		if redactFn != nil && ans != "" {
			ans, _ = redactFn(ans)
		}
		if len([]rune(ans)) > 220 {
			ans = string([]rune(ans)[:220]) + "…"
		}
		if q != "" {
			b.WriteString(locales.AiSummaryQ(q))
		}
		if ans != "" {
			b.WriteString(locales.AiSummaryA(ans))
		}
	}
	return strings.TrimSpace(b.String())
}

func (a *app) isolateConversationOnProviderChange(oldProviderID, newProviderID string) {
	if oldProviderID == "" || newProviderID == "" || oldProviderID == newProviderID {
		return
	}
	a.syncAITab()
	if len(a.ai.chatHistory) == 0 && len(a.ai.turns) == 0 {
		a.ai.providerID = newProviderID
		return
	}
	var redactFn func(string) (string, int)
	if !a.disableAIRedact.Load() {
		_, _, redactRx := a.compiledAIRegexes()
		redactFn = func(s string) (string, int) {
			return ai.RedactSecretsWithCustom(s, redactRx)
		}
	}
	summary := buildRedactedConversationSummary(a.ai.turns, redactFn)
	a.newAIConversation()
	a.ai.providerID = newProviderID
	a.ai.prevConvSummary = summary
	a.ai.providerSwitchFrom = oldProviderID
	a.ai.touchStream()
	a.ai.touchComposer()
}

func (a *app) togglePinAIConversation(id string) {
	a.syncAITab()
	c := a.ai.convByID(id)
	if c == nil {
		return
	}
	if !c.Pinned {
		pinnedCount := 0
		for _, item := range a.ai.convs {
			if item != nil && item.Pinned {
				pinnedCount++
			}
		}
		if pinnedCount >= 5 {
			a.toast(ui.Toast{Title: locales.AiMaxPinsToast()})
			return
		}
	}
	c.Pinned = !c.Pinned
	if a.ai.convID == id {
		a.ai.convPinned = c.Pinned
	}
	sortAIConversations(a.ai.convs)
	a.ai.touchHistory()
	a.persistAIConversation(a.currentAITabID(), c)
}

func (a *app) forkAIConversationAt(turnIdx int) {
	a.syncAITab()
	if turnIdx < 0 || turnIdx >= len(a.ai.turns) {
		return
	}
	saveActiveConversation(&a.ai)
	turnsCopy := slices.Clone(a.ai.turns[:turnIdx+1])
	for i := range turnsCopy {
		turnsCopy[i].running = false
		turnsCopy[i].statusRevSig = nil
		turnsCopy[i].stepsRevSig = nil
		turnsCopy[i].init()
	}
	var histCopy []ai.Message
	if turnIdx+1 < len(a.ai.turns) {
		end := a.ai.turns[turnIdx+1].historyStart
		if end > 0 && end <= len(a.ai.chatHistory) {
			histCopy = slices.Clone(a.ai.chatHistory[:end])
		}
	} else {
		histCopy = slices.Clone(a.ai.chatHistory)
	}
	histCopy = ai.SanitizeMessageSequence(histCopy)
	now := time.Now()
	forked := &aiConversation{
		ID:          vault.NewID(),
		Title:       locales.AiForkTitlePrefix(convTitleFromTurns(turnsCopy)),
		CreatedAt:   now,
		UpdatedAt:   now,
		Turns:       turnsCopy,
		ChatHistory: histCopy,
		Plan:        slices.Clone(a.ai.plan),
		OutputStore: ai.NewToolOutputStore(),
		Redactor:    a.ai.redactor.Clone(),
	}
	a.ai.convs = append([]*aiConversation{forked}, a.ai.convs...)
	sortAIConversations(a.ai.convs)
	loadConversationInto(&a.ai, forked)
	a.persistAIConversation(a.currentAITabID(), forked)
	a.toast(ui.Toast{Title: locales.AiForkedToast()})
}

func (a *app) compactCurrentAIConversation() {
	a.syncAITab()
	if a.ai.loading || len(a.ai.chatHistory) < 4 {
		a.toast(ui.Toast{Title: locales.AiCompactTooShort()})
		return
	}
	targetTabID := a.currentAITabID()
	targetConvID := a.ai.convID
	client := a.aiClient()
	cfg := a.activeAIConfig()
	win := ai.ModelContextWindow(cfg.Model)
	hist := slices.Clone(a.ai.chatHistory)
	beforeTokens := ai.EstimateMessagesTokens(hist)
	parentCtx := a.vaultContext()
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 45*time.Second)
		defer cancel()
		compacted, ok := ai.CompactMessages(ctx, client, hist, win/2)
		afterTokens := ai.EstimateMessagesTokens(compacted)
		a.post(func() {
			sess := a.aiSessionForTab(targetTabID)
			c := sess.convByID(targetConvID)
			if !ok || c == nil {
				a.toast(ui.Toast{Title: locales.AiCompactNoop()})
				return
			}
			c.ChatHistory = compacted
			if sess.convID == targetConvID {
				sess.chatHistory = compacted
				sess.touchHeader()
			}
			a.persistAIConversation(targetTabID, c)
			a.toast(ui.Toast{Title: locales.AiCompactDone(beforeTokens, afterTokens)})
		})
	}()
}

func (a *app) exportAIConversationMarkdown() {
	a.syncAITab()
	if len(a.ai.turns) == 0 {
		a.toast(ui.Toast{Title: locales.AiExportEmpty()})
		return
	}
	var sb strings.Builder
	title := a.ai.convTitle
	if title == "" {
		title = convTitleFromTurns(a.ai.turns)
	}
	sb.WriteString("# " + title + "\n\n")
	if cur := a.current(); cur != nil {
		sb.WriteString(locales.AiExportTarget(tabLabel(cur)))
	}
	sb.WriteString(locales.AiExportTime(time.Now().Format("2006-01-02 15:04:05")))
	if len(a.ai.plan) > 0 {
		sb.WriteString(locales.AiExportPlanHeading())
		for i, st := range a.ai.plan {
			mark := " "
			if st.Status == planCompleted {
				mark = "x"
			}
			sb.WriteString(fmt.Sprintf("%d. [%s] %s", i+1, mark, st.Title))
			if st.Note != "" {
				sb.WriteString(" — " + st.Note)
			}
			sb.WriteString("\n")
		}
		sb.WriteString("\n")
	}
	for idx, tr := range a.ai.turns {
		sb.WriteString(locales.AiExportTurnHeading(idx+1, tr.query))
		for _, st := range tr.steps {
			for _, tl := range st.Tools {
				sb.WriteString(locales.AiExportToolLine(tl.Name, tl.Summary))
			}
			if strings.TrimSpace(st.Content) != "" {
				sb.WriteString("\n" + st.Content + "\n\n")
			}
		}
	}
	content := sb.String()
	if !a.local.DisableAIRedact {
		content, _ = ai.RedactSecrets(content)
	}
	if a.chooseSavePath == nil {
		a.toast(ui.Toast{Title: locales.AiSaveDialogUnsupported(), Type: "error"})
		return
	}
	choose := a.chooseSavePath
	defaultName := "serval-ai-report-" + time.Now().Format("20060102-150405") + ".md"
	go func() {
		savePath, err := choose(defaultName)
		if err != nil || savePath == "" {
			return
		}
		wErr := os.WriteFile(savePath, []byte(content), 0600)
		a.post(func() {
			if wErr != nil {
				a.toast(ui.Toast{Title: locales.AiExportFailed(), Description: wErr.Error(), Type: "error"})
				return
			}
			a.toast(ui.Toast{Title: locales.AiExportDone(), Description: savePath})
		})
	}()
}

func (a *app) executeAIRollback(tool *aiToolRecord) {
	if tool == nil || tool.Rollback == nil || tool.Rollback.RolledBack {
		return
	}
	rb := tool.Rollback
	parentCtx := a.vaultContext()
	var client *sshconn.Client
	if !rb.IsLocal {
		t := a.tabByID(rb.TabID)
		if t != nil && a.isTabReadOnly(t) {
			a.notifyReadOnlyBlocked(readOnlyPaneInTab(t))
			return
		}
		if t != nil {
			client = t.client
		}
		if client == nil {
			a.toast(ui.Toast{Title: locales.AiRollbackDisconnected(), Type: "error"})
			return
		}
	}
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 15*time.Second)
		defer cancel()
		var err error
		if rb.IsLocal {
			if rb.Existed {
				size, mod, _, sErr := localAgentFS{}.Stat(rb.Path)
				if sErr != nil {
					err = sErr
				} else {
					err = writeLocalFileAtomic(rb.Path, []byte(rb.Before), true, size, mod.Unix(), rb.Mode)
				}
			} else {
				err = os.Remove(rb.Path)
			}
		} else {
			files, fErr := client.OpenFiles()
			if fErr != nil {
				err = fErr
			} else {
				defer files.Close()
				if rb.Existed {
					size, mod, _, sErr := files.Stat(rb.Path)
					if sErr != nil {
						err = sErr
					} else {
						err = files.WriteOrCreateFile(ctx, rb.Path, []byte(rb.Before), true, size, mod.Unix(), rb.Mode, false)
					}
				} else {
					err = files.Remove(rb.Path)
				}
			}
		}
		a.post(func() {
			if err != nil {
				a.toast(ui.Toast{Title: locales.AiRollbackFailed(), Description: err.Error(), Type: "error"})
				return
			}
			rb.RolledBack = true
			tool.syncUI()
			a.toast(ui.Toast{Title: locales.AiRollbackDone(rb.Path)})
		})
	}()
}

func (a *app) resolveAgentApproval(ap *aiApproval, dec aiApprovalDecision) {
	if ap == nil {
		return
	}
	inQueue := a.ai.pendingApproval == ap || slices.Contains(a.ai.pendingApprovals, ap)
	if !inQueue {
		return
	}
	ap.command = ap.commandText()
	ap.denyFeedback = ap.denyText()
	a.ai.removeApproval(ap)
	if c := a.ai.convByID(a.ai.convID); c != nil {
		c.removeApproval(ap)
	}
	a.ai.touchComposer()
	a.emitAIActivity()
	select {
	case ap.answer <- dec:
	default:
	}
}
