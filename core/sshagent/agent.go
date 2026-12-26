// Package sshagent 提供纯 Go、跨平台的内置 SSH Agent 服务端。
//
// 它通过本机 Unix domain socket（macOS/Linux）或仅限当前用户的 Named Pipe（Windows）
// 实现 OpenSSH agent 协议（只读暴露保险库中允许对外使用的私钥与 OpenSSH 用户证书），
// 可选透传系统 ssh-agent（兼容 FIDO2 sk-* 硬件密钥），并支持每次签名确认与审计记录。
package sshagent

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"serval/core/keys"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

const (
	// maxAuditEntries 控制内存中保留的最近签名审计条数。
	maxAuditEntries = 100
	// upstreamListTimeout 限制枚举上游系统 agent 的等待时间，避免上游挂起拖慢所有客户端。
	upstreamListTimeout = 2 * time.Second
	// upstreamSignTimeout 放宽上游签名等待时间，给 FIDO2 硬件按键触摸或 PIN 验证留出充足空间。
	upstreamSignTimeout = 60 * time.Second
	// upstreamDialTimeout 限制连接上游系统 agent 的超时时间。
	upstreamDialTimeout = 3 * time.Second
)

var (
	// ErrReadOnly 表示内置 Agent 只读暴露保险库密钥，拒绝外部增删或锁解锁请求。
	ErrReadOnly = errors.New("sshagent: 内置 SSH Agent 为只读，请在 Serval 密钥管理中增删私钥")
	// ErrLocked 表示保险库当前已锁定或内存签名器已清空。
	ErrLocked = errors.New("sshagent: 保险库已锁定，SSH Agent 暂不可用")
	// ErrKeyNotFound 表示请求的公钥不在当前暴露的钥匙列表中。
	ErrKeyNotFound = errors.New("sshagent: 未找到请求的公钥")
	// ErrApprovalDenied 表示用户拒绝或策略阻止了此次签名请求。
	ErrApprovalDenied = errors.New("sshagent: 签名请求已被拒绝")
	// ErrPassphraseRequired 表示私钥已加密但未保存口令，无法加载进内置 Agent。
	ErrPassphraseRequired = errors.New("sshagent: 私钥加密且未保存口令")
	// ErrAddressInUse 表示目标套接字或命名管道已被其他运行中的进程占用。
	ErrAddressInUse = errors.New("sshagent: SSH Agent 地址已被占用")
)

// KeySource 标识密钥来自 Serval 保险库还是上游系统 ssh-agent。
type KeySource string

const (
	SourceVault    KeySource = "vault"
	SourceUpstream KeySource = "upstream"
)

// SignOutcome 标识一次签名请求的处理结果。
type SignOutcome string

const (
	OutcomeAllowed SignOutcome = "allowed"
	OutcomeDenied  SignOutcome = "denied"
	OutcomeError   SignOutcome = "error"
)

// SignRequest 描述待审批的签名请求元数据（绝不含私钥原文或签名载荷内容）。
type SignRequest struct {
	KeyID       string
	KeyName     string
	KeyType     string
	Fingerprint string
	Source      KeySource
	IsCert      bool
	DataLen     int
	Flags       agent.SignatureFlags
}

// AuditEntry 记录一次签名尝试的脱敏审计信息。
type AuditEntry struct {
	Seq         uint64
	Time        time.Time
	KeyID       string
	KeyName     string
	KeyType     string
	Fingerprint string
	Source      KeySource
	IsCert      bool
	Outcome     SignOutcome
	Error       string
}

// ApproveFunc 在 ConfirmBeforeSign 为真时询问是否允许本次签名。
type ApproveFunc func(ctx context.Context, req SignRequest) (bool, error)

// UpstreamDialer 用于连接上游系统 ssh-agent；为空时使用平台默认 Dial。
type UpstreamDialer func(ctx context.Context, addr string) (net.Conn, error)

// LoadStats 统计 SetKeys 加载保险库密钥时的成功与跳过情况。
type LoadStats struct {
	LoadedKeys       int
	LoadedIdentities int
	SkippedEncrypted int
	SkippedInvalid   int
}

// Config 定义内置 SSH Agent 的启动参数与策略回调。
type Config struct {
	// Endpoint 是监听地址（Unix socket 路径或 Windows Named Pipe 名称）。
	// 为空时按 ConfigDir 自动推导。
	Endpoint  string
	ConfigDir string

	ConfirmBeforeSign bool
	Approve           ApproveFunc

	Passthrough    bool
	UpstreamAddr   string
	UpstreamDialer UpstreamDialer

	OnAudit func(AuditEntry)
}

type vaultEntry struct {
	keyID       string
	name        string
	keyType     string
	fingerprint string
	comment     string
	isCert      bool
	pubBlob     []byte
	signer      ssh.Signer
}

// Server 实现 agent.ExtendedAgent 并在本机套接字/命名管道上提供服务。
type Server struct {
	endpoint       string
	upstreamAddr   string
	upstreamDialer UpstreamDialer
	approve        ApproveFunc
	onAudit        func(AuditEntry)

	ctx    context.Context
	cancel context.CancelFunc

	ln      net.Listener
	cleanup func()

	mu                sync.RWMutex
	locked            bool
	confirmBeforeSign bool
	passthrough       bool
	entries           []vaultEntry
	stats             LoadStats
	auditSeq          uint64
	audit             []AuditEntry
	closed            bool
	conns             map[io.Closer]struct{}

	wg sync.WaitGroup
}

// Start 启动内置 SSH Agent 监听。刚启动时默认处于锁定/空密钥状态，
// 由调用方随后调用 SetKeys 装入已解锁的保险库密钥。
func Start(cfg Config) (*Server, error) {
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		endpoint = DefaultEndpoint(cfg.ConfigDir)
	}
	ln, cleanup, err := listenEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	upstreamAddr := strings.TrimSpace(cfg.UpstreamAddr)
	if upstreamAddr == "" {
		upstreamAddr = defaultUpstreamAddr()
	}
	dialer := cfg.UpstreamDialer
	if dialer == nil {
		dialer = Dial
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		endpoint:          endpoint,
		upstreamAddr:      upstreamAddr,
		upstreamDialer:    dialer,
		approve:           cfg.Approve,
		onAudit:           cfg.OnAudit,
		ctx:               ctx,
		cancel:            cancel,
		ln:                ln,
		cleanup:           cleanup,
		locked:            true,
		confirmBeforeSign: cfg.ConfirmBeforeSign,
		passthrough:       cfg.Passthrough,
		conns:             make(map[io.Closer]struct{}),
	}
	s.wg.Add(1)
	go s.acceptLoop()
	return s, nil
}

// Addr 返回实际监听的端点路径或命名管道名。
func (s *Server) Addr() string {
	return s.endpoint
}

// UpstreamAddr 返回配置的上游系统 ssh-agent 地址（可能为空）。
func (s *Server) UpstreamAddr() string {
	return s.upstreamAddr
}

// Stats 返回最近一次 SetKeys 的加载统计。
func (s *Server) Stats() LoadStats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.stats
}

// Audit 返回最近签名审计记录的副本（最新在前）。
func (s *Server) Audit() []AuditEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.audit)
}

// ClearAudit 清空内存中的审计记录。
func (s *Server) ClearAudit() {
	s.mu.Lock()
	s.audit = nil
	s.mu.Unlock()
}

// UpdatePolicy 热更新签名审批与系统 agent 透传策略，不中断现有连接。
func (s *Server) UpdatePolicy(confirmBeforeSign, passthrough bool) {
	s.mu.Lock()
	s.confirmBeforeSign = confirmBeforeSign
	s.passthrough = passthrough
	s.mu.Unlock()
}

// SetKeys 用保险库当前解锁的私钥替换内存中的暴露集合。
// 仅加载 AgentEnabled 为真的私钥；若绑定了有效的 OpenSSH 用户证书，会先暴露证书条目再暴露基础公钥条目。
func (s *Server) SetKeys(list []keys.Key) LoadStats {
	var entries []vaultEntry
	var stats LoadStats

	for _, k := range list {
		if !k.AgentEnabled {
			continue
		}
		if k.HasUnsavedPassphrase() {
			stats.SkippedEncrypted++
			continue
		}
		pemBytes := []byte(strings.TrimSpace(k.PrivateKey) + "\n")
		var baseSigner ssh.Signer
		var err error
		if k.Passphrase != "" {
			passBytes := []byte(k.Passphrase)
			baseSigner, err = ssh.ParsePrivateKeyWithPassphrase(pemBytes, passBytes)
			clear(passBytes)
		} else {
			baseSigner, err = ssh.ParsePrivateKey(pemBytes)
		}
		clear(pemBytes)
		if err != nil {
			stats.SkippedInvalid++
			continue
		}
		stats.LoadedKeys++

		basePub := baseSigner.PublicKey()
		name := strings.TrimSpace(k.Name)
		if name == "" {
			name = "serval-key"
		}

		// 若绑定有效用户证书且公钥匹配，先暴露证书（与 OpenSSH ssh-add 一致），再暴露普通公钥。
		if certRaw := strings.TrimSpace(k.Certificate); certRaw != "" {
			if pub, _, _, _, perr := ssh.ParseAuthorizedKey([]byte(certRaw)); perr == nil {
				if cert, ok := pub.(*ssh.Certificate); ok && cert.CertType == ssh.UserCert && cert.Key != nil && bytes.Equal(cert.Key.Marshal(), basePub.Marshal()) {
					if certSigner, cerr := ssh.NewCertSigner(cert, baseSigner); cerr == nil {
						certPub := certSigner.PublicKey()
						entries = append(entries, vaultEntry{
							keyID:       k.ID,
							name:        name,
							keyType:     certPub.Type(),
							fingerprint: ssh.FingerprintSHA256(cert),
							comment:     name + " (cert)",
							isCert:      true,
							pubBlob:     certPub.Marshal(),
							signer:      certSigner,
						})
						stats.LoadedIdentities++
					}
				}
			}
		}

		entries = append(entries, vaultEntry{
			keyID:       k.ID,
			name:        name,
			keyType:     basePub.Type(),
			fingerprint: ssh.FingerprintSHA256(basePub),
			comment:     name,
			isCert:      false,
			pubBlob:     basePub.Marshal(),
			signer:      baseSigner,
		})
		stats.LoadedIdentities++
	}

	s.mu.Lock()
	s.entries = entries
	s.stats = stats
	s.locked = false
	s.mu.Unlock()
	return stats
}

// ClearKeys 在锁定保险库或停用服务时立即清空所有内存签名器。
func (s *Server) ClearKeys() {
	s.mu.Lock()
	s.entries = nil
	s.stats = LoadStats{}
	s.locked = true
	s.mu.Unlock()
}

// Close 关闭监听、取消阻塞中的审批请求、强制断开所有活跃连接并清理端点文件。
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.entries = nil
	s.stats = LoadStats{}
	s.locked = true
	s.cancel()
	conns := make([]io.Closer, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.conns = make(map[io.Closer]struct{})
	ln := s.ln
	cleanup := s.cleanup
	s.cleanup = nil
	s.mu.Unlock()

	var err error
	if ln != nil {
		err = ln.Close()
	}
	for _, c := range conns {
		_ = c.Close()
	}
	s.wg.Wait()
	if cleanup != nil {
		cleanup()
	}
	return err
}

func (s *Server) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			s.mu.RLock()
			closed := s.closed
			s.mu.RUnlock()
			if closed || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		if err := verifyPeerCredentials(conn); err != nil {
			_ = conn.Close()
			continue
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			_ = conn.Close()
			return
		}
		s.conns[conn] = struct{}{}
		s.mu.Unlock()

		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			defer func() {
				s.mu.Lock()
				delete(s.conns, c)
				s.mu.Unlock()
				_ = c.Close()
			}()
			_ = agent.ServeAgent(s, c)
		}(conn)
	}
}

func (s *Server) recordAudit(entry AuditEntry) {
	if entry.Time.IsZero() {
		entry.Time = time.Now()
	}
	s.mu.Lock()
	s.auditSeq++
	entry.Seq = s.auditSeq
	s.audit = append([]AuditEntry{entry}, s.audit...)
	if len(s.audit) > maxAuditEntries {
		s.audit = s.audit[:maxAuditEntries]
	}
	cb := s.onAudit
	s.mu.Unlock()
	if cb != nil {
		cb(entry)
	}
}

func (s *Server) usableUpstream() (string, bool) {
	s.mu.RLock()
	passthrough := s.passthrough
	locked := s.locked
	s.mu.RUnlock()
	if !passthrough || locked || s.upstreamAddr == "" {
		return "", false
	}
	if sameEndpoint(s.endpoint, s.upstreamAddr) {
		return "", false
	}
	return s.upstreamAddr, true
}

func (s *Server) dialUpstream(ctx context.Context, addr string) (net.Conn, error) {
	dctx, cancel := context.WithTimeout(ctx, upstreamDialTimeout)
	defer cancel()
	return s.upstreamDialer(dctx, addr)
}

// List 返回当前保险库中允许暴露的钥匙；开启透传且上游可用时追加去重后的系统 agent 钥匙（含 FIDO2 sk-*）。
func (s *Server) List() ([]*agent.Key, error) {
	s.mu.RLock()
	if s.locked {
		s.mu.RUnlock()
		return []*agent.Key{}, nil
	}
	out := make([]*agent.Key, 0, len(s.entries))
	seen := make(map[string]struct{}, len(s.entries))
	for _, e := range s.entries {
		out = append(out, &agent.Key{
			Format:  e.keyType,
			Blob:    slices.Clone(e.pubBlob),
			Comment: e.comment,
		})
		seen[string(e.pubBlob)] = struct{}{}
	}
	passthrough := s.passthrough
	s.mu.RUnlock()

	if passthrough {
		if addr, ok := s.usableUpstream(); ok {
			if conn, err := s.dialUpstream(s.ctx, addr); err == nil {
				stopWatch := context.AfterFunc(s.ctx, func() { _ = conn.Close() })
				_ = conn.SetDeadline(time.Now().Add(upstreamListTimeout))
				upKeys, lerr := agent.NewClient(conn).List()
				stopWatch()
				_ = conn.Close()
				if lerr == nil {
					for _, uk := range upKeys {
						if uk == nil {
							continue
						}
						if _, dup := seen[string(uk.Blob)]; dup {
							continue
						}
						seen[string(uk.Blob)] = struct{}{}
						out = append(out, &agent.Key{
							Format:  uk.Format,
							Blob:    slices.Clone(uk.Blob),
							Comment: uk.Comment,
						})
					}
				}
			}
		}
	}
	return out, nil
}

// Sign 使用默认算法flags=0执行签名。
func (s *Server) Sign(key ssh.PublicKey, data []byte) (*ssh.Signature, error) {
	return s.SignWithFlags(key, data, 0)
}

// SignWithFlags 执行签名，按策略在锁外询问用户确认并记录审计结果。
func (s *Server) SignWithFlags(key ssh.PublicKey, data []byte, flags agent.SignatureFlags) (*ssh.Signature, error) {
	if key == nil {
		return nil, ErrKeyNotFound
	}
	wanted := key.Marshal()

	s.mu.RLock()
	if s.locked || s.ctx.Err() != nil {
		s.mu.RUnlock()
		return nil, ErrLocked
	}
	confirm := s.confirmBeforeSign
	passthrough := s.passthrough
	var matched *vaultEntry
	for i := range s.entries {
		if bytes.Equal(s.entries[i].pubBlob, wanted) {
			cp := s.entries[i]
			matched = &cp
			break
		}
	}
	s.mu.RUnlock()

	if matched != nil {
		return s.signVaultEntry(*matched, data, flags, confirm)
	}
	if passthrough {
		return s.signUpstream(key, wanted, data, flags, confirm)
	}
	return nil, ErrKeyNotFound
}

func (s *Server) signVaultEntry(e vaultEntry, data []byte, flags agent.SignatureFlags, confirm bool) (*ssh.Signature, error) {
	req := SignRequest{
		KeyID:       e.keyID,
		KeyName:     e.name,
		KeyType:     e.keyType,
		Fingerprint: e.fingerprint,
		Source:      SourceVault,
		IsCert:      e.isCert,
		DataLen:     len(data),
		Flags:       flags,
	}
	if err := s.checkApproval(req, confirm); err != nil {
		outcome := OutcomeDenied
		if !errors.Is(err, ErrApprovalDenied) {
			outcome = OutcomeError
		}
		s.recordAudit(AuditEntry{
			KeyID:       req.KeyID,
			KeyName:     req.KeyName,
			KeyType:     req.KeyType,
			Fingerprint: req.Fingerprint,
			Source:      req.Source,
			IsCert:      req.IsCert,
			Outcome:     outcome,
			Error:       err.Error(),
		})
		return nil, err
	}

	// 审批期间用户可能锁定保险库、关闭服务或关闭该密钥的 Agent 暴露开关，必须二次核验。
	s.mu.RLock()
	stillValid := !s.locked && s.ctx.Err() == nil && slices.ContainsFunc(s.entries, func(cur vaultEntry) bool {
		return cur.keyID == e.keyID && bytes.Equal(cur.pubBlob, e.pubBlob)
	})
	s.mu.RUnlock()
	if !stillValid {
		s.recordAudit(AuditEntry{
			KeyID:       req.KeyID,
			KeyName:     req.KeyName,
			KeyType:     req.KeyType,
			Fingerprint: req.Fingerprint,
			Source:      req.Source,
			IsCert:      req.IsCert,
			Outcome:     OutcomeError,
			Error:       ErrLocked.Error(),
		})
		return nil, ErrLocked
	}

	sig, err := signWithSignerFlags(e.signer, data, flags)
	if err != nil {
		s.recordAudit(AuditEntry{
			KeyID:       req.KeyID,
			KeyName:     req.KeyName,
			KeyType:     req.KeyType,
			Fingerprint: req.Fingerprint,
			Source:      req.Source,
			IsCert:      req.IsCert,
			Outcome:     OutcomeError,
			Error:       err.Error(),
		})
		return nil, err
	}
	s.recordAudit(AuditEntry{
		KeyID:       req.KeyID,
		KeyName:     req.KeyName,
		KeyType:     req.KeyType,
		Fingerprint: req.Fingerprint,
		Source:      req.Source,
		IsCert:      req.IsCert,
		Outcome:     OutcomeAllowed,
	})
	return sig, nil
}

func (s *Server) signUpstream(key ssh.PublicKey, wanted, data []byte, flags agent.SignatureFlags, confirm bool) (*ssh.Signature, error) {
	addr, ok := s.usableUpstream()
	if !ok {
		return nil, ErrKeyNotFound
	}
	conn, err := s.dialUpstream(s.ctx, addr)
	if err != nil {
		return nil, ErrKeyNotFound
	}
	defer conn.Close()
	stopWatch := context.AfterFunc(s.ctx, func() { _ = conn.Close() })
	defer stopWatch()

	client := agent.NewClient(conn)
	_ = conn.SetDeadline(time.Now().Add(upstreamListTimeout))
	upKeys, err := client.List()
	if err != nil {
		return nil, ErrKeyNotFound
	}
	var found *agent.Key
	for _, uk := range upKeys {
		if uk != nil && bytes.Equal(uk.Blob, wanted) {
			found = uk
			break
		}
	}
	if found == nil {
		return nil, ErrKeyNotFound
	}

	name := strings.TrimSpace(found.Comment)
	if name == "" {
		name = found.Format
	}
	req := SignRequest{
		KeyName:     name,
		KeyType:     found.Format,
		Fingerprint: ssh.FingerprintSHA256(key),
		Source:      SourceUpstream,
		IsCert:      strings.Contains(found.Format, "-cert-"),
		DataLen:     len(data),
		Flags:       flags,
	}
	if err := s.checkApproval(req, confirm); err != nil {
		outcome := OutcomeDenied
		if !errors.Is(err, ErrApprovalDenied) {
			outcome = OutcomeError
		}
		s.recordAudit(AuditEntry{
			KeyName:     req.KeyName,
			KeyType:     req.KeyType,
			Fingerprint: req.Fingerprint,
			Source:      req.Source,
			IsCert:      req.IsCert,
			Outcome:     outcome,
			Error:       err.Error(),
		})
		return nil, err
	}

	s.mu.RLock()
	stillValid := !s.locked && s.passthrough && s.ctx.Err() == nil
	s.mu.RUnlock()
	if !stillValid {
		return nil, ErrLocked
	}

	// 为硬件密钥（如 FIDO2 触摸确认）放宽上游签名等待时间。
	_ = conn.SetDeadline(time.Now().Add(upstreamSignTimeout))
	sig, err := client.SignWithFlags(key, data, flags)
	if err != nil {
		s.recordAudit(AuditEntry{
			KeyName:     req.KeyName,
			KeyType:     req.KeyType,
			Fingerprint: req.Fingerprint,
			Source:      req.Source,
			IsCert:      req.IsCert,
			Outcome:     OutcomeError,
			Error:       err.Error(),
		})
		return nil, err
	}
	s.recordAudit(AuditEntry{
		KeyName:     req.KeyName,
		KeyType:     req.KeyType,
		Fingerprint: req.Fingerprint,
		Source:      req.Source,
		IsCert:      req.IsCert,
		Outcome:     OutcomeAllowed,
	})
	return sig, nil
}

func (s *Server) checkApproval(req SignRequest, confirm bool) error {
	if !confirm {
		return nil
	}
	if s.approve == nil {
		return ErrApprovalDenied
	}
	allowed, err := s.approve(s.ctx, req)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("%w: %v", ErrApprovalDenied, err)
		}
		return err
	}
	if !allowed {
		return ErrApprovalDenied
	}
	return nil
}

func signWithSignerFlags(signer ssh.Signer, data []byte, flags agent.SignatureFlags) (*ssh.Signature, error) {
	if flags == 0 {
		return signer.Sign(rand.Reader, data)
	}
	algSigner, ok := signer.(ssh.AlgorithmSigner)
	if !ok {
		return nil, fmt.Errorf("sshagent: 该密钥不支持指定签名算法标记 %d", flags)
	}
	var alg string
	switch flags {
	case agent.SignatureFlagRsaSha256:
		alg = ssh.KeyAlgoRSASHA256
	case agent.SignatureFlagRsaSha512:
		alg = ssh.KeyAlgoRSASHA512
	default:
		return nil, fmt.Errorf("sshagent: 不支持的签名算法标记 %d", flags)
	}
	return algSigner.SignWithAlgorithm(rand.Reader, data, alg)
}

// Signers 返回当前所有暴露密钥的签名器，签名始终路由回 Server.SignWithFlags 以保证审批、审计和锁库拦截。
func (s *Server) Signers() ([]ssh.Signer, error) {
	list, err := s.List()
	if err != nil {
		return nil, err
	}
	signers := make([]ssh.Signer, 0, len(list))
	for _, k := range list {
		pub, err := ssh.ParsePublicKey(k.Blob)
		if err != nil {
			pub = rawPublicKey{format: k.Format, blob: slices.Clone(k.Blob)}
		}
		signers = append(signers, &agentKeySigner{srv: s, pub: pub})
	}
	return signers, nil
}

type rawPublicKey struct {
	format string
	blob   []byte
}

func (r rawPublicKey) Type() string    { return r.format }
func (r rawPublicKey) Marshal() []byte { return slices.Clone(r.blob) }
func (r rawPublicKey) Verify(_ []byte, _ *ssh.Signature) error {
	return fmt.Errorf("sshagent: 暂不支持本地校验 %s 签名", r.format)
}

type agentKeySigner struct {
	srv *Server
	pub ssh.PublicKey
}

func (a *agentKeySigner) PublicKey() ssh.PublicKey { return a.pub }

func (a *agentKeySigner) Sign(_ io.Reader, data []byte) (*ssh.Signature, error) {
	return a.srv.SignWithFlags(a.pub, data, 0)
}

func (a *agentKeySigner) SignWithAlgorithm(_ io.Reader, data []byte, algorithm string) (*ssh.Signature, error) {
	var flags agent.SignatureFlags
	switch algorithm {
	case "", ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
		ssh.KeyAlgoRSA, ssh.KeyAlgoMLDSA44Ed25519, ssh.KeyAlgoMLDSA44, ssh.KeyAlgoMLDSA65, ssh.KeyAlgoMLDSA87,
		ssh.KeyAlgoSKECDSA256, ssh.KeyAlgoSKED25519:
		flags = 0
	case ssh.KeyAlgoRSASHA256:
		flags = agent.SignatureFlagRsaSha256
	case ssh.KeyAlgoRSASHA512:
		flags = agent.SignatureFlagRsaSha512
	default:
		return nil, fmt.Errorf("sshagent: 不支持的签名算法 %s", algorithm)
	}
	return a.srv.SignWithFlags(a.pub, data, flags)
}

var _ agent.ExtendedAgent = (*Server)(nil)
var _ ssh.AlgorithmSigner = (*agentKeySigner)(nil)

func (s *Server) Add(_ agent.AddedKey) error   { return ErrReadOnly }
func (s *Server) Remove(_ ssh.PublicKey) error { return ErrReadOnly }
func (s *Server) RemoveAll() error             { return ErrReadOnly }
func (s *Server) Lock(_ []byte) error          { return ErrReadOnly }
func (s *Server) Unlock(_ []byte) error        { return ErrReadOnly }
func (s *Server) Extension(_ string, _ []byte) ([]byte, error) {
	return nil, agent.ErrExtensionUnsupported
}
