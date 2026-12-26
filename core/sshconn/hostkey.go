package sshconn

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// ErrHostKeyRejected 表示用户拒绝信任未知主机，或没有提供确认回调。
var ErrHostKeyRejected = errors.New("未信任该主机的密钥")

// HostKeyChangedError 表示主机密钥与已保存的记录不一致，可能存在中间人攻击，
// 这种情况一律拒绝连接，不提供“继续”的选项。
type HostKeyChangedError struct {
	Host        string
	Fingerprint string
}

func (e *HostKeyChangedError) Error() string {
	return fmt.Sprintf("%s 的主机密钥已变化（当前 %s），已拒绝连接", e.Host, e.Fingerprint)
}

// HostKeyInfo 是需要用户确认的未知主机信息。
type HostKeyInfo struct {
	Host        string
	KeyType     string
	Fingerprint string
}

// TrustedKeys 是应用自己保存的主机信任记录（Serval 存在保险库里，随同步到其他设备）。
// host 是 knownhosts.Normalize 之后的形式，例如 example.com 或 [example.com]:2222。
// 方法会在连接的 goroutine 里调用，实现必须并发安全。
type TrustedKeys interface {
	Lookup(host string) ([]ssh.PublicKey, error)
	Trust(host string, key ssh.PublicKey) error
}

// HostKeyPolicy 按 known_hosts 校验服务器身份。
//
// ReadOnlyFiles（通常是 ~/.ssh/known_hosts）只读取，不会写入，避免改动用户
// 现有的 OpenSSH 配置。用户确认的新密钥保存到 Trusted；没有 Trusted 时保存到 TrustStore 文件。
type HostKeyPolicy struct {
	ReadOnlyFiles []string
	TrustStore    string
	Trusted       TrustedKeys
	// Confirm 询问用户是否信任未知主机，可以阻塞。为 nil 时拒绝所有未知主机。
	Confirm func(HostKeyInfo) bool
}

// storeMu 保护同一进程内对 TrustStore 的并发追加。
var storeMu sync.Mutex

func (p *HostKeyPolicy) files() ([]string, error) {
	var files []string
	for _, f := range append(slices.Clone(p.ReadOnlyFiles), p.TrustStore) {
		if f == "" {
			continue
		}
		if _, err := os.Stat(f); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("无法读取 known_hosts 文件 %s: %w", f, err)
		}
		files = append(files, f)
	}
	return files, nil
}

// callback 返回握手用的校验函数和应优先协商的主机密钥算法。
// onWaiting 在开始和结束等待用户确认时被调用。
func (p *HostKeyPolicy) callback(addr string, onWaiting func(bool)) (ssh.HostKeyCallback, []string, error) {
	check := func(string, net.Addr, ssh.PublicKey) error {
		return &knownhosts.KeyError{}
	}
	files, err := p.files()
	if err != nil {
		return nil, nil, err
	}
	if len(files) > 0 {
		cb, err := knownhosts.New(files...)
		if err != nil {
			return nil, nil, fmt.Errorf("读取 known_hosts 失败: %w", err)
		}
		check = cb
	}
	if p.Trusted != nil {
		check = p.withTrusted(check)
	}

	callback := func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		normAddr := normalizedDialAddress(hostname)
		err := check(normAddr, remote, key)
		var keyErr *knownhosts.KeyError
		if !errors.As(err, &keyErr) {
			return err // nil（已信任）或吊销等其他错误
		}
		fingerprint := ssh.FingerprintSHA256(key)
		if len(keyErr.Want) > 0 {
			return &HostKeyChangedError{Host: NormalizeHostAddress(hostname), Fingerprint: fingerprint}
		}
		if p.Confirm == nil {
			return ErrHostKeyRejected
		}
		onWaiting(true)
		defer onWaiting(false)
		if !p.Confirm(HostKeyInfo{Host: hostname, KeyType: key.Type(), Fingerprint: fingerprint}) {
			return ErrHostKeyRejected
		}
		return p.trust(hostname, key)
	}
	return callback, knownAlgorithms(check, addr), nil
}

var (
	probeKeyOnce sync.Once
	probePubKey  ssh.PublicKey
)

func getProbePublicKey() ssh.PublicKey {
	probeKeyOnce.Do(func() {
		_, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return
		}
		if signer, err := ssh.NewSignerFromKey(private); err == nil {
			probePubKey = signer.PublicKey()
		}
	})
	return probePubKey
}

// knownAlgorithms 查出已保存的该主机密钥类型，优先协商这些算法。
//
// 否则服务器可能选用另一种同样合法的密钥（比如记录的是 RSA，协商到 ed25519），
// 被误判为“密钥已变化”。这里用一把固定缓存的探测公钥探测：它不可能匹配任何记录，
// knownhosts 会在错误中列出该主机的全部已知密钥。
func knownAlgorithms(check ssh.HostKeyCallback, addr string) []string {
	pub := getProbePublicKey()
	if pub == nil {
		return nil
	}
	remote := &net.TCPAddr{IP: net.IPv4zero}
	var keyErr *knownhosts.KeyError
	if !errors.As(check(addr, remote, pub), &keyErr) {
		return nil
	}
	var algorithms []string
	seen := map[string]bool{}
	add := func(alg string) {
		if alg != "" && !seen[alg] {
			seen[alg] = true
			algorithms = append(algorithms, alg)
		}
	}
	for _, known := range keyErr.Want {
		switch t := known.Key.Type(); t {
		case ssh.KeyAlgoRSA:
			add(ssh.KeyAlgoRSASHA512)
			add(ssh.KeyAlgoRSASHA256)
			add(ssh.KeyAlgoRSA)
			add(ssh.CertAlgoRSASHA512v01)
			add(ssh.CertAlgoRSASHA256v01)
			add(ssh.CertAlgoRSAv01)
		case ssh.KeyAlgoED25519:
			add(ssh.KeyAlgoED25519)
			add(ssh.CertAlgoED25519v01)
		case ssh.KeyAlgoECDSA256:
			add(ssh.KeyAlgoECDSA256)
			add(ssh.CertAlgoECDSA256v01)
		case ssh.KeyAlgoECDSA384:
			add(ssh.KeyAlgoECDSA384)
			add(ssh.CertAlgoECDSA384v01)
		case ssh.KeyAlgoECDSA521:
			add(ssh.KeyAlgoECDSA521)
			add(ssh.CertAlgoECDSA521v01)
		default:
			add(t)
		}
	}
	return algorithms
}

// NormalizeHostAddress 将 host[:port] 规范化为一致的主机信任键：
// 域名转小写并去掉尾点，IPv6 压缩为标准形式（保留 zone 小写），再交由 knownhosts.Normalize 处理默认端口。
func NormalizeHostAddress(addr string) string {
	raw := strings.TrimSpace(addr)
	if raw == "" {
		return ""
	}
	host, port, err := net.SplitHostPort(raw)
	if err != nil {
		// 未带端口时按默认 22 端口处理，保留已有括号。
		host = strings.Trim(raw, "[]")
		port = "22"
	}
	host = strings.TrimRight(strings.ToLower(strings.TrimSpace(host)), ".")
	if ipPart, zone, hasZone := strings.Cut(host, "%"); hasZone {
		if ip := net.ParseIP(ipPart); ip != nil {
			host = ip.String() + "%" + zone
		}
	} else if ip := net.ParseIP(host); ip != nil {
		host = ip.String()
	}
	port = strings.TrimSpace(port)
	if port == "" {
		port = "22"
	}
	return knownhosts.Normalize(net.JoinHostPort(host, port))
}

func normalizedDialAddress(addr string) string {
	norm := NormalizeHostAddress(addr)
	if norm == "" {
		return addr
	}
	if _, _, err := net.SplitHostPort(norm); err == nil {
		return norm
	}
	if strings.HasPrefix(norm, "[") && strings.HasSuffix(norm, "]") {
		return norm + ":22"
	}
	if strings.Contains(norm, ":") {
		return "[" + norm + "]:22"
	}
	return norm + ":22"
}

// withTrusted 在文件校验之外再查 Trusted 里的记录，结果合成 knownhosts 的错误格式：
// 必须先过 fileCheck 检查吊销（@revoked）与既有记录，绝不被 Trusted 绕过吊销或掩盖密钥变更。
func (p *HostKeyPolicy) withTrusted(fileCheck ssh.HostKeyCallback) ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		norm := NormalizeHostAddress(hostname)
		dialAddr := normalizedDialAddress(hostname)
		saved, err := p.Trusted.Lookup(norm)
		if err != nil {
			return fmt.Errorf("读取已信任的主机密钥失败: %w", err)
		}
		fileErr := fileCheck(dialAddr, remote, key)
		var revokedErr *knownhosts.RevokedError
		if errors.As(fileErr, &revokedErr) {
			return fileErr
		}
		var keyErr *knownhosts.KeyError
		if !errors.As(fileErr, &keyErr) && fileErr != nil {
			return fileErr
		}

		inTrusted := false
		for _, k := range saved {
			if bytes.Equal(k.Marshal(), key.Marshal()) {
				inTrusted = true
				break
			}
		}
		if inTrusted {
			// 若 known_hosts 里对该主机有记录且不匹配当前公钥，拒绝绕过冲突。
			if keyErr != nil && len(keyErr.Want) > 0 {
				return &knownhosts.KeyError{Want: keyErr.Want}
			}
			return nil
		}
		if fileErr == nil {
			// known_hosts 命中但 Trusted 里已经记录了另一把不同的密钥，同样视为密钥变化。
			if len(saved) > 0 {
				combined := &knownhosts.KeyError{}
				for _, k := range saved {
					combined.Want = append(combined.Want, knownhosts.KnownKey{Key: k, Filename: "Serval"})
				}
				return combined
			}
			return nil
		}
		combined := &knownhosts.KeyError{Want: keyErr.Want}
		for _, k := range saved {
			combined.Want = append(combined.Want, knownhosts.KnownKey{Key: k, Filename: "Serval"})
		}
		return combined
	}
}

func (p *HostKeyPolicy) trust(hostname string, key ssh.PublicKey) error {
	norm := NormalizeHostAddress(hostname)
	if p.Trusted != nil {
		if err := p.Trusted.Trust(norm, key); err != nil {
			return fmt.Errorf("保存主机密钥失败: %w", err)
		}
		return nil
	}
	if p.TrustStore == "" {
		return nil // 只信任本次连接
	}
	storeMu.Lock()
	defer storeMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(p.TrustStore), 0o700); err != nil {
		return fmt.Errorf("保存主机密钥失败: %w", err)
	}
	f, err := os.OpenFile(p.TrustStore, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("保存主机密钥失败: %w", err)
	}
	defer f.Close()
	line := knownhosts.Line([]string{norm}, key)
	if _, err := fmt.Fprintln(f, line); err != nil {
		return fmt.Errorf("保存主机密钥失败: %w", err)
	}
	return nil
}
