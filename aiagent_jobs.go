package main

import (
	"context"
	"fmt"
	"serval/locales"
	"strings"
	"sync"
	"time"

	"serval/core/ai"
	"serval/core/hosts"
	"serval/core/sshconn"
)

const maxAIJobLines = 4000

type aiBackgroundJob struct {
	id        string
	tabID     int
	isMCP     bool
	command   string
	startedAt time.Time
	cancel    context.CancelFunc

	mu        sync.Mutex
	done      bool
	exitCode  int
	errText   string
	lines     []string
	dropped   int
	pending   strings.Builder
	truncated bool
}

func (j *aiBackgroundJob) pushLineLocked(line string) {
	if len(j.lines) >= maxAIJobLines {
		copy(j.lines, j.lines[1:])
		j.lines[len(j.lines)-1] = line
		j.dropped++
		j.truncated = true
		return
	}
	j.lines = append(j.lines, line)
}

func (j *aiBackgroundJob) appendChunk(chunk string) {
	if chunk == "" {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.pending.WriteString(strings.ReplaceAll(chunk, "\r\n", "\n"))
	raw := j.pending.String()
	for {
		idx := strings.IndexByte(raw, '\n')
		if idx < 0 {
			break
		}
		line := raw[:idx]
		raw = raw[idx+1:]
		j.pushLineLocked(line)
	}
	j.pending.Reset()
	j.pending.WriteString(raw)
}

func (j *aiBackgroundJob) finish(exitCode int, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if rem := j.pending.String(); rem != "" {
		j.pushLineLocked(rem)
		j.pending.Reset()
	}
	j.done = true
	j.exitCode = exitCode
	if err != nil {
		j.errText = err.Error()
	}
}

func (j *aiBackgroundJob) snapshot(offset, limit int, turnState *aiTurnExecState) (done bool, exitCode int, errText string, firstLine, totalLines, startLine, endLine, redactedCount int, out string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	done = j.done
	exitCode = j.exitCode
	errText = j.errText
	firstLine = j.dropped + 1
	totalLines = j.dropped + len(j.lines)
	if offset <= 0 || offset < firstLine {
		offset = firstLine
	}
	if limit <= 0 {
		limit = 80
	}
	if limit > 200 {
		limit = 200
	}
	start := offset - firstLine
	if start >= len(j.lines) {
		return done, exitCode, errText, firstLine, totalLines, 0, 0, 0, ""
	}
	end := min(start+limit, len(j.lines))
	joined := strings.Join(j.lines[start:end], "\n")
	clean, _ := ai.StripANSIAndBidi(joined)
	if turnState != nil {
		clean, redactedCount = turnState.maybeRedactCount(clean)
		if errText != "" {
			errText = turnState.maybeRedact(errText)
		}
	}
	return done, exitCode, errText, firstLine, totalLines, firstLine + start, firstLine + end - 1, redactedCount, clean
}

type aiJobRegistry struct {
	mu   sync.Mutex
	seq  int
	jobs map[string]*aiBackgroundJob
}

func (a *app) ensureAIJobs() *aiJobRegistry {
	a.aiJobsOnce.Do(func() {
		if a.aiJobs == nil {
			a.aiJobs = &aiJobRegistry{jobs: map[string]*aiBackgroundJob{}}
		}
	})
	return a.aiJobs
}

func (a *app) startBackgroundJob(snap aiSessionSnapshot, cmd string, timeout time.Duration, isMCP bool) (string, error) {
	reg := a.ensureAIJobs()
	reg.mu.Lock()
	activeForTab := 0
	for _, jb := range reg.jobs {
		jb.mu.Lock()
		isRunning := !jb.done && jb.tabID == snap.tabID
		jb.mu.Unlock()
		if isRunning {
			activeForTab++
		}
	}
	if activeForTab >= 4 {
		reg.mu.Unlock()
		return "", fmt.Errorf("%s", locales.AiJobLimitErr())
	}
	reg.seq++
	id := fmt.Sprintf("job_%d", reg.seq)
	parentCtx := a.vaultContext()
	if timeout <= 0 || timeout > 30*time.Minute {
		timeout = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(parentCtx, timeout)
	jb := &aiBackgroundJob{
		id:        id,
		tabID:     snap.tabID,
		isMCP:     isMCP,
		command:   cmd,
		startedAt: time.Now(),
		cancel:    cancel,
	}
	reg.jobs[id] = jb
	if len(reg.jobs) > 32 {
		for k, v := range reg.jobs {
			v.mu.Lock()
			finished := v.done
			v.mu.Unlock()
			if finished && k != id {
				delete(reg.jobs, k)
				if len(reg.jobs) <= 32 {
					break
				}
			}
		}
	}
	reg.mu.Unlock()

	go func() {
		defer cancel()
		emitChunk := func(stream, chunk string) {
			if stream == "stderr" && chunk != "" {
				jb.appendChunk("[stderr] " + chunk)
				return
			}
			jb.appendChunk(chunk)
		}
		var res sshconn.ExecResult
		var err error
		if snap.isLocal {
			res, err = execLocalCommandStream(ctx, cmd, snap.liveDir, 1<<20, emitChunk)
		} else {
			memLimitKB := 0
			if ai.ShouldApplyMemorySandbox(cmd) {
				memLimitKB = 524288
				if snap.monitorStats.MemTotalBytes > 0 && float64(snap.monitorStats.MemUsedBytes)/float64(snap.monitorStats.MemTotalBytes) >= 0.80 {
					memLimitKB = 262144
				}
			}
			remoteCmd := wrapRemoteCommandWithSandbox(cmd, snap.liveDir, int(timeout.Seconds()), memLimitKB, true)
			res, err = snap.client.ExecContextStream(ctx, remoteCmd, 1<<20, emitChunk)
		}
		jb.finish(res.ExitCode, err)
	}()
	return id, nil
}

func (a *app) checkBackgroundJobAccess(ctx context.Context, jb *aiBackgroundJob, snap aiSessionSnapshot, mode aiPermissionMode, turnState *aiTurnExecState, isMCP, explicitTab, forStop bool) (string, bool) {
	if jb.isMCP != isMCP {
		return locales.AiJobNotFound(fmt.Sprintf("%q", jb.id)), true
	}
	if !isMCP && jb.tabID != snap.tabID {
		return "无权访问其他终端标签页的后台任务。", true
	}
	if isMCP && explicitTab && jb.tabID != snap.tabID {
		return "无权跨标签访问其他终端标签页的后台任务。", true
	}
	localModel := turnState != nil && turnState.localModel
	var denyMsg string
	if err := a.runMainSync(ctx, func() {
		if !a.vaultOpen() {
			denyMsg = "保险库已锁定，无法访问后台任务。"
			return
		}
		t := a.tabByID(jb.tabID)
		if t == nil {
			denyMsg = "后台任务所属终端标签已关闭。"
			return
		}
		if !aiHostAllowed(t.host.AIPolicy, localModel) {
			denyMsg = "目标主机的 AI 策略禁止访问该后台任务。"
			return
		}
		if forStop {
			if mode == aiModeObserver || t.host.AIPolicy == hosts.AIPolicyReadOnly || a.isTabReadOnly(t) {
				denyMsg = "当前处于只读观察或只读锁定状态，已阻止中止后台任务。"
				return
			}
			if sess := a.aiSessionForTab(t.id); sess != nil {
				sess.init()
				if sess.mode.Peek() == aiModeObserver || sess.takeover.Peek() {
					denyMsg = "当前会话已切换为只读观察或人工接管，已阻止中止后台任务。"
					return
				}
			}
		}
	}); err != nil {
		return "校验后台任务权限失败：" + err.Error(), true
	}
	if denyMsg != "" {
		return denyMsg, true
	}
	return "", false
}

func (a *app) pollBackgroundJob(ctx context.Context, snap aiSessionSnapshot, mode aiPermissionMode, turnState *aiTurnExecState, toolRec *aiToolRecord, isMCP, explicitTab bool, jobID string, offset, limit int) (string, bool) {
	reg := a.ensureAIJobs()
	reg.mu.Lock()
	jb := reg.jobs[strings.TrimSpace(jobID)]
	reg.mu.Unlock()
	if jb == nil {
		return locales.AiJobNotFound(fmt.Sprintf("%q", jobID)), true
	}
	if msg, denied := a.checkBackgroundJobAccess(ctx, jb, snap, mode, turnState, isMCP, explicitTab, false); denied {
		return msg, true
	}
	done, code, errText, firstLine, total, startLine, endLine, rc, out := jb.snapshot(offset, limit, turnState)
	if rc > 0 && toolRec != nil {
		_ = a.runMainSync(ctx, func() { toolRec.RedactedCount += rc; toolRec.syncUI() })
	}
	status := "running"
	if done {
		status = fmt.Sprintf("exited(%d)", code)
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("job_id=%s status=%s total_lines=%d", jb.id, status, total))
	if firstLine > 1 {
		b.WriteString(fmt.Sprintf(" earliest_line=%d", firstLine))
	}
	if startLine > 0 && endLine >= startLine {
		b.WriteString(fmt.Sprintf(" lines=%d-%d", startLine, endLine))
	}
	b.WriteString(fmt.Sprintf(" elapsed=%ds\n", int(time.Since(jb.startedAt).Seconds())))
	if errText != "" {
		b.WriteString("error: " + errText + "\n")
	}
	if out != "" {
		b.WriteString(ai.WrapUntrustedOutput("exec_poll", out))
	} else {
		b.WriteString(locales.AiJobNoNewOutput())
	}
	return strings.TrimSpace(b.String()), false
}

func (a *app) stopBackgroundJob(ctx context.Context, snap aiSessionSnapshot, mode aiPermissionMode, turnState *aiTurnExecState, isMCP, explicitTab bool, jobID string) (string, bool) {
	reg := a.ensureAIJobs()
	reg.mu.Lock()
	jb := reg.jobs[strings.TrimSpace(jobID)]
	reg.mu.Unlock()
	if jb == nil {
		return locales.AiJobNotFound(fmt.Sprintf("%q", jobID)), true
	}
	if msg, denied := a.checkBackgroundJobAccess(ctx, jb, snap, mode, turnState, isMCP, explicitTab, true); denied {
		return msg, true
	}
	if jb.cancel != nil {
		jb.cancel()
	}
	return locales.AiJobStopSent(jb.id), false
}

func (a *app) stopBackgroundJobsForTab(tabID int) {
	if tabID <= 0 {
		return
	}
	reg := a.ensureAIJobs()
	reg.mu.Lock()
	defer reg.mu.Unlock()
	for _, jb := range reg.jobs {
		if jb != nil && jb.tabID == tabID && jb.cancel != nil {
			jb.cancel()
		}
	}
}

func (a *app) stopAllBackgroundJobs() {
	reg := a.ensureAIJobs()
	reg.mu.Lock()
	defer reg.mu.Unlock()
	for _, jb := range reg.jobs {
		if jb != nil && jb.cancel != nil {
			jb.cancel()
		}
	}
	reg.jobs = map[string]*aiBackgroundJob{}
}
