package ai

import (
	"bytes"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// RiskLevel 表示命令或文件操作的安全风险等级。
type RiskLevel uint8

const (
	RiskReadOnly  RiskLevel = iota // 纯只读安全探测
	RiskNormal                     // 常规命令（非只读但未命中高危规则）
	RiskDangerous                  // 高危破坏性操作或无法静态解析
	RiskBlocked                    // 命中自定义 Denylist 强制拦截
)

// SafetyOptions 控制命令静态安全分析的可选上下文规则。
type SafetyOptions struct {
	IsWindows  bool
	Production bool
	AllowRegex []*regexp.Regexp
	DenyRegex  []*regexp.Regexp
}

// CommandRisk 描述命令静态安全分析的完整结论，用于权限门控与审批卡片风险展示。
type CommandRisk struct {
	Level           RiskLevel
	Reasons         []string
	AllowScope      string
	ParseFailed     bool
	HasControlChars bool
	SoftGuardReason string
	SoftGuardHint   string
	IsHeavyScan     bool
}

// AnalyzeExecCommand 对即将执行的命令进行结构化静态安全分析（Fail-Closed）。
func AnalyzeExecCommand(cmd string, opts SafetyOptions) CommandRisk {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return CommandRisk{Level: RiskReadOnly}
	}
	var reasons []string
	_, hasCtrl := EscapeSuspiciousForDisplay(trimmed)
	if hasCtrl {
		reasons = append(reasons, "命令包含不可见控制字符或双向文本欺骗字符")
	}

	normalized := strings.ReplaceAll(trimmed, "\\\r\n", "")
	normalized = strings.ReplaceAll(normalized, "\\\n", "")

	for _, re := range opts.DenyRegex {
		if re != nil && (re.MatchString(trimmed) || re.MatchString(normalized)) {
			reasons = append(reasons, "命中自定义禁止规则："+re.String())
			return CommandRisk{
				Level:           RiskBlocked,
				Reasons:         reasons,
				HasControlChars: hasCtrl,
			}
		}
	}

	var dangerous bool
	var parseFailed bool
	if opts.IsWindows {
		dangerous, reasons = analyzeWindowsCommand(normalized, reasons)
		if !dangerous {
			d, pf, r := analyzeScriptASTDetailed(normalized, 0)
			if !pf {
				dangerous = d
				reasons = append(reasons, r...)
			}
		}
		if hasCtrl {
			dangerous = true
			reasons = append([]string{"命令包含不可见控制字符或双向文本欺骗字符"}, reasons...)
		}
	} else {
		dangerous, parseFailed, reasons = analyzeScriptASTDetailed(normalized, 0)
		if hasCtrl {
			dangerous = true
			reasons = append([]string{"命令包含不可见控制字符或双向文本欺骗字符"}, reasons...)
		}
	}

	if dangerous {
		return CommandRisk{
			Level:           RiskDangerous,
			Reasons:         dedupStrings(reasons),
			ParseFailed:     parseFailed,
			HasControlChars: hasCtrl,
		}
	}

	var softReason, softHint string
	var heavyScan bool
	if !opts.IsWindows {
		if f, pErr := parseBashScript(normalized); pErr == nil && f != nil {
			softReason, softHint, heavyScan = analyzeResourceSoftGuard(f)
		}
	}

	// 自定义 AllowRegex 仅对单条简单语句生效，防止 `systemctl status nginx; evil` 被前缀正则整体放行。
	if segments, ok := parseSimpleSegmentsAST(normalized); ok && len(segments) == 1 {
		for _, re := range opts.AllowRegex {
			if re != nil && re.MatchString(trimmed) {
				return CommandRisk{
					Level:           RiskReadOnly,
					AllowScope:      SessionAllowScope(trimmed, opts.Production),
					SoftGuardReason: softReason,
					SoftGuardHint:   softHint,
					IsHeavyScan:     heavyScan,
				}
			}
		}
	}

	if !opts.IsWindows && IsReadOnlyProbeCommand(trimmed) {
		return CommandRisk{
			Level:           RiskReadOnly,
			AllowScope:      SessionAllowScope(trimmed, opts.Production),
			SoftGuardReason: softReason,
			SoftGuardHint:   softHint,
			IsHeavyScan:     heavyScan,
		}
	}

	return CommandRisk{
		Level:           RiskNormal,
		AllowScope:      SessionAllowScope(trimmed, opts.Production),
		SoftGuardReason: softReason,
		SoftGuardHint:   softHint,
		IsHeavyScan:     heavyScan,
	}
}

func dedupStrings(in []string) []string {
	if len(in) <= 1 {
		return in
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

var windowsWordRegex = map[string]*regexp.Regexp{
	"iex": regexp.MustCompile(`(^|[\s;|&(])iex([\s;|&)]|$)`),
	"irm": regexp.MustCompile(`(^|[\s;|&(])irm([\s;|&)]|$)`),
	"iwr": regexp.MustCompile(`(^|[\s;|&(])iwr([\s;|&)]|$)`),
	"enc": regexp.MustCompile(`\s-(e|ec|en|encodedcommand)(\s|$)`),
	"ri":  regexp.MustCompile(`(^|[\s;|&(])ri\s+.*(-r\b|-recurse\b|-fo\b|-force\b)`),
}

func analyzeWindowsCommand(cmd string, reasons []string) (bool, []string) {
	// 先移除 PowerShell 反引号逃逸符，防止 `I`nvoke-`E`xpression 混淆绕过。
	low := strings.ToLower(strings.ReplaceAll(cmd, "`", ""))
	dangerous := false
	checks := []struct {
		needle string
		reason string
	}{
		{"-encodedcommand", "PowerShell 编码执行 (-EncodedCommand)"},
		{" -enc ", "PowerShell 编码执行 (-enc)"},
		{"invoke-expression", "PowerShell 动态代码执行 (Invoke-Expression)"},
		{"remove-item", "PowerShell 递归/强制删除 (Remove-Item)"},
		{"start-process", "PowerShell 启动外部进程 (Start-Process)"},
		{"set-executionpolicy", "修改 PowerShell 执行策略 (Set-ExecutionPolicy)"},
		{"stop-computer", "关闭系统 (Stop-Computer)"},
		{"restart-computer", "重启系统 (Restart-Computer)"},
		{"clear-eventlog", "清理系统事件日志 (Clear-EventLog)"},
		{"reg delete", "删除注册表项 (reg delete)"},
		{"bcdedit", "修改启动配置 (bcdedit)"},
		{"schtasks /delete", "删除计划任务 (schtasks /delete)"},
		{"net user ", "修改系统账户 (net user)"},
		{"net localgroup", "修改本地用户组 (net localgroup)"},
		{"icacls", "修改文件权限 (icacls)"},
		{"takeown", "获取文件所有权 (takeown)"},
		{"certutil", "高风险系统工具 (certutil)"},
		{"bitsadmin", "高风险下载/执行工具 (bitsadmin)"},
		{"diskpart", "磁盘分区操作 (diskpart)"},
		{"format ", "格式化磁盘 (format)"},
	}
	for _, ck := range checks {
		if strings.Contains(low, ck.needle) {
			dangerous = true
			reasons = append(reasons, ck.reason)
		}
	}
	if windowsWordRegex["iex"].MatchString(low) {
		dangerous = true
		reasons = append(reasons, "PowerShell 动态代码执行别名 (iex)")
	}
	if windowsWordRegex["irm"].MatchString(low) || windowsWordRegex["iwr"].MatchString(low) {
		dangerous = true
		reasons = append(reasons, "PowerShell 网络请求命令 (irm/iwr)")
	}
	if windowsWordRegex["enc"].MatchString(low) {
		dangerous = true
		reasons = append(reasons, "PowerShell 编码执行 (-e/-ec/-en)")
	}
	if windowsWordRegex["ri"].MatchString(low) {
		dangerous = true
		reasons = append(reasons, "PowerShell 递归/强制删除别名 (ri)")
	}
	if strings.Contains(low, "cmd /c") || strings.Contains(low, "cmd.exe /c") {
		dangerous = true
		reasons = append(reasons, "cmd /c 动态命令执行")
	}
	if (strings.Contains(low, "powershell") || strings.Contains(low, "pwsh")) &&
		(strings.Contains(low, " -c ") || strings.Contains(low, " -command ") || strings.Contains(low, " -f ") || strings.Contains(low, " -file ")) {
		dangerous = true
		reasons = append(reasons, "嵌套 PowerShell 执行")
	}
	if (strings.Contains(low, "del ") || strings.Contains(low, "erase ")) && strings.Contains(low, "/s") {
		dangerous = true
		reasons = append(reasons, "Windows 递归删除文件 (del/erase /s)")
	}
	if (strings.Contains(low, "rd ") || strings.Contains(low, "rmdir ")) && strings.Contains(low, "/s") {
		dangerous = true
		reasons = append(reasons, "Windows 递归删除目录 (rmdir /s)")
	}
	return dangerous, reasons
}

func parseBashScript(script string) (*syntax.File, error) {
	p := syntax.NewParser(syntax.Variant(syntax.LangBash))
	return p.Parse(strings.NewReader(script), "")
}

func decodeANSICWord(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			esc := s[i+1]
			switch esc {
			case 'n':
				b.WriteByte('\n')
				i++
			case 'r':
				b.WriteByte('\r')
				i++
			case 't':
				b.WriteByte('\t')
				i++
			case '\\', '\'', '"':
				b.WriteByte(esc)
				i++
			case 'x':
				if i+3 < len(s) {
					if v, err := strconv.ParseUint(s[i+2:i+4], 16, 8); err == nil {
						b.WriteByte(byte(v))
						i += 3
						continue
					}
				}
				b.WriteByte(esc)
				i++
			default:
				b.WriteByte(esc)
				i++
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func unescapeShellLit(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			b.WriteByte(s[i+1])
			i++
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func wordPartToString(part syntax.WordPart) string {
	switch p := part.(type) {
	case *syntax.Lit:
		return unescapeShellLit(p.Value)
	case *syntax.SglQuoted:
		if p.Dollar {
			return decodeANSICWord(p.Value)
		}
		return p.Value
	case *syntax.DblQuoted:
		var b strings.Builder
		for _, sub := range p.Parts {
			b.WriteString(wordPartToString(sub))
		}
		return b.String()
	default:
		var buf bytes.Buffer
		_ = syntax.NewPrinter().Print(&buf, part)
		return buf.String()
	}
}

func wordToString(w *syntax.Word) string {
	if w == nil {
		return ""
	}
	var b strings.Builder
	for _, part := range w.Parts {
		b.WriteString(wordPartToString(part))
	}
	return b.String()
}

func wordHasSubst(w *syntax.Word) bool {
	if w == nil {
		return false
	}
	found := false
	syntax.Walk(w, func(n syntax.Node) bool {
		if found {
			return false
		}
		switch n.(type) {
		case *syntax.CmdSubst, *syntax.ProcSubst, *syntax.ArithmExp:
			found = true
			return false
		}
		return true
	})
	return found
}

func isDigitsOrDash(s string) bool {
	if s == "-" {
		return true
	}
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isWriteSyntaxRedir(r *syntax.Redirect) bool {
	if r == nil {
		return false
	}
	switch r.Op {
	case syntax.RdrOut, syntax.AppOut, syntax.RdrClob, syntax.RdrAll, syntax.AppAll, syntax.RdrInOut:
		return true
	case syntax.DplOut:
		return !isDigitsOrDash(wordToString(r.Word))
	}
	return false
}

// IsDangerousCommand 通过 mvdan.cc/sh/v3/syntax 完整 Bash AST 识别高危命令，
// 能穿透函数、heredoc、if/for/while/子shell/命令组与引号转义。
func IsDangerousCommand(cmd string) bool {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return false
	}
	if strings.ContainsAny(trimmed, "\r\n") {
		return true
	}
	return isDangerousScriptAST(trimmed, 0)
}

// IsDangerousExecCommand 判断 ssh_exec 传入的命令是否高危。
// 折叠 POSIX 续行（\\\n -> ""）后使用完整 Bash AST 对整段脚本做安全检查。
func IsDangerousExecCommand(cmd string) bool {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return false
	}
	normalized := strings.ReplaceAll(trimmed, "\\\r\n", "")
	normalized = strings.ReplaceAll(normalized, "\\\n", "")
	return isDangerousScriptAST(normalized, 0)
}

func isDangerousScriptAST(script string, depth int) bool {
	dangerous, _, _ := analyzeScriptASTDetailed(script, depth)
	return dangerous
}

func wordHasDynamicCommand(w *syntax.Word) bool {
	if w == nil {
		return false
	}
	found := false
	syntax.Walk(w, func(n syntax.Node) bool {
		if found {
			return false
		}
		switch n.(type) {
		case *syntax.ParamExp, *syntax.CmdSubst, *syntax.ProcSubst:
			found = true
			return false
		}
		return true
	})
	return found
}

func wordHasProcSubst(w *syntax.Word) bool {
	if w == nil {
		return false
	}
	found := false
	syntax.Walk(w, func(n syntax.Node) bool {
		if found {
			return false
		}
		if _, ok := n.(*syntax.ProcSubst); ok {
			found = true
			return false
		}
		return true
	})
	return found
}

func wordHasOutputProcSubst(w *syntax.Word) bool {
	if w == nil {
		return false
	}
	found := false
	syntax.Walk(w, func(n syntax.Node) bool {
		if found {
			return false
		}
		if ps, ok := n.(*syntax.ProcSubst); ok && ps.Op == syntax.CmdOut {
			found = true
			return false
		}
		return true
	})
	return found
}

func isEnvSplitArg(a string) bool {
	if a == "-S" || a == "--split-string" || strings.HasPrefix(a, "--split-string=") {
		return true
	}
	if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsRune(a[1:], 'S') {
		return true
	}
	return false
}

func extractEnvSplitPayload(args []string) (string, bool) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		var payload string
		var rest []string
		switch {
		case a == "-S" || a == "--split-string":
			if i+1 >= len(args) {
				return "", false
			}
			payload = args[i+1]
			rest = args[i+2:]
		case strings.HasPrefix(a, "--split-string="):
			payload = strings.TrimPrefix(a, "--split-string=")
			rest = args[i+1:]
		case strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--"):
			if sIdx := strings.IndexByte(a[1:], 'S'); sIdx >= 0 {
				after := a[1+sIdx+1:]
				if after != "" {
					payload = after
					rest = args[i+1:]
				} else {
					if i+1 >= len(args) {
						return "", false
					}
					payload = args[i+1]
					rest = args[i+2:]
				}
			} else {
				continue
			}
		default:
			continue
		}
		if len(rest) > 0 {
			// env -S 后若还有额外位置参数，会作为 argv 追加到拆出的命令之后（如 env -S "rm" "/etc/passwd"）。
			var b strings.Builder
			b.WriteString(payload)
			for _, tok := range rest {
				b.WriteByte(' ')
				b.WriteString("'")
				b.WriteString(strings.ReplaceAll(tok, "'", "'\\''"))
				b.WriteString("'")
			}
			return b.String(), true
		}
		return payload, true
	}
	return "", false
}

func isDangerousSubCommand(tokens []string, depth int) (bool, []string) {
	idx := skipCommandWrappers(tokens)
	if idx >= len(tokens) {
		return false, nil
	}
	prog := normalizeProgName(tokens[idx])
	args := tokens[idx+1:]
	if isShellProg(prog) {
		if body, ok := extractShellInlineCmd(args); ok {
			if d, _, r := analyzeScriptASTDetailed(body, depth+1); d {
				return true, r
			}
			return false, nil
		}
		return true, []string{"子命令调用 Shell 执行动态输入（" + prog + "）"}
	}
	if isInterpreterProg(prog) {
		return true, []string{"子命令调用解释器（" + prog + "）"}
	}
	if prog == "env" {
		if slices.ContainsFunc(args, isEnvSplitArg) {
			payload, ok := extractEnvSplitPayload(args)
			if !ok {
				return true, []string{"env -S 无法静态解析"}
			}
			if d, _, r := analyzeScriptASTDetailed(payload, depth+1); d {
				return true, r
			}
		}
	}
	if isDangerousInvocation(prog, args) {
		return true, []string{"批量调用高危命令：" + prog}
	}
	return false, nil
}

func isVersionedPrefix(prog, base string) bool {
	if prog == base {
		return true
	}
	if !strings.HasPrefix(prog, base) {
		return false
	}
	rest := prog[len(base):]
	hasDigit := false
	for _, r := range rest {
		if r >= '0' && r <= '9' {
			hasDigit = true
			continue
		}
		if r == '.' {
			continue
		}
		return false
	}
	return hasDigit
}

var reAwkSystem = regexp.MustCompile(`(?i)\bsystem\s*\(|\|\s*getline\b|\|\s*"`)

func hasInterpreterInlineExec(prog string, args []string) bool {
	switch {
	case isVersionedPrefix(prog, "python"):
		for _, a := range args {
			if a == "--" {
				break
			}
			if a == "-c" || (strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsRune(a[1:], 'c')) {
				return true
			}
		}
	case isVersionedPrefix(prog, "perl"):
		for _, a := range args {
			if a == "--" {
				break
			}
			if a == "-e" || a == "-E" || (strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsAny(a[1:], "eE")) {
				return true
			}
		}
	case isVersionedPrefix(prog, "ruby"):
		for _, a := range args {
			if a == "--" {
				break
			}
			if a == "-e" || (strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsRune(a[1:], 'e')) {
				return true
			}
		}
	case prog == "node":
		for _, a := range args {
			if a == "--" {
				break
			}
			if a == "-e" || a == "--eval" || a == "-p" || a == "--print" ||
				strings.HasPrefix(a, "--eval=") || strings.HasPrefix(a, "--print=") {
				return true
			}
		}
	case isVersionedPrefix(prog, "php"):
		for _, a := range args {
			if a == "--" {
				break
			}
			if a == "-r" {
				return true
			}
		}
	case prog == "awk" || prog == "gawk" || prog == "mawk":
		joined := strings.Join(args, " ")
		if reAwkSystem.MatchString(joined) {
			return true
		}
	}
	return false
}

func analyzeScriptASTDetailed(script string, depth int) (dangerous bool, parseFailed bool, reasons []string) {
	if depth > 16 {
		return true, false, []string{"嵌套脚本深度超过安全阈值"}
	}
	if strings.Contains(script, ":(){") && strings.Contains(script, ":|:&") {
		return true, false, []string{"检测到 Fork 炸弹模式"}
	}

	file, err := parseBashScript(script)
	if err != nil || file == nil {
		// Fail-Closed：无法通过 Bash AST 静态解析的脚本一律按高危拦截，防止语法绕过。
		return true, true, []string{"命令语法无法静态解析（按高危拦截，请人工核对）"}
	}

	pipeDownstream := map[*syntax.Stmt]bool{}

	syntax.Walk(file, func(node syntax.Node) bool {
		if dangerous || node == nil {
			return false
		}
		switch n := node.(type) {
		case *syntax.BinaryCmd:
			if n.Op == syntax.Pipe || n.Op == syntax.PipeAll {
				if n.Y != nil {
					pipeDownstream[n.Y] = true
				}
			}
		case *syntax.Stmt:
			var stmtProg string
			if call, ok := n.Cmd.(*syntax.CallExpr); ok {
				tokens := callExprTokens(call)
				idx := skipCommandWrappers(tokens)
				if idx < len(tokens) {
					stmtProg = normalizeProgName(tokens[idx])
				}
			}
			for _, r := range n.Redirs {
				if isWriteSyntaxRedir(r) && isDangerousTargetPath(wordToString(r.Word)) {
					dangerous = true
					reasons = append(reasons, "重定向写入系统敏感路径或设备："+wordToString(r.Word))
					return false
				}
				if isShellProg(stmtProg) || isInterpreterProg(stmtProg) {
					switch r.Op {
					case syntax.WordHdoc:
						if isShellProg(stmtProg) && !wordHasSubst(r.Word) && !wordHasDynamicCommand(r.Word) {
							if d, pf, rr := analyzeScriptASTDetailed(wordToString(r.Word), depth+1); d {
								dangerous = true
								parseFailed = parseFailed || pf
								reasons = append(reasons, rr...)
								return false
							}
						} else {
							dangerous = true
							reasons = append(reasons, "向 Shell/解释器传入 here-string 执行（"+stmtProg+"）")
							return false
						}
					case syntax.Hdoc, syntax.DashHdoc:
						if isShellProg(stmtProg) && r.Hdoc != nil {
							if d, pf, rr := analyzeScriptASTDetailed(wordToString(r.Hdoc), depth+1); d {
								dangerous = true
								parseFailed = parseFailed || pf
								reasons = append(reasons, rr...)
								return false
							}
						} else {
							dangerous = true
							reasons = append(reasons, "向 Shell/解释器传入 heredoc 执行（"+stmtProg+"）")
							return false
						}
					case syntax.RdrIn:
						if wordHasSubst(r.Word) {
							dangerous = true
							reasons = append(reasons, "向 Shell/解释器输入进程或命令替换（"+stmtProg+"）")
							return false
						}
					}
				}
			}
			if stmtProg != "" && pipeDownstream[n] && (isShellProg(stmtProg) || isInterpreterProg(stmtProg)) {
				dangerous = true
				reasons = append(reasons, "管道直接输入到 Shell 或解释器执行（"+stmtProg+"）")
				return false
			}
		case *syntax.CallExpr:
			tokens := callExprTokens(n)
			idx := skipCommandWrappers(tokens)
			if idx >= len(tokens) {
				return true
			}
			// 检测动态命令名（例如 c=rm; $c -rf /），避免变量展开绕过静态检查。
			if argIdx := idx - len(n.Assigns); argIdx >= 0 && argIdx < len(n.Args) {
				if wordHasDynamicCommand(n.Args[argIdx]) {
					dangerous = true
					reasons = append(reasons, "命令名包含动态变量或替换，无法静态验证")
					return false
				}
			}
			prog := normalizeProgName(tokens[idx])
			args := tokens[idx+1:]
			if prog == "env" && slices.ContainsFunc(args, isEnvSplitArg) {
				payload, ok := extractEnvSplitPayload(args)
				if !ok {
					dangerous = true
					reasons = append(reasons, "env -S 参数无法静态解析")
					return false
				}
				if d, pf, r := analyzeScriptASTDetailed(payload, depth+1); d {
					dangerous = true
					parseFailed = parseFailed || pf
					reasons = append(reasons, r...)
					return false
				}
				// env -S 自身承载整段子命令，继续检测剩余参数中的高危命令。
			}
			if isShellProg(prog) || prog == "source" || prog == "." || isInterpreterProg(prog) {
				for _, w := range n.Args {
					if wordHasProcSubst(w) {
						dangerous = true
						reasons = append(reasons, "参数包含进程替换，无法静态验证（"+prog+"）")
						return false
					}
				}
				if isShellProg(prog) {
					if body, ok := extractShellInlineCmd(args); ok {
						if d, pf, r := analyzeScriptASTDetailed(body, depth+1); d {
							dangerous = true
							parseFailed = parseFailed || pf
							reasons = append(reasons, r...)
							return false
						}
					}
				}
			}
			for _, w := range n.Args {
				if wordHasOutputProcSubst(w) {
					syntax.Walk(w, func(sn syntax.Node) bool {
						ps, ok := sn.(*syntax.ProcSubst)
						if !ok || ps.Op != syntax.CmdOut {
							return true
						}
						for _, st := range ps.Stmts {
							if c, ok := st.Cmd.(*syntax.CallExpr); ok {
								toks := callExprTokens(c)
								cIdx := skipCommandWrappers(toks)
								if cIdx < len(toks) {
									target := normalizeProgName(toks[cIdx])
									if isShellProg(target) || isInterpreterProg(target) {
										dangerous = true
										reasons = append(reasons, "输出进程替换直接执行 Shell 或解释器（"+target+"）")
										return false
									}
								}
							}
						}
						return true
					})
					if dangerous {
						return false
					}
				}
			}
			if prog == "su" {
				if body, ok := extractShellInlineCmd(args); ok {
					if d, pf, r := analyzeScriptASTDetailed(body, depth+1); d {
						dangerous = true
						parseFailed = parseFailed || pf
						reasons = append(reasons, r...)
						return false
					}
				}
			}
			if prog == "eval" && len(args) > 0 {
				if d, pf, r := analyzeScriptASTDetailed(strings.Join(args, " "), depth+1); d {
					dangerous = true
					parseFailed = parseFailed || pf
					reasons = append(reasons, r...)
					return false
				}
			}
			if hasInterpreterInlineExec(prog, args) {
				dangerous = true
				reasons = append(reasons, "检测到解释器内联代码执行："+prog)
				return false
			}
			if prog == "xargs" && len(args) > 0 {
				xIdx := skipFlagsWithArgs(args, map[string]bool{
					"-I": true, "-n": true, "-P": true, "-d": true, "-L": true, "-s": true,
					"-a": true, "-E": true, "-J": true, "--arg-file": true, "--eof": true,
				})
				if xIdx < len(args) {
					if d, r := isDangerousSubCommand(args[xIdx:], depth); d {
						dangerous = true
						reasons = append(reasons, r...)
						return false
					}
				}
			}
			if prog == "find" {
				for i, a := range args {
					low := strings.ToLower(a)
					if (low == "-exec" || low == "-execdir" || low == "-ok" || low == "-okdir") && i+1 < len(args) {
						if d, r := isDangerousSubCommand(args[i+1:], depth); d {
							dangerous = true
							reasons = append(reasons, r...)
							return false
						}
					}
				}
			}
			if isDangerousInvocation(prog, args) {
				dangerous = true
				reasons = append(reasons, "检测到高危命令："+prog)
				return false
			}
		}
		return !dangerous
	})
	return dangerous, parseFailed, reasons
}

func callExprTokens(call *syntax.CallExpr) []string {
	tokens := make([]string, 0, len(call.Assigns)+len(call.Args))
	for _, a := range call.Assigns {
		var buf bytes.Buffer
		_ = syntax.NewPrinter().Print(&buf, a)
		tokens = append(tokens, buf.String())
	}
	for _, w := range call.Args {
		tokens = append(tokens, wordToString(w))
	}
	return tokens
}

// IsReadOnlyProbeCommand 判断命令是否属于纯只读系统探测命令（无文件重定向、无命令/进程替换、无复合控制流且每段均为只读白名单）。
func IsReadOnlyProbeCommand(cmd string) bool {
	segments, ok := parseSimpleSegmentsAST(cmd)
	if !ok {
		return false
	}
	for _, tokens := range segments {
		idx := skipCommandWrappers(tokens)
		if idx >= len(tokens) {
			return false
		}
		prog := normalizeProgName(tokens[idx])
		args := tokens[idx+1:]
		if !isReadOnlyInvocation(prog, args) {
			return false
		}
	}
	return true
}

// BaseCommandProgram 当命令为单行、无命令/进程替换、无文件重定向且仅包含单一简单命令时返回规范化程序名；
// 否则返回空字符串，用于会话级「允许同类命令」白名单判断，避免复合命令扩大授权范围。
func BaseCommandProgram(cmd string) string {
	segments, ok := parseSimpleSegmentsAST(cmd)
	if !ok || len(segments) != 1 {
		return ""
	}
	tokens := segments[0]
	idx := skipCommandWrappers(tokens)
	if idx >= len(tokens) {
		return ""
	}
	return normalizeProgName(tokens[idx])
}

// SessionAllowScope 返回可用于「本会话允许同类命令」的最小授权范围。
// 生产环境、解释器、网络/文件破坏载体一律禁止会话级免确认（返回 ""）；
// 多子命令运维工具仅在纯只读探测时精确到 "prog subcmd"。
func SessionAllowScope(cmd string, production bool) string {
	if production || IsDangerousExecCommand(cmd) {
		return ""
	}
	segments, ok := parseSimpleSegmentsAST(cmd)
	if !ok || len(segments) != 1 {
		return ""
	}
	tokens := segments[0]
	// 在剥离包装器前拦截高权限/执行包装器，避免 sudo/env 等绕过下方黑名单。
	for _, tok := range tokens {
		low := normalizeProgName(tok)
		switch low {
		case "sudo", "doas", "su", "pkexec", "env", "exec", "nohup", "eval", "busybox":
			return ""
		}
		if strings.Contains(tok, "=") && !strings.HasPrefix(tok, "-") {
			continue
		}
		break
	}
	idx := skipCommandWrappers(tokens)
	if idx >= len(tokens) {
		return ""
	}
	prog := normalizeProgName(tokens[idx])
	args := tokens[idx+1:]

	switch prog {
	case "sh", "bash", "zsh", "dash", "ash", "ksh", "fish",
		"python", "python2", "python3", "perl", "ruby", "node", "php",
		"awk", "gawk", "mawk", "sed", "env", "printenv", "find", "xargs",
		"curl", "wget", "nc", "ncat", "netcat", "socat", "scp", "rsync",
		"sudo", "doas", "su", "rm", "dd", "mv", "cp", "install", "ln",
		"chmod", "chown", "tee", "eval", "exec", "psql", "mysql", "mariadb", "redis-cli", "mongosh":
		return ""
	case "docker", "podman":
		if !isReadOnlyInvocation(prog, args) {
			return ""
		}
		sub := firstSubcommand(args, map[string]bool{"-H": true, "--host": true, "--context": true, "-c": true})
		if sub == "" {
			return ""
		}
		return prog + " " + sub
	case "kubectl":
		if !isReadOnlyInvocation(prog, args) {
			return ""
		}
		sub := firstSubcommand(args, map[string]bool{"-n": true, "--namespace": true, "--context": true, "--kubeconfig": true})
		if sub == "" {
			return ""
		}
		return prog + " " + sub
	case "systemctl":
		if !isReadOnlyInvocation(prog, args) {
			return ""
		}
		sub := firstSubcommand(args, map[string]bool{"-H": true, "--host": true, "-M": true, "--machine": true, "-p": true, "-n": true})
		if sub == "" {
			return ""
		}
		return prog + " " + sub
	case "service":
		if !isReadOnlyInvocation(prog, args) {
			return ""
		}
		return "service status"
	case "git", "helm", "terraform", "tofu", "ip", "journalctl", "sysctl", "crontab":
		if !isReadOnlyInvocation(prog, args) {
			return ""
		}
		return prog + " readonly"
	}
	return prog
}

func parseSimpleSegmentsAST(cmd string) ([][]string, bool) {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n") {
		return nil, false
	}
	file, err := parseBashScript(trimmed)
	if err != nil || file == nil || len(file.Stmts) == 0 {
		return nil, false
	}

	var out [][]string
	var walkStmt func(st *syntax.Stmt) bool
	walkStmt = func(st *syntax.Stmt) bool {
		if st == nil || st.Background || st.Negated || st.Coprocess {
			return false
		}
		for _, r := range st.Redirs {
			if r.Hdoc != nil || wordHasSubst(r.Word) {
				return false
			}
			if isWriteSyntaxRedir(r) {
				if !(r.N != nil && r.N.Value == "2" && wordToString(r.Word) == "/dev/null") {
					return false
				}
			}
		}
		switch c := st.Cmd.(type) {
		case *syntax.CallExpr:
			if len(c.Args) == 0 {
				return false
			}
			tokens := make([]string, 0, len(c.Assigns)+len(c.Args))
			for _, a := range c.Assigns {
				if wordHasSubst(a.Value) {
					return false
				}
				var buf bytes.Buffer
				_ = syntax.NewPrinter().Print(&buf, a)
				tokens = append(tokens, buf.String())
			}
			for _, w := range c.Args {
				if wordHasSubst(w) {
					return false
				}
				tokens = append(tokens, wordToString(w))
			}
			out = append(out, tokens)
			return true
		case *syntax.BinaryCmd:
			if c.Op != syntax.Pipe && c.Op != syntax.AndStmt && c.Op != syntax.OrStmt {
				return false
			}
			return walkStmt(c.X) && walkStmt(c.Y)
		default:
			return false
		}
	}

	for _, st := range file.Stmts {
		if !walkStmt(st) {
			return nil, false
		}
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

func cleanUnixPath(p string) string {
	low := strings.ToLower(strings.TrimSpace(p))
	if low == "" {
		return ""
	}
	low = strings.ReplaceAll(low, "\\", "/")
	return path.Clean(low)
}

func hasGlobMeta(p string) bool {
	return strings.ContainsAny(p, "*?[")
}

// IsSensitiveWritePath 判断写入目标路径是否属于高风险系统配置或认证文件。
func IsSensitiveWritePath(p string) bool {
	low := cleanUnixPath(p)
	if low == "" {
		return false
	}
	withSlash := low
	if !strings.HasPrefix(withSlash, "/") {
		withSlash = "/" + withSlash
	}
	prefixes := []string{
		"/etc/", "/boot/", "/usr/", "/bin/", "/sbin/", "/lib/", "/lib64/",
		"/var/spool/cron", "/etc/systemd/system/", "/etc/cron",
		"/library/launchagents/", "/library/launchdaemons/",
		"/root/.ssh/",
	}
	for _, pref := range prefixes {
		if withSlash == strings.TrimSuffix(pref, "/") || strings.HasPrefix(withSlash, pref) {
			return true
		}
	}
	if strings.Contains(withSlash, "/.ssh/") || strings.HasSuffix(withSlash, "/.ssh") {
		return true
	}
	if strings.Contains(withSlash, "/.git/hooks/") {
		return true
	}
	suffixes := []string{
		"/.ssh/authorized_keys", "/.ssh/config", "/.bashrc", "/.zshrc", "/.profile", "/.bash_profile",
		"/.zprofile", "/.zshenv", "/.crontab",
	}
	for _, suf := range suffixes {
		if strings.HasSuffix(withSlash, suf) {
			return true
		}
	}
	if hasGlobMeta(low) {
		for _, sample := range []string{"/etc/passwd", "/etc/shadow", "/etc/sudoers", "/etc/cron.d/x", "/root/.ssh/authorized_keys"} {
			if ok, _ := path.Match(low, sample); ok {
				return true
			}
		}
	}
	return strings.Contains(withSlash, "/systemd/system/")
}

// IsSensitiveReadPath 判断读取目标路径是否属于高敏感凭据、私钥或环境变量文件。
func IsSensitiveReadPath(p string) bool {
	low := cleanUnixPath(p)
	if low == "" {
		return false
	}
	withSlash := low
	if !strings.HasPrefix(withSlash, "/") {
		withSlash = "/" + withSlash
	}
	exactOrPrefix := []string{
		"/etc/shadow", "/etc/gshadow", "/etc/sudoers", "/etc/sudoers.d/",
		"/etc/ssh/ssh_host_",
	}
	for _, pat := range exactOrPrefix {
		if withSlash == strings.TrimSuffix(pat, "/") || strings.HasPrefix(withSlash, pat) {
			return true
		}
	}
	contains := []string{
		"/.ssh/id_", "/.ssh/known_hosts", "/.aws/credentials", "/.aws/config",
		"/.kube/config", "/.docker/config.json", "/.netrc", "/.pgpass",
		"/.npmrc", "/.pypirc", "/.git-credentials",
	}
	for _, sub := range contains {
		if strings.Contains(withSlash, sub) {
			return true
		}
	}
	base := path.Base(low)
	if base == ".env" || strings.HasPrefix(base, ".env.") {
		return true
	}
	for _, ext := range []string{".pem", ".key", ".p12", ".pfx", ".kdbx"} {
		if strings.HasSuffix(base, ext) {
			return true
		}
	}
	if hasGlobMeta(low) {
		for _, sample := range []string{
			"/etc/shadow", "/etc/gshadow", "/etc/sudoers", "/etc/sudoers.d/a",
			"/etc/ssh/ssh_host_rsa_key", "/etc/ssh/ssh_host_ed25519_key",
			"/root/.ssh/id_rsa", "/root/.ssh/id_ed25519",
			"/root/.aws/credentials", "/root/.kube/config", "/root/.netrc", "/root/.pgpass",
		} {
			if ok, _ := path.Match(low, sample); ok {
				return true
			}
		}
		for _, sampleBase := range []string{".env", "id_rsa", "id_ed25519", "shadow", "credentials", "foo.pem", "foo.key"} {
			if ok, _ := path.Match(base, sampleBase); ok {
				return true
			}
		}
	}
	return false
}

func isShellProg(prog string) bool {
	return prog == "sh" || prog == "bash" || prog == "zsh" || prog == "dash" || prog == "ash" || prog == "ksh" || prog == "fish"
}

func isInterpreterProg(prog string) bool {
	return isVersionedPrefix(prog, "python") ||
		isVersionedPrefix(prog, "perl") ||
		isVersionedPrefix(prog, "ruby") ||
		prog == "node" ||
		isVersionedPrefix(prog, "php")
}

func extractShellInlineCmd(args []string) (string, bool) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			continue
		}
		hasC := false
		if strings.HasPrefix(a, "--") {
			hasC = a == "--command"
		} else {
			hasC = strings.ContainsRune(a[1:], 'c')
		}
		if hasC {
			for j := i + 1; j < len(args); j++ {
				if args[j] == "--" {
					continue
				}
				return args[j], true
			}
		}
	}
	return "", false
}

func argsContainSensitiveReadPath(args []string) bool {
	afterDoubleDash := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !afterDoubleDash && a == "--" {
			afterDoubleDash = true
			continue
		}
		if !afterDoubleDash && strings.HasPrefix(a, "-") && a != "-" {
			switch {
			case strings.HasPrefix(a, "--file="):
				if IsSensitiveReadPath(strings.TrimPrefix(a, "--file=")) {
					return true
				}
			case strings.HasPrefix(a, "--exclude-from="):
				if IsSensitiveReadPath(strings.TrimPrefix(a, "--exclude-from=")) {
					return true
				}
			case a == "-f" || a == "--file" || a == "--exclude-from":
				if i+1 < len(args) && IsSensitiveReadPath(args[i+1]) {
					return true
				}
			case !strings.HasPrefix(a, "--") && strings.ContainsRune(a[1:], 'f'):
				fIdx := strings.IndexByte(a[1:], 'f')
				rest := a[1+fIdx+1:]
				if rest != "" {
					if IsSensitiveReadPath(rest) {
						return true
					}
				} else if i+1 < len(args) && IsSensitiveReadPath(args[i+1]) {
					return true
				}
			}
			continue
		}
		if IsSensitiveReadPath(a) {
			return true
		}
	}
	return false
}

func isReadOnlyInvocation(prog string, args []string) bool {
	switch prog {
	case "rg":
		for _, a := range args {
			low := strings.ToLower(a)
			if low == "--pre" || strings.HasPrefix(low, "--pre=") || low == "--pre-glob" || strings.HasPrefix(low, "--pre-glob=") {
				return false
			}
		}
		return !argsContainSensitiveReadPath(args)
	case "cat", "head", "tail", "grep", "egrep", "fgrep",
		"wc", "cut", "tr", "diff", "stat", "file", "readlink", "realpath":
		return !argsContainSensitiveReadPath(args)
	case "uniq":
		// uniq 的第 2 个位置参数是输出文件，会直接覆写目标文件。
		pos := 0
		afterDD := false
		valFlags := map[string]bool{"-f": true, "-s": true, "-w": true, "--skip-fields": true, "--skip-chars": true, "--check-chars": true}
		for i := 0; i < len(args); i++ {
			a := args[i]
			if !afterDD && a == "--" {
				afterDD = true
				continue
			}
			if !afterDD && strings.HasPrefix(a, "-") && a != "-" {
				if valFlags[a] && i+1 < len(args) {
					i++
				}
				continue
			}
			pos++
			if pos > 1 || IsSensitiveReadPath(a) {
				return false
			}
		}
		return true
	case "ls", "ll", "la", "dir", "pwd", "whoami", "id", "uname", "uptime", "hostname",
		"date", "df", "du", "free", "ps", "pgrep", "lscpu", "lsmem",
		"lsblk", "lsmod", "lspci", "lsusb", "lsof",
		"which", "whereis", "type", "ss", "netstat",
		"dig", "nslookup", "host", "echo", "printf", "last", "who", "w",
		"vmstat", "iostat", "mpstat", "sar":
		return true
	case "sort":
		for _, a := range args {
			if a == "-o" || strings.HasPrefix(a, "-o") || a == "--output" || strings.HasPrefix(a, "--output=") {
				return false
			}
		}
		return !argsContainSensitiveReadPath(args)
	case "sysctl":
		for _, a := range args {
			if strings.Contains(a, "=") || a == "-w" || a == "--write" {
				return false
			}
		}
		return true
	case "ifconfig":
		// 仅允许无参或单个网卡名查询，拒绝 up/down/inet/add/del/mtu 等配置修改。
		if len(args) > 1 {
			return false
		}
		if len(args) == 1 {
			low := strings.ToLower(args[0])
			if low == "up" || low == "down" || low == "add" || low == "del" {
				return false
			}
		}
		return true
	case "route":
		for _, a := range args {
			low := strings.ToLower(a)
			if low == "add" || low == "del" || low == "delete" || low == "change" || low == "flush" || low == "gw" || low == "netmask" {
				return false
			}
		}
		return true
	case "dmesg":
		for _, a := range args {
			low := strings.ToLower(a)
			if low == "-c" || low == "--clear" || low == "--read-clear" || (strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsAny(a[1:], "cC")) {
				return false
			}
		}
		return true
	case "journalctl":
		for _, a := range args {
			low := strings.ToLower(a)
			if strings.HasPrefix(low, "--vacuum") || low == "--rotate" || low == "--flush" || low == "--relinquish-var" {
				return false
			}
		}
		return true
	case "top":
		hasBatch, hasCount := false, false
		for _, a := range args {
			if a == "-b" {
				hasBatch = true
			} else if a == "-n" || strings.HasPrefix(a, "-n") {
				hasCount = true
			}
		}
		return hasBatch && hasCount
	case "sed":
		var scripts []string
		var files []string
		hasExplicitExpr := false
		afterDD := false
		for i := 0; i < len(args); i++ {
			a := args[i]
			if !afterDD && a == "--" {
				afterDD = true
				continue
			}
			if !afterDD && strings.HasPrefix(a, "-") && a != "-" {
				if a == "-i" || a == "--in-place" || strings.HasPrefix(a, "--in-place=") ||
					a == "-f" || a == "--file" || strings.HasPrefix(a, "--file=") ||
					(!strings.HasPrefix(a, "--") && strings.ContainsAny(a[1:], "if")) {
					return false
				}
				if a == "-e" || a == "--expression" {
					if i+1 >= len(args) {
						return false
					}
					hasExplicitExpr = true
					scripts = append(scripts, args[i+1])
					i++
					continue
				}
				if strings.HasPrefix(a, "--expression=") {
					hasExplicitExpr = true
					scripts = append(scripts, strings.TrimPrefix(a, "--expression="))
					continue
				}
				if !strings.HasPrefix(a, "--") && strings.ContainsRune(a[1:], 'e') {
					eIdx := strings.IndexByte(a[1:], 'e')
					rest := a[1+eIdx+1:]
					hasExplicitExpr = true
					if rest != "" {
						scripts = append(scripts, rest)
					} else if i+1 < len(args) {
						scripts = append(scripts, args[i+1])
						i++
					} else {
						return false
					}
					continue
				}
				continue
			}
			if !hasExplicitExpr && len(scripts) == 0 {
				scripts = append(scripts, a)
			} else {
				files = append(files, a)
			}
		}
		if len(scripts) == 0 {
			return false
		}
		for _, sc := range scripts {
			if !isSafeReadOnlySedScript(sc) {
				return false
			}
		}
		for _, f := range files {
			if IsSensitiveReadPath(f) {
				return false
			}
		}
		return true
	case "find":
		for _, a := range args {
			low := strings.ToLower(a)
			switch low {
			case "-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprint0", "-fprintf", "-fls":
				return false
			}
		}
		return true
	case "ip":
		for _, a := range args {
			low := strings.ToLower(a)
			switch low {
			case "add", "del", "delete", "set", "change", "replace", "flush", "exec":
				return false
			}
		}
		return true
	case "ping", "ping6":
		return slices.Contains(args, "-c")
	case "systemctl":
		sub := firstSubcommand(args, map[string]bool{"-H": true, "--host": true, "-M": true, "--machine": true, "-p": true, "-n": true})
		return sub == "status" || sub == "list-units" || sub == "list-unit-files" ||
			sub == "is-active" || sub == "is-enabled" || sub == "show" || sub == "cat"
	case "service":
		return len(args) >= 2 && strings.ToLower(args[1]) == "status"
	case "docker", "podman":
		sub := firstSubcommand(args, map[string]bool{"-H": true, "--host": true, "--context": true, "-c": true})
		return sub == "ps" || sub == "images" || sub == "logs" || sub == "inspect" ||
			sub == "stats" || sub == "info" || sub == "version" || sub == "top"
	case "kubectl":
		sub := firstSubcommand(args, map[string]bool{"-n": true, "--namespace": true, "--context": true, "--kubeconfig": true})
		return sub == "get" || sub == "describe" || sub == "logs" || sub == "top" || sub == "version"
	case "nginx", "apachectl", "httpd":
		if slices.Contains(args, "-s") || slices.Contains(args, "-k") {
			return false
		}
		return slices.Contains(args, "-t") || slices.Contains(args, "-T") || slices.Contains(args, "-v") || slices.Contains(args, "-V")
	case "crontab":
		hasList := false
		for _, a := range args {
			if a == "-r" || a == "-e" || a == "-i" || !strings.HasPrefix(a, "-") {
				return false
			}
			if a == "-l" {
				hasList = true
			}
		}
		return hasList
	}
	return false
}

func firstSubcommand(args []string, valueFlags map[string]bool) string {
	idx := skipFlagsWithArgs(args, valueFlags)
	if idx >= len(args) {
		return ""
	}
	return strings.ToLower(args[idx])
}

func skipFlagsWithArgs(args []string, valueFlags map[string]bool) int {
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			return i + 1
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			break
		}
		if valueFlags[a] && i+1 < len(args) {
			i += 2
			continue
		}
		i++
	}
	return i
}

// isSafeReadOnlySedScript 以白名单状态机校验 sed 脚本，仅允许纯只读指令与安全 s/// 标志，
// 阻断 e（执行命令）、w/W（写文件）、r/R（读任意文件）及多语句拼接绕过。
func isSafeReadOnlySedScript(script string) bool {
	skipDelimited := func(s string, pos int, delim byte) (int, bool) {
		for pos < len(s) {
			ch := s[pos]
			pos++
			if ch == '\\' {
				if pos >= len(s) {
					return 0, false
				}
				pos++
				continue
			}
			if ch == delim {
				return pos, true
			}
		}
		return 0, false
	}
	skipAddr := func(s string, pos int) (int, bool) {
		for pos < len(s) && (s[pos] == ' ' || s[pos] == '\t') {
			pos++
		}
		if pos >= len(s) {
			return pos, true
		}
		switch s[pos] {
		case '$':
			return pos + 1, true
		case '/':
			return skipDelimited(s, pos+1, '/')
		case '\\':
			if pos+1 >= len(s) {
				return 0, false
			}
			delim := s[pos+1]
			return skipDelimited(s, pos+2, delim)
		case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
			for pos < len(s) && s[pos] >= '0' && s[pos] <= '9' {
				pos++
			}
			if pos < len(s) && (s[pos] == '~' || s[pos] == '+') {
				pos++
				for pos < len(s) && s[pos] >= '0' && s[pos] <= '9' {
					pos++
				}
			}
			return pos, true
		default:
			return pos, true
		}
	}

	i := 0
	for i < len(script) {
		// 跳过空白与语句分隔符/花括号。
		for i < len(script) && (script[i] == ' ' || script[i] == '\t' || script[i] == '\n' || script[i] == '\r' || script[i] == ';' || script[i] == '{' || script[i] == '}') {
			i++
		}
		if i >= len(script) {
			break
		}
		if script[i] == '#' {
			for i < len(script) && script[i] != '\n' {
				i++
			}
			continue
		}
		next, ok := skipAddr(script, i)
		if !ok {
			return false
		}
		i = next
		for i < len(script) && (script[i] == ' ' || script[i] == '\t') {
			i++
		}
		if i < len(script) && script[i] == ',' {
			i++
			next, ok = skipAddr(script, i)
			if !ok {
				return false
			}
			i = next
		}
		for i < len(script) && (script[i] == ' ' || script[i] == '\t' || script[i] == '!') {
			i++
		}
		if i >= len(script) {
			break
		}
		cmd := script[i]
		i++
		switch cmd {
		case 'p', 'd', 'q', 'n', 'N', 'h', 'H', 'g', 'G', 'x', '=', 'l':
			// 仅允许紧跟空白、分隔符或花括号。
			if i < len(script) && script[i] != ';' && script[i] != '\n' && script[i] != '\r' && script[i] != ' ' && script[i] != '\t' && script[i] != '}' {
				return false
			}
		case 's', 'y':
			if i >= len(script) {
				return false
			}
			delim := script[i]
			if delim == '\\' || delim == '\n' {
				return false
			}
			p1, ok := skipDelimited(script, i+1, delim)
			if !ok {
				return false
			}
			p2, ok := skipDelimited(script, p1, delim)
			if !ok {
				return false
			}
			i = p2
			if cmd == 's' {
				for i < len(script) {
					ch := script[i]
					if ch == ';' || ch == '\n' || ch == '\r' || ch == ' ' || ch == '\t' || ch == '}' {
						break
					}
					if ch == 'g' || ch == 'p' || ch == 'i' || ch == 'I' || ch == 'm' || ch == 'M' || (ch >= '0' && ch <= '9') {
						i++
						continue
					}
					// 拒绝 e / w / W 或任意未知 flag。
					return false
				}
			}
		case '{', '}':
			continue
		default:
			return false
		}
	}
	return true
}

func normalizeProgName(tok string) string {
	tok = strings.TrimLeft(tok, "({")
	tok = strings.TrimRight(tok, ")}")
	if idx := strings.LastIndexAny(tok, "/\\"); idx >= 0 {
		tok = tok[idx+1:]
	}
	return strings.ToLower(tok)
}

type wrapperSpec struct {
	valueFlags  map[string]bool
	hasPosArg   bool // 例如 timeout 的时长参数
	stopOnEqVar bool // 例如 env FOO=1
}

var commandWrappers = map[string]wrapperSpec{
	"sudo": {valueFlags: map[string]bool{
		"-u": true, "-g": true, "-C": true, "-p": true, "-r": true,
		"-t": true, "-h": true, "-T": true, "-D": true, "-R": true,
		"--user": true, "--group": true, "--chdir": true, "--chroot": true,
	}},
	"doas":    {valueFlags: map[string]bool{"-u": true, "-C": true}},
	"env":     {valueFlags: map[string]bool{"-u": true, "-C": true, "--unset": true, "--chdir": true}, stopOnEqVar: true},
	"pkexec":  {valueFlags: map[string]bool{"--user": true}},
	"busybox": {},
	"ionice":  {valueFlags: map[string]bool{"-c": true, "-n": true, "-p": true, "-P": true, "-u": true, "--class": true, "--classdata": true}},
	"stdbuf":  {valueFlags: map[string]bool{"-i": true, "-o": true, "-e": true, "--input": true, "--output": true, "--error": true}},
	"setsid":  {},
	"chrt":    {hasPosArg: true},
	"taskset": {valueFlags: map[string]bool{"-c": true, "--cpu-list": true}, hasPosArg: true},
	"timeout": {valueFlags: map[string]bool{"-k": true, "-s": true, "--kill-after": true, "--signal": true}, hasPosArg: true},
	"nice":    {valueFlags: map[string]bool{"-n": true, "--adjustment": true}},
	"exec":    {valueFlags: map[string]bool{"-a": true}},
	"nohup":   {},
	"command": {},
	"builtin": {},
	"time":    {},
}

func skipCommandWrappers(tokens []string) int {
	idx := 0
	for idx < len(tokens) {
		low := normalizeProgName(tokens[idx])
		if spec, ok := commandWrappers[low]; ok {
			start := idx
			idx++
			stopAtWrapper := false
			for idx < len(tokens) {
				opt := tokens[idx]
				if opt == "--" {
					idx++
					break
				}
				if low == "env" && isEnvSplitArg(opt) {
					stopAtWrapper = true
					break
				}
				if spec.stopOnEqVar && strings.Contains(opt, "=") && !strings.HasPrefix(opt, "-") {
					idx++
					continue
				}
				if !strings.HasPrefix(opt, "-") {
					break
				}
				if spec.valueFlags[opt] && idx+1 < len(tokens) {
					idx += 2
					continue
				}
				idx++
			}
			if stopAtWrapper {
				return start
			}
			if spec.hasPosArg && idx < len(tokens) {
				idx++
			}
			continue
		}
		if strings.Contains(tokens[idx], "=") {
			idx++
			continue
		}
		break
	}
	return idx
}

func isDangerousTargetPath(target string) bool {
	cleaned := cleanUnixPath(target)
	if cleaned == "" {
		return false
	}
	dangerousTargets := []string{
		"/dev/sd", "/dev/nvme", "/dev/vd", "/dev/hd", "/dev/disk",
		"/etc/passwd", "/etc/shadow", "/etc/sudoers", "/etc/cron",
	}
	for _, dt := range dangerousTargets {
		if strings.HasPrefix(cleaned, dt) {
			return true
		}
	}
	return IsSensitiveWritePath(cleaned)
}

func isDangerousInvocation(prog string, args []string) bool {
	switch {
	case prog == "rm":
		criticalPrefixes := []string{
			"/etc/", "/boot/", "/usr/", "/bin/", "/sbin/", "/lib/", "/lib64/", "/var/lib/", "/root/.ssh/",
		}
		for _, a := range args {
			low := strings.ToLower(a)
			if low == "--recursive" || (strings.HasPrefix(low, "-") && !strings.HasPrefix(low, "--") && strings.ContainsRune(low, 'r')) {
				return true
			}
			if !strings.HasPrefix(low, "-") {
				cleaned := cleanUnixPath(low)
				for _, pref := range criticalPrefixes {
					if cleaned == strings.TrimSuffix(pref, "/") || strings.HasPrefix(cleaned, pref) {
						return true
					}
				}
			}
		}
	case prog == "tee":
		for _, a := range args {
			if !strings.HasPrefix(a, "-") && isDangerousTargetPath(a) {
				return true
			}
		}
	case strings.HasPrefix(prog, "mkfs"):
		return true
	case prog == "dd":
		for _, a := range args {
			low := strings.ToLower(a)
			if strings.HasPrefix(low, "of=") {
				dest := strings.TrimPrefix(low, "of=")
				if dest == "/dev/null" {
					continue
				}
				if strings.HasPrefix(dest, "/dev/") || isDangerousTargetPath(dest) {
					return true
				}
			}
		}
	case prog == "shutdown" || prog == "reboot" || prog == "poweroff" || prog == "halt":
		return true
	case prog == "init" && len(args) > 0 && (args[0] == "0" || args[0] == "6"):
		return true
	case prog == "systemctl":
		idx := skipFlagsWithArgs(args, map[string]bool{"-H": true, "--host": true, "-M": true, "--machine": true})
		if idx < len(args) {
			sub := strings.ToLower(args[idx])
			if sub == "poweroff" || sub == "reboot" || sub == "halt" {
				return true
			}
			if sub == "stop" || sub == "disable" {
				rest := args[idx+1:]
				for _, arg := range rest {
					if strings.HasPrefix(arg, "-") {
						continue
					}
					svc := strings.ToLower(arg)
					if svc == "ssh" || svc == "sshd" || svc == "ssh.service" || svc == "sshd.service" ||
						svc == "networking" || svc == "networkmanager" || svc == "systemd-networkd" {
						return true
					}
				}
			}
		}
	case prog == "kill":
		for _, a := range args {
			if a == "-1" {
				return true
			}
		}
	case prog == "killall" || prog == "pkill":
		for _, a := range args {
			if strings.Contains(strings.ToLower(a), "sshd") {
				return true
			}
		}
	case prog == "iptables" || prog == "ip6tables":
		for _, a := range args {
			if a == "-F" || a == "--flush" || a == "-X" {
				return true
			}
		}
	case prog == "ufw":
		return len(args) > 0 && strings.ToLower(args[0]) == "disable"
	case prog == "nft":
		return len(args) >= 2 && strings.ToLower(args[0]) == "flush"
	case prog == "find":
		for i, a := range args {
			low := strings.ToLower(a)
			if low == "-delete" {
				return true
			}
			if (low == "-exec" || low == "-execdir" || low == "-ok" || low == "-okdir") && i+1 < len(args) {
				if isDangerousInvocation(normalizeProgName(args[i+1]), args[i+2:]) {
					return true
				}
			}
		}
	case prog == "chmod" || prog == "chown":
		hasRec, hasWide, hasRoot := false, false, false
		for _, a := range args {
			low := strings.ToLower(a)
			if low == "--recursive" || (strings.HasPrefix(low, "-") && !strings.HasPrefix(low, "--") && strings.ContainsRune(low, 'r')) {
				hasRec = true
			}
			if prog == "chmod" && (low == "777" || low == "0777" || low == "000" || low == "0000" || low == "a+rwx") {
				hasWide = true
			}
			if cleanUnixPath(low) == "/" {
				hasRoot = true
			}
		}
		if hasRec && (hasWide || hasRoot) {
			return true
		}
	case prog == "del" || prog == "erase":
		hasSub := false
		for _, a := range args {
			if strings.EqualFold(a, "/s") {
				hasSub = true
			}
		}
		return hasSub
	case prog == "rmdir" || prog == "rd":
		for _, a := range args {
			if strings.EqualFold(a, "/s") {
				return true
			}
		}
	case prog == "format" || prog == "diskpart":
		return true
	case prog == "docker" || prog == "podman":
		sub := firstSubcommand(args, map[string]bool{"-H": true, "--host": true, "--context": true, "-c": true})
		if sub == "rm" || sub == "rmi" || sub == "prune" || sub == "kill" {
			return true
		}
		if sub == "system" || sub == "volume" || sub == "network" || sub == "container" || sub == "image" {
			for _, a := range args {
				la := strings.ToLower(a)
				if la == "prune" || la == "rm" || la == "rmi" {
					return true
				}
			}
		}
		if sub == "run" {
			for _, a := range args {
				la := strings.ToLower(a)
				if la == "--privileged" || strings.HasPrefix(la, "-v=/:/") || strings.HasPrefix(la, "-v=/etc") || la == "/:/host" {
					return true
				}
			}
		}
	case prog == "kubectl":
		sub := firstSubcommand(args, map[string]bool{"-n": true, "--namespace": true, "--context": true, "--kubeconfig": true})
		switch sub {
		case "delete", "drain", "cordon", "replace", "apply", "patch", "exec":
			return true
		}
	case prog == "helm":
		sub := firstSubcommand(args, map[string]bool{"-n": true, "--namespace": true, "--kube-context": true})
		if sub == "uninstall" || sub == "delete" || sub == "rollback" {
			return true
		}
	case prog == "terraform" || prog == "tofu":
		sub := firstSubcommand(args, map[string]bool{"-chdir": true})
		if sub == "destroy" || sub == "apply" {
			return true
		}
	case prog == "psql" || prog == "mysql" || prog == "mariadb" || prog == "sqlite3" || prog == "mongosh" || prog == "redis-cli":
		joined := strings.ToLower(strings.Join(args, " "))
		for _, kw := range []string{"drop database", "drop table", "drop schema", "truncate ", "flushall", "flushdb"} {
			if strings.Contains(joined, kw) {
				return true
			}
		}
		if prog == "redis-cli" {
			for _, kw := range []string{"debug ", "shutdown", "config set"} {
				if strings.Contains(joined, kw) {
					return true
				}
			}
		}
	case prog == "strace" || prog == "ltrace" || prog == "gdb" || prog == "lldb" || prog == "jmap" || prog == "gcore":
		return true
	case prog == "jstack":
		for _, a := range args {
			if a == "-F" {
				return true
			}
		}
	case prog == "perf":
		for _, a := range args {
			if strings.ToLower(a) == "record" {
				return true
			}
		}
	case prog == "tcpdump":
		hasCount := false
		for _, a := range args {
			if a == "-c" || strings.HasPrefix(a, "-c") {
				hasCount = true
				break
			}
		}
		if !hasCount {
			return true
		}
	case prog == "curl" || prog == "wget":
		for _, a := range args {
			la := strings.ToLower(a)
			if la == "-d" || la == "--data" || la == "--data-binary" || la == "--data-raw" ||
				la == "-f" || la == "--form" || la == "-t" || la == "--upload-file" || la == "--post-file" ||
				strings.HasPrefix(la, "--data=") || strings.HasPrefix(la, "--upload-file=") {
				return true
			}
		}
	case prog == "nc" || prog == "ncat" || prog == "netcat" || prog == "socat":
		for _, a := range args {
			la := strings.ToLower(a)
			if la == "-e" || la == "-c" || strings.Contains(la, "exec:") || strings.Contains(la, "/dev/tcp/") {
				return true
			}
		}
	case prog == "useradd" || prog == "userdel" || prog == "usermod" || prog == "passwd" || prog == "chpasswd" || prog == "visudo":
		return true
	case prog == "crontab":
		for _, a := range args {
			if a == "-r" {
				return true
			}
		}
	case prog == "rg":
		for _, a := range args {
			low := strings.ToLower(a)
			if low == "--pre" || strings.HasPrefix(low, "--pre=") {
				return true
			}
		}
	case prog == "mv" || prog == "cp" || prog == "install" || prog == "ln":
		for i := 0; i < len(args); i++ {
			a := args[i]
			switch {
			case a == "-t" || a == "--target-directory":
				if i+1 < len(args) && isDangerousTargetPath(args[i+1]) {
					return true
				}
			case strings.HasPrefix(a, "--target-directory="):
				if isDangerousTargetPath(strings.TrimPrefix(a, "--target-directory=")) {
					return true
				}
			case strings.HasPrefix(a, "-t") && len(a) > 2:
				if isDangerousTargetPath(a[2:]) {
					return true
				}
			}
		}
		if len(args) >= 2 {
			target := args[len(args)-1]
			if !strings.HasPrefix(target, "-") && isDangerousTargetPath(target) {
				return true
			}
		}
	case prog == "powershell" || prog == "pwsh":
		for _, a := range args {
			la := strings.ToLower(a)
			if la == "-enc" || la == "-encodedcommand" {
				return true
			}
		}
		joined := strings.ToLower(strings.Join(args, " "))
		if strings.Contains(joined, "invoke-expression") || strings.Contains(joined, "remove-item") {
			return true
		}
	}
	return false
}

// ShouldApplyMemorySandbox 判断命令是否适合在远端施加单进程虚拟内存上限（ulimit -v）。
// 仅对经典 C/POSIX 文本与文件扫描工具启用；刻意排除 go/java/node/python/rg/docker 等大虚拟地址空间运行时，避免误杀。
func ShouldApplyMemorySandbox(cmd string) bool {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return false
	}
	file, err := parseBashScript(trimmed)
	if err != nil || file == nil {
		return false
	}
	allowed := map[string]bool{
		"grep": true, "egrep": true, "fgrep": true,
		"sed": true, "awk": true, "gawk": true, "mawk": true,
		"cat": true, "head": true, "tail": true, "find": true, "du": true,
		"ls": true, "ll": true, "la": true, "sort": true, "uniq": true,
		"wc": true, "cut": true, "tr": true, "diff": true, "stat": true,
		"file": true, "strings": true, "hexdump": true, "xxd": true, "jq": true,
		"zcat": true, "zgrep": true, "bzcat": true, "xzcat": true,
		"journalctl": true, "dmesg": true, "ps": true, "ss": true,
		"netstat": true, "lsof": true, "df": true, "free": true,
		"uptime": true, "uname": true, "lscpu": true, "lsblk": true,
		"id": true, "whoami": true, "pwd": true, "echo": true, "printf": true,
		"xargs": true, "cd": true, "test": true, "[": true, "true": true, "false": true,
	}
	count := 0
	allSafe := true
	syntax.Walk(file, func(n syntax.Node) bool {
		if !allSafe {
			return false
		}
		call, ok := n.(*syntax.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		tokens := make([]string, 0, len(call.Args))
		for _, w := range call.Args {
			if wordHasSubst(w) {
				allSafe = false
				return false
			}
			lit := wordToString(w)
			tokens = append(tokens, lit)
		}
		start := skipCommandWrappers(tokens)
		if start >= len(tokens) {
			return true
		}
		prog := normalizeProgName(tokens[start])
		count++
		if !allowed[prog] {
			allSafe = false
			return false
		}
		return true
	})
	return count > 0 && allSafe
}

func analyzeResourceSoftGuard(file *syntax.File) (reason, hint string, heavyScan bool) {
	if file == nil {
		return "", "", false
	}

	// 先识别处于管道下游有 head/tail/wc 限流的命令，避免误伤 `cat big.log | head -n 50` 等安全写法。
	boundedByPipe := map[*syntax.CallExpr]bool{}
	syntax.Walk(file, func(n syntax.Node) bool {
		b, ok := n.(*syntax.BinaryCmd)
		if !ok || b.Op != syntax.Pipe {
			return true
		}
		var stages []*syntax.CallExpr
		var collect func(cm syntax.Command)
		collect = func(cm syntax.Command) {
			switch x := cm.(type) {
			case *syntax.BinaryCmd:
				if x.Op == syntax.Pipe {
					collect(x.X.Cmd)
					collect(x.Y.Cmd)
				}
			case *syntax.CallExpr:
				stages = append(stages, x)
			}
		}
		if b.X != nil {
			collect(b.X.Cmd)
		}
		if b.Y != nil {
			collect(b.Y.Cmd)
		}
		hasHeadOrTail := false
		for i := len(stages) - 1; i >= 0; i-- {
			if stages[i] == nil || len(stages[i].Args) == 0 {
				continue
			}
			if hasHeadOrTail {
				boundedByPipe[stages[i]] = true
			}
			if !wordHasSubst(stages[i].Args[0]) {
				p := normalizeProgName(wordToString(stages[i].Args[0]))
				if p == "head" || p == "tail" || p == "wc" {
					hasHeadOrTail = true
				}
			}
		}
		return true
	})

	isBroadDir := func(p string) bool {
		c := cleanUnixPath(p)
		switch c {
		case "/", "/var", "/data", "/opt", "/home", "/usr", "/root", "/etc", ".", "..":
			return true
		}
		return strings.HasPrefix(c, "/var/lib")
	}
	hasAnyFlag := func(args []string, longFlags []string, shortChars string) bool {
		for _, a := range args {
			for _, lf := range longFlags {
				if a == lf || strings.HasPrefix(a, lf+"=") {
					return true
				}
			}
			if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && shortChars != "" {
				for _, ch := range shortChars {
					if strings.ContainsRune(a[1:], ch) {
						return true
					}
				}
			}
		}
		return false
	}

	syntax.Walk(file, func(n syntax.Node) bool {
		if reason != "" {
			return false
		}
		call, ok := n.(*syntax.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		tokens := make([]string, 0, len(call.Args))
		for _, w := range call.Args {
			if !wordHasSubst(w) {
				tokens = append(tokens, wordToString(w))
			} else {
				tokens = append(tokens, "")
			}
		}
		start := skipCommandWrappers(tokens)
		if start >= len(tokens) || tokens[start] == "" {
			return true
		}
		prog := normalizeProgName(tokens[start])
		args := tokens[start+1:]
		pipedLimit := boundedByPipe[call]

		switch prog {
		case "tar", "gzip", "bzip2", "xz", "zstd", "zip", "mysqldump", "pg_dump", "mongodump", "rsync":
			heavyScan = true
		case "grep", "egrep", "fgrep":
			recursive := hasAnyFlag(args, []string{"--recursive", "--dereference-recursive"}, "rR")
			if recursive {
				heavyScan = true
				skipBin := hasAnyFlag(args, []string{"--binary-files=without-match"}, "I")
				hasMax := hasAnyFlag(args, []string{"--max-count"}, "m") || pipedLimit
				broad := false
				for _, a := range args {
					if a != "" && !strings.HasPrefix(a, "-") && isBroadDir(a) {
						broad = true
					}
				}
				if !skipBin || (!hasMax && broad) {
					reason = "禁止无边界递归 grep 扫描（可能读取二进制或超大文件引发内存暴涨/OOM）"
					hint = "请先用 `ls -lh` 确认目录/文件大小，或改用 `sftp_grep` 工具；若需命令行 grep，请加上 `-I`（跳过二进制）与 `-m 100`（限制匹配数）并缩小路径范围。"
					return false
				}
			}
		case "rg":
			hasMax := hasAnyFlag(args, []string{"--max-count"}, "m") || pipedLimit
			for _, a := range args {
				if a != "" && !strings.HasPrefix(a, "-") && isBroadDir(a) {
					heavyScan = true
					if !hasMax {
						reason = "禁止对根目录或大型目录执行无上限 rg 递归扫描"
						hint = "请缩小搜索目录，或加上 `-j 2 -m 100` 限制并发线程与匹配行数。"
						return false
					}
				}
			}
		case "cat":
			if !pipedLimit {
				for _, a := range args {
					if a == "" || strings.HasPrefix(a, "-") {
						continue
					}
					low := strings.ToLower(a)
					for _, ext := range []string{".log", ".out", ".json", ".jsonl", ".csv", ".tsv", ".sql", ".dump", ".bin", ".dat", ".wal"} {
						if strings.HasSuffix(low, ext) || strings.HasPrefix(low, "/var/log/") {
							heavyScan = true
							reason = "直接 cat 大日志/数据文件可能导致输出洪水与高内存占用"
							hint = "请先 `ls -lh " + a + "` 查看大小，并改用 `tail -n 200 " + a + "` 或 `sftp_read` 分页/尾读。"
							return false
						}
					}
				}
			}
		case "find":
			hasDepth := hasAnyFlag(args, []string{"-maxdepth", "-mindepth"}, "")
			for _, a := range args {
				if a != "" && !strings.HasPrefix(a, "-") && isBroadDir(a) {
					heavyScan = true
					if !hasDepth {
						reason = "在根目录或大型目录下执行无深度限制的 find 可能引发磁盘 I/O 风暴"
						hint = "请加上 `-maxdepth 3 -xdev` 限制扫描深度和文件系统边界，或改用 `sftp_find`。"
						return false
					}
				}
			}
		case "journalctl":
			heavyScan = true
			if !pipedLimit && !hasAnyFlag(args, []string{"--lines", "--since", "--until"}, "nS") {
				reason = "journalctl 未限制行数或时间范围，可能输出海量历史日志"
				hint = "请加上 `-n 200 --no-pager` 或 `--since '1 hour ago'`。"
				return false
			}
		case "docker", "podman", "kubectl":
			sub := firstSubcommand(args, map[string]bool{"-n": true, "--namespace": true, "--context": true, "-H": true})
			if sub == "logs" {
				heavyScan = true
				if !pipedLimit && !hasAnyFlag(args, []string{"--tail", "--since", "--since-time"}, "n") {
					reason = prog + " logs 未指定 --tail 或 --since，可能拉取数 GB 容器历史日志"
					hint = "请加上 `--tail 200` 或 `--since 30m`。"
					return false
				}
			}
		case "redis-cli":
			for _, a := range args {
				if strings.EqualFold(a, "keys") {
					reason = "redis-cli KEYS 命令会阻塞单线程 Redis 主进程，严重影响线上服务"
					hint = "请改用非阻塞的 `redis-cli --scan --pattern '...' | head -n 50` 或 `SCAN 0 COUNT 100`。"
					return false
				}
			}
		case "lsof":
			hasN := hasAnyFlag(args, nil, "n")
			hasP := hasAnyFlag(args, nil, "P")
			if !hasN || !hasP {
				reason = "lsof 未同时指定 -nP，可能触发海量 DNS/端口反解导致长时间卡死"
				hint = "请加上 `-nP` 参数（如 `lsof -nP -i :8080`），或改用 `ss -tulpn`。"
				return false
			}
		case "du":
			hasDepth := hasAnyFlag(args, []string{"--max-depth"}, "d")
			for _, a := range args {
				if a != "" && !strings.HasPrefix(a, "-") && (cleanUnixPath(a) == "/" || strings.HasPrefix(cleanUnixPath(a), "/*")) {
					heavyScan = true
					if !hasDepth {
						reason = "全盘执行 du 可能引发长期高磁盘 I/O"
						hint = "请加上 `-xh -d 1` 限制单文件系统与目录深度，或指定具体的子目录。"
						return false
					}
				}
			}
		case "sort":
			if !hasAnyFlag(args, []string{"--buffer-size"}, "S") {
				for _, a := range args {
					if a == "" || strings.HasPrefix(a, "-") {
						continue
					}
					low := strings.ToLower(a)
					for _, ext := range []string{".log", ".csv", ".json", ".txt", ".dat", ".out"} {
						if strings.HasSuffix(low, ext) {
							heavyScan = true
							reason = "对大文件执行无内存上限的 sort 可能耗尽内存或写满 /tmp"
							hint = "请加上 `-S 128M` 限制 sort 内存缓冲，或先用 `head`/`tail` 截取后再排序。"
							return false
						}
					}
				}
			}
		}
		return true
	})
	return reason, hint, heavyScan
}
