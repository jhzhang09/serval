package main

import (
	"bytes"
	"testing"

	"serval/core/hosts"
)

type recordingShellConn struct {
	writes [][]byte
}

func (r *recordingShellConn) Read([]byte) (int, error) { select {} }
func (r *recordingShellConn) Write(p []byte) (int, error) {
	r.writes = append(r.writes, append([]byte(nil), p...))
	return len(p), nil
}
func (r *recordingShellConn) Close() error          { return nil }
func (r *recordingShellConn) Resize(int, int) error { return nil }

func TestReadOnlyZmodemConnWriteGuard(t *testing.T) {
	raw := &recordingShellConn{}
	z := newZmodemConn(raw, func(*zmodemSession) {})
	defer z.Close()

	z.readOnly.Store(true)
	if n, err := z.Write([]byte("rm -rf /\r")); err != nil || n != len("rm -rf /\r") {
		t.Fatalf("readOnly Write returned (%d, %v)", n, err)
	}
	if len(raw.writes) != 0 {
		t.Fatalf("只读锁定时不应写入用户输入: %q", raw.writes)
	}
	// 放行终端 DSR 光标位置应答避免远端卡死。
	dsr := []byte("\x1b[12;34R")
	if _, err := z.Write(dsr); err != nil {
		t.Fatal(err)
	}
	if len(raw.writes) != 1 || !bytes.Equal(raw.writes[0], dsr) {
		t.Fatalf("只读锁定时应放行终端应答，got=%q", raw.writes)
	}
	// 解锁后正常转发用户输入。
	z.readOnly.Store(false)
	if _, err := z.Write([]byte("ls\r")); err != nil {
		t.Fatal(err)
	}
	if len(raw.writes) != 2 || string(raw.writes[1]) != "ls\r" {
		t.Fatalf("解锁后应正常写入，got=%q", raw.writes)
	}
}

func TestReadOnlyDefaultOnConnectAndGuards(t *testing.T) {
	h := newHarness(t)
	h.a.saveProdReadOnlyOnConnect(true)
	dev := h.a.hosts[0]
	dev.Production = true
	if err := h.a.apply(hostChange(dev)); err != nil {
		t.Fatal(err)
	}
	tb := h.connectDev()
	p := tb.focus
	if !h.a.isPaneReadOnly(p) || p.zconn == nil || !p.zconn.readOnly.Load() {
		t.Fatal("开启生产只读保护后，生产主机连接应默认只读锁定")
	}

	// 只读窗格禁止加入广播。
	h.a.requestJoin(tb, p)
	if h.a.broadcast.PeekHas(p.id) || h.a.broadcastAsk.Peek() != nil {
		t.Fatal("只读窗格不应加入广播或弹出生产广播确认")
	}

	// 单主机手动配置 ReadOnlyOnConnect 也生效。
	h.a.saveProdReadOnlyOnConnect(false)
	dev.Production = false
	dev.ReadOnlyOnConnect = true
	if err := h.a.apply(hostChange(dev)); err != nil {
		t.Fatal(err)
	}
	h.a.closeTab(tb)
	h.pump("关闭首个会话", func() bool { return len(h.a.tabs) == 0 })
	h.enterPassword(testPassword)
	h.pump("第二个会话建立", func() bool { return len(h.a.tabs) == 1 })
	tb2 := h.a.tabs[0]
	if !h.a.isPaneReadOnly(tb2.focus) {
		t.Fatal("ReadOnlyOnConnect 为真时连接应默认只读锁定")
	}

	// 切换解锁后可再次锁定。
	h.a.togglePaneReadOnly(tb2, tb2.focus)
	h.tt.Frame()
	if h.a.isPaneReadOnly(tb2.focus) || tb2.focus.zconn.readOnly.Load() {
		t.Fatal("togglePaneReadOnly 应解除锁定并同步 zconn.readOnly")
	}
	h.a.addBroadcast(tb2.focus)
	h.a.togglePaneReadOnly(tb2, tb2.focus)
	h.tt.Frame()
	if !h.a.isPaneReadOnly(tb2.focus) || h.a.broadcast.PeekHas(tb2.focus.id) {
		t.Fatal("开启只读锁定后应同步移出广播组")
	}

	// 拦截代码片段发送、AI 命令填入与 cdTerminal。
	beforeSend := h.a.isPaneReadOnly(tb2.focus)
	h.a.sendToFocused("echo blocked")
	h.a.insertCommandToTerminalWithConfirm("echo blocked", true)
	tb2.dir = "/tmp"
	h.a.cdTerminalToRemoteDir(tb2)
	if !beforeSend || tb2.followed == "/tmp" {
		t.Fatal("只读锁定时不应执行 cdTerminalToRemoteDir")
	}
}

func TestHostReadOnlyOnConnectPersistence(t *testing.T) {
	h := newHarness(t)
	dev := h.a.hosts[0]
	dev.ReadOnlyOnConnect = true
	if err := h.a.apply(hostChange(dev)); err != nil {
		t.Fatal(err)
	}
	got, ok := h.a.hostByID(dev.ID)
	if !ok || !got.ReadOnlyOnConnect {
		t.Fatalf("ReadOnlyOnConnect 未正确持久化: ok=%v host=%+v", ok, got)
	}
	h.a.openEdit(got)
	h.tt.Frame()
	if !h.a.form.readOnlyOnConnect.Peek() {
		t.Fatal("编辑表单应回显 ReadOnlyOnConnect")
	}
	var _ = hosts.Host{}
}
