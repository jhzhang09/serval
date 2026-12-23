package main

import (
	"path/filepath"
	"strings"
	"testing"

	"serval/core/hosts"
	"serval/core/keys"
	"serval/core/vault"
	"serval/internal/devsshd"
	"serval/locales"

	"golang.org/x/crypto/ssh"
)

func TestIdentityCreateEditDeleteAndFilter(t *testing.T) {
	h := newHarness(t)
	h.tt.Frame()

	// 打开身份面板并新建一个身份
	h.click("身份")
	h.tt.Frame()
	if !h.tt.HasText(locales.IdentityEmptyTitle()) {
		t.Fatalf("应展示空身份提示: %q", h.tt.Texts())
	}
	h.click("添加身份")
	h.tt.Frame()
	h.a.identityPanel.name.Set("prod-ops")
	h.a.identityPanel.user.Set("ops")
	h.a.identityPanel.password.Set(testPassword)
	h.click("添加")
	h.pump("身份保存", func() bool { return len(h.a.identities) == 1 })
	ident := h.a.identities[0]
	if ident.Name != "prod-ops" || ident.User != "ops" || ident.Password != testPassword {
		t.Fatalf("保存的身份不符合预期: %+v", ident)
	}
	h.click("完成")
	h.tt.Frame()

	// 创建主机绑定该身份
	devHost := h.host("dev")
	h.a.openEdit(devHost)
	h.tt.Frame()
	h.a.form.identityName.Set("prod-ops")
	h.tt.Frame()
	if !h.tt.HasText(locales.Edit()) {
		t.Fatalf("选中身份后应展示摘要卡与编辑按钮: %q", h.tt.Texts())
	}
	h.click("保存")
	h.pump("主机绑定身份保存", func() bool { return h.host("dev").IdentityID == ident.ID })
	saved := h.host("dev")
	if saved.User != "" || saved.Password != "" || saved.KeyID != "" {
		t.Fatalf("绑定身份后主机自身冗余凭据应清空: %+v", saved)
	}
	h.tt.Frame()
	if !h.tt.HasText("ops@127.0.0.1") {
		for _, txt := range h.tt.Texts() {
			if strings.HasPrefix(txt, "ops@") {
				goto foundSub
			}
		}
		t.Fatalf("侧栏主机行应展示身份用户名 ops@..., texts=%q", h.tt.Texts())
	}
foundSub:

	// 按身份用户名搜索过滤
	h.a.hostFilter.Set("ops@")
	h.tt.Frame()
	if len(h.a.hostsInGroup(devHost.Group)) != 1 {
		t.Fatalf("按身份用户名过滤应命中关联主机: %+v", h.a.hostsInGroup(devHost.Group))
	}
	h.a.hostFilter.Set("")
	h.tt.Frame()

	// 编辑身份用户名，侧栏主机副标题应即时刷新
	h.a.openIdentityEdit(ident, false)
	h.tt.Frame()
	h.a.identityPanel.user.Set("admin")
	h.click("保存")
	h.pump("身份用户名更新", func() bool {
		got, ok := h.a.identityByID(ident.ID)
		return ok && got.User == "admin"
	})
	h.tt.Frame()
	foundAdmin := false
	for _, txt := range h.tt.Texts() {
		if strings.HasPrefix(txt, "admin@") {
			foundAdmin = true
			break
		}
	}
	if !foundAdmin {
		t.Fatalf("编辑身份用户名后侧栏应刷新为 admin@..., texts=%q", h.tt.Texts())
	}

	// 删除身份应解除主机关联并回填非秘密用户名
	h.a.deleteIdentity(h.a.identities[0])
	h.tt.Frame()
	if len(h.a.identities) != 0 {
		t.Fatal("身份应已删除")
	}
	after := h.host("dev")
	if after.IdentityID != "" || after.User != "admin" {
		t.Fatalf("删除身份后主机应解除关联并保留用户名 admin: %+v", after)
	}
}

func TestIdentityBareVaultRequiresMasterPassword(t *testing.T) {
	h := newBareHarness(t)
	h.tt.Frame()
	h.a.openIdentityAdd(false)
	h.tt.Frame()
	h.a.identityPanel.name.Set("secret-id")
	h.a.identityPanel.user.Set("root")
	h.a.identityPanel.password.Set("pw12345")
	h.click("添加")
	h.tt.Frame()
	if !h.a.setup.open.Peek() {
		t.Fatal("未加密保险库保存含密码身份前必须弹出设置主密码")
	}
	h.a.setup.password.Set(masterPassword)
	h.a.setup.confirm.Set(masterPassword)
	h.click("设置并继续")
	h.pump("设置主密码并继续保存身份", func() bool {
		return h.a.vault.State() == vault.Unlocked && len(h.a.identities) == 1
	})
	if h.a.identities[0].Password != "pw12345" {
		t.Fatalf("身份密码未保存: %+v", h.a.identities[0])
	}
}

func TestIdentityInlineCreateFromHostForm(t *testing.T) {
	h := newHarness(t)
	h.tt.Frame()
	h.a.openAdd()
	h.tt.Frame()
	h.a.form.address.Set("10.0.0.8")
	h.a.form.name.Set("inline-host")
	h.click("新建身份")
	h.tt.Frame()
	if !h.a.identityPanel.open.Peek() {
		t.Fatal("应打开新建身份子面板")
	}
	h.a.identityPanel.name.Set("shared-inline")
	h.a.identityPanel.user.Set("ubuntu")
	h.click("添加")
	h.pump("内联创建身份", func() bool {
		return !h.a.identityPanel.open.Peek() && h.a.form.identityName.Peek() == "shared-inline"
	})
	h.tt.Frame()
	if !h.a.form.open.Peek() {
		t.Fatal("内联创建身份后应回到主机表单")
	}
	h.click("添加")
	h.pump("保存关联身份主机", func() bool {
		for _, host := range h.a.hosts {
			if host.Name == "inline-host" && host.IdentityID == h.a.identities[0].ID {
				return true
			}
		}
		return false
	})
}

func TestIdentityConnectPasswordAndKeyAndRemember(t *testing.T) {
	h := newHarness(t)
	port := h.server.Addr().Port

	// 1. 密码身份：首次未存密码，连接时勾选记住密码，应写回身份并让第二台主机免输密码直连
	pwIdent := hosts.Identity{
		ID:   vault.NewID(),
		Name: "pw-shared",
		User: "dev",
		Auth: hosts.AuthPassword,
	}
	h1 := hosts.Host{ID: vault.NewID(), Name: "node-1", Address: "127.0.0.1", Port: port, Group: defaultGroup, IdentityID: pwIdent.ID}
	h2 := hosts.Host{ID: vault.NewID(), Name: "node-2", Address: "127.0.0.1", Port: port, Group: defaultGroup, IdentityID: pwIdent.ID}
	if err := h.a.apply(identityChange(pwIdent), hostChange(h1), hostChange(h2)); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()

	h.a.connect(h1, nil)
	h.pump("等待密码弹窗", func() bool { return h.a.auth.open.Peek() })
	h.a.auth.remember.Set(true)
	h.a.auth.secret.Set(testPassword)
	h.tt.Frame()
	h.click("连接")
	h.pump("node-1 主机指纹确认", func() bool { return len(h.a.prompts) > 0 })
	h.click("信任并连接")
	h.pump("node-1 连接成功", func() bool { return len(h.a.tabs) == 1 && h.a.tabs[0].client != nil })
	gotIdent, _ := h.a.identityByID(pwIdent.ID)
	if gotIdent.Password != testPassword {
		t.Fatalf("勾选记住密码应回写到共享身份，实际 = %q", gotIdent.Password)
	}
	if h.host("node-1").Password != "" {
		t.Fatal("共享身份的密码不应重复写入主机记录")
	}

	// 第二台主机复用同一身份，免输密码直接连通（共用同一 devsshd 指纹，无需再次信任）
	h.a.connect(h2, nil)
	h.pump("node-2 免密直连", func() bool { return len(h.a.tabs) == 2 && h.a.tabs[1].client != nil })

	// 2. 私钥身份：使用带公钥的独立 devsshd 验证私钥身份认证与删私钥联动解绑
	key, err := keys.Generate("ed25519", "id-key", "", "")
	if err != nil {
		t.Fatal(err)
	}
	key.ID = vault.NewID()
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(key.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	keyDir := t.TempDir()
	keySrv, err := devsshd.Start(devsshd.Options{AuthorizedKey: pub, Dir: keyDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = keySrv.Close() })
	keyIdent := hosts.Identity{
		ID:    vault.NewID(),
		Name:  "key-shared",
		User:  "dev",
		Auth:  hosts.AuthKey,
		KeyID: key.ID,
	}
	h3 := hosts.Host{ID: vault.NewID(), Name: "key-node", Address: "127.0.0.1", Port: keySrv.Addr().Port, Group: defaultGroup, IdentityID: keyIdent.ID}
	if err := h.a.apply(keyChange(key), identityChange(keyIdent), hostChange(h3)); err != nil {
		t.Fatal(err)
	}
	h.a.connect(h3, nil)
	h.pump("key-node 主机指纹确认", func() bool { return len(h.a.prompts) > 0 })
	h.click("信任并连接")
	h.pump("key-node 私钥身份连接成功", func() bool { return len(h.a.tabs) == 3 && h.a.tabs[2].client != nil })

	// 删除私钥应同步清理身份中的 KeyID 并回退为 AuthAuto
	h.a.deleteKey(key)
	updatedIdent, ok := h.a.identityByID(keyIdent.ID)
	if !ok || updatedIdent.KeyID != "" || updatedIdent.Auth != hosts.AuthAuto {
		t.Fatalf("删除私钥后身份应解除引用并回退 AuthAuto: %+v", updatedIdent)
	}

	// 删除身份后再次连接应明确报错（不静默回退）
	h.a.deleteIdentity(updatedIdent)
	// 手动制造悬空引用验证连接阶段拒绝静默回退
	dangling := h3
	dangling.IdentityID = "gone-id"
	if err := h.a.apply(hostChange(dangling)); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := h.a.prepareDialConfig(h.a.vaultCtx, dangling, nil); err == nil {
		t.Fatal("悬空 IdentityID 连接准备阶段应报错")
	}
}

func TestIdentityBackupImportMerge(t *testing.T) {
	h := newHarness(t)
	existing := hosts.Identity{ID: "id-same-name", Name: "ops", User: "existing-user"}
	if err := h.a.apply(identityChange(existing)); err != nil {
		t.Fatal(err)
	}
	bv, err := vault.Open(filepath.Join(t.TempDir(), "backup.json"), "other-dev")
	if err != nil {
		t.Fatal(err)
	}
	if err := bv.Protect("backup-pass"); err != nil {
		t.Fatal(err)
	}
	incoming := hosts.Identity{ID: "id-from-backup", Name: "ops", User: "backup-user", Password: "secret"}
	if err := bv.Apply([]vault.Change{identityChange(incoming)}); err != nil {
		t.Fatal(err)
	}

	h.a.applyBackupRecords(bv)
	h.tt.Frame()
	if len(h.a.identities) != 2 {
		t.Fatalf("备份导入后应有 2 条身份记录，实际 = %d (%+v)", len(h.a.identities), h.a.identities)
	}
	got, ok := h.a.identityByID("id-from-backup")
	if !ok || got.Name == "ops" || got.Password != "secret" {
		t.Fatalf("备份导入身份应去重名称并保留密码: ok=%v got=%+v", ok, got)
	}
}
