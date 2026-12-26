package main

import (
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"serval/core/hosts"
	"serval/core/sshconn"
	"serval/core/vault"
	"serval/design"
	"serval/locales"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// liveTunnel 是一条已经听上的转发。tunnel 的计数可以在转发协程里读，其余字段只在主线程用。
type liveTunnel struct {
	tunnel *sshconn.Tunnel
	tabID  int
}

// forwardPanel 是端口转发规则的列表面板。
type forwardPanel struct {
	open    *ui.Signal[bool]
	editing *ui.Signal[bool]
	id      *ui.Signal[string]

	name       *ui.Signal[string]
	bindHost   *ui.Signal[string]
	bindPort   *ui.Signal[string]
	targetHost *ui.Signal[string]
	targetPort *ui.Signal[string]
	kind       *ui.Signal[int]
	hostID     *ui.Signal[string]
	err        *ui.Signal[string]

	deleting *ui.Signal[*hosts.Forward]
}

func (p *forwardPanel) init() {
	if p.open != nil {
		return
	}
	p.open = ui.NewSignal(false)
	p.editing = ui.NewSignal(false)
	p.id = ui.NewSignal("")
	p.name = ui.NewSignal("")
	p.bindHost = ui.NewSignal("")
	p.bindPort = ui.NewSignal("")
	p.targetHost = ui.NewSignal("")
	p.targetPort = ui.NewSignal("")
	p.kind = ui.NewSignal(0)
	p.hostID = ui.NewSignal("")
	p.err = ui.NewSignal("")
	p.deleting = ui.NewSignalFunc[*hosts.Forward](nil, func(x, y *hosts.Forward) bool { return x == y })
}

func (p *forwardPanel) resetFields() {
	p.init()
	p.editing.Set(false)
	p.id.Set("")
	p.name.Set("")
	p.bindHost.Set("")
	p.bindPort.Set("")
	p.targetHost.Set("")
	p.targetPort.Set("")
	p.kind.Set(0)
	p.hostID.Set("")
	p.err.Set("")
}

func (p *forwardPanel) reset() {
	p.resetFields()
	p.open.Set(false)
	p.deleting.Set(nil)
}

var forwardKinds = []string{hosts.ForwardLocal, hosts.ForwardRemote, hosts.ForwardDynamic}

func (a *app) openForwards() {
	a.forwardPanel.reset()
	a.forwardPanel.open.Set(true)
}

func (a *app) openForwardAdd() {
	p := &a.forwardPanel
	p.editing.Set(true)
	p.id.Set("")
	p.err.Set("")
	p.name.Set("")
	p.bindHost.Set("127.0.0.1")
	p.bindPort.Set("")
	p.targetHost.Set("")
	p.targetPort.Set("")
	p.kind.Set(0)
	p.hostID.Set("")
}

func (a *app) editForward(f hosts.Forward) {
	p := &a.forwardPanel
	p.editing.Set(true)
	p.id.Set(f.ID)
	p.err.Set("")
	p.name.Set(f.Name)
	p.bindHost.Set(f.ListenHost())
	p.bindPort.Set(strconv.Itoa(f.BindPort))
	p.targetHost.Set(f.TargetHost)
	if f.TargetPort > 0 {
		p.targetPort.Set(strconv.Itoa(f.TargetPort))
	} else {
		p.targetPort.Set("")
	}
	kindIdx := 0
	for i, k := range forwardKinds {
		if k == f.Kind {
			kindIdx = i
		}
	}
	p.kind.Set(kindIdx)
	p.hostID.Set(f.HostID)
}

func (a *app) forwardByID(id string) (hosts.Forward, bool) {
	for _, f := range a.forwards {
		if f.ID == id {
			return f, true
		}
	}
	return hosts.Forward{}, false
}

func (a *app) saveForward() {
	p := &a.forwardPanel
	kIdx := p.kind.Peek()
	if kIdx < 0 || kIdx >= len(forwardKinds) {
		p.err.Set(locales.ForwardKindRequired())
		return
	}
	kind := forwardKinds[kIdx]
	bindHost, msg := normalizeForwardBind(p.bindHost.Peek())
	if msg != "" {
		p.err.Set(msg)
		return
	}
	port, err := strconv.Atoi(strings.TrimSpace(p.bindPort.Peek()))
	if err != nil || port < 1 || port > 65535 {
		p.err.Set(locales.ForwardListenPortInvalid())
		return
	}
	targetHost := strings.TrimSpace(p.targetHost.Peek())
	var targetPort int
	if kind != hosts.ForwardDynamic {
		if targetHost == "" {
			p.err.Set(locales.ForwardTargetAddrRequired())
			return
		}
		targetPort, err = strconv.Atoi(strings.TrimSpace(p.targetPort.Peek()))
		if err != nil || targetPort < 1 || targetPort > 65535 {
			p.err.Set(locales.ForwardTargetPortInvalid())
			return
		}
	} else {
		targetHost = ""
	}
	hostID := p.hostID.Peek()
	if hostID != "" {
		if _, ok := a.hostByID(hostID); !ok {
			p.err.Set(locales.ForwardHostGone())
			return
		}
	}
	name := strings.TrimSpace(p.name.Peek())
	if name == "" {
		switch kind {
		case hosts.ForwardRemote:
			name = locales.ForwardDefaultRemoteName(port)
		case hosts.ForwardDynamic:
			name = locales.ForwardDefaultDynamicName(port)
		default:
			name = locales.ForwardDefaultLocalName(port)
		}
	}
	id := p.id.Peek()
	for _, f := range a.forwards {
		if f.Name == name && f.ID != id {
			p.err.Set(locales.ForwardNameTaken(name))
			return
		}
	}
	f := hosts.Forward{
		ID: id, Name: name, Kind: kind, HostID: hostID,
		BindHost: bindHost, BindPort: port,
		TargetHost: targetHost, TargetPort: targetPort,
	}
	if f.ID == "" {
		f.ID = vault.NewID()
		p.id.Set(f.ID)
	}
	live := a.tunnels[f.ID]
	if err := a.apply(forwardChange(f)); err != nil {
		p.err.Set(locales.ForwardSaveFailed())
		return
	}
	p.editing.Set(false)
	p.err.Set("")
	if live != nil {
		// 先等旧监听放开端口再开新的，否则同一个端口会报占用。
		a.restartForward(f.ID, live)
		return
	}
	a.ensureForward(f)
}

func normalizeForwardBind(s string) (string, string) {
	s = strings.TrimSpace(s)
	if s == "" || strings.EqualFold(s, "localhost") {
		return "127.0.0.1", ""
	}
	if net.ParseIP(s) == nil {
		return "", locales.ForwardListenAddrInvalid()
	}
	return s, ""
}

func (a *app) deleteForward(f hosts.Forward) {
	a.stopForward(f.ID)
	if err := a.apply(vault.Change{ID: f.ID, Delete: true}); err != nil {
		a.forwardPanel.err.Set(locales.ForwardDeleteFailed())
	}
}

func (a *app) forwardStarted(id string) bool {
	return a.tunnels[id] != nil || a.pendingForwards[id] != nil
}

func (a *app) toggleForward(f hosts.Forward) {
	if a.forwardStarted(f.ID) {
		a.stopForward(f.ID)
		return
	}
	t := a.tabForForward(f)
	if t == nil {
		if f.HostID != "" {
			if h, ok := a.hostByID(f.HostID); ok {
				a.forwardErr[f.ID] = locales.ForwardConnectAutoHost(h.Name)
				a.emitForward()
				return
			}
		}
		a.forwardErr[f.ID] = locales.ForwardNeedHost()
		a.emitForward()
		return
	}
	a.startOn(f, t)
}

func (a *app) tabByID(id int) *tab {
	for _, t := range a.tabs {
		if t.id == id {
			return t
		}
	}
	return nil
}

func (a *app) tabForHost(hostID string) *tab {
	if hostID == "" {
		return nil
	}
	for _, t := range a.tabs {
		if t.local || t.client == nil || t.reconnecting || t.host.ID != hostID {
			continue
		}
		return t
	}
	return nil
}

func (a *app) tabForForward(f hosts.Forward) *tab {
	if f.HostID != "" {
		return a.tabForHost(f.HostID)
	}
	if t := a.current(); t != nil && !t.local && t.client != nil && !t.reconnecting {
		return t
	}
	return nil
}

// ensureForward 在绑定的主机已经连着时把规则听起来。没绑定主机的规则只手动启动。
func (a *app) ensureForward(f hosts.Forward) {
	if f.HostID == "" {
		return
	}
	if _, ok := a.tunnels[f.ID]; ok {
		return
	}
	a.startOn(f, a.tabForHost(f.HostID))
}

func (a *app) syncHostForwards(hostID string) {
	if hostID == "" {
		return
	}
	for _, f := range a.forwards {
		if f.HostID == hostID {
			a.ensureForward(f)
		}
	}
}

// 以每次启动独有的指针区分同一条规则的不同请求。
type pendingForward struct {
	rule  hosts.Forward
	tabID int
}

func (a *app) startOn(f hosts.Forward, t *tab) {
	if t == nil || t.client == nil {
		return
	}
	if _, ok := a.tunnels[f.ID]; ok {
		return
	}
	// ListenRemote 走 SSH 远端请求往返，放到后台线程避免阻塞 UI 主线程。
	if f.Kind == hosts.ForwardRemote {
		if a.pendingForwards == nil {
			a.pendingForwards = make(map[string]*pendingForward)
		}
		if a.pendingForwards[f.ID] != nil {
			return
		}
		pending := &pendingForward{rule: f, tabID: t.id}
		a.pendingForwards[f.ID] = pending
		delete(a.forwardErr, f.ID)
		a.emitForward()
		client := t.client
		vctx := a.vaultContext()
		go func() {
			tun, err := client.ListenRemote(f.ListenHost(), f.BindPort, f.TargetHost, f.TargetPort)
			if !a.post(func() {
				active := a.pendingForwards[f.ID] == pending
				if active {
					delete(a.pendingForwards, f.ID)
				}
				current, exists := a.forwardByID(f.ID)
				validRule := active && exists && current == f && a.tunnels[f.ID] == nil
				validSession := a.vaultOpen() && vctx.Err() == nil && slices.Contains(a.tabs, t) && t.client == client
				if !validRule || !validSession {
					if active {
						a.emitForward()
					}
					if tun != nil {
						go tun.Close()
					}
					return
				}
				if err != nil {
					a.forwardErr[f.ID] = forwardStartError(err)
					a.emitForward()
					return
				}
				delete(a.forwardErr, f.ID)
				a.tunnels[f.ID] = &liveTunnel{tunnel: tun, tabID: t.id}
				a.emitForward()
			}) {
				if tun != nil {
					_ = tun.Close()
				}
				return
			}
		}()
		return
	}
	var tun *sshconn.Tunnel
	var err error
	switch f.Kind {
	case hosts.ForwardDynamic:
		tun, err = t.client.ListenDynamic(f.ListenHost(), f.BindPort)
	default:
		tun, err = t.client.ListenLocal(f.ListenHost(), f.BindPort, f.TargetHost, f.TargetPort)
	}
	if err != nil {
		a.forwardErr[f.ID] = forwardStartError(err)
		a.emitForward()
		return
	}
	delete(a.forwardErr, f.ID)
	a.tunnels[f.ID] = &liveTunnel{tunnel: tun, tabID: t.id}
	a.emitForward()
}

func forwardStartError(err error) string {
	switch {
	case errors.Is(err, sshconn.ErrForwardDenied):
		return locales.ForwardRemoteDenied()
	case errors.Is(err, sshconn.ErrForwardInUse):
		return locales.ForwardPortInUse()
	default:
		return locales.ForwardStartFailed()
	}
}

func (a *app) stopForward(id string) {
	lives := a.takeTunnels(id, 0)
	if len(lives) == 0 {
		return
	}
	// 远程转发的关闭要等服务器确认，不放在主线程。
	go closeLiveTunnels(lives)
}

// takeTunnels 把监听从地图摘下来。id 非空时只摘这一条；否则 tabID 为 0 摘全部，非 0 摘这个标签上的。
// 调用方要在关掉对应的 SSH 连接之前把它们关掉，远程转发的取消请求才能从这条连接发出去。
func (a *app) takeTunnels(id string, tabID int) []*liveTunnel {
	var lives []*liveTunnel
	changed := false
	for key, p := range a.pendingForwards {
		if id != "" && key != id || id == "" && tabID != 0 && p.tabID != tabID {
			continue
		}
		delete(a.pendingForwards, key)
		changed = true
	}
	for key, live := range a.tunnels {
		if id != "" && key != id {
			continue
		}
		if id == "" && tabID != 0 && live.tabID != tabID {
			continue
		}
		lives = append(lives, live)
		delete(a.tunnels, key)
		delete(a.forwardErr, key)
		changed = true
	}
	if id != "" {
		if _, hasErr := a.forwardErr[id]; hasErr {
			delete(a.forwardErr, id)
			changed = true
		}
	} else if tabID == 0 && len(a.forwardErr) > 0 {
		clear(a.forwardErr)
		changed = true
	}
	if changed {
		a.emitForward()
	}
	return lives
}

// closeLiveTunnels 关掉监听。远程转发要等服务器确认，最多等 2 秒：
// 确认到了再让调用方关 SSH 连接；超时也返回，避免取消请求卡住时会话关不掉。
func closeLiveTunnels(lives []*liveTunnel) {
	if len(lives) == 0 {
		return
	}
	done := make(chan struct{})
	go func() {
		var wg sync.WaitGroup
		wg.Add(len(lives))
		for _, live := range lives {
			go func(live *liveTunnel) {
				defer wg.Done()
				if live != nil && live.tunnel != nil {
					live.tunnel.Close()
				}
			}(live)
		}
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

// restartForward 关掉正在听的规则，端口释放后再按保险库里的最新内容打开。
func (a *app) restartForward(id string, live *liveTunnel) {
	tabID := live.tabID
	delete(a.tunnels, id)
	delete(a.forwardErr, id)
	a.emitForward()
	go func() {
		closeLiveTunnels([]*liveTunnel{live})
		a.post(func() {
			current, ok := a.forwardByID(id)
			if !ok || a.tunnels[id] != nil {
				return
			}
			if current.HostID != "" {
				a.ensureForward(current)
				return
			}
			a.startOn(current, a.tabByID(tabID))
		})
	}()
}

func (a *app) stopTunnelsForTab(tabID int, done func()) {
	lives := a.takeTunnels("", tabID)
	if len(lives) == 0 {
		if done != nil {
			done()
		}
		return
	}
	go func() {
		closeLiveTunnels(lives)
		if done != nil {
			a.post(done)
		}
	}()
}

func (a *app) stopAllTunnels() {
	lives := a.takeTunnels("", 0)
	if len(lives) == 0 {
		return
	}
	go closeLiveTunnels(lives)
}

func (a *app) dropStaleTunnels() {
	for id, p := range a.pendingForwards {
		if current, ok := a.forwardByID(id); !ok || current != p.rule {
			delete(a.pendingForwards, id)
		}
	}
	for id := range a.tunnels {
		if _, ok := a.forwardByID(id); !ok {
			a.stopForward(id)
		}
	}
}

func (a *app) forwardStatus(f hosts.Forward) string {
	if live := a.tunnels[f.ID]; live != nil && live.tunnel != nil {
		in, out := live.tunnel.Bytes()
		text := locales.ForwardListening(live.tunnel.Addr())
		if in+out > 0 {
			text += locales.ForwardTraffic(formatTransfer(in), formatTransfer(out))
		}
		if msg := live.tunnel.Err(); msg != "" {
			text += "  " + msg
		}
		return text
	}
	if msg := a.forwardErr[f.ID]; msg != "" {
		return msg
	}
	if f.HostID != "" {
		if h, ok := a.hostByID(f.HostID); ok {
			return locales.ForwardAutoStartLabel(h.Name)
		}
		return locales.ForwardBoundHostGone()
	}
	return locales.ForwardNotStarted()
}

func formatTransfer(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}

func (a *app) forwardsDialog() {
	p := &a.forwardPanel
	a.sheet(p.open, 520, 22, p.resetFields, func() {
		ui.Show(p.editing, a.forwardEditPage, a.forwardListPage)
	})
	a.forwardDeleteDialog()
}

func (a *app) forwardListPage() {
	p := &a.forwardPanel
	listSheet(listSheetConfig{
		icon:       "arrow-left-right",
		title:      locales.PortForward(),
		addKey:     "forwardsAdd",
		addLabel:   locales.ForwardAdd(),
		onAdd:      a.openForwardAdd,
		empty:      func() bool { return len(a.forwardsSig.Get()) == 0 },
		emptyTitle: locales.ForwardEmptyTitle(),
		emptyBody:  locales.ForwardEmptyBody(),
		emptyPadV:  12,
		scrollKey:  "forwardsListScroll",
		maxHCap:    360,
		renderRows: func() {
			ui.For(a.forwardsSig, func(f hosts.Forward) string { return f.ID }, func(f hosts.Forward) {
				a.forwardRow(f)
			})
		},
		errText:    p.err,
		closeKey:   "forwardsClose",
		closeLabel: locales.Done(),
		onClose:    p.reset,
	})
}

func (a *app) forwardFailure(f hosts.Forward) string {
	if live := a.tunnels[f.ID]; live != nil && live.tunnel != nil {
		return live.tunnel.Err()
	}
	return a.forwardErr[f.ID]
}

func (a *app) forwardRow(f hosts.Forward) {
	runningFn := func() bool {
		_ = a.forwardRev.Get()
		return a.forwardStarted(f.ID)
	}
	actionTextFn := func() string {
		if runningFn() {
			return locales.ForwardStop()
		}
		return locales.ForwardStart()
	}
	actionLabelFn := func() string {
		return actionTextFn() + " " + f.Name
	}
	errMsgFn := func() string {
		_ = a.forwardRev.Get()
		return a.forwardFailure(f)
	}
	metaFn := func() string {
		_ = a.forwardRev.Get()
		meta := f.Summary()
		if live, running := a.tunnels[f.ID]; running && live != nil && live.tunnel != nil {
			in, out := live.tunnel.Bytes()
			meta += "  " + locales.ForwardListening(live.tunnel.Addr())
			if in+out > 0 {
				meta += locales.ForwardTraffic(formatTransfer(in), formatTransfer(out))
			}
		}
		return meta
	}
	statusLineFn := func() string {
		_ = a.forwardRev.Get()
		_ = a.hostsSig.Get()
		return f.Summary() + "  " + a.forwardStatus(f)
	}

	ui.Row().Key("forwardline:"+f.ID).Style(
		style.Align(style.Center), style.Gap(6), style.Radius(design.RadiusRow),
		design.Hover, style.Hover(style.Background(design.ColorHover)),
	).Children(func() {
		ui.ButtonBase().Key("forward:"+f.ID).Label(f.Name).
			Style(style.Grow(1), style.MinWidth(0), style.Padding(8, 10), style.Gap(10), style.Justify(style.Start), style.Align(style.Center)).
			Children(func() {
				ui.Icon(design.Icon("arrow-left-right")).Style(style.FontSize(18), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
					ui.Text(f.Name).Style(style.FontWeight(500), style.SingleLine(true), style.Ellipsis("…"))
					ui.Show(func() bool { return errMsgFn() != "" },
						func() {
							ui.Text(metaFn).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"))
							ui.Text(errMsgFn).Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorDanger), style.SingleLine(true), style.Ellipsis("…")).Tooltip(errMsgFn)
						},
						func() {
							ui.Text(statusLineFn).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"))
						},
					)
				})
			}).OnClick(func() { a.editForward(f) })
		design.Button(actionTextFn).Key("forwardRun:" + f.ID).Label(actionLabelFn).Style(style.NoShrink(true)).OnClick(func() { a.toggleForward(f) })
		ui.Show(func() bool {
			_ = a.forwardRev.Get()
			return localForwardBrowserURL(f, a.tunnels[f.ID]) != ""
		}, func() {
			ui.ButtonBase().Key("forwardOpenBrowser:"+f.ID).
				Label(locales.ForwardOpenBrowser()).
				Tooltip(func() string {
					_ = a.forwardRev.Get()
					return locales.ForwardOpenBrowserURL(localForwardBrowserURL(f, a.tunnels[f.ID]))
				}).
				Style(
					style.Width(26), style.Height(26), style.Align(style.Center), style.Justify(style.Center), style.Radius(6), style.NoShrink(true),
					design.Hover, style.Hover(style.Background(design.ColorHover)),
				).
				Children(func() {
					ui.Icon(design.Icon("external-link")).Style(style.FontSize(14), style.TextColor(style.Palette.Accent))
				}).
				OnClick(func() { a.openForwardInBrowser(f) })
		})
		ui.ButtonBase().Key("forwardDelete:"+f.ID).Label(locales.ForwardDeleteItem(f.Name)).Tooltip(locales.ForwardDeleteItem(f.Name)).Style(
			style.Width(26), style.Height(26), style.Align(style.Center), style.Justify(style.Center), style.Radius(6), style.NoShrink(true),
			design.Hover, style.Hover(style.Background(design.ColorHover)),
		).Children(func() {
			ui.Icon(design.Icon("trash-2")).Style(style.FontSize(14), style.TextColor(design.ColorDanger))
		}).OnClick(func() {
			del := f
			a.forwardPanel.deleting.Set(&del)
		})
	})
}

func localForwardBrowserURL(f hosts.Forward, live *liveTunnel) string {
	if f.Kind != hosts.ForwardLocal || live == nil || live.tunnel == nil {
		return ""
	}
	addr := strings.TrimSpace(live.tunnel.Addr())
	if addr == "" {
		return ""
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return ""
	}
	switch host {
	case "", "0.0.0.0", "::", "*":
		host = "127.0.0.1"
	}
	scheme := "http"
	if f.TargetPort == 443 || f.TargetPort == 8443 {
		scheme = "https"
	}
	return scheme + "://" + net.JoinHostPort(host, portStr)
}

func (a *app) openForwardInBrowser(f hosts.Forward) {
	u := localForwardBrowserURL(f, a.tunnels[f.ID])
	if u == "" || a.openURL == nil {
		return
	}
	if err := a.openURL(u); err != nil {
		a.toast(ui.Toast{Title: locales.ForwardOpenBrowserFailed(), Description: err.Error(), Type: "error"})
	}
}

func forwardAutoHostLabel(hostList []hosts.Host, hostID string) string {
	noAutoHost := locales.ForwardNoAutoHost()
	missingAutoHost := locales.ForwardMissingAutoHost()
	if hostID == "" {
		return noAutoHost
	}
	for _, h := range hostList {
		if h.EffectiveProtocol() == hosts.ProtocolSSH && h.ID == hostID {
			return h.Name + " (" + h.Target() + ")"
		}
	}
	return missingAutoHost
}

func (a *app) forwardEditPage() {
	c := ui.Current()
	p := &a.forwardPanel
	size := c.Size()
	maxBodyH := func() float32 {
		return max(min(size.Get().Height-200, 500), 120)
	}
	titleFn := func() string {
		id := p.id.Get()
		_ = a.forwardsSig.Get()
		if _, saved := a.forwardByID(id); id != "" && saved {
			return locales.ForwardEditTitle()
		}
		return locales.ForwardAdd()
	}
	ui.Column().Style(style.Gap(12)).Children(func() {
		panelTitle("arrow-left-right", titleFn)
		panelScroll().Key("forwardEditScroll").Style(style.MaxHeight(maxBodyH)).Children(func() {
			ui.Column().Style(design.ConfigGroup).Children(func() {
				ui.Field(locales.ForwardType(), func() {
					configChoice(p.kind, locales.ForwardTypeLocal(), locales.ForwardTypeRemote(), locales.ForwardTypeDynamic()).Key("forwardKind")
				}).Description(locales.ForwardTypeHint())
				ui.Field(locales.Name(), func() {
					ui.TextInput(p.name).Placeholder(locales.ForwardNamePlaceholder()).OnSubmit(a.saveForward).Key("forwardName").AutoFocus()
				})
				ui.Row().Style(style.Gap(10)).Children(func() {
					ui.Column().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
						ui.Field(locales.ForwardListenAddr(), func() {
							ui.TextInput(p.bindHost).Keyboard(ui.KeyboardASCII).InputMethod(false).Placeholder("127.0.0.1").OnSubmit(a.saveForward).Key("forwardBindHost")
						})
					})
					ui.Column().Style(style.Width(110)).Children(func() {
						ui.Field(locales.ForwardListenPort(), func() {
							ui.TextInput(p.bindPort).Keyboard(ui.KeyboardNumber).InputMethod(false).Placeholder("8080").OnSubmit(a.saveForward).Key("forwardBindPort")
						})
					})
				})
				ui.Show(func() bool {
					k := p.kind.Get()
					return k >= 0 && k < len(forwardKinds) && forwardKinds[k] != hosts.ForwardDynamic
				}, func() {
					ui.Row().Style(style.Gap(10)).Children(func() {
						ui.Column().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
							ui.Field(locales.ForwardTargetAddr(), func() {
								ui.TextInput(p.targetHost).Keyboard(ui.KeyboardASCII).InputMethod(false).Placeholder("127.0.0.1").OnSubmit(a.saveForward).Key("forwardTargetHost")
							})
						})
						ui.Column().Style(style.Width(110)).Children(func() {
							ui.Field(locales.ForwardTargetPort(), func() {
								ui.TextInput(p.targetPort).Keyboard(ui.KeyboardNumber).InputMethod(false).Placeholder("5432").OnSubmit(a.saveForward).Key("forwardTargetPort")
							})
						})
					})
				})
				ui.Field(locales.ForwardAutoStart(), func() {
					noAutoHost := locales.ForwardNoAutoHost()
					missingAutoHost := locales.ForwardMissingAutoHost()
					selectedLabel := ui.NewSignal(forwardAutoHostLabel(a.hosts, p.hostID.Peek()))
					ui.Watch(func() string {
						return forwardAutoHostLabel(a.hostsSig.Get(), p.hostID.Get())
					}, func(cur, _ string) {
						selectedLabel.Set(cur)
					})
					optionsFn := func() []string {
						hostList := a.hostsSig.Get()
						hid := p.hostID.Get()
						labels := []string{noAutoHost}
						found := hid == ""
						for _, h := range hostList {
							if h.EffectiveProtocol() != hosts.ProtocolSSH {
								continue
							}
							lbl := h.Name + " (" + h.Target() + ")"
							labels = append(labels, lbl)
							if h.ID == hid {
								found = true
							}
						}
						if hid != "" && !found {
							labels = append(labels, missingAutoHost)
						}
						return labels
					}
					ui.Select(selectedLabel, optionsFn).Key("forwardHost").OnChange(func() {
						p.err.Set("")
						sel := selectedLabel.Peek()
						switch sel {
						case noAutoHost:
							p.hostID.Set("")
						case missingAutoHost:
							// 保留原 hostID，提示用户重新选择有效主机。
						default:
							for _, h := range a.hosts {
								if h.EffectiveProtocol() == hosts.ProtocolSSH && h.Name+" ("+h.Target()+")" == sel {
									p.hostID.Set(h.ID)
									break
								}
							}
						}
					})
				}).Description(locales.ForwardAutoStartHint())
			})
		})
		ui.Show(func() bool { return p.err.Get() != "" }, func() {
			ui.Text(p.err).Key("forwardError").Style(style.TextColor(style.Palette.Danger))
		})
		ui.Row().Style(style.Gap(8), style.Justify(style.End)).Children(func() {
			design.Button(locales.Back()).Key("forwardBack").OnClick(func() {
				p.editing.Set(false)
				p.err.Set("")
			})
			design.PrimaryButton(locales.ForwardSaveBtn()).Key("forwardSubmit").OnClick(a.saveForward)
		})
	})
}

func (a *app) forwardDeleteDialog() {
	confirmDeleteDialog(a.forwardPanel.deleting,
		func(f hosts.Forward) string { return locales.ForwardDeleteTitle(f.Name) },
		func(hosts.Forward) string {
			return locales.ForwardDeleteBody()
		},
		locales.Delete(), locales.Cancel(),
		a.deleteForward,
	)
}
