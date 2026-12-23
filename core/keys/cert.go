package keys

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

var (
	// ErrInvalidCertificate 表示内容不是合法的 OpenSSH 证书。
	ErrInvalidCertificate = errors.New("这不是有效的 OpenSSH 证书（*-cert.pub）")
	// ErrNotUserCertificate 表示提供的是主机证书而非用户证书。
	ErrNotUserCertificate = errors.New("请选择用户证书（user cert），不支持主机证书")
	// ErrCertificateKeyMismatch 表示证书签发的公钥与当前私钥不匹配。
	ErrCertificateKeyMismatch = errors.New("证书对应的公钥与该私钥不匹配")
)

// CertInfo 是 OpenSSH 用户证书的展示元数据。
type CertInfo struct {
	Type          string
	KeyID         string
	Serial        uint64
	Principals    []string
	ValidAfter    uint64
	ValidBefore   uint64
	CAFingerprint string
	Expired       bool
	NotYetValid   bool
}

// ParseCertificate 解析并校验 OpenSSH 用户证书。
// expectedPubKey 非空时校验两者公钥是否一致；返回规范化后的 authorized_keys 单行文本。
func ParseCertificate(certText, expectedPubKey string) (string, CertInfo, error) {
	cert, err := parseUserCert(certText)
	if err != nil {
		return "", CertInfo{}, err
	}
	if strings.TrimSpace(expectedPubKey) != "" {
		expected, _, _, _, err := ssh.ParseAuthorizedKey([]byte(strings.TrimSpace(expectedPubKey)))
		if err != nil {
			return "", CertInfo{}, fmt.Errorf("解析待匹配公钥失败: %w", err)
		}
		if !bytes.Equal(cert.Key.Marshal(), expected.Marshal()) {
			return "", CertInfo{}, ErrCertificateKeyMismatch
		}
	}
	normalized := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(cert)))
	return normalized, certInfoFrom(cert, time.Now()), nil
}

// ParseCertInfo 解析 OpenSSH 用户证书元数据，并按 now 计算生效/过期状态。
func ParseCertInfo(certText string, now time.Time) (CertInfo, error) {
	cert, err := parseUserCert(certText)
	if err != nil {
		return CertInfo{}, err
	}
	return certInfoFrom(cert, now), nil
}

func parseUserCert(certText string) (*ssh.Certificate, error) {
	text := strings.TrimSpace(certText)
	if text == "" {
		return nil, ErrInvalidCertificate
	}
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(text))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCertificate, err)
	}
	cert, ok := pub.(*ssh.Certificate)
	if !ok {
		return nil, ErrInvalidCertificate
	}
	if cert.CertType != ssh.UserCert {
		return nil, ErrNotUserCertificate
	}
	if cert.Key == nil {
		return nil, ErrInvalidCertificate
	}
	return cert, nil
}

func certInfoFrom(cert *ssh.Certificate, now time.Time) CertInfo {
	unix := now.Unix()
	info := CertInfo{
		Type:        cert.Type(),
		KeyID:       cert.KeyId,
		Serial:      cert.Serial,
		Principals:  append([]string(nil), cert.ValidPrincipals...),
		ValidAfter:  cert.ValidAfter,
		ValidBefore: cert.ValidBefore,
		Expired:     cert.ValidBefore != ssh.CertTimeInfinity && unix >= 0 && uint64(unix) > cert.ValidBefore,
		NotYetValid: cert.ValidAfter > 0 && (unix < 0 || uint64(unix) < cert.ValidAfter),
	}
	if cert.SignatureKey != nil {
		info.CAFingerprint = ssh.FingerprintSHA256(cert.SignatureKey)
	}
	return info
}

// IsForever 报告证书是否没有设置过期上限（ValidBefore == ssh.CertTimeInfinity）。
func (c CertInfo) IsForever() bool {
	return c.ValidBefore == ssh.CertTimeInfinity
}

// HasCertificate 报告密钥是否绑定了 OpenSSH 用户证书。
func (k Key) HasCertificate() bool {
	return strings.TrimSpace(k.Certificate) != ""
}

// CertInfo 解析密钥绑定的用户证书信息；未绑定证书时返回 ok=false, err=nil。
func (k Key) CertInfo(now time.Time) (CertInfo, bool, error) {
	if !k.HasCertificate() {
		return CertInfo{}, false, nil
	}
	info, err := ParseCertInfo(k.Certificate, now)
	if err != nil {
		return CertInfo{}, true, err
	}
	return info, true, nil
}
