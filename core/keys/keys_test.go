package keys

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestGenerateAndParse(t *testing.T) {
	k, err := Generate(Ed25519, "笔记本", "me@laptop", "")
	if err != nil {
		t.Fatal(err)
	}
	if k.Type != ssh.KeyAlgoED25519 || k.Label() != "ED25519" || !strings.HasSuffix(k.PublicKey, " me@laptop") ||
		!strings.HasPrefix(k.Fingerprint, "SHA256:") || k.IsPostQuantum() || k.FormatLabel() != "OpenSSH PEM" {
		t.Fatalf("k=%+v", k)
	}
	again, err := Parse("x", []byte(k.PrivateKey), "")
	if err != nil || again.Fingerprint != k.Fingerprint {
		t.Fatalf("重新解析应得到同一把钥匙: %v %v", again.Fingerprint, err)
	}
	if again.PublicKey != k.PublicKey {
		t.Fatalf("导入时应保留公钥注释: got=%q want=%q", again.PublicKey, k.PublicKey)
	}
}

func TestParsePreservesComment(t *testing.T) {
	// 带口令的 Ed25519 私钥
	enc, err := Generate(Ed25519, "工作", "alice@work", "kp")
	if err != nil {
		t.Fatal(err)
	}
	gotEnc, err := Parse("工作", []byte(enc.PrivateKey), "kp")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(gotEnc.PublicKey, " alice@work") {
		t.Fatalf("加密私钥导入后未保留注释: %q", gotEnc.PublicKey)
	}

	// ECDSA 带注释，以及无注释时不附加多余空格
	priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	withComment, _ := ssh.MarshalPrivateKey(priv, "ec@host")
	gotEC, err := Parse("ec", pem.EncodeToMemory(withComment), "")
	if err != nil || !strings.HasSuffix(gotEC.PublicKey, " ec@host") {
		t.Fatalf("ECDSA 注释未保留: got=%q err=%v", gotEC.PublicKey, err)
	}

	withoutComment, _ := ssh.MarshalPrivateKey(priv, "")
	gotNoComment, err := Parse("ec-plain", pem.EncodeToMemory(withoutComment), "")
	if err != nil || strings.Contains(gotNoComment.PublicKey, "\n") || strings.HasSuffix(gotNoComment.PublicKey, " ") {
		t.Fatalf("无注释公钥格式异常: got=%q err=%v", gotNoComment.PublicKey, err)
	}

	// 注释里的换行/控制字符应被清理，保持 authorized_keys 单行格式
	dirty, _ := ssh.MarshalPrivateKey(priv, "user@host\ninjected")
	gotDirty, err := Parse("dirty", pem.EncodeToMemory(dirty), "")
	if err != nil || strings.ContainsAny(gotDirty.PublicKey, "\r\n") || !strings.HasSuffix(gotDirty.PublicKey, " user@hostinjected") {
		t.Fatalf("控制字符未清理: got=%q err=%v", gotDirty.PublicKey, err)
	}
}

func TestEncryptedKeyNeedsPassphrase(t *testing.T) {
	k, err := Generate(Ed25519, "加密", "", "kp")
	if err != nil {
		t.Fatal(err)
	}
	if !Encrypted([]byte(k.PrivateKey)) {
		t.Fatal("生成时给了口令，私钥应是加密的")
	}
	if _, err := Parse("x", []byte(k.PrivateKey), ""); !errors.Is(err, ErrPassphraseNeeded) {
		t.Fatalf("err=%v", err)
	}
	if _, err := Parse("x", []byte(k.PrivateKey), "wrong"); !errors.Is(err, ErrBadPassphrase) {
		t.Fatalf("err=%v", err)
	}
	got, err := Parse("x", []byte(k.PrivateKey), "kp")
	if err != nil || got.Fingerprint != k.Fingerprint || got.Passphrase != "kp" {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}

func TestParseRejectsPublicKeyAndGarbage(t *testing.T) {
	k, _ := Generate(Ed25519, "", "", "")
	if _, err := Parse("x", []byte(k.PublicKey), ""); !errors.Is(err, ErrNotPrivateKey) {
		t.Fatalf("粘贴公钥应提示选错了文件: %v", err)
	}
	if _, err := Parse("x", []byte("hello"), ""); !errors.Is(err, ErrNotPrivateKey) {
		t.Fatalf("err=%v", err)
	}
	if _, err := Parse("x", []byte("  "), ""); err == nil {
		t.Fatal("空内容应报错")
	}
}

func TestRSAAndECDSALabels(t *testing.T) {
	if testing.Short() {
		t.Skip("生成 RSA 4096 较慢")
	}
	k, err := Generate(RSA4096, "", "rsa@host", "")
	if err != nil || k.Label() != "RSA 4096" {
		t.Fatalf("label=%q err=%v", k.Label(), err)
	}
	parsedRSA, err := Parse("rsa", []byte(k.PrivateKey), "")
	if err != nil || !strings.HasSuffix(parsedRSA.PublicKey, " rsa@host") {
		t.Fatalf("RSA 注释未保留: got=%q err=%v", parsedRSA.PublicKey, err)
	}
	priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	block, _ := ssh.MarshalPrivateKey(priv, "")
	e, err := Parse("e", pem.EncodeToMemory(block), "")
	if err != nil || e.Label() != "ECDSA 256" {
		t.Fatalf("label=%q err=%v", e.Label(), err)
	}
}

func TestPostQuantumKeysGenerateAndParse(t *testing.T) {
	// 1. 混合抗量子复合签名 ML-DSA-44 + Ed25519（无口令）
	comp, err := Generate(MLDSA44Ed25519, "pq-hybrid", "alice@pq", "")
	if err != nil {
		t.Fatal(err)
	}
	if comp.Type != ssh.KeyAlgoMLDSA44Ed25519 || comp.Label() != "ML-DSA-44 + Ed25519" ||
		!comp.IsPostQuantum() || comp.FormatLabel() != "OpenSSH PEM" ||
		!strings.HasPrefix(comp.PublicKey, "ssh-mldsa44-ed25519 ") ||
		!strings.HasSuffix(comp.PublicKey, " alice@pq") ||
		!strings.HasPrefix(comp.Fingerprint, "SHA256:") {
		t.Fatalf("复合抗量子密钥属性异常: %+v", comp)
	}
	parsedComp, err := Parse("pq-hybrid", []byte(comp.PrivateKey), "")
	if err != nil || parsedComp.Fingerprint != comp.Fingerprint || parsedComp.PublicKey != comp.PublicKey {
		t.Fatalf("复合抗量子密钥重新解析失败: got=%+v err=%v", parsedComp, err)
	}

	// 2. 带口令的复合抗量子密钥：口令校验、错口令报错、正确口令保留注释
	compEnc, err := Generate(MLDSA44Ed25519, "pq-enc", "bob@pq", "pq-pass")
	if err != nil {
		t.Fatal(err)
	}
	if !Encrypted([]byte(compEnc.PrivateKey)) {
		t.Fatal("带口令生成的复合密钥应标记为已加密")
	}
	if _, err := Parse("x", []byte(compEnc.PrivateKey), ""); !errors.Is(err, ErrPassphraseNeeded) {
		t.Fatalf("缺口令应返回 ErrPassphraseNeeded，得到 %v", err)
	}
	if _, err := Parse("x", []byte(compEnc.PrivateKey), "wrong"); !errors.Is(err, ErrBadPassphrase) {
		t.Fatalf("错口令应返回 ErrBadPassphrase，得到 %v", err)
	}
	parsedEnc, err := Parse("pq-enc", []byte(compEnc.PrivateKey), "pq-pass")
	if err != nil || parsedEnc.Fingerprint != compEnc.Fingerprint || parsedEnc.PublicKey != compEnc.PublicKey || parsedEnc.Passphrase != "pq-pass" {
		t.Fatalf("带口令复合密钥解析结果异常: got=%+v err=%v", parsedEnc, err)
	}
	if _, err := Parse("pub", []byte(comp.PublicKey), ""); !errors.Is(err, ErrNotPrivateKey) {
		t.Fatalf("粘贴复合公钥应被拒绝，得到 %v", err)
	}

	// 3. 纯 ML-DSA-87（FIPS 204 Level 5，PKCS#8 PEM）：若传入独立口令应明确报错而非静默丢弃
	if SupportsPassphrase(MLDSA87) || !SupportsPassphrase(MLDSA44Ed25519) {
		t.Fatal("SupportsPassphrase 返回值不符合预期")
	}
	if _, err := Generate(MLDSA87, "pq87-bad", "", "pass"); err == nil {
		t.Fatal("纯 ML-DSA-87 不支持独立口令时必须明确报错")
	}
	pure87, err := Generate(MLDSA87, "pq87", "sec@pq", "")
	if err != nil {
		t.Fatal(err)
	}
	if pure87.Type != ssh.KeyAlgoMLDSA87 || pure87.Label() != "ML-DSA-87" ||
		!pure87.IsPostQuantum() || pure87.FormatLabel() != "PKCS#8 PEM" ||
		!strings.HasPrefix(pure87.PublicKey, "ssh-mldsa-87 ") ||
		!strings.HasSuffix(pure87.PublicKey, " sec@pq") {
		t.Fatalf("纯 ML-DSA-87 属性异常: %+v", pure87)
	}
	parsed87, err := Parse("pq87", []byte(pure87.PrivateKey), "")
	if err != nil || parsed87.Fingerprint != pure87.Fingerprint || parsed87.Label() != "ML-DSA-87" {
		t.Fatalf("纯 ML-DSA-87 解析失败: got=%+v err=%v", parsed87, err)
	}
	if _, err := Parse("pub87", []byte(pure87.PublicKey), ""); !errors.Is(err, ErrNotPrivateKey) {
		t.Fatalf("粘贴 ML-DSA-87 公钥应被拒绝，得到 %v", err)
	}

	// 4. 导入外部纯 ML-DSA-44 / ML-DSA-65 PKCS#8 私钥
	for _, tc := range []struct {
		params mldsa.Parameters
		algo   string
		label  string
	}{
		{mldsa.MLDSA44(), ssh.KeyAlgoMLDSA44, "ML-DSA-44"},
		{mldsa.MLDSA65(), ssh.KeyAlgoMLDSA65, "ML-DSA-65"},
	} {
		priv, err := mldsa.GenerateKey(tc.params)
		if err != nil {
			t.Fatal(err)
		}
		der, err := x509.MarshalPKCS8PrivateKey(priv)
		if err != nil {
			t.Fatal(err)
		}
		pemData := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
		parsed, err := Parse(tc.label, pemData, "")
		if err != nil || parsed.Type != tc.algo || parsed.Label() != tc.label || !parsed.IsPostQuantum() || parsed.FormatLabel() != "PKCS#8 PEM" {
			t.Fatalf("导入 %s 失败: got=%+v err=%v", tc.label, parsed, err)
		}
	}
}

func TestParseAndInspectCertificate(t *testing.T) {
	_, caPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caSigner, err := ssh.NewSignerFromKey(caPriv)
	if err != nil {
		t.Fatal(err)
	}
	userKey, err := Generate(Ed25519, "cert-k", "u@host", "")
	if err != nil {
		t.Fatal(err)
	}
	otherKey, err := Generate(Ed25519, "other-k", "o@host", "")
	if err != nil {
		t.Fatal(err)
	}
	userPub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(userKey.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)

	sign := func(certType uint32, after, before uint64) string {
		t.Helper()
		c := &ssh.Certificate{
			Key:             userPub,
			Serial:          42,
			CertType:        certType,
			KeyId:           "alice@laptop",
			ValidPrincipals: []string{"alice", "deploy"},
			ValidAfter:      after,
			ValidBefore:     before,
		}
		if err := c.SignCert(rand.Reader, caSigner); err != nil {
			t.Fatal(err)
		}
		return string(ssh.MarshalAuthorizedKey(c))
	}

	// 有效用户证书
	validRaw := sign(ssh.UserCert, uint64(now.Add(-time.Hour).Unix()), uint64(now.Add(time.Hour).Unix()))
	norm, info, err := ParseCertificate(validRaw, userKey.PublicKey)
	if err != nil {
		t.Fatalf("解析有效用户证书失败: %v", err)
	}
	if strings.ContainsAny(norm, "\r\n") || !strings.Contains(norm, "-cert-v01@openssh.com") {
		t.Fatalf("规范化证书格式异常: %q", norm)
	}
	if info.KeyID != "alice@laptop" || info.Serial != 42 || len(info.Principals) != 2 ||
		info.CAFingerprint != ssh.FingerprintSHA256(caSigner.PublicKey()) || info.Expired || info.NotYetValid {
		t.Fatalf("证书元数据异常: %+v", info)
	}

	// 公钥不匹配
	if _, _, err := ParseCertificate(validRaw, otherKey.PublicKey); !errors.Is(err, ErrCertificateKeyMismatch) {
		t.Fatalf("期望 ErrCertificateKeyMismatch，得到 %v", err)
	}
	// 主机证书被拒
	hostCert := sign(ssh.HostCert, uint64(now.Add(-time.Hour).Unix()), uint64(now.Add(time.Hour).Unix()))
	if _, _, err := ParseCertificate(hostCert, userKey.PublicKey); !errors.Is(err, ErrNotUserCertificate) {
		t.Fatalf("期望 ErrNotUserCertificate，得到 %v", err)
	}
	// 普通公钥与无效文本被拒
	if _, _, err := ParseCertificate(userKey.PublicKey, userKey.PublicKey); !errors.Is(err, ErrInvalidCertificate) {
		t.Fatalf("普通公钥应返回 ErrInvalidCertificate，得到 %v", err)
	}
	if _, _, err := ParseCertificate("not-a-cert", ""); !errors.Is(err, ErrInvalidCertificate) {
		t.Fatalf("无效文本应返回 ErrInvalidCertificate，得到 %v", err)
	}

	// 过期、未生效、永久有效
	expiredRaw := sign(ssh.UserCert, uint64(now.Add(-2*time.Hour).Unix()), uint64(now.Add(-time.Minute).Unix()))
	expInfo, err := ParseCertInfo(expiredRaw, now)
	if err != nil || !expInfo.Expired || expInfo.NotYetValid {
		t.Fatalf("过期状态异常: %+v err=%v", expInfo, err)
	}
	futureRaw := sign(ssh.UserCert, uint64(now.Add(time.Hour).Unix()), uint64(now.Add(2*time.Hour).Unix()))
	futInfo, err := ParseCertInfo(futureRaw, now)
	if err != nil || futInfo.Expired || !futInfo.NotYetValid {
		t.Fatalf("未生效状态异常: %+v err=%v", futInfo, err)
	}
	foreverRaw := sign(ssh.UserCert, 0, ssh.CertTimeInfinity)
	forInfo, err := ParseCertInfo(foreverRaw, now)
	if err != nil || forInfo.Expired || forInfo.NotYetValid {
		t.Fatalf("永久有效状态异常: %+v err=%v", forInfo, err)
	}

	// Key 辅助方法
	if _, ok, err := userKey.CertInfo(now); ok || err != nil {
		t.Fatalf("无证书时应返回 ok=false err=nil，实际 ok=%v err=%v", ok, err)
	}
	userKey.Certificate = norm
	if !userKey.HasCertificate() {
		t.Fatal("HasCertificate 应返回 true")
	}
	if info2, ok, err := userKey.CertInfo(now); !ok || err != nil || info2.KeyID != "alice@laptop" {
		t.Fatalf("CertInfo 返回异常: ok=%v info=%+v err=%v", ok, info2, err)
	}
}

func TestKeyAgentEnabledJSONAndUnsavedPassphrase(t *testing.T) {
	plain, err := Generate(Ed25519, "plain", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if plain.HasUnsavedPassphrase() {
		t.Fatal("无口令私钥不应判定为未保存口令")
	}
	raw, err := json.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "agentEnabled") {
		t.Fatalf("AgentEnabled 为 false 时应 omitempty，实际: %s", raw)
	}
	plain.AgentEnabled = true
	raw, err = json.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Key
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded.AgentEnabled {
		t.Fatal("反序列化后 AgentEnabled 应为 true")
	}

	enc, err := Generate(Ed25519, "enc", "", "secret-pass")
	if err != nil {
		t.Fatal(err)
	}
	if enc.HasUnsavedPassphrase() {
		t.Fatal("已保存口令时不应判定为未保存口令")
	}
	enc.Passphrase = ""
	if !enc.HasUnsavedPassphrase() {
		t.Fatal("加密私钥且口令为空时应判定为未保存口令")
	}
}
