package hosts

// Identity 是一条可被多台主机复用的认证身份，整条记录（包括密码与验证码密钥）加密存进保险库。
type Identity struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	User          string `json:"user"`
	Auth          string `json:"auth,omitempty"`
	KeyID         string `json:"keyId,omitempty"`
	Password      string `json:"password,omitempty"`
	TOTPSecret    string `json:"totpSecret,omitempty"`
	TOTPDigits    int    `json:"totpDigits,omitempty"`
	TOTPPeriod    int    `json:"totpPeriod,omitempty"`
	TOTPAlgorithm string `json:"totpAlgorithm,omitempty"`
}

// HasSecrets 报告该身份是否包含必须加密存储的凭据（密码或验证码密钥）。
func (id Identity) HasSecrets() bool {
	return id.Password != "" || id.TOTPSecret != ""
}

// ApplyIdentity 返回 h 的副本，并用 id 的用户名、认证方式、私钥、密码与验证码参数覆盖连接凭据。
func ApplyIdentity(h Host, id Identity) Host {
	out := h
	out.User = id.User
	out.Auth = id.Auth
	out.KeyID = id.KeyID
	out.Password = id.Password
	out.TOTPSecret = id.TOTPSecret
	out.TOTPDigits = id.TOTPDigits
	out.TOTPPeriod = id.TOTPPeriod
	out.TOTPAlgorithm = id.TOTPAlgorithm
	return out
}
