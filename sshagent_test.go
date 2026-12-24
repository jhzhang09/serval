package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"serval/core/keys"
	"serval/core/sshagent"
	"serval/core/vault"

	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

func shortTestAgentSock(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "serval-ui-sa-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "a.sock")
}

func addTestVaultKey(t *testing.T, h *harness, kind, name, passphrase string, agentOn bool) keys.Key {
	t.Helper()
	k, err := keys.Generate(kind, name, name+"@test", passphrase)
	if err != nil {
		t.Fatal(err)
	}
	k.ID = vault.NewID()
	k.AgentEnabled = agentOn
	if err := h.a.apply(keyChange(k)); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	return k
}

func dialTestAgent(t *testing.T, sock string) agent.ExtendedAgent {
	t.Helper()
	conn, err := sshagent.Dial(context.Background(), sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return agent.NewClient(conn)
}

func scrollSettingsToBottom(t *testing.T, h *harness) {
	t.Helper()
	var view ui.Rect
	for _, n := range h.tt.AccessAll() {
		if n.Role == ui.RoleScroll && n.Bounds.W > view.W {
			view = n.Bounds
		}
	}
	if view.W == 0 {
		t.Fatal("未找到设置滚动区")
	}
	h.tt.MoveTo(view.Center())
	h.tt.Scroll(view.Center(), 0, 1000)
	h.tt.Frame()
}

func TestSSHAgentLifecyclePerKeyToggleAndLockRevocation(t *testing.T) {
	h := newHarness(t)
	h.a.sshAgentEndpoint = shortTestAgentSock(t)
	addTestVaultKey(t, h, keys.Ed25519, "dev-agent-key", "", false)

	h.tt.Frame()
	h.a.openSSHAgentSettings()
	h.tt.Frame()
	if !h.tt.HasText("启用内置 SSH Agent") {
		t.Fatalf("应展开内置 SSH Agent 设置区: %q", h.tt.Texts())
	}

	// 开启内置 Agent：当前无启用密钥，列表应为空。
	scrollSettingsToBottom(t, h)
	h.click("启用内置 SSH Agent")
	h.tt.Frame()
	if !h.a.local.SSHAgentOn || h.a.sshAgentAddr() != h.a.sshAgentEndpoint {
		t.Fatalf("内置 SSH Agent 未启动: on=%v addr=%q", h.a.local.SSHAgentOn, h.a.sshAgentAddr())
	}
	cli := dialTestAgent(t, h.a.sshAgentAddr())
	list, err := cli.List()
	if err != nil || len(list) != 0 {
		t.Fatalf("未启用密钥时 list 应为空: len=%d err=%v", len(list), err)
	}

	// 前往密钥详情开启单密钥暴露开关。
	scrollSettingsToBottom(t, h)
	h.click("管理密钥")
	h.tt.Frame()
	h.click("dev-agent-key")
	h.tt.Frame()
	h.click("允许通过内置 SSH Agent 暴露给本机工具")
	h.tt.Frame()

	list, err = cli.List()
	if err != nil || len(list) != 1 || list[0].Comment != "dev-agent-key" {
		t.Fatalf("启用密钥后应立即出现在 agent 中: %+v err=%v", list, err)
	}
	pub, err := ssh.ParsePublicKey(list[0].Blob)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("ui-agent-sign")
	sig, err := cli.Sign(pub, payload)
	if err != nil {
		t.Fatalf("签名失败: %v", err)
	}
	if err := pub.Verify(payload, sig); err != nil {
		t.Fatalf("验签失败: %v", err)
	}
	h.pump("audit updated", func() bool { return len(h.a.sshAgentAuditEntries()) == 1 })

	// 列表行应显示 Agent 徽章。
	h.click("返回")
	h.tt.Frame()
	if !h.tt.HasText("Agent") {
		t.Fatalf("已启用 Agent 的密钥行应显示 Agent 徽章: %q", h.tt.Texts())
	}

	// 锁定保险库后立即撤销服务与端点。
	h.a.lockVault()
	h.tt.Frame()
	if h.a.sshAgentAddr() != "" {
		t.Fatal("锁定保险库后应立即停止 SSH Agent")
	}
	if _, err := os.Lstat(h.a.sshAgentEndpoint); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("锁定保险库后应删除套接字文件: err=%v", err)
	}
	if len(h.a.sshAgentAuditEntries()) != 0 {
		t.Fatal("锁定保险库后应清空内存审计记录")
	}
}

func TestSSHAgentSigningApprovalAllowAndDeny(t *testing.T) {
	h := newHarness(t)
	h.a.sshAgentEndpoint = shortTestAgentSock(t)
	addTestVaultKey(t, h, keys.Ed25519, "confirm-key", "", true)
	next := h.a.local
	next.SSHAgentOn = true
	next.SSHAgentConfirm = true
	if err := h.a.saveLocal(next); err != nil {
		t.Fatal(err)
	}
	h.a.syncSSHAgent()
	h.tt.Frame()

	cli := dialTestAgent(t, h.a.sshAgentAddr())
	list, err := cli.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("list 异常: len=%d err=%v", len(list), err)
	}
	pub, _ := ssh.ParsePublicKey(list[0].Blob)

	// 1. 拒绝路径。
	denyCh := make(chan error, 1)
	go func() {
		_, serr := cli.Sign(pub, []byte("req-deny"))
		denyCh <- serr
	}()
	h.pump("approval dialog open (deny)", func() bool {
		return h.a.sshAgentAsksHead.Get() != nil
	})
	h.tt.Frame()
	if !h.tt.HasText("允许 SSH Agent 签名？") {
		t.Fatalf("应弹出签名审批弹窗: %q", h.tt.Texts())
	}
	h.click("拒绝")
	h.tt.Frame()
	select {
	case serr := <-denyCh:
		if serr == nil {
			t.Fatal("点击拒绝后签名必须失败")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("拒绝后签名协程未返回")
	}

	// 2. 允许路径。
	allowCh := make(chan error, 1)
	go func() {
		_, serr := cli.Sign(pub, []byte("req-allow"))
		allowCh <- serr
	}()
	h.pump("approval dialog open (allow)", func() bool {
		return h.a.sshAgentAsksHead.Get() != nil
	})
	h.tt.Frame()
	h.click("允许签名")
	h.tt.Frame()
	select {
	case serr := <-allowCh:
		if serr != nil {
			t.Fatalf("点击允许签名后应成功: %v", serr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("允许后签名协程未返回")
	}

	h.pump("two audit entries", func() bool { return len(h.a.sshAgentAuditEntries()) == 2 })
	audits := h.a.sshAgentAuditEntries()
	if audits[0].Outcome != sshagent.OutcomeAllowed || audits[1].Outcome != sshagent.OutcomeDenied {
		t.Fatalf("审计记录结果异常: %+v", audits)
	}
}

func TestSSHAgentUpstreamPassthroughFIDO2(t *testing.T) {
	// 启动模拟上游系统 agent，暴露一把 FIDO2 风格钥匙。
	upSock := shortTestAgentSock(t)
	ln, err := net.Listen("unix", upSock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	kr := agent.NewKeyring()
	if err := kr.Add(agent.AddedKey{PrivateKey: priv, Comment: "hardware-fido2"}); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			go func() {
				defer c.Close()
				_ = agent.ServeAgent(kr, c)
			}()
		}
	}()

	h := newHarness(t)
	h.a.sshAgentEndpoint = shortTestAgentSock(t)
	h.a.sshAgentUpstream = upSock
	addTestVaultKey(t, h, keys.Ed25519, "vault-key", "", true)
	next := h.a.local
	next.SSHAgentOn = true
	next.SSHAgentPassthrough = true
	if err := h.a.saveLocal(next); err != nil {
		t.Fatal(err)
	}
	h.a.syncSSHAgent()
	h.tt.Frame()

	cli := dialTestAgent(t, h.a.sshAgentAddr())
	list, err := cli.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("应包含 1 把保险库密钥与 1 把上游密钥，实际 %d", len(list))
	}
	var hwPub ssh.PublicKey
	for _, k := range list {
		if k.Comment == "hardware-fido2" {
			hwPub, _ = ssh.ParsePublicKey(k.Blob)
		}
	}
	if hwPub == nil {
		t.Fatalf("未透传上游密钥: %+v", list)
	}
	sig, err := cli.Sign(hwPub, []byte("upstream-msg"))
	if err != nil {
		t.Fatalf("透传签名失败: %v", err)
	}
	if err := hwPub.Verify([]byte("upstream-msg"), sig); err != nil {
		t.Fatalf("透传验签失败: %v", err)
	}
	h.pump("upstream audit", func() bool { return len(h.a.sshAgentAuditEntries()) == 1 })
	if got := h.a.sshAgentAuditEntries()[0]; got.Source != sshagent.SourceUpstream || got.Outcome != sshagent.OutcomeAllowed {
		t.Fatalf("审计来源异常: %+v", got)
	}
}

func TestSSHAgentCopyEnvSnippetAndPaletteEntry(t *testing.T) {
	h := newHarness(t)
	h.a.sshAgentEndpoint = shortTestAgentSock(t)
	h.tt.Frame()

	// 从命令面板直达安全页并自动展开内置 SSH Agent 折叠区。
	h.click("搜索主机和操作")
	h.a.pal.query.Set("SSH Agent")
	h.tt.Frame()
	h.click("内置 SSH Agent")
	h.tt.Frame()
	if !h.a.settingsPanel.open.Peek() || !h.a.settingsPanel.securityShowAgent.Peek() {
		t.Fatal("命令面板应打开设置安全页并展开内置 SSH Agent")
	}

	scrollSettingsToBottom(t, h)
	h.click("启用内置 SSH Agent")
	h.tt.Frame()
	if !h.tt.HasText(h.a.sshAgentEndpoint) {
		t.Fatalf("应展示监听地址 %s: %q", h.a.sshAgentEndpoint, h.tt.Texts())
	}
	scrollSettingsToBottom(t, h)
	h.click("复制环境变量")
	h.tt.Frame()
	got := h.tt.Clipboard()
	want := sshagent.ShellEnvSnippet(h.a.sshAgentEndpoint)
	if !strings.Contains(got, h.a.sshAgentEndpoint) || got != want {
		t.Fatalf("剪贴板内容不符: got=%q want=%q", got, want)
	}
}

func TestSSHAgentUnsavedPassphraseKeyDisabledInDetail(t *testing.T) {
	h := newHarness(t)
	h.a.sshAgentEndpoint = shortTestAgentSock(t)
	k := addTestVaultKey(t, h, keys.Ed25519, "enc-no-pass", "temp-pass", false)
	k.Passphrase = ""
	if err := h.a.apply(keyChange(k)); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()

	h.a.openKeys()
	h.tt.Frame()
	h.click("enc-no-pass")
	h.tt.Frame()
	if !h.tt.HasText("该私钥已加密且未保存口令") {
		t.Fatalf("未保存口令的加密私钥应展示提示: %q", h.tt.Texts())
	}
	// 点击禁用态开关不应改变 AgentEnabled。
	h.a.toggleKeyAgentEnabled(k.ID, true)
	h.tt.Frame()
	cur, ok := h.a.keyByID(k.ID)
	if !ok || cur.AgentEnabled {
		t.Fatalf("未保存口令的加密私钥不允许启用 Agent: %+v", cur)
	}
}
