package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"serval/core/engine"
)

func TestContainerPanelAndSharedClientRefSafety(t *testing.T) {
	h := newHarness(t)
	parent := h.connectDev()

	// 验证容器面板状态、筛选与日志视图。
	h.a.containers.init()
	h.a.containers.targetTab = parent
	h.a.containers.runtime.Set("docker")
	h.a.containers.items.Set([]engine.ContainerInfo{
		{Runtime: "docker", ID: "c1", Name: "api-srv", Image: "node:22", Status: "Up 2h", State: "running"},
		{Runtime: "docker", ID: "c2", Name: "old-job", Image: "alpine:3", Status: "Exited (0)", State: "exited"},
	})
	h.a.containers.open.Set(true)
	h.tt.Frame()
	if !h.tt.HasText("api-srv") || !h.tt.HasText("old-job") {
		t.Fatal("容器面板应渲染全部容器")
	}
	h.a.containers.onlyRun.Set(true)
	h.tt.Frame()
	if !h.tt.HasText("api-srv") || h.tt.HasText("old-job") {
		t.Fatal("开启仅运行筛选后应只显示 api-srv")
	}
	h.a.containers.reset()
	h.tt.Frame()

	// 验证共享 *sshconn.Client 的关闭顺序安全性（情形 1：先关容器标签，父标签仍存活）。
	h.a.spawnContainerTab(parent, "box-a", "printf 'container-a\\n'; sleep 10")
	h.pump("等待容器标签建立", func() bool { return len(h.a.tabs) == 2 })
	ctab := h.a.tabs[1]
	if ctab.client != parent.client || ctab.containerExec == "" {
		t.Fatal("容器标签应共享父标签 SSH client 并记录 containerExec")
	}
	h.a.closeTab(ctab)
	h.pump("关闭容器标签", func() bool { return len(h.a.tabs) == 1 })
	time.Sleep(150 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	res, err := parent.client.ExecContext(ctx, "printf 'parent-alive\\n'", 4<<10)
	cancel()
	if err != nil || !strings.Contains(res.Stdout, "parent-alive") {
		t.Fatalf("关闭共享容器标签后父连接应仍存活: out=%q err=%v", res.Stdout, err)
	}

	// 验证共享 *sshconn.Client 的关闭顺序安全性（情形 2：先关父标签，容器标签仍存活）。
	h.a.spawnContainerTab(parent, "box-b", "printf 'container-b\\n'; sleep 10")
	h.pump("等待第二个容器标签建立", func() bool { return len(h.a.tabs) == 2 })
	ctab2 := h.a.tabs[1]
	h.a.closeTab(parent)
	h.pump("关闭父标签", func() bool { return len(h.a.tabs) == 1 && h.a.tabs[0] == ctab2 })
	time.Sleep(150 * time.Millisecond)

	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	res2, err2 := ctab2.client.ExecContext(ctx2, "printf 'child-alive\\n'", 4<<10)
	cancel2()
	if err2 != nil || !strings.Contains(res2.Stdout, "child-alive") {
		t.Fatalf("关闭父标签后共享容器标签连接应仍存活: out=%q err=%v", res2.Stdout, err2)
	}

	// 重连容器标签时不应重复叠加标题前缀（parent 已关闭，用 ctab2 验证）。
	wantTitle := ctab2.host.Name
	h.a.spawnContainerTab(ctab2, "box-c", "printf 'container-c\\n'; sleep 10")
	h.pump("等待第三个容器标签建立", func() bool { return len(h.a.tabs) == 2 })
	ctab3 := h.a.tabs[1]
	wantC3 := strings.SplitN(wantTitle, " / ", 2)[0] + " / box-c"
	if ctab3.host.Name != wantC3 || ctab3.containerName != "box-c" {
		t.Fatalf("容器标签标题重复叠加: got=%q want=%q containerName=%q", ctab3.host.Name, wantC3, ctab3.containerName)
	}
	h.a.reconnect(ctab2)
	h.pump("等待重连容器标签", func() bool { return len(h.a.tabs) == 2 && h.a.tabs[1].containerName == "box-b" })
	if h.a.tabs[1].host.Name != wantTitle {
		t.Fatalf("重连后容器标签标题应保持 %q，got=%q", wantTitle, h.a.tabs[1].host.Name)
	}
}

func TestContainerPaneEndedDoesNotAutoReconnectOrPanic(t *testing.T) {
	h := newHarness(t)
	parent := h.connectDev()
	h.a.spawnContainerTab(parent, "box-end", "printf 'done\\n'; sleep 10")
	h.pump("等待容器标签建立", func() bool { return len(h.a.tabs) == 2 })
	ctab := h.a.tabs[1]
	if ctab.stop != nil {
		t.Fatal("前提条件：容器标签 t.stop 为 nil")
	}
	h.a.paneEnded(ctab, ctab.focus, ctab.focus.shell)
	if ctab.reconnecting {
		t.Fatal("容器标签不应进入宿主机自动重连")
	}
	// finishReconnect 面对 t.stop == nil 和共享 oldClient 也不应 Panic 或关闭父连接。
	h.a.startAutoReconnect(ctab)
	if ctab.reconnecting {
		t.Fatal("startAutoReconnect 应拒绝容器标签")
	}
}

func TestContainerShortcutAndActions(t *testing.T) {
	bin := t.TempDir()
	fake := `#!/bin/sh
case "$1" in
ps)
printf 'a01\tworker\talpine\tExited (1)\texited\n'
if test -f started;then printf 'b02\tweb\tnginx\tUp 1 min\trunning\n';fi;;
start) touch started;;
logs) echo "container-output";;
*) exit 1;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	h := newHarness(t)
	tab := h.connectDev()
	h.pump("自动发现已停止的容器", func() bool { return tab.containerBadge.Peek() == "Docker 0/1" })
	h.click("Docker 0/1")
	s := &h.a.containers
	h.pump("打开容器管理", func() bool { return s.open.Peek() && !s.loading.Peek() })
	if len(s.items.Peek()) != 1 {
		t.Fatal("容器数量错误")
	}
	item := s.items.Peek()[0]
	tab.focus.setReadOnly(true)
	h.a.runContainerAction(containerAction{item, "start", "启动"})
	if s.loading.Peek() {
		t.Fatal("只读状态下不应执行操作")
	}
	tab.focus.setReadOnly(false)
	h.click("更多操作 worker")
	h.click("启动")
	h.tt.Frame()
	if s.ask.Peek() == nil {
		t.Fatal("缺少启动确认")
	}
	h.click("取消")
	h.tt.Frame()
	if s.ask.Peek() != nil || s.loading.Peek() {
		t.Fatal("取消后不应运行命令")
	}
	h.click("更多操作 worker")
	h.click("启动")
	h.tt.Frame()
	h.click("启动")
	h.pump("执行后刷新数量", func() bool { return tab.containerBadge.Peek() == "Docker 1/2" && !s.loading.Peek() })
	h.click("镜像")
	h.tt.Frame()
	if s.order.Peek().column != 1 {
		t.Fatal("未按镜像排序")
	}
	s.filter.Set("exited")
	h.tt.Frame()
	if h.tt.HasText("web") || !h.tt.HasText("worker") {
		t.Fatal("状态筛选错误")
	}
	h.click("日志")
	h.pump("查看日志", func() bool { return s.logText.Peek() == "container-output" })
	h.click("刷新")
	h.pump("刷新日志", func() bool { return !s.loading.Peek() })
	if s.logName.Peek() != "worker" || s.logText.Peek() != "container-output" {
		t.Fatal("刷新未保留日志视图")
	}
	h.a.closeTab(tab)
	if s.open.Peek() {
		t.Fatal("关闭会话后容器面板未退出")
	}
}
