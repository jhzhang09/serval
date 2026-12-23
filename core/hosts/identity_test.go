package hosts

import (
	"encoding/json"
	"testing"
)

func TestApplyIdentityAndHasSecrets(t *testing.T) {
	id := Identity{
		ID:            "id-1",
		Name:          "prod-deploy",
		User:          "deploy",
		Auth:          AuthAuto,
		KeyID:         "key-1",
		Password:      "secret",
		TOTPSecret:    "JBSWY3DPEHPK3PXP",
		TOTPDigits:    6,
		TOTPPeriod:    30,
		TOTPAlgorithm: "SHA1",
	}
	if !id.HasSecrets() {
		t.Fatal("包含密码与 TOTP 的身份 HasSecrets 应为 true")
	}
	if (Identity{ID: "id-2", Name: "user-only", User: "ops"}).HasSecrets() {
		t.Fatal("仅含用户名的身份 HasSecrets 应为 false")
	}
	if !(Identity{ID: "id-3", Name: "totp-only", User: "ops", TOTPSecret: "ABC"}).HasSecrets() {
		t.Fatal("仅含 TOTP 的身份 HasSecrets 应为 true")
	}

	orig := Host{
		ID:         "h-1",
		Name:       "web-01",
		Address:    "10.0.0.1",
		Port:       2222,
		User:       "stale-user",
		Auth:       AuthPassword,
		KeyID:      "old-key",
		Password:   "old-pw",
		IdentityID: "id-1",
		Production: true,
	}
	got := ApplyIdentity(orig, id)
	if got.User != "deploy" || got.Auth != AuthAuto || got.KeyID != "key-1" || got.Password != "secret" {
		t.Fatalf("ApplyIdentity 凭据未正确覆盖: %+v", got)
	}
	if got.TOTPSecret != "JBSWY3DPEHPK3PXP" || got.TOTPDigits != 6 || got.TOTPPeriod != 30 || got.TOTPAlgorithm != "SHA1" {
		t.Fatalf("ApplyIdentity TOTP 未正确覆盖: %+v", got)
	}
	if got.ID != "h-1" || got.Name != "web-01" || got.Address != "10.0.0.1" || got.Port != 2222 || !got.Production || got.IdentityID != "id-1" {
		t.Fatalf("ApplyIdentity 不应改动主机非凭据字段: %+v", got)
	}
	if orig.User != "stale-user" || orig.Password != "old-pw" {
		t.Fatalf("ApplyIdentity 不应修改原 Host 副本: %+v", orig)
	}

	raw, err := json.Marshal(orig)
	if err != nil {
		t.Fatal(err)
	}
	var roundTrip Host
	if err := json.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatal(err)
	}
	if roundTrip.IdentityID != "id-1" {
		t.Fatalf("Host.IdentityID JSON 往返丢失: %+v", roundTrip)
	}

	emptyID := Identity{ID: "id-empty", Name: "empty", User: "ubuntu", Auth: AuthKey}
	gotEmpty := ApplyIdentity(orig, emptyID)
	if gotEmpty.Password != "" || gotEmpty.KeyID != "" || gotEmpty.TOTPSecret != "" || gotEmpty.User != "ubuntu" || gotEmpty.Auth != AuthKey {
		t.Fatalf("ApplyIdentity 应清空旧主机残余凭据: %+v", gotEmpty)
	}
}
