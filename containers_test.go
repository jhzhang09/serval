package main

import (
	"context"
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
