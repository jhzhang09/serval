package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/egoist/mygo/ui"
	"maps"
	"net"
	"serval/core/hosts"
	"serval/core/keys"
	"serval/core/serial"
	"serval/core/sshconn"
	"serval/core/telnet"
	"serval/core/totp"
	"serval/core/vault"
	"serval/locales"
	"slices"
	"strconv"
	"strings"
	"time"
)

// open 打开主机：已有会话时切换过去，否则新建连接。
func (a *app) open(h hosts.Host) {
	// 先保留当前同名会话，也允许返回串口、Telnet 和重连中的标签。
	t := a.current()
	if t == nil || t.host.ID != h.ID {
		t = nil
		for _, candidate := range a.tabs {
			if candidate.host.ID == h.ID {
				t = candidate
				break
			}
		}
	}
	if t != nil {
		a.activateTab(t)
		if a.isSavedHost(h.ID) {
			a.recordRecentHost(h.ID)
		}
		return
	}
	a.connect(h, nil)
}

// connect 在后台建立连接，有跳板机时逐跳连接。creds 是用户刚输入的密码或口令，
// 按链路位置（见 authSheet.hop）索引，只用于这一次连接尝试；没输入的部分用保险库里保存的。
func (a *app) connect(h hosts.Host, creds map[int]credential) {
	a.connectWithLayout(h, creds, nil, 0)
}

// connectOpts 控制新建连接的布局恢复、槽位排序、同主机并行拨号与自动监控选项。
type connectOpts struct {
	layout        *savedPane
	slot          int
	allowParallel bool
	autoMonitor   bool
}

// connectWithLayout 在后台建立连接，并按 layout 恢复窗格结构（为 nil 时打开单个窗格）。
// slot 是恢复会话时这个标签在上次会话里的位置（从 1 开始），普通连接为 0。
func (a *app) connectWithLayout(h hosts.Host, creds map[int]credential, layout *savedPane, slot int) {
	a.connectWithOptions(h, creds, connectOpts{layout: layout, slot: slot})
}

func (a *app) connectWithOptions(h hosts.Host, creds map[int]credential, opts connectOpts) {
	if !opts.allowParallel && !a.hasTabForHost(h.ID) && a.isHostConnecting(h.ID) {
		return
	}
	switch h.EffectiveProtocol() {
	case hosts.ProtocolTelnet:
		a.connectTelnetAt(h, opts.slot)
		return
	case hosts.ProtocolSerial:
		a.connectSerialAt(h, opts.slot)
		return
	}

	a.notice.Set("")
	ctx, cancel := context.WithCancel(context.Background())
	cfg, route, used, chain, err := a.prepareDialConfig(ctx, h, creds)
	if err != nil {
		cancel()
		a.notice.Set(err.Error())
		return
	}
	connKey := a.beginConnect(h, ctx, cancel, locales.AppPhaseEstablishing())

	leafCount := 1
	if opts.layout != nil {
		leafCount = opts.layout.leaves()
	}
	if leafCount < 1 {
		leafCount = 1
	}

	shellTimeout := a.shellTimeout()

	// cancel 只能在回到主线程之后调用：connectFailed 靠 ctx 区分“用户主动取消”和
	// 真正的连接失败，提前调用会把失败误判成取消，错误提示就丢了。
	go func() {
		client, err := sshconn.Dial(ctx, cfg)
		var shells []*sshconn.Shell
		if err == nil {
			a.post(func() {
				if !a.vaultOpen() || a.connectingPhase == nil {
					return
				}
				if _, ok := a.connecting[connKey]; ok {
					a.connectingPhase[connKey] = locales.AppPhaseOpeningShell()
					a.emitConnecting()
				}
			})
			shells = make([]*sshconn.Shell, leafCount)
			for i := 0; i < leafCount; i++ {
				shellCtx, cancelShell := context.WithTimeout(ctx, shellTimeout)
				shells[i], err = client.OpenShellContext(shellCtx, 80, 24)
				cancelShell()
				if err != nil {
					for j := 0; j < i; j++ {
						shells[j].Close()
					}
					client.Close()
					shells = nil
					break
				}
			}
		}
		if !a.post(func() {
			defer cancel()
			a.endConnect(connKey)
			if err != nil {
				a.connectFailed(ctx, h, route, used, err)
				return
			}
			if ctx.Err() != nil {
				// 用户在连接刚好完成时取消了，不再打开会话。
				go func() {
					for _, s := range shells {
						s.Close()
					}
					client.Close()
				}()
				return
			}
			a.rememberCredentials(chain, used)
			if !a.local.DisableDistroProbe && h.Distro == "" {
				a.probeDistroAsync(h, client)
			}
			if opts.layout != nil {
				a.addTabWithLayoutOptions(h, client, shells, opts.layout, opts.slot, opts.autoMonitor)
			} else if opts.slot > 0 || opts.autoMonitor {
				a.addTabWithLayoutOptions(h, client, shells, &savedPane{}, opts.slot, opts.autoMonitor)
			} else {
				a.addTab(h, client, shells[0])
			}
		}) {
			cancel()
			if err == nil {
				for _, s := range shells {
					if s != nil {
						s.Close()
					}
				}
				if client != nil {
					client.Close()
				}
			}
		}
	}()
}

// prepareDialConfig 准备连接一台主机所需的全部跳板机和认证配置。必须在主线程调用。
func (a *app) prepareDialConfig(ctx context.Context, h hosts.Host, creds map[int]credential) (sshconn.Config, []hosts.Host, map[int]credential, []hosts.Host, error) {
	return a.prepareDialConfigForHost(ctx, h, creds, true)
}

func (a *app) prepareDialConfigForHost(ctx context.Context, h hosts.Host, creds map[int]credential, refreshSaved bool) (sshconn.Config, []hosts.Host, map[int]credential, []hosts.Host, error) {
	// 调用方手里的可能是旧副本（例如标签里的主机，之后又保存了密码），以保险库里的为准；
	// 表单“测试连接”则直接使用表单当前未保存的候选配置。
	if refreshSaved {
		if fresh, ok := a.hostByID(h.ID); ok {
			h = fresh
		}
	}
	route, err := hosts.ResolveRoute(h, a.hosts, a.localUser)
	if err != nil {
		return sshconn.Config{}, nil, nil, nil, fmt.Errorf("%s%w", locales.ConnectFailed(h.Name), err)
	}
	// 代理只用于第一跳。目标主机没设代理时，沿用第一台跳板机自己的代理设置：
	// 那台跳板机单独连接时要走这个代理，经由它连接时自然也要。
	proxyOwner := h
	if !hasProxy(h) && len(route) > 0 {
		proxyOwner = route[0]
	}
	proxy, err := a.dialProxy(proxyOwner)
	if err != nil {
		return sshconn.Config{}, nil, nil, nil, fmt.Errorf("%s%w", locales.ConnectFailed(h.Name), err)
	}

	// 所有跳共用一个主机密钥策略：每台机器都要核对指纹，信任记录也存在同一处。
	policy := &sshconn.HostKeyPolicy{
		ReadOnlyFiles: a.knownHosts,
		Trusted: vaultTrust{
			Vault: a.vault,
			OnChanged: func() {
				a.post(func() {
					if !a.vaultOpen() {
						return
					}
					a.emitKnownHosts()
					a.noteVaultChanged()
				})
			},
		},
		Confirm: func(info sshconn.HostKeyInfo) bool { return a.confirmHostKey(ctx, info) },
	}
	chain := append(slices.Clone(route), h) // 链路上的全部机器，最后一台是目标
	used := make(map[int]credential, len(chain))
	configs := make([]sshconn.Config, len(chain))
	for i, hh := range chain {
		if hh.IdentityID != "" {
			ident, ok := a.identityByID(hh.IdentityID)
			if !ok {
				return sshconn.Config{}, nil, nil, nil, errors.New(locales.AppSelectedIdentityDeleted(hh.Name))
			}
			hh = hosts.ApplyIdentity(hh, ident)
		}
		key, hasKey := a.keyByID(hh.KeyID)
		if hh.Auth == hosts.AuthKey && !hasKey {
			return sshconn.Config{}, nil, nil, nil, errors.New(locales.AppSelectedKeyDeleted(hh.Name))
		}
		c := creds[i]
		fillSaved(hh, key, hasKey, &c)
		used[i] = c
		configs[i] = hopConfig(hh, key, hasKey, c, a.localUser, policy)
		if i < len(route) {
			configs[i].ForwardAgent = false
		}
		if ag := a.activeSSHAgent(); ag != nil && (configs[i].UseAgent || configs[i].ForwardAgent) {
			configs[i].Agent = ag
		}
		who := hh
		configs[i].Challenge = func(name, instruction string, questions []sshconn.Question) ([]string, error) {
			return a.askChallenge(ctx, who, name, instruction, questions)
		}
	}
	cfg := configs[len(route)]
	cfg.Jumps = configs[:len(route)]
	cfg.Proxy = proxy
	return cfg, route, used, chain, nil
}

// hasProxy 报告主机是否设置了代理（引用的代理配置或旧版直接填写的地址）。
func hasProxy(h hosts.Host) bool { return h.ProxyID != "" || h.Proxy != "" }

// dialProxy 把主机的代理设置转成连接用的配置。没有代理时返回 nil。
// 引用的代理已被删除时报错，而不是悄悄直连：用户可能就是靠代理才能出网。
func (a *app) dialProxy(h hosts.Host) (*sshconn.Proxy, error) {
	if h.ProxyID != "" {
		p, ok := a.proxyByID(h.ProxyID)
		if !ok {
			return nil, errors.New(locales.AppSelectedProxyDeleted(h.Name))
		}
		kind := p.Kind
		if kind == "" {
			kind = hosts.ProxySOCKS5
		}
		return &sshconn.Proxy{Kind: kind, Addr: net.JoinHostPort(p.Address, strconv.Itoa(p.Port)),
			User: p.User, Password: p.Password}, nil
	}
	proxy, err := sshconn.ParseProxy(h.Proxy)
	if err != nil {
		return nil, fmt.Errorf("%s%w", locales.AppProxyInvalid(), err)
	}
	return proxy, nil
}

// hopConfig 生成连接链路上一台机器的配置。认证方式决定尝试哪些登录方法。
func hopConfig(h hosts.Host, key keys.Key, hasKey bool, c credential, localUser string, policy *sshconn.HostKeyPolicy) sshconn.Config {
	user := h.User
	if user == "" {
		user = localUser
	}
	cfg := sshconn.Config{Host: h.Address, Port: h.Port, User: user, UseAgent: true,
		ForwardAgent: h.ForwardAgent,
		HostKeys:     policy, Password: c.password, KeyPassphrase: c.passphrase}
	if hasKey && h.Auth != hosts.AuthPassword {
		cfg.KeyPEM = []byte(key.PrivateKey)
		if cert := strings.TrimSpace(key.Certificate); cert != "" {
			cfg.CertText = []byte(cert)
		}
	}
	switch h.Auth {
	case hosts.AuthPassword:
		cfg.UseAgent, cfg.KeyPassphrase = false, ""
	case hosts.AuthKey:
		cfg.UseAgent, cfg.Password = false, ""
	}
	return cfg
}

// fillSaved 用保险库里保存的内容补上用户这次没输入的密码和口令。
func fillSaved(h hosts.Host, key keys.Key, hasKey bool, c *credential) {
	if c.password == "" && h.Auth != hosts.AuthKey && h.Password != "" {
		c.password, c.storedPassword = h.Password, true
	}
	if c.passphrase == "" && hasKey && h.Auth != hosts.AuthPassword && key.Passphrase != "" {
		c.passphrase, c.storedPassphrase = key.Passphrase, true
	}
}

// rememberCredentials 在连接成功后处理“记住密码”：勾选了的存进保险库（绑定了身份的写回身份，
// 否则密码存在主机上；口令存在私钥上）；这次手动输入却没勾选的，清掉保险库里的旧内容，取消勾选就是不想让它记住。
// 临时写在跳板机列表里的地址（不是保存的主机）没有地方存，跳过。
func (a *app) rememberCredentials(chain []hosts.Host, used map[int]credential) {
	var changes []vault.Change
	updatedIdentities := map[string]hosts.Identity{}
	updatedKeys := map[string]keys.Key{}
	for i, hh := range chain {
		c := used[i]
		saved, isSaved := a.hostByID(hh.ID)
		if !isSaved {
			continue
		}
		effKeyID := saved.KeyID
		if saved.IdentityID != "" {
			ident, ok := updatedIdentities[saved.IdentityID]
			if !ok {
				ident, ok = a.identityByID(saved.IdentityID)
			}
			if ok {
				effKeyID = ident.KeyID
				if c.password != "" && !c.storedPassword {
					if next := choose(c.savePassword, c.password); next != ident.Password {
						ident.Password = next
						updatedIdentities[ident.ID] = ident
					}
				}
			}
		} else if c.password != "" && !c.storedPassword {
			if next := choose(c.savePassword, c.password); next != saved.Password {
				saved.Password = next
				changes = append(changes, hostChange(saved))
			}
		}
		if effKeyID != "" && c.passphrase != "" && !c.storedPassphrase {
			key, ok := updatedKeys[effKeyID]
			if !ok {
				key, ok = a.keyByID(effKeyID)
			}
			if ok {
				if next := choose(c.savePassphrase, c.passphrase); next != key.Passphrase {
					key.Passphrase = next
					updatedKeys[key.ID] = key
				}
			}
		}
	}
	for _, ident := range updatedIdentities {
		changes = append(changes, identityChange(ident))
	}
	for _, key := range updatedKeys {
		changes = append(changes, keyChange(key))
	}
	if len(changes) == 0 || a.vault.State() == vault.Unprotected {
		return // 保存秘密前一定已经设置了主密码（见 submitSecret），这里只是兜底，不把秘密写进未加密的保险库
	}
	if err := a.apply(changes...); err != nil {
		a.toast(ui.Toast{Title: locales.AppSavePasswordFailed(), Description: err.Error(), Type: "error"})
	}
}

func choose(keep bool, value string) string {
	if keep {
		return value
	}
	return ""
}

func (a *app) cancelConnect(id string) {
	hostID := id
	if ch, ok := a.connectingHost[id]; ok && ch.ID != "" {
		hostID = ch.ID
	}
	if a.openFilesOnHostID == hostID {
		a.openFilesOnHostID = ""
	}
	if cancel, ok := a.connecting[id]; ok {
		cancel()
	}
}

func (a *app) connectFailed(ctx context.Context, h hosts.Host, route []hosts.Host, creds map[int]credential, err error) {
	if ctx.Err() != nil {
		return // 用户主动取消，无需提示
	}
	// 先弄清楚是哪一台机器出的错：跳板机的错误包在 HopError 里，其余都属于目标主机。
	hop, who := len(route), h
	var hopErr *sshconn.HopError
	if errors.As(err, &hopErr) && hopErr.Hop < len(route) {
		hop, who = hopErr.Hop, route[hopErr.Hop]
	}
	c := creds[hop]
	var changed *sshconn.HostKeyChangedError
	switch {
	case errors.As(err, &changed):
		// 最需要讲清楚的安全事件：说明风险，并给出确实需要时的处理办法。
		a.notice.Set(locales.AppHostKeyMismatch(who.Name, changed.Host))
	case errors.Is(err, sshconn.ErrHostKeyRejected):
		a.notice.Set(locales.AppHostKeyNotTrusted(who.Name))
	case errors.Is(err, sshconn.ErrKeyEncrypted):
		a.askSecret(h, who, hop, creds, true, locales.AppKeyEncryptedContinue())
		return
	case errors.Is(err, sshconn.ErrBadPassphrase):
		message := locales.AppPassphraseWrong()
		if c.storedPassphrase {
			message = locales.AppSavedPassphraseWrong()
		}
		a.askSecret(h, who, hop, creds, true, message)
		return
	case errors.Is(err, errChallengeCancelled):
		a.notice.Set(locales.AppChallengeIncomplete(who.Name))
	case errors.Is(err, sshconn.ErrNoAuthMethod):
		a.askSecret(h, who, hop, creds, false, "")
		return
	case errors.Is(err, sshconn.ErrAgentUnavailable):
		a.notice.Set(locales.AppNoLocalSSHAgent(who.Name))
	case errors.Is(err, sshconn.ErrAgentForwardDenied):
		a.notice.Set(locales.AppSSHAgentRejected(who.Name))
	case errors.Is(err, sshconn.ErrAuthFailed):
		// 这次带了密码还失败，说明是密码本身不对；否则只是还没输入过。
		message := ""
		switch {
		case c.storedPassword:
			message = locales.AppSavedPasswordWrong()
		case c.password != "":
			message = locales.AppPasswordWrong()
		}
		a.askSecret(h, who, hop, creds, false, message)
		return
	default:
		a.notice.Set(friendlySSHConnectError(who.Name, err))
	}
	if a.openFilesOnHostID == h.ID {
		a.openFilesOnHostID = ""
	}
}

// askSecret 为链路上的一台机器询问密码或口令。之前几跳的内容原样带着；
// 这一跳要问的那一项（已经证明不对或者缺失）丢掉，另一项保留。
func (a *app) askSecret(target, who hosts.Host, hop int, creds map[int]credential, passphrase bool, message string) {
	kept := maps.Clone(creds)
	c := kept[hop]
	if passphrase {
		c.passphrase, c.storedPassphrase = "", false
	} else {
		c.password, c.storedPassword = "", false
	}
	kept[hop] = c
	a.auth.reset()
	a.auth.target = target
	a.auth.host = a.effectiveHost(who)
	a.auth.hop = hop
	a.auth.via = who.ID != target.ID
	a.auth.creds = kept
	a.auth.passphrase = passphrase
	a.auth.message = message
	a.auth.remember.Set(true)
	a.auth.open.Set(true)
}

// submitSecret 用输入的密码或口令重新连接，然后立刻清空面板。勾选了“记住”而保险库还没有
// 主密码时，先设置主密码：秘密不能写进未加密的保险库。
func (a *app) submitSecret() {
	remember := a.auth.remember.Peek()
	if _, saved := a.hostByID(a.auth.host.ID); remember && saved && a.vault.State() == vault.Unprotected {
		a.requireProtection(a.submitSecret)
		return
	}
	creds := maps.Clone(a.auth.creds)
	if creds == nil {
		creds = map[int]credential{}
	}
	secret := a.auth.secret.Peek()
	c := creds[a.auth.hop]
	if a.auth.passphrase {
		c.passphrase, c.savePassphrase = secret, remember
	} else {
		c.password, c.savePassword = secret, remember
	}
	creds[a.auth.hop] = c
	target := a.auth.target
	a.auth.reset()
	a.connect(target, creds)
}

func (a *app) connectTelnet(h hosts.Host) {
	a.connectTelnetAt(h, 0)
}

func (a *app) connectTelnetAt(h hosts.Host, slot int) {
	if slot == 0 && !a.hasTabForHost(h.ID) && a.isHostConnecting(h.ID) {
		return
	}
	a.notice.Set("")
	ctx, cancel := context.WithCancel(context.Background())
	connKey := a.beginConnect(h, ctx, cancel, locales.AppPhaseConnectingTelnet())

	port := h.Port
	if port <= 0 {
		port = 23
	}
	addr := net.JoinHostPort(h.Address, strconv.Itoa(port))

	go func() {
		tConn, err := telnet.DialContext(ctx, addr)
		if !a.post(func() {
			defer cancel()
			a.endConnect(connKey)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				a.notice.Set(friendlyTelnetError(err))
				return
			}
			if ctx.Err() != nil {
				_ = tConn.Close()
				return
			}
			a.addTabWithConnAt(h, tConn, tConn, slot)
		}) {
			cancel()
			if err == nil && tConn != nil {
				_ = tConn.Close()
			}
		}
	}()
}

func (a *app) connectSerial(h hosts.Host) {
	a.connectSerialAt(h, 0)
}

func (a *app) connectSerialAt(h hosts.Host, slot int) {
	if a.isHostConnecting(h.ID) {
		return
	}
	a.notice.Set("")
	ctx, cancel := context.WithCancel(context.Background())
	connKey := a.beginConnect(h, ctx, cancel, locales.AppPhaseOpeningSerial())

	stopBits := serial.StopBits1
	if h.EffectiveStopBits() == 2 {
		stopBits = serial.StopBits2
	}
	cfg := serial.Config{
		Name:     h.Address,
		BaudRate: h.EffectiveBaudRate(),
		DataBits: h.EffectiveDataBits(),
		Parity:   serial.Parity(h.EffectiveParity()),
		StopBits: stopBits,
	}

	go func() {
		port, err := serial.Open(cfg)
		if !a.post(func() {
			defer cancel()
			a.endConnect(connKey)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				a.notice.Set(friendlySerialError(err, h.Address))
				return
			}
			if ctx.Err() != nil {
				_ = port.Close()
				return
			}
			a.addTabWithConnAt(h, port, port, slot)
		}) {
			cancel()
			if err == nil && port != nil {
				_ = port.Close()
			}
		}
	}()
}

// confirmHostKey 在连接 goroutine 上阻塞，直到用户回答或连接被取消。
func (a *app) confirmHostKey(ctx context.Context, info sshconn.HostKeyInfo) bool {
	answer := make(chan bool, 1)
	prompt := &hostKeyPrompt{info: info, answer: answer}
	if !a.post(func() {
		if ctx.Err() != nil || !a.vaultOpen() {
			return
		}
		a.prompts = append(a.prompts, prompt)
		a.emitPrompts()
	}) {
		return false
	}
	select {
	case v := <-answer:
		return v
	case <-ctx.Done():
		a.post(func() {
			a.prompts = slices.DeleteFunc(a.prompts, func(p *hostKeyPrompt) bool { return p == prompt })
			a.emitPrompts()
		})
		return false
	}
}

// ErrChallengeCancelled 表示用户取消了多步验证。
var errChallengeCancelled = errors.New("已取消多步验证")

// askChallenge 在连接 goroutine 上阻塞，直到用户回答多步验证或连接被取消。
// 询问排队显示：经跳板机时跳板机和目标主机可能先后都要验证码，后来的不能覆盖前面的。
func (a *app) askChallenge(ctx context.Context, host hosts.Host, name, instruction string, questions []sshconn.Question) ([]string, error) {
	// 验证码能全部算出来时不弹面板：连接 goroutine 上就能回答，不必回到主线程。
	if answers, ok := autoTOTP(host, questions, time.Now()); ok {
		return answers, nil
	}
	ch := make(chan challengeResult, 1)
	prompt := &challengeSheet{
		host:        host,
		name:        name,
		instruction: instruction,
		questions:   questions,
		answers:     make([]string, len(questions)),
		answerChan:  ch,
	}
	if !a.post(func() {
		if ctx.Err() != nil || !a.vaultOpen() {
			return
		}
		prompt.ensureSignals()
		a.challenges = append(a.challenges, prompt)
		a.emitChallenges()
	}) {
		return nil, context.Canceled
	}
	select {
	case res := <-ch:
		return res.answers, res.err
	case <-ctx.Done():
		a.post(func() { a.removeChallenge(prompt) })
		return nil, ctx.Err()
	}
}

// autoTOTP 在每个问题都像验证码、并且主机保存了密钥时，算出全部答案。
// 有一题不像验证码，或者密钥无效，就交给用户，避免把验证码填进不相干的问题。
func autoTOTP(host hosts.Host, questions []sshconn.Question, now time.Time) ([]string, bool) {
	if host.TOTPSecret == "" || len(questions) == 0 {
		return nil, false
	}
	answers := make([]string, len(questions))
	for i, q := range questions {
		if !looksLikeOTP(q.Text) {
			return nil, false
		}
		code, err := totp.Code(totp.Params{
			Secret: host.TOTPSecret, Digits: host.TOTPDigits,
			Period: host.TOTPPeriod, Algorithm: host.TOTPAlgorithm,
		}, now)
		if err != nil {
			return nil, false
		}
		answers[i] = code
	}
	return answers, true
}

// looksLikeOTP 判断多步验证的问题是不是在要一次性验证码。
func looksLikeOTP(q string) bool {
	q = strings.ToLower(q)
	if strings.Contains(q, "password") || strings.Contains(q, "密码") {
		return false
	}
	for _, hint := range []string{
		"otp", "totp", "验证码", "动态口令", "one-time", "one time",
		"authenticator", "verification code", "2fa", "two-factor", "two factor",
	} {
		if strings.Contains(q, hint) {
			return true
		}
	}
	return false
}

// currentChallenge 返回正在显示的多步验证询问。
func (a *app) currentChallenge() *challengeSheet {
	if len(a.challenges) == 0 {
		return nil
	}
	return a.challenges[0]
}

func (a *app) removeChallenge(c *challengeSheet) {
	a.challenges = slices.DeleteFunc(a.challenges, func(x *challengeSheet) bool { return x == c })
	a.emitChallenges()
}

// submitChallenge 交出当前询问的回答。答案只经 channel 交给连接 goroutine，不留在界面状态里。
func (a *app) submitChallenge() {
	ch := a.currentChallenge()
	if ch == nil {
		return
	}
	answers := make([]string, len(ch.questions))
	for i := range ch.questions {
		if i < len(ch.answerSigs) && ch.answerSigs[i] != nil {
			answers[i] = ch.answerSigs[i].Peek()
		} else if i < len(ch.answers) {
			answers[i] = ch.answers[i]
		}
	}
	ch.answers = answers
	a.removeChallenge(ch)
	ch.answerChan <- challengeResult{answers: answers}
}

func (a *app) cancelChallenge() {
	ch := a.currentChallenge()
	if ch == nil {
		return
	}
	a.removeChallenge(ch)
	ch.answerChan <- challengeResult{err: errChallengeCancelled}
}
