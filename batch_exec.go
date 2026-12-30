package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"serval/core/hosts"
	"serval/core/sshconn"
	"serval/locales"
)

const batchExecMaxBytes = 256 << 10

var batchExecTimeouts = []int{15, 30, 60, 120}

type batchExecState int

const (
	batchExecQueued batchExecState = iota
	batchExecRunning
	batchExecOK
	batchExecNonZero
	batchExecFailed
	batchExecCanceled
)

type batchExecItem struct {
	HostID     string
	HostName   string
	Production bool
	State      batchExecState
	ExitCode   int
	Stdout     string
	Stderr     string
	Truncated  bool
	Err        string
	Duration   time.Duration
}

type batchExecTask struct {
	host     hosts.Host
	existing *sshconn.Client
	cfg      sshconn.Config
	prepErr  string
}

// batchExecPanel 保存按分组/标签并发批量执行代码片段的状态与结果（零 Token，不落盘）。
type batchExecPanel struct {
	open        *ui.Signal[bool]
	page        *ui.Signal[int] // 0: 配置页，1: 结果页
	groupFilter *ui.Signal[string]
	tagFilter   *ui.Signal[string]
	search      *ui.Signal[string]
	selected    *ui.Set[string]
	snippetID   *ui.Signal[string]
	vars        *ui.Signal[[]string]
	varValues   []*ui.Signal[string]
	timeoutSec  *ui.Signal[int]
	running     *ui.Signal[bool]
	items       *ui.Signal[[]batchExecItem]
	expanded    *ui.Set[string]
	err         *ui.Signal[string]
	confirmProd *ui.Signal[bool]

	gen                uint64
	cancel             context.CancelFunc
	lastCmd            string
	lastSnippetName    string
	confirmProdHosts   []string
	confirmTargets     []hosts.Host
	confirmCmd         string
	confirmSnippetName string
	confirmKeepOther   bool
}

func (p *batchExecPanel) init() {
	if p.open != nil {
		return
	}
	p.open = ui.NewSignal(false)
	p.page = ui.NewSignal(0)
	p.groupFilter = ui.NewSignal("")
	p.tagFilter = ui.NewSignal("")
	p.search = ui.NewSignal("")
	p.selected = ui.NewSet[string]()
	p.snippetID = ui.NewSignal("")
	p.vars = ui.NewSignalFunc[[]string](nil, slices.Equal)
	p.timeoutSec = ui.NewSignal(30)
	p.running = ui.NewSignal(false)
	p.items = ui.NewSignalFunc[[]batchExecItem](nil, nil)
	p.expanded = ui.NewSet[string]()
	p.err = ui.NewSignal("")
	p.confirmProd = ui.NewSignal(false)
}

func (p *batchExecPanel) reset() {
	p.init()
	p.open.Set(false)
	p.page.Set(0)
	p.groupFilter.Set("")
	p.tagFilter.Set("")
	p.search.Set("")
	p.selected.Clear()
	p.snippetID.Set("")
	p.vars.Set(nil)
	p.varValues = nil
	p.timeoutSec.Set(30)
	p.running.Set(false)
	p.items.Set(nil)
	p.expanded.Clear()
	p.err.Set("")
	p.confirmProd.Set(false)
	p.lastCmd = ""
	p.lastSnippetName = ""
	p.confirmProdHosts = nil
	p.confirmTargets = nil
	p.confirmCmd = ""
	p.confirmSnippetName = ""
	p.confirmKeepOther = false
}

func (a *app) cancelBatchExec() {
	p := &a.batchExec
	p.gen++
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	if p.running != nil {
		p.running.Set(false)
	}
	a.syncActivityIndicators()
}

func (a *app) closeBatchExec() {
	a.cancelBatchExec()
	a.batchExec.reset()
	a.syncActivityIndicators()
}

func (a *app) prepareBatchExecOpen() {
	a.cancelBatchExec()
	a.batchExec.reset()
	a.syncActivityIndicators()
	ordered := a.sortedSnippets()
	if len(ordered) > 0 {
		a.selectBatchExecSnippet(ordered[0].ID)
	}
}

func (a *app) openBatchExec() {
	a.prepareBatchExecOpen()
	a.batchExec.open.Set(true)
}

func (a *app) openBatchExecForGroup(group string) {
	a.prepareBatchExecOpen()
	p := &a.batchExec
	p.groupFilter.Set(group)
	for _, h := range a.allHostsInGroup(group) {
		if h.EffectiveProtocol() == hosts.ProtocolSSH {
			p.selected.Add(h.ID)
		}
	}
	p.open.Set(true)
}

func (a *app) openBatchExecForTag(tag string) {
	a.prepareBatchExecOpen()
	p := &a.batchExec
	p.tagFilter.Set(tag)
	for _, h := range a.hosts {
		if h.EffectiveProtocol() == hosts.ProtocolSSH && slices.Contains(h.Tags, tag) {
			p.selected.Add(h.ID)
		}
	}
	p.open.Set(true)
}

func (a *app) openBatchExecForSnippet(s snippet) {
	a.prepareBatchExecOpen()
	a.selectBatchExecSnippet(s.ID)
	a.batchExec.open.Set(true)
}

// selectBatchExecSnippet 切换当前选中的代码片段并按模板默认值重建变量输入信号。
// 仅在主线程事件处理或打开面板时调用，绝不在视图渲染体中调用。
func (a *app) selectBatchExecSnippet(id string) {
	p := &a.batchExec
	p.err.Set("")
	s, ok := a.snippetByID(id)
	if !ok {
		p.varValues = nil
		p.vars.Set(nil)
		p.snippetID.Set(id)
		return
	}
	names, defaults := snippetVars(s.Body)
	vals := make([]*ui.Signal[string], len(names))
	for i, name := range names {
		vals[i] = ui.NewSignal(defaults[name])
	}
	p.varValues = vals
	p.vars.Set(names)
	p.snippetID.Set(id)
}

func (a *app) batchExecVarMap() (map[string]string, error) {
	p := &a.batchExec
	names := p.vars.Peek()
	vals := make(map[string]string, len(names))
	for i, name := range names {
		v := ""
		if i < len(p.varValues) {
			v = p.varValues[i].Peek()
		}
		if v == "" {
			return nil, errors.New(locales.SnippetVarRequired(name))
		}
		vals[name] = v
	}
	return vals, nil
}

func (a *app) requestBatchExec() {
	p := &a.batchExec
	p.err.Set("")
	s, ok := a.snippetByID(p.snippetID.Peek())
	if !ok {
		p.err.Set(locales.BatchExecSelectSnippetErr())
		return
	}
	varMap, err := a.batchExecVarMap()
	if err != nil {
		p.err.Set(err.Error())
		return
	}
	cmd, err := expandSnippet(normalizeNewlines(s.Body), varMap)
	if err != nil {
		p.err.Set(err.Error())
		return
	}
	if strings.TrimSpace(cmd) == "" {
		p.err.Set(locales.BatchExecEmptyCmdErr())
		return
	}
	var targets []hosts.Host
	for _, h := range a.sshHosts() {
		if p.selected.PeekHas(h.ID) {
			targets = append(targets, h)
		}
	}
	if len(targets) == 0 {
		p.err.Set(locales.BatchExecSelectHostErr())
		return
	}
	a.requestBatchExecTargets(targets, s.Name, cmd, false)
}

// retryFailedBatchExec 仅重试上一轮非零退出、失败或已取消的主机，仍强制校验生产环境确认。
func (a *app) retryFailedBatchExec() {
	p := &a.batchExec
	if p.running.Peek() || strings.TrimSpace(p.lastCmd) == "" {
		return
	}
	var targets []hosts.Host
	for _, it := range p.items.Peek() {
		if it.State != batchExecFailed && it.State != batchExecNonZero && it.State != batchExecCanceled {
			continue
		}
		if h, ok := a.hostByID(it.HostID); ok && h.EffectiveProtocol() == hosts.ProtocolSSH {
			targets = append(targets, h)
		}
	}
	if len(targets) == 0 {
		return
	}
	a.requestBatchExecTargets(targets, p.lastSnippetName, p.lastCmd, true)
}

func (a *app) requestBatchExecTargets(targets []hosts.Host, snippetName, cmd string, keepOther bool) {
	p := &a.batchExec
	if len(targets) == 0 || strings.TrimSpace(cmd) == "" {
		return
	}
	var prodNames []string
	for _, h := range targets {
		if h.Production {
			prodNames = append(prodNames, h.Name)
		}
	}
	if len(prodNames) > 0 {
		p.confirmProdHosts = prodNames
		p.confirmTargets = slices.Clone(targets)
		p.confirmCmd = cmd
		p.confirmSnippetName = snippetName
		p.confirmKeepOther = keepOther
		p.confirmProd.Set(true)
		return
	}
	a.executeBatchSnippet(targets, snippetName, cmd, keepOther)
}

func (a *app) confirmBatchExecProd() {
	p := &a.batchExec
	targets := p.confirmTargets
	snippetName := p.confirmSnippetName
	cmd := p.confirmCmd
	keepOther := p.confirmKeepOther
	a.cancelBatchExecProd()
	if len(targets) > 0 && strings.TrimSpace(cmd) != "" {
		a.executeBatchSnippet(targets, snippetName, cmd, keepOther)
	}
}

func (a *app) cancelBatchExecProd() {
	p := &a.batchExec
	p.confirmProd.Set(false)
	p.confirmProdHosts = nil
	p.confirmTargets = nil
	p.confirmCmd = ""
	p.confirmSnippetName = ""
	p.confirmKeepOther = false
}

func friendlyBatchExecError(hostName string, err error) string {
	if err == nil {
		return ""
	}
	var changed *sshconn.HostKeyChangedError
	switch {
	case errors.As(err, &changed):
		return locales.AppHostKeyMismatch(hostName, changed.Host)
	case errors.Is(err, sshconn.ErrHostKeyRejected):
		return locales.AppHostKeyNotTrusted(hostName)
	case errors.Is(err, sshconn.ErrAuthFailed), errors.Is(err, sshconn.ErrNoAuthMethod),
		errors.Is(err, sshconn.ErrKeyEncrypted), errors.Is(err, sshconn.ErrBadPassphrase):
		return locales.BatchExecAuthErr(hostName)
	case errors.Is(err, context.DeadlineExceeded):
		return locales.BatchExecTimeoutErr()
	case errors.Is(err, context.Canceled):
		return locales.BatchExecCanceled()
	default:
		if msg := friendlySSHConnectError(hostName, err); msg != "" {
			return msg
		}
		return err.Error()
	}
}

func (a *app) executeBatchSnippet(targets []hosts.Host, snippetName, cmd string, keepOther bool) {
	p := &a.batchExec
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	p.gen++
	gen := p.gen
	vctx := a.vaultContext()
	batchCtx, cancel := context.WithCancel(vctx)
	p.cancel = cancel
	p.page.Set(1)
	p.running.Set(true)
	p.lastCmd = cmd
	p.lastSnippetName = snippetName
	p.err.Set("")
	for _, h := range targets {
		if !a.isHostReadOnly(h) {
			a.recordCommandHistory(cmd, h.ID, h.Name, "batch")
		}
	}

	timeout := time.Duration(p.timeoutSec.Peek()) * time.Second
	if timeout <= 0 {
		timeout = 30 * time.Second
	}

	targetSet := make(map[string]struct{}, len(targets))
	for _, h := range targets {
		targetSet[h.ID] = struct{}{}
	}
	var items []batchExecItem
	targetIndex := make(map[string]int, len(targets))
	if keepOther {
		items = slices.Clone(p.items.Peek())
		for i, it := range items {
			if _, retry := targetSet[it.HostID]; retry {
				items[i] = batchExecItem{
					HostID:     it.HostID,
					HostName:   it.HostName,
					Production: it.Production,
					State:      batchExecQueued,
				}
				targetIndex[it.HostID] = i
			}
		}
	}
	for _, h := range targets {
		if _, exists := targetIndex[h.ID]; !exists {
			targetIndex[h.ID] = len(items)
			items = append(items, batchExecItem{
				HostID:     h.ID,
				HostName:   h.Name,
				Production: h.Production,
				State:      batchExecQueued,
			})
		}
	}

	var runnable []batchExecTask
	for _, h := range targets {
		tk := batchExecTask{host: h}
		if a.isHostReadOnly(h) {
			tk.prepErr = locales.ReadOnlyBlockedToast(shortcutText("L"))
			idx := targetIndex[h.ID]
			items[idx].State = batchExecFailed
			items[idx].Err = tk.prepErr
			p.expanded.Add(h.ID)
			continue
		}
		for _, tb := range a.tabs {
			if !tb.local && tb.host.ID == h.ID && tb.client != nil && !tb.reconnecting {
				tk.existing = tb.client
				break
			}
		}
		if tk.existing == nil {
			cfg, _, _, _, err := a.prepareDialConfig(batchCtx, h, nil)
			if err != nil {
				tk.prepErr = friendlyBatchExecError(h.Name, err)
				idx := targetIndex[h.ID]
				items[idx].State = batchExecFailed
				items[idx].Err = tk.prepErr
				p.expanded.Add(h.ID)
			} else {
				tk.cfg = cfg
			}
		}
		if tk.prepErr == "" {
			runnable = append(runnable, tk)
		}
	}
	p.items.Set(items)
	if len(runnable) == 0 {
		p.running.Set(false)
		p.cancel = nil
		cancel()
		a.syncActivityIndicators()
		return
	}
	a.syncActivityIndicators()

	go func() {
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for _, tk := range runnable {
			wg.Add(1)
			go func(task batchExecTask) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-batchCtx.Done():
					a.post(func() {
						if !a.vaultOpen() || vctx.Err() != nil || a.batchExec.gen != gen {
							return
						}
						a.updateBatchExecItem(task.host.ID, func(it *batchExecItem) {
							it.State = batchExecCanceled
							it.Err = locales.BatchExecCanceled()
						}, false)
					})
					return
				}
				if batchCtx.Err() != nil {
					a.post(func() {
						if !a.vaultOpen() || vctx.Err() != nil || a.batchExec.gen != gen {
							return
						}
						a.updateBatchExecItem(task.host.ID, func(it *batchExecItem) {
							it.State = batchExecCanceled
							it.Err = locales.BatchExecCanceled()
						}, false)
					})
					return
				}
				a.post(func() {
					if !a.vaultOpen() || vctx.Err() != nil || a.batchExec.gen != gen {
						return
					}
					a.updateBatchExecItem(task.host.ID, func(it *batchExecItem) {
						it.State = batchExecRunning
						it.Err = ""
					}, false)
				})

				start := time.Now()
				client := task.existing
				if client == nil {
					dialCtx, dialCancel := context.WithTimeout(batchCtx, 20*time.Second)
					c, err := sshconn.Dial(dialCtx, task.cfg)
					dialCancel()
					if err != nil {
						st := batchExecFailed
						msg := friendlyBatchExecError(task.host.Name, err)
						if errors.Is(err, context.Canceled) || batchCtx.Err() != nil {
							st = batchExecCanceled
							msg = locales.BatchExecCanceled()
						}
						dur := time.Since(start)
						a.post(func() {
							if !a.vaultOpen() || vctx.Err() != nil || a.batchExec.gen != gen {
								return
							}
							a.updateBatchExecItem(task.host.ID, func(it *batchExecItem) {
								it.State = st
								it.Err = msg
								it.Duration = dur
							}, st == batchExecFailed)
						})
						return
					}
					defer c.Close()
					client = c
				}

				execCtx, execCancel := context.WithTimeout(batchCtx, timeout)
				res, err := client.ExecContext(execCtx, cmd, batchExecMaxBytes)
				execCancel()
				dur := time.Since(start)
				if err != nil {
					st := batchExecFailed
					msg := friendlyBatchExecError(task.host.Name, err)
					if errors.Is(err, context.Canceled) || batchCtx.Err() != nil {
						st = batchExecCanceled
						msg = locales.BatchExecCanceled()
					}
					a.post(func() {
						if !a.vaultOpen() || vctx.Err() != nil || a.batchExec.gen != gen {
							return
						}
						a.updateBatchExecItem(task.host.ID, func(it *batchExecItem) {
							it.State = st
							it.Err = msg
							it.Duration = dur
						}, st == batchExecFailed)
					})
					return
				}

				st := batchExecOK
				expand := false
				if res.ExitCode != 0 {
					st = batchExecNonZero
					expand = true
				}
				a.post(func() {
					if !a.vaultOpen() || vctx.Err() != nil || a.batchExec.gen != gen {
						return
					}
					a.updateBatchExecItem(task.host.ID, func(it *batchExecItem) {
						it.State = st
						it.ExitCode = res.ExitCode
						it.Stdout = res.Stdout
						it.Stderr = res.Stderr
						it.Truncated = res.Truncated
						it.Err = ""
						it.Duration = dur
					}, expand)
				})
			}(tk)
		}
		wg.Wait()
		a.post(func() {
			if !a.vaultOpen() || vctx.Err() != nil || a.batchExec.gen != gen {
				return
			}
			a.batchExec.running.Set(false)
			a.batchExec.cancel = nil
			a.syncActivityIndicators()
		})
	}()
}

func (a *app) updateBatchExecItem(hostID string, fn func(*batchExecItem), autoExpand bool) {
	p := &a.batchExec
	next := slices.Clone(p.items.Peek())
	for i := range next {
		if next[i].HostID == hostID {
			fn(&next[i])
			break
		}
	}
	p.items.Set(next)
	a.syncActivityIndicators()
	if autoExpand {
		p.expanded.Add(hostID)
	}
}

func batchExecSummaryCounts(items []batchExecItem) (total, okCount, nonZero, failed, canceled int) {
	total = len(items)
	for _, it := range items {
		switch it.State {
		case batchExecOK:
			okCount++
		case batchExecNonZero:
			nonZero++
		case batchExecFailed:
			failed++
		case batchExecCanceled:
			canceled++
		}
	}
	return
}

func formatBatchExecDuration(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}

func formatBatchExecHostOutput(it batchExecItem) string {
	var b strings.Builder
	if it.Stdout != "" {
		b.WriteString(it.Stdout)
		if !strings.HasSuffix(it.Stdout, "\n") {
			b.WriteByte('\n')
		}
	}
	if it.Stderr != "" {
		if b.Len() > 0 {
			b.WriteString("\n[stderr]\n")
		} else {
			b.WriteString("[stderr]\n")
		}
		b.WriteString(it.Stderr)
		if !strings.HasSuffix(it.Stderr, "\n") {
			b.WriteByte('\n')
		}
	}
	if it.Err != "" {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(it.Err)
		b.WriteByte('\n')
	}
	if it.Truncated {
		b.WriteString(locales.BatchExecTruncatedNote())
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

func (a *app) formatBatchExecReport() string {
	p := &a.batchExec
	items := p.items.Peek()
	total, okCount, nonZero, failed, canceled := batchExecSummaryCounts(items)
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s\n", locales.BatchExecTitle(), p.lastSnippetName)
	fmt.Fprintf(&b, "%s\n\n", locales.BatchExecReportSummary(total, okCount, nonZero, failed, canceled))
	for _, it := range items {
		stateText := batchExecStateLabel(it.State, it.ExitCode)
		if dur := formatBatchExecDuration(it.Duration); dur != "" {
			fmt.Fprintf(&b, "=== %s [%s, %s] ===\n", it.HostName, stateText, dur)
		} else {
			fmt.Fprintf(&b, "=== %s [%s] ===\n", it.HostName, stateText)
		}
		if out := formatBatchExecHostOutput(it); out != "" {
			b.WriteString(out)
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

func batchExecStateLabel(st batchExecState, exitCode int) string {
	switch st {
	case batchExecRunning:
		return locales.BatchExecStatusRunning()
	case batchExecOK:
		return locales.BatchExecStatusOK()
	case batchExecNonZero:
		return locales.BatchExecStatusNonZero(exitCode)
	case batchExecFailed:
		return locales.BatchExecStatusFailed()
	case batchExecCanceled:
		return locales.BatchExecStatusCanceled()
	default:
		return locales.BatchExecStatusQueued()
	}
}
