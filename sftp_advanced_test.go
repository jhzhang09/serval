package main

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"serval/core/hosts"
	"serval/internal/devsshd"
	"serval/locales"

	"github.com/egoist/mygo/ui"
)

func pressRowWithMods(t *testing.T, h *harness, label string, mods ui.Modifiers) {
	t.Helper()
	box, ok := h.tt.Find(label)
	if !ok {
		t.Fatalf("找不到 %s: %q", label, h.tt.Texts())
	}
	pt := ui.Point{X: box.X + box.W/2, Y: box.Y + min(box.H/2, 8)}
	h.tt.Press(pt, mods)
	h.tt.Release(pt)
	h.tt.Frame()
}

func makePatternFile(t *testing.T, path string, size int) [32]byte {
	t.Helper()
	buf := make([]byte, size)
	var x uint32 = 0x12345678
	for i := range buf {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		buf[i] = byte(x)
	}
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(buf)
}

func fileSHA256(t *testing.T, path string) [32]byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(data)
}

func connectNamedHost(t *testing.T, h *harness, name string) *tab {
	t.Helper()
	before := len(h.a.tabs)
	h.click(name)
	h.pump("密码询问 "+name, func() bool { return h.a.auth.open.Peek() })
	h.a.auth.secret.Set(testPassword)
	h.tt.Frame()
	h.click("连接")
	h.pump("主机密钥询问 "+name, func() bool { return len(h.a.prompts) > 0 })
	h.click("信任并连接")
	h.pump("会话建立 "+name, func() bool { return len(h.a.tabs) == before+1 })
	return h.a.tabs[before]
}

func TestDualPaneMultiSelectAndBatchActions(t *testing.T) {
	h := newHarness(t)
	tb := h.connectDev()

	for name, body := range map[string]string{
		"a.txt": "alpha",
		"b.txt": "beta",
		"c.txt": "gamma",
	} {
		if err := os.WriteFile(filepath.Join(h.a.localDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	h.click("文件（" + shortcutText("J") + "）")
	h.pump("两栏列出文件", func() bool {
		return tb.dir != "" && h.tt.HasText("本地 a.txt") && h.tt.HasText("本地 c.txt") && h.tt.HasText("go.mod")
	})

	aBefore, ok := h.tt.Find("本地 a.txt")
	if !ok {
		t.Fatal("找不到 本地 a.txt")
	}

	// Cmd 点选：选中 a 与 c，排除 b，且首行 Y 不偏移。
	h.click("本地 a.txt")
	h.tt.Frame()
	pressRowWithMods(t, h, "本地 c.txt", ui.Cmd)
	if h.a.localSelected.PeekLen() != 2 ||
		!h.a.localSelected.PeekHas(filepath.Join(h.a.localDir, "a.txt")) ||
		!h.a.localSelected.PeekHas(filepath.Join(h.a.localDir, "c.txt")) ||
		h.a.localSelected.PeekHas(filepath.Join(h.a.localDir, "b.txt")) {
		t.Fatalf("Cmd 点选结果异常: %v", h.a.localSelected.PeekKeys())
	}
	aAfter, ok := h.tt.Find("本地 a.txt")
	if !ok || aAfter.Y != aBefore.Y {
		t.Fatalf("选中后首行 Y 不应偏移: before=%v after=%v", aBefore.Y, aAfter.Y)
	}

	// Shift 连选：选中 a..c 全部 3 项。
	h.click("本地 a.txt")
	h.tt.Frame()
	pressRowWithMods(t, h, "本地 c.txt", ui.Shift)
	if h.a.localSelected.PeekLen() != 3 {
		t.Fatalf("Shift 连选应选中 3 项，实际 %d: %v", h.a.localSelected.PeekLen(), h.a.localSelected.PeekKeys())
	}

	// 全选按钮在全选状态时再次点击应清空，再点一次恢复全选。
	h.click(locales.DualSelectAllLocal())
	h.tt.Frame()
	if h.a.localSelected.PeekLen() != 0 {
		t.Fatalf("再次点击全选本地应清空选区，实际 %d", h.a.localSelected.PeekLen())
	}
	h.click(locales.DualSelectAllLocal())
	h.tt.Frame()
	if h.a.localSelected.PeekLen() != 3 {
		t.Fatalf("点击全选本地应选中 3 项，实际 %d", h.a.localSelected.PeekLen())
	}

	// 批量上传 3 个本地文件。
	h.click(locales.DualBatchUpload())
	h.pump("批量上传完成", func() bool {
		for _, pair := range [][2]string{{"a.txt", "alpha"}, {"b.txt", "beta"}, {"c.txt", "gamma"}} {
			got, err := os.ReadFile(filepath.Join(tb.dir, pair[0]))
			if err != nil || string(got) != pair[1] {
				return false
			}
		}
		return true
	})

	// 准备 2 个远端新文件并测试批量下载（确认仅创建 2 条传输，无 N² 重复）。
	for name, body := range map[string]string{
		"r1.txt": "remote-1",
		"r2.txt": "remote-2",
	} {
		if err := os.WriteFile(filepath.Join(tb.dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h.click("刷新")
	h.pump("刷新出 r1 与 r2", func() bool {
		return h.tt.HasText("r1.txt") && h.tt.HasText("r2.txt")
	})

	r1Before, ok := h.tt.Find("r1.txt")
	if !ok {
		t.Fatal("找不到 r1.txt")
	}
	prevTransfers := len(tb.transfers)
	h.click("r1.txt")
	h.tt.Frame()
	pressRowWithMods(t, h, "r2.txt", ui.Cmd)
	if tb.remoteSelected.PeekLen() != 2 {
		t.Fatalf("远端 Cmd 多选应选中 2 项，实际 %d", tb.remoteSelected.PeekLen())
	}
	r1After, ok := h.tt.Find("r1.txt")
	if !ok || r1After.Y != r1Before.Y {
		t.Fatalf("远端选中后行 Y 不应偏移: before=%v after=%v", r1Before.Y, r1After.Y)
	}

	h.click(locales.DualBatchDownload())
	h.pump("批量下载完成", func() bool {
		for _, pair := range [][2]string{{"r1.txt", "remote-1"}, {"r2.txt", "remote-2"}} {
			got, err := os.ReadFile(filepath.Join(h.a.localDir, pair[0]))
			if err != nil || string(got) != pair[1] {
				return false
			}
		}
		return true
	})
	if added := len(tb.transfers) - prevTransfers; added != 2 {
		t.Fatalf("批量下载 2 项应只产生 2 条传输记录，实际新增 %d", added)
	}

	// 批量修改权限为 0750。
	h.click(locales.DualBatchChmod())
	h.pump("打开批量权限弹窗", func() bool {
		return h.a.fileOp.open.Peek() && h.tt.HasText(locales.SheetBatchModeTitle(2))
	})
	h.a.fileOp.input.Set("0750")
	h.tt.Frame()
	h.click(locales.ChangeMode())
	h.pump("批量改权限生效", func() bool {
		if h.a.fileOp.open.Peek() {
			return false
		}
		for _, name := range []string{"r1.txt", "r2.txt"} {
			info, err := os.Stat(filepath.Join(tb.dir, name))
			if err != nil || info.Mode().Perm() != 0o750 {
				return false
			}
		}
		return true
	})

	// 批量删除：先取消保留文件，再确认删除并清空选区。
	h.click(locales.DualBatchDeleteRemote())
	h.pump("弹出批量删除确认", func() bool {
		return h.tt.HasText(locales.SheetDeleteMultipleTitle(2))
	})
	h.click(locales.Cancel())
	h.tt.Frame()
	for _, name := range []string{"r1.txt", "r2.txt"} {
		if _, err := os.Stat(filepath.Join(tb.dir, name)); err != nil {
			t.Fatalf("取消批量删除后应保留 %s: %v", name, err)
		}
	}

	h.click(locales.DualBatchDeleteRemote())
	h.pump("再次弹出批量删除确认", func() bool {
		return h.tt.HasText(locales.SheetDeleteMultipleTitle(2))
	})
	h.click(locales.Delete())
	h.pump("批量删除完成并清空选区", func() bool {
		_, e1 := os.Stat(filepath.Join(tb.dir, "r1.txt"))
		_, e2 := os.Stat(filepath.Join(tb.dir, "r2.txt"))
		return os.IsNotExist(e1) && os.IsNotExist(e2) && tb.remoteSelected.PeekLen() == 0
	})
}

func waitStartedAndPause(t *testing.T, h *harness, tb *tab, tr *fileTransfer, label string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if tr.done.Load() {
			t.Fatalf("%s 在触发暂停前已完成（transferred=%d total=%d err=%q）", label, tr.transferred.Load(), tr.total.Load(), tr.err)
		}
		if tr.transferred.Load() > 0 {
			h.a.pauseTransfer(tb, tr)
			break
		}
		time.Sleep(100 * time.Microsecond)
	}
	if tr.pauseCancel == nil && !tr.paused.Load() && !tr.done.Load() {
		t.Fatalf("%s 未在限定时间内命中暂停窗口", label)
	}
	h.pump(label+"进入已暂停状态", func() bool {
		return tr.done.Load() && tr.paused.Load()
	})
}

func TestTransferPauseResumeAndCancelCleanup(t *testing.T) {
	h := newHarness(t)
	h.a.transferHideDelay = 80 * time.Millisecond
	tb := h.connectDev()

	h.click("文件（" + shortcutText("J") + "）")
	h.pump("打开文件抽屉", func() bool { return tb.dir != "" })

	const fileSize = 48 << 20
	dlName := "big-download.bin"
	remoteSrc := filepath.Join(tb.dir, dlName)
	wantHash := makePatternFile(t, remoteSrc, fileSize)
	localDst := filepath.Join(h.a.localDir, dlName)

	// 1. 下载：暂停 -> 校验 .part 与 UI -> 收起抽屉浮层不自动隐藏 -> 点击继续 -> 校验 SHA-256 与 .part 清理。
	h.a.runTransfer(tb, transferDownload, remoteSrc, localDst, dlName, false)
	dlTr := tb.transfers[len(tb.transfers)-1]
	waitStartedAndPause(t, h, tb, dlTr, "下载")

	if dlTr.checkpoint == nil || dlTr.checkpoint.PartPath == "" || dlTr.checkpoint.Offset <= 0 || dlTr.checkpoint.Offset >= fileSize {
		t.Fatalf("下载断点元数据异常: %+v", dlTr.checkpoint)
	}
	partPath := dlTr.checkpoint.PartPath
	if _, err := os.Stat(partPath); err != nil {
		t.Fatalf("暂停后本地应保留 .part 文件: %v", err)
	}
	if !h.tt.HasText(locales.TransferPaused()) && !strings.Contains(strings.Join(h.tt.Texts(), "\n"), locales.TransferPaused()) {
		t.Fatalf("传输队列应展示已暂停状态: %q", h.tt.Texts())
	}

	// 收起抽屉后浮层队列应保持显示，不会因自动隐藏定时器收起。
	h.a.setFilesOpen(tb, false)
	h.tt.Frame()
	if !tb.floatingQueue.Peek() {
		t.Fatal("存在已暂停传输时收起抽屉应显示浮层队列")
	}
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		h.tt.Frame()
		time.Sleep(20 * time.Millisecond)
	}
	if !tb.floatingQueue.Peek() {
		t.Fatal("存在已暂停传输时浮层队列不应自动隐藏")
	}

	h.click(locales.TransferResumeNamed(dlName))
	h.pump("下载续传完成", func() bool {
		return dlTr.done.Load() && !dlTr.paused.Load() && dlTr.err == ""
	})
	if gotHash := fileSHA256(t, localDst); gotHash != wantHash {
		t.Fatal("续传下载完成后的 SHA-256 不一致")
	}
	if _, err := os.Stat(partPath); !os.IsNotExist(err) {
		t.Fatalf("续传完成后应删除 .part 文件: %v", err)
	}

	// 2. 上传：暂停后移除记录，应安全清理远端 .serval-part-* 临时文件。
	upName := "big-upload.bin"
	remoteDst := filepath.Join(tb.dir, upName)
	h.a.setFilesOpen(tb, true)
	h.tt.Frame()
	h.a.runTransfer(tb, transferUpload, remoteDst, localDst, upName, false)
	upTr := tb.transfers[len(tb.transfers)-1]
	waitStartedAndPause(t, h, tb, upTr, "上传")

	if upTr.checkpoint == nil || upTr.checkpoint.PartPath == "" {
		t.Fatalf("上传暂停后应记录断点: %+v", upTr.checkpoint)
	}
	remotePart := upTr.checkpoint.PartPath
	if _, err := os.Stat(remotePart); err != nil {
		t.Fatalf("上传暂停后远端应保留 .serval-part-* 文件: %v", err)
	}
	h.click(locales.ViewDismissTransferNamed(upName))
	h.pump("移除已暂停上传并清理远端临时文件", func() bool {
		_, err := os.Stat(remotePart)
		return os.IsNotExist(err)
	})
}

func TestDualPaneServerToServerDirectStream(t *testing.T) {
	dirB := t.TempDir()
	if err := os.WriteFile(filepath.Join(dirB, "peer-file.txt"), []byte("from-peer"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "peer-dup.txt"), []byte("new-from-peer"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dirB, "peer-dir", "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "peer-dir", "nested", "deep.txt"), []byte("deep-data"), 0o644); err != nil {
		t.Fatal(err)
	}

	srvB, err := devsshd.Start(devsshd.Options{Password: testPassword, Dir: dirB})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srvB.Close() })

	hostB := hosts.Host{
		ID:      "dev-b",
		Name:    "dev-b",
		Address: "127.0.0.1",
		Port:    srvB.Addr().Port,
		User:    "tester",
	}
	h := newHarness(t, hostB)
	tbA := connectNamedHost(t, h, "dev")
	tbB := connectNamedHost(t, h, "dev-b")

	// 切回 dev 标签页并打开文件抽屉。
	h.a.setActiveTab(0)
	h.tt.Frame()
	h.click("文件（" + shortcutText("J") + "）")
	h.pump("打开 dev 文件抽屉", func() bool { return tbA.dir != "" })

	// 预先在 dev 上创建同名文件和两个待反向批量直传的文件。
	if err := os.WriteFile(filepath.Join(tbA.dir, "peer-dup.txt"), []byte("old-dev"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tbA.dir, "rev1.txt"), []byte("rev-one"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tbA.dir, "rev2.txt"), []byte("rev-two"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.click("刷新")
	h.pump("刷新 dev 目录", func() bool { return h.tt.HasText("rev1.txt") && h.tt.HasText("rev2.txt") })

	// 切换左侧来源到 dev-b。
	h.click(locales.DualSwitchSource())
	if err := h.chooseMenu("dev-b"); err != nil {
		t.Fatalf("切换左侧来源到 dev-b 失败: %v，菜单=%q", err, h.menuItems())
	}
	h.pump("左侧加载 dev-b 文件", func() bool {
		return tbB.dir != "" && h.tt.HasText(locales.DualPeerItemLabel("peer-file.txt"))
	})

	// 1. 单文件直传 dev-b -> dev。
	if err := h.tt.RightClick(locales.DualPeerItemLabel("peer-file.txt")); err != nil {
		t.Fatal(err)
	}
	if err := h.chooseMenu(locales.DualCopyToRight()); err != nil {
		t.Fatalf("右键复制到右侧失败: %v，菜单=%q", err, h.menuItems())
	}
	h.pump("单文件直传完成", func() bool {
		got, err := os.ReadFile(filepath.Join(tbA.dir, "peer-file.txt"))
		return err == nil && string(got) == "from-peer"
	})

	// 2. 同名冲突确认：先取消保留旧内容，再确认替换。
	if err := h.tt.RightClick(locales.DualPeerItemLabel("peer-dup.txt")); err != nil {
		t.Fatal(err)
	}
	if err := h.chooseMenu(locales.DualCopyToRight()); err != nil {
		t.Fatal(err)
	}
	h.pump("等待 S2S 替换确认", func() bool {
		return h.tt.HasText(locales.DualS2SReplaceTitle("peer-dup.txt"))
	})
	h.click(locales.Cancel())
	h.tt.Frame()
	if got := readFile(t, filepath.Join(tbA.dir, "peer-dup.txt")); got != "old-dev" {
		t.Fatalf("取消替换后应保留旧内容，实际 %q", got)
	}

	if err := h.tt.RightClick(locales.DualPeerItemLabel("peer-dup.txt")); err != nil {
		t.Fatal(err)
	}
	if err := h.chooseMenu(locales.DualCopyToRight()); err != nil {
		t.Fatal(err)
	}
	h.pump("再次等待 S2S 替换确认", func() bool {
		return h.tt.HasText(locales.DualS2SReplaceTitle("peer-dup.txt"))
	})
	h.click(locales.FileReplace())
	h.pump("确认替换后写入新内容", func() bool {
		got, err := os.ReadFile(filepath.Join(tbA.dir, "peer-dup.txt"))
		return err == nil && string(got) == "new-from-peer"
	})

	// 3. 递归文件夹直传 dev-b -> dev。
	if err := h.tt.RightClick(locales.DualPeerItemLabel("peer-dir")); err != nil {
		t.Fatal(err)
	}
	if err := h.chooseMenu(locales.DualCopyFolderToRight()); err != nil {
		t.Fatal(err)
	}
	h.pump("文件夹直传完成", func() bool {
		got, err := os.ReadFile(filepath.Join(tbA.dir, "peer-dir", "nested", "deep.txt"))
		return err == nil && string(got) == "deep-data"
	})

	// 4. 反向批量直传 dev -> dev-b。
	h.click("rev1.txt")
	h.tt.Frame()
	pressRowWithMods(t, h, "rev2.txt", ui.Cmd)
	h.click(locales.DualBatchCopyToLeft())
	h.pump("反向批量直传完成", func() bool {
		g1, e1 := os.ReadFile(filepath.Join(dirB, "rev1.txt"))
		g2, e2 := os.ReadFile(filepath.Join(dirB, "rev2.txt"))
		return e1 == nil && e2 == nil && string(g1) == "rev-one" && string(g2) == "rev-two"
	})

	// 全程零本地磁盘落盘。
	localItems, err := os.ReadDir(h.a.localDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(localItems) != 0 {
		t.Fatalf("跨主机直传不应在本地目录产生任何文件，发现: %v", localItems)
	}

	// 关闭 dev-b 标签页后左侧应自动回退回本地栏。
	h.a.closeTab(tbB)
	h.pump("关闭对端标签后回退到本地栏", func() bool {
		return tbA.leftPeerTabID.Peek() == 0 && h.tt.HasText(locales.ViewLocal())
	})
}
