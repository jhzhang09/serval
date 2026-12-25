package ai

import (
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"sync"
)

var (
	rePEMPrivateKey   = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	rePGPPrivateKey   = regexp.MustCompile(`(?s)-----BEGIN PGP PRIVATE KEY BLOCK-----.*?-----END PGP PRIVATE KEY BLOCK-----`)
	reAWSAccessKey    = regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)
	reAliyunAccessKey = regexp.MustCompile(`\bLTAI[A-Za-z0-9]{12,24}\b`)
	reTencentKey      = regexp.MustCompile(`\bAKID[A-Za-z0-9]{20,40}\b`)
	reAnthropicKey    = regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}\b`)
	reOpenAIKey       = regexp.MustCompile(`\bsk-(?:proj-|svcacct-|admin-)?[A-Za-z0-9_-]{20,}\b`)
	reStripeKey       = regexp.MustCompile(`\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}\b`)
	reGitHubToken     = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})\b`)
	reGitLabToken     = regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}\b`)
	reNpmToken        = regexp.MustCompile(`\bnpm_[A-Za-z0-9]{20,}\b`)
	rePyPIToken       = regexp.MustCompile(`\bpypi-[A-Za-z0-9_-]{20,}\b`)
	reHFToken         = regexp.MustCompile(`\bhf_[A-Za-z0-9]{20,}\b`)
	reSlackToken      = regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`)
	reGoogleAPIKey    = regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)
	reJWT             = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	reAuthHeader      = regexp.MustCompile(`(?i)\b(Authorization\s*:\s*(?:Bearer|Basic|Token)\s+)([^\s"';]+)`)
	reURLCreds        = regexp.MustCompile(`\b([a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@]+:)([^/\s@]{3,})(@)`)
	reKubeCertData    = regexp.MustCompile(`(?im)^(\s*(?:client-key-data|client-certificate-data|token)\s*:\s*)(\S+)$`)
	reJSONPrivKey     = regexp.MustCompile(`(?i)("(?:private_key|client_secret|secret_key|access_token|refresh_token)"\s*:\s*")([^"\r\n]{8,})(")`)
	reNetrcPass       = regexp.MustCompile(`(?im)(\bmachine\s+\S+.*?\bpassword\s+)(\S+)`)
	reSensitiveKV     = regexp.MustCompile(`(?im)\b([A-Z0-9_]*(?:PASSWORD|PASSWD|SECRET|API_KEY|APIKEY|ACCESS_KEY|SECRET_KEY|ACCESS_TOKEN|AUTH_TOKEN|REFRESH_TOKEN|PRIVATE_KEY|JWT_SECRET|DB_PASS|REDIS_PASS)[A-Z0-9_]*)\s*([=:])\s*("([^"\r\n]{6,})"|'([^'\r\n]{6,})'|([^\s"'#;,\r\n]{6,}))`)
)

func isIgnoredSecretValue(v string) bool {
	low := strings.ToLower(strings.TrimSpace(v))
	if low == "" || strings.Contains(low, "已脱敏") || strings.Contains(low, "***") {
		return true
	}
	// 仅跳过 $ENV_VAR / ${ENV_VAR} 变量引用，不跳过 $2a$ / $6$ 等密码哈希。
	if strings.HasPrefix(low, "${") || (strings.HasPrefix(low, "$") && len(low) > 1 && ((low[1] >= 'a' && low[1] <= 'z') || low[1] == '_')) {
		return true
	}
	switch low {
	case "true", "false", "yes", "no", "none", "null", "undefined", "empty", "changeme", "<redacted>":
		return true
	}
	return false
}

// RedactSecrets 对发送给模型的文本执行常见私钥、API Token、URL 凭据与敏感键值对脱敏。
// 返回脱敏后的文本以及替换次数。
func RedactSecrets(s string) (string, int) {
	return RedactSecretsWithCustom(s, nil)
}

// RedactSecretsWithCustom 在内置规则基础上额外应用用户自定义的脱敏正则表达式。
func RedactSecretsWithCustom(s string, customPatterns []*regexp.Regexp) (string, int) {
	if s == "" {
		return "", 0
	}
	count := 0
	replaceAll := func(re *regexp.Regexp, src, repl string) string {
		return re.ReplaceAllStringFunc(src, func(_ string) string {
			count++
			return repl
		})
	}

	out := replaceAll(rePEMPrivateKey, s, "[已脱敏:PRIVATE_KEY]")
	out = replaceAll(rePGPPrivateKey, out, "[已脱敏:PGP_KEY]")
	out = replaceAll(reAWSAccessKey, out, "[已脱敏:AWS_KEY]")
	out = replaceAll(reAliyunAccessKey, out, "[已脱敏:ALIYUN_KEY]")
	out = replaceAll(reTencentKey, out, "[已脱敏:TENCENT_KEY]")
	out = replaceAll(reAnthropicKey, out, "[已脱敏:API_KEY]")
	out = replaceAll(reOpenAIKey, out, "[已脱敏:API_KEY]")
	out = replaceAll(reStripeKey, out, "[已脱敏:STRIPE_KEY]")
	out = replaceAll(reGitHubToken, out, "[已脱敏:GH_TOKEN]")
	out = replaceAll(reGitLabToken, out, "[已脱敏:GL_TOKEN]")
	out = replaceAll(reNpmToken, out, "[已脱敏:NPM_TOKEN]")
	out = replaceAll(rePyPIToken, out, "[已脱敏:PYPI_TOKEN]")
	out = replaceAll(reHFToken, out, "[已脱敏:HF_TOKEN]")
	out = replaceAll(reSlackToken, out, "[已脱敏:SLACK_TOKEN]")
	out = replaceAll(reGoogleAPIKey, out, "[已脱敏:GOOGLE_KEY]")
	out = replaceAll(reJWT, out, "[已脱敏:JWT]")

	out = reAuthHeader.ReplaceAllStringFunc(out, func(m string) string {
		sub := reAuthHeader.FindStringSubmatch(m)
		if len(sub) != 3 || isIgnoredSecretValue(sub[2]) {
			return m
		}
		count++
		return sub[1] + "[已脱敏]"
	})

	out = reURLCreds.ReplaceAllStringFunc(out, func(m string) string {
		sub := reURLCreds.FindStringSubmatch(m)
		if len(sub) != 4 || isIgnoredSecretValue(sub[2]) {
			return m
		}
		count++
		return sub[1] + "[已脱敏]" + sub[3]
	})

	out = reKubeCertData.ReplaceAllStringFunc(out, func(m string) string {
		sub := reKubeCertData.FindStringSubmatch(m)
		if len(sub) != 3 || isIgnoredSecretValue(sub[2]) {
			return m
		}
		count++
		return sub[1] + "[已脱敏]"
	})

	out = reJSONPrivKey.ReplaceAllStringFunc(out, func(m string) string {
		sub := reJSONPrivKey.FindStringSubmatch(m)
		if len(sub) != 4 || isIgnoredSecretValue(sub[2]) {
			return m
		}
		count++
		return sub[1] + "[已脱敏]" + sub[3]
	})

	out = reNetrcPass.ReplaceAllStringFunc(out, func(m string) string {
		sub := reNetrcPass.FindStringSubmatch(m)
		if len(sub) != 3 || isIgnoredSecretValue(sub[2]) {
			return m
		}
		count++
		return sub[1] + "[已脱敏]"
	})

	out = reSensitiveKV.ReplaceAllStringFunc(out, func(m string) string {
		sub := reSensitiveKV.FindStringSubmatch(m)
		if len(sub) < 7 {
			return m
		}
		key, sep := sub[1], sub[2]
		val := sub[4]
		quote := `"`
		if val == "" {
			val = sub[5]
			quote = `'`
		}
		if val == "" {
			val = sub[6]
			quote = ""
		}
		if isIgnoredSecretValue(val) {
			return m
		}
		count++
		return key + sep + quote + "[已脱敏]" + quote
	})

	for _, re := range customPatterns {
		if re == nil {
			continue
		}
		out = replaceAll(re, out, "[已脱敏:自定义]")
	}

	return out, count
}

// RedactMessagesWithFunc 使用自定义脱敏函数对消息切片做深拷贝脱敏（覆盖正文、推理与工具参数）。
func RedactMessagesWithFunc(msgs []Message, fn func(string) (string, int)) ([]Message, int) {
	if fn == nil || len(msgs) == 0 {
		return msgs, 0
	}
	total := 0
	out := make([]Message, len(msgs))
	for i, m := range msgs {
		if m.Content != "" {
			c, n := fn(m.Content)
			m.Content = c
			total += n
		}
		if m.ReasoningContent != "" {
			r, n := fn(m.ReasoningContent)
			m.ReasoningContent = r
			total += n
		}
		if len(m.ToolCalls) > 0 {
			tcs := make([]ToolCall, len(m.ToolCalls))
			copy(tcs, m.ToolCalls)
			for j := range tcs {
				if tcs[j].Function.Arguments != "" {
					a, n := fn(tcs[j].Function.Arguments)
					tcs[j].Function.Arguments = a
					total += n
				}
			}
			m.ToolCalls = tcs
		}
		out[i] = m
	}
	return out, total
}

// RedactMessages 使用内置与自定义正则对整组消息做统一出站脱敏。
func RedactMessages(msgs []Message, customPatterns []*regexp.Regexp) ([]Message, int) {
	return RedactMessagesWithFunc(msgs, func(s string) (string, int) {
		return RedactSecretsWithCustom(s, customPatterns)
	})
}

var (
	cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")
	reIPv4Cand  = regexp.MustCompile(`(?:\d{1,3}\.){3}\d{1,3}`)
	reIPv6Cand  = regexp.MustCompile(`[0-9A-Fa-f:]{2,39}`)
	reIPAlias   = regexp.MustCompile(`\[IP_(\d+)\]`)
)

// RedactSessionOptions 控制会话级脱敏器行为：私钥/Token/密码始终单向脱敏不可还原；
// 仅私有 IP 与自定义 CIDR 使用会话内稳定可逆占位符（[IP_1]、[IP_2]...）。
type RedactSessionOptions struct {
	CustomPatterns   []*regexp.Regexp
	RedactPrivateIPs bool
	ExtraCIDRs       []netip.Prefix
	MaxAliases       int // 默认 512
}

// RedactSession 在单个对话或 MCP 连接内维持稳定的 IP 占位符映射（线程安全）。
type RedactSession struct {
	mu      sync.Mutex
	opts    RedactSessionOptions
	ipToTag map[string]string
	tagToIP map[string]string
	nextIdx int
}

// NewRedactSession 创建一个新的会话级可逆 IP 脱敏器。
func NewRedactSession(opts RedactSessionOptions) *RedactSession {
	if opts.MaxAliases <= 0 {
		opts.MaxAliases = 512
	}
	return &RedactSession{
		opts:    opts,
		ipToTag: make(map[string]string),
		tagToIP: make(map[string]string),
	}
}

// Reset 清空会话内所有 IP 占位符映射（锁库/关闭连接时调用）。
func (rs *RedactSession) Reset() {
	if rs == nil {
		return
	}
	rs.mu.Lock()
	defer rs.mu.Unlock()
	clear(rs.ipToTag)
	clear(rs.tagToIP)
	rs.nextIdx = 0
}

// ParseCIDRLines 逐行解析并校验 CIDR 网段列表，遇到无效行返回 1-based 行号与原文。
func ParseCIDRLines(lines []string) ([]netip.Prefix, int, string, error) {
	var out []netip.Prefix
	for i, raw := range lines {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		pfx, err := netip.ParsePrefix(s)
		if err != nil {
			return nil, i + 1, s, err
		}
		out = append(out, pfx.Masked())
	}
	return out, 0, "", nil
}

func (rs *RedactSession) shouldMaskAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	// 先匹配用户显式指定的 ExtraCIDRs（允许用户主动掩码回环或特定公网段）
	for _, pfx := range rs.opts.ExtraCIDRs {
		if pfx.Contains(addr) {
			return true
		}
	}
	if !rs.opts.RedactPrivateIPs {
		return false
	}
	// 默认保留回环地址（127.0.0.1 / ::1），避免破坏本机调试或端口转发语义。
	if addr.IsLoopback() {
		return false
	}
	return addr.IsPrivate() || addr.IsLinkLocalUnicast() || cgnatPrefix.Contains(addr)
}

func (rs *RedactSession) aliasLocked(canonical string) string {
	if tag, ok := rs.ipToTag[canonical]; ok {
		return tag
	}
	if rs.nextIdx >= rs.opts.MaxAliases {
		return "[已脱敏:IP]"
	}
	rs.nextIdx++
	tag := fmt.Sprintf("[IP_%d]", rs.nextIdx)
	rs.ipToTag[canonical] = tag
	rs.tagToIP[tag] = canonical
	return tag
}

func isIPv4BoundaryByte(b byte) bool {
	return (b >= '0' && b <= '9') || b == '.'
}

func isIPv6BoundaryByte(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F') || b == ':'
}

// Redact 执行单向秘密脱敏 + 可选私有 IP / CIDR 会话级占位符替换。
func (rs *RedactSession) Redact(s string) (string, int) {
	if s == "" {
		return "", 0
	}
	if rs == nil {
		return RedactSecrets(s)
	}
	out, count := RedactSecretsWithCustom(s, rs.opts.CustomPatterns)
	if !rs.opts.RedactPrivateIPs && len(rs.opts.ExtraCIDRs) == 0 {
		return out, count
	}

	rs.mu.Lock()
	defer rs.mu.Unlock()

	replaceIPv4 := func(src string) string {
		idxs := reIPv4Cand.FindAllStringIndex(src, -1)
		if len(idxs) == 0 {
			return src
		}
		var b strings.Builder
		last := 0
		for _, pair := range idxs {
			start, end := pair[0], pair[1]
			if (start > 0 && isIPv4BoundaryByte(src[start-1])) || (end < len(src) && isIPv4BoundaryByte(src[end])) {
				continue
			}
			cand := src[start:end]
			addr, err := netip.ParseAddr(cand)
			if err != nil || !addr.Is4() || !rs.shouldMaskAddr(addr) {
				continue
			}
			b.WriteString(src[last:start])
			b.WriteString(rs.aliasLocked(addr.String()))
			count++
			last = end
		}
		if last == 0 {
			return src
		}
		b.WriteString(src[last:])
		return b.String()
	}

	replaceIPv6 := func(src string) string {
		if !strings.ContainsRune(src, ':') {
			return src
		}
		idxs := reIPv6Cand.FindAllStringIndex(src, -1)
		if len(idxs) == 0 {
			return src
		}
		var b strings.Builder
		last := 0
		for _, pair := range idxs {
			start, end := pair[0], pair[1]
			if (start > 0 && isIPv6BoundaryByte(src[start-1])) || (end < len(src) && isIPv6BoundaryByte(src[end])) {
				continue
			}
			cand := src[start:end]
			if !strings.ContainsRune(cand, ':') || strings.Count(cand, ":") < 2 {
				continue
			}
			// 避免把纯时间格式如 12:34:56 误判为 IPv6；必须通过 ParseAddr 校验。
			addr, err := netip.ParseAddr(cand)
			if err != nil || !addr.Is6() || !rs.shouldMaskAddr(addr) {
				continue
			}
			b.WriteString(src[last:start])
			b.WriteString(rs.aliasLocked(addr.String()))
			count++
			last = end
		}
		if last == 0 {
			return src
		}
		b.WriteString(src[last:])
		return b.String()
	}

	out = replaceIPv4(out)
	out = replaceIPv6(out)
	return out, count
}

// Restore 仅将本会话生成的 [IP_N] 占位符还原为对应真实 IP；私钥/Token/密码等单向脱敏永不还原。
func (rs *RedactSession) Restore(s string) string {
	if rs == nil || s == "" || !strings.Contains(s, "[IP_") {
		return s
	}
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if len(rs.tagToIP) == 0 {
		return s
	}
	return reIPAlias.ReplaceAllStringFunc(s, func(tag string) string {
		if ip, ok := rs.tagToIP[tag]; ok {
			return ip
		}
		return tag
	})
}
