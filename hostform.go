package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/egoist/mygo/ui"
	"net"
	"serval/core/hosts"
	"serval/core/keys"
	"serval/core/serial"
	"serval/core/sshconn"
	"serval/core/telnet"
	"serval/core/totp"
	"serval/core/vault"
	"serval/locales"
	"slices"
	"strconv"
	"strings"
	"time"
)

// defaultGroup 是没填分组的主机所在的分组。
const defaultGroup = "我的主机"

// noKey 是私钥下拉框里“不用私钥”的选项。
// 选项文字同时是表单里的哨兵值，渲染和比较都走这里，不能在 init 时钉死语言。
func noKey() string { return locales.HostNoKey() }

// noIdentity 是“复用身份”下拉框里“单独配置主机凭据”的选项。
func noIdentity() string { return locales.IdentityCustom() }

// 表单里认证方式的顺序，和 Segmented 的选项一一对应。
var authModes = []string{hosts.AuthAuto, hosts.AuthPassword, hosts.AuthKey}

// serialBaudRates 是串口常见波特率选项。
var serialBaudRates = []string{"9600", "19200", "38400", "57600", "115200", "230400"}

var serialDataBits = []string{"8", "7", "6", "5"}

func serialParities() []string {
	return []string{locales.HostParityNone(), locales.HostParityOdd(), locales.HostParityEven()}
}

func serialManualInput() string { return locales.HostSerialManual() }

var serialStopBits = []string{"1", "2"}

// hostTerminalThemes 是单主机手动覆盖终端配色的可选 Ghostty 主题名；
// 空值表示跟随全局设置（生产环境主机不会默认强制变红）。
var hostTerminalThemes = []string{
	"",
	"Dracula",
	"Nord",
	"TokyoNight",
	"Catppuccin Mocha",
	"Catppuccin Latte",
	"GitHub Light Default",
	"Atom One Light",
}

func hostTerminalThemeChoices(current string) (vals, labels []string) {
	baseLabels := []string{
		locales.HostTerminalThemeGlobal(),
		"Dracula",
		"Nord",
		"Tokyo Night",
		"Catppuccin Mocha",
		"Catppuccin Latte",
		"GitHub",
		"One Light",
	}
	vals = slices.Clone(hostTerminalThemes)
	labels = slices.Clone(baseLabels)
	if cur := strings.TrimSpace(current); cur != "" && !slices.Contains(vals, cur) {
		vals = append(vals, cur)
		labels = append(labels, cur)
	}
	return vals, labels
}

// hostForm 是添加、编辑和复制主机共用的表单。
type hostForm struct {
	open *ui.Signal[bool]
	// editing 是正在编辑的主机 ID，新建（包括复制）时为空。
	editing *ui.Signal[string]
	// copyOf 是复制来源的 ID：没填新密码时，沿用来源保存的密码。
	copyOf *ui.Signal[string]
	// tempHostID 是当前正在保存的临时主机 ID。
	tempHostID string

	name, address, port, user, group *ui.Signal[string]
	tagsText                         *ui.Signal[string] // 逗号分隔的标签字符串
	logonScript                      *ui.Signal[string] // 登录成功后自动执行的初始化命令
	distro                           *ui.Signal[string] // 操作系统或发行版标识
	terminalTheme                    *ui.Signal[string] // 单主机手动覆盖终端配色名称
	protoIdx                         *ui.Signal[int]    // 0: SSH, 1: Telnet, 2: 串口
	baudRateText                     *ui.Signal[string] // 串口波特率字符串
	dataBitsText                     *ui.Signal[string] // 数据位: 5/6/7/8
	parityText                       *ui.Signal[string] // 校验位: N/O/E 选项文本
	stopBitsText                     *ui.Signal[string] // 停止位: 1/2
	showSerialAdv                    *ui.Signal[bool]   // 是否展开高级串口参数
	serialPorts                      *ui.Signal[[]string]
	serialPortPick                   *ui.Signal[string] // 下拉框当前选中的串口
	auth                             *ui.Signal[int]    // authModes 的下标
	identityName                     *ui.Signal[string] // 选中的可复用身份名称，noIdentity 表示单独配置
	keyName                          *ui.Signal[string] // 选中的私钥名称，noKey 表示不用
	production                       *ui.Signal[bool]
	readOnlyOnConnect                *ui.Signal[bool]
	forwardAgent                     *ui.Signal[bool]
	aiPolicyIdx                      *ui.Signal[int]    // 0: 默认, 1: 仅只读, 2: 禁止 AI, 3: 仅本地模型
	aiNote                           *ui.Signal[string] // 主机级 AI 运维备注
	showSSHAdv                       *ui.Signal[bool]   // 是否展开高级设置（发行版、验证码、Agent 转发、登录脚本、AI 策略）

	// jumps 是按顺序选择的跳板机（主机名称；旧记录里直接填写的地址原样保留）。
	// 默认不显示，点“添加跳板机”后才出现。
	jumps     *ui.Signal[[]string]
	showJumps *ui.Signal[bool]
	// proxyName 是选中的代理名称；legacyProxy 是旧记录里直接填写的代理地址。
	// 代理同样默认不显示，点“使用代理”后才出现。
	proxyName   *ui.Signal[string]
	legacyProxy string
	showProxy   *ui.Signal[bool]

	// password 是新输入的密码，留空表示保持保存的密码不变。
	password     *ui.Signal[string]
	showPassword *ui.Signal[bool]
	// passwordSaved 表示已经保存了密码；clearPassword 表示用户要求清除。
	passwordSaved *ui.Signal[bool]
	clearPassword *ui.Signal[bool]

	// totp 是新粘贴的验证码密钥或 otpauth 链接，留空表示保持已保存的密钥。
	totp     *ui.Signal[string]
	showTOTP *ui.Signal[bool]
	// totpSaved 表示已经保存了密钥；clearTOTP 表示用户要求清除。
	totpSaved *ui.Signal[bool]
	clearTOTP *ui.Signal[bool]

	testBusy   *ui.Signal[bool]
	testOK     *ui.Signal[bool]
	testMsg    *ui.Signal[string]
	testSeq    uint64
	testCancel context.CancelFunc

	err *ui.Signal[string]
}

func (f *hostForm) init() {
	if f.open != nil {
		return
	}
	f.open = ui.NewSignal(false)
	f.editing = ui.NewSignal("")
	f.copyOf = ui.NewSignal("")
	f.name = ui.NewSignal("")
	f.address = ui.NewSignal("")
	f.port = ui.NewSignal("")
	f.user = ui.NewSignal("")
	f.group = ui.NewSignal("")
	f.tagsText = ui.NewSignal("")
	f.logonScript = ui.NewSignal("")
	f.distro = ui.NewSignal("")
	f.terminalTheme = ui.NewSignal("")
	f.protoIdx = ui.NewSignal(0)
	f.baudRateText = ui.NewSignal("115200")
	f.dataBitsText = ui.NewSignal("8")
	f.parityText = ui.NewSignal(serialParities()[0])
	f.stopBitsText = ui.NewSignal("1")
	f.showSerialAdv = ui.NewSignal(false)
	f.serialPorts = ui.NewSignalFunc([]string(nil), slices.Equal)
	f.serialPortPick = ui.NewSignal(serialManualInput())
	f.auth = ui.NewSignal(0)
	f.identityName = ui.NewSignal(noIdentity())
	f.keyName = ui.NewSignal(noKey())
	f.production = ui.NewSignal(false)
	f.readOnlyOnConnect = ui.NewSignal(false)
	f.forwardAgent = ui.NewSignal(false)
	f.aiPolicyIdx = ui.NewSignal(0)
	f.aiNote = ui.NewSignal("")
	f.showSSHAdv = ui.NewSignal(false)
	f.jumps = ui.NewSignalFunc([]string(nil), slices.Equal)
	f.showJumps = ui.NewSignal(false)
	f.proxyName = ui.NewSignal("")
	f.showProxy = ui.NewSignal(false)
	f.password = ui.NewSignal("")
	f.showPassword = ui.NewSignal(false)
	f.passwordSaved = ui.NewSignal(false)
	f.clearPassword = ui.NewSignal(false)
	f.totp = ui.NewSignal("")
	f.showTOTP = ui.NewSignal(false)
	f.totpSaved = ui.NewSignal(false)
	f.clearTOTP = ui.NewSignal(false)
	f.testBusy = ui.NewSignal(false)
	f.testOK = ui.NewSignal(false)
	f.testMsg = ui.NewSignal("")
	f.err = ui.NewSignal("")
}

func (f *hostForm) resetFields() {
	f.init()
	f.open.Set(false)
	f.editing.Set("")
	f.copyOf.Set("")
	f.tempHostID = ""
	f.name.Set("")
	f.address.Set("")
	f.port.Set("")
	f.user.Set("")
	f.group.Set("")
	f.tagsText.Set("")
	f.logonScript.Set("")
	f.distro.Set("")
	f.terminalTheme.Set("")
	f.protoIdx.Set(0)
	f.baudRateText.Set("115200")
	f.dataBitsText.Set("8")
	f.parityText.Set(serialParities()[0])
	f.stopBitsText.Set("1")
	f.showSerialAdv.Set(false)
	f.serialPorts.Set(nil)
	f.serialPortPick.Set(serialManualInput())
	f.auth.Set(0)
	f.identityName.Set(noIdentity())
	f.keyName.Set(noKey())
	f.production.Set(false)
	f.readOnlyOnConnect.Set(false)
	f.forwardAgent.Set(false)
	f.aiPolicyIdx.Set(0)
	f.aiNote.Set("")
	f.showSSHAdv.Set(false)
	f.jumps.Set(nil)
	f.showJumps.Set(false)
	f.proxyName.Set("")
	f.legacyProxy = ""
	f.showProxy.Set(false)
	f.password.Set("")
	f.showPassword.Set(false)
	f.passwordSaved.Set(false)
	f.clearPassword.Set(false)
	f.totp.Set("")
	f.showTOTP.Set(false)
	f.totpSaved.Set(false)
	f.clearTOTP.Set(false)
	f.testBusy.Set(false)
	f.testOK.Set(false)
	f.testMsg.Set("")
	f.err.Set("")
}

func (f *hostForm) reset() {
	f.init()
	if f.testCancel != nil {
		f.testCancel()
		f.testCancel = nil
	}
	f.testSeq++
	f.resetFields()
}

func (a *app) closeHostForm() {
	a.form.reset()
}

func parityOption(p string) string {
	switch strings.ToUpper(strings.TrimSpace(p)) {
	case "O":
		return serialParities()[1]
	case "E":
		return serialParities()[2]
	default:
		return serialParities()[0]
	}
}

func parseParityOption(opt string) string {
	switch {
	case strings.HasPrefix(opt, "O"):
		return "O"
	case strings.HasPrefix(opt, "E"):
		return "E"
	default:
		return "N"
	}
}

// openAdd 打开空白的添加主机表单。
func (a *app) openAdd() {
	a.form.reset()
	if len(a.keys) == 1 {
		a.form.keyName.Set(a.keys[0].Name) // 只有一把私钥时直接选上，添加完私钥就能用
	}
	a.form.open.Set(true)
	if a.hasPost() {
		go func() {
			ports := serial.ListPorts()
			a.post(func() {
				if a.form.open.Peek() {
					a.form.serialPorts.Set(ports)
				}
			})
		}()
	}
}

// fillFormFrom 用已有主机的信息填好表单（供编辑、复制与保存临时主机复用）。
func (a *app) fillFormFrom(h hosts.Host) {
	a.form.reset()
	f := &a.form

	var ports []string
	pick := serialManualInput()
	if h.EffectiveProtocol() == hosts.ProtocolSerial {
		ports = serial.ListPorts()
		if slices.Contains(ports, h.Address) {
			pick = h.Address
		}
	} else if a.hasPost() {
		go func() {
			scanned := serial.ListPorts()
			a.post(func() {
				if f.open.Peek() {
					f.serialPorts.Set(scanned)
					if slices.Contains(scanned, f.address.Peek()) {
						f.serialPortPick.Set(f.address.Peek())
					} else if !slices.Contains(scanned, f.serialPortPick.Peek()) {
						f.serialPortPick.Set(serialManualInput())
					}
				}
			})
		}()
	}

	f.name.Set(h.Name)
	f.address.Set(h.Address)
	f.user.Set(h.User)
	f.group.Set(h.Group)
	f.tagsText.Set(formatTags(h.Tags))
	f.logonScript.Set(h.LogonScript)
	f.distro.Set(h.Distro)
	f.terminalTheme.Set(h.TerminalTheme)
	f.production.Set(h.Production)
	f.readOnlyOnConnect.Set(h.ReadOnlyOnConnect)
	f.forwardAgent.Set(h.ForwardAgent)
	f.aiPolicyIdx.Set(aiPolicyToIdx(h.AIPolicy))
	f.aiNote.Set(h.AINote)
	f.passwordSaved.Set(h.Password != "")
	f.totpSaved.Set(h.TOTPSecret != "")
	f.keyName.Set(noKey())
	jumps := hosts.SplitJumps(h.ProxyJump)
	f.jumps.Set(jumps)
	f.baudRateText.Set(strconv.Itoa(h.EffectiveBaudRate()))
	f.dataBitsText.Set(strconv.Itoa(h.EffectiveDataBits()))
	f.parityText.Set(parityOption(h.EffectiveParity()))
	f.stopBitsText.Set(strconv.Itoa(h.EffectiveStopBits()))
	f.serialPorts.Set(ports)
	f.serialPortPick.Set(pick)

	if h.DataBits != 0 && h.DataBits != 8 || (h.Parity != "" && h.Parity != "N") || (h.StopBits != 0 && h.StopBits != 1) {
		f.showSerialAdv.Set(true)
	}
	if h.Distro != "" || h.TerminalTheme != "" || h.TOTPSecret != "" || h.ForwardAgent || strings.TrimSpace(h.LogonScript) != "" || h.AIPolicy != "" || strings.TrimSpace(h.AINote) != "" {
		f.showSSHAdv.Set(true)
	}
	switch h.EffectiveProtocol() {
	case hosts.ProtocolTelnet:
		f.protoIdx.Set(1)
	case hosts.ProtocolSerial:
		f.protoIdx.Set(2)
	default:
		f.protoIdx.Set(0)
	}
	f.showJumps.Set(len(jumps) > 0)
	if p, ok := a.proxyByID(h.ProxyID); ok {
		f.proxyName.Set(p.Name)
		f.showProxy.Set(true)
	} else if h.ProxyID != "" {
		f.proxyName.Set(pickProxy())
		f.showProxy.Set(true) // 引用的代理已删除：展开让用户重新选择
	} else if h.Proxy != "" {
		f.legacyProxy = h.Proxy
		f.showProxy.Set(true)
		f.proxyName.Set(legacyProxyLabel(h.Proxy))
	}
	if k, ok := a.keyByID(h.KeyID); ok {
		f.keyName.Set(k.Name)
	}
	if ident, ok := a.identityByID(h.IdentityID); ok {
		f.identityName.Set(ident.Name)
	} else {
		f.identityName.Set(noIdentity())
	}
	defPort := 22
	switch h.EffectiveProtocol() {
	case hosts.ProtocolTelnet:
		defPort = 23
	case hosts.ProtocolSerial:
		defPort = 0
	}
	if h.Port != 0 && h.Port != defPort {
		f.port.Set(strconv.Itoa(h.Port))
	}
	f.auth.Set(max(slices.Index(authModes, h.Auth), 0))
	f.open.Set(true)
}

// openEdit 编辑主机。
func (a *app) openEdit(h hosts.Host) {
	a.fillFormFrom(h)
	a.form.editing.Set(h.ID)
}

// openDuplicate 以 h 为模板新建主机。
func (a *app) openDuplicate(h hosts.Host) {
	a.fillFormFrom(h)
	a.form.copyOf.Set(h.ID)
	a.form.name.Set(a.uniqueName(locales.HostCopyName(h.Name)))
}

// openSaveHost 从临时快速连接的主机打开添加主机表单。
func (a *app) openSaveHost(h hosts.Host) {
	a.fillFormFrom(h)
	a.form.editing.Set("")
	a.form.copyOf.Set("")
	a.form.tempHostID = h.ID
	a.form.name.Set(a.uniqueName(h.Name))
}

// uniqueName 在 name 已被占用时加上序号。跳板机按名称查找主机，名称必须唯一。
func (a *app) uniqueName(name string) string {
	candidate := name
	for i := 2; a.nameTaken(candidate, ""); i++ {
		candidate = fmt.Sprintf("%s %d", name, i)
	}
	return candidate
}

func (a *app) nameTaken(name, exceptID string) bool {
	return slices.ContainsFunc(a.hosts, func(h hosts.Host) bool { return h.Name == name && h.ID != exceptID })
}

// buildHostFromForm 校验当前主机表单并构造候选的主机配置、原记录与去除自身后的主机列表。
func (a *app) buildHostFromForm(requireUniqueName bool) (hosts.Host, hosts.Host, []hosts.Host, bool) {
	f := &a.form
	address := strings.TrimSpace(f.address.Peek())
	protoIdx := f.protoIdx.Peek()
	if address == "" {
		if protoIdx == 2 {
			f.err.Set(locales.HostSerialPathRequired())
		} else {
			f.err.Set(locales.HostAddressRequired())
		}
		return hosts.Host{}, hosts.Host{}, nil, false
	}

	var proto string
	port := 22
	baudRate := 115200
	if text := strings.TrimSpace(f.baudRateText.Peek()); text != "" {
		if parsed, err := strconv.Atoi(text); err == nil && parsed > 0 {
			baudRate = parsed
		}
	}

	switch protoIdx {
	case 1:
		proto = hosts.ProtocolTelnet
		port = 23
		if text := strings.TrimSpace(f.port.Peek()); text != "" {
			parsed, err := strconv.Atoi(text)
			if err != nil || parsed < 1 || parsed > 65535 {
				f.err.Set(locales.HostPortInvalid())
				return hosts.Host{}, hosts.Host{}, nil, false
			}
			port = parsed
		}
	case 2:
		proto = hosts.ProtocolSerial
		port = 0
	default:
		proto = hosts.ProtocolSSH
		if text := strings.TrimSpace(f.port.Peek()); text != "" {
			parsed, err := strconv.Atoi(text)
			if err != nil || parsed < 1 || parsed > 65535 {
				f.err.Set(locales.HostPortInvalid())
				return hosts.Host{}, hosts.Host{}, nil, false
			}
			port = parsed
		}
	}

	identityID := ""
	identityName := f.identityName.Peek()
	useIdentity := protoIdx == 0 && identityName != "" && identityName != noIdentity()
	if useIdentity {
		idx := slices.IndexFunc(a.identities, func(x hosts.Identity) bool { return x.Name == identityName })
		if idx < 0 {
			f.err.Set(locales.IdentityMissing())
			return hosts.Host{}, hosts.Host{}, nil, false
		}
		identityID = a.identities[idx].ID
	}

	user := strings.TrimSpace(f.user.Peek())
	if useIdentity {
		user = ""
	} else if protoIdx == 0 && user == "" {
		f.err.Set(locales.HostUserRequired())
		return hosts.Host{}, hosts.Host{}, nil, false
	}
	if protoIdx == 1 && user == "" {
		user = "telnet"
	}
	if protoIdx == 2 && user == "" {
		user = "serial"
	}

	auth := authModes[f.auth.Peek()]
	keyName := f.keyName.Peek()
	keyID := ""
	if useIdentity {
		auth = hosts.AuthAuto
	} else if protoIdx == 0 {
		if auth != hosts.AuthPassword && keyName != noKey() {
			i := slices.IndexFunc(a.keys, func(k keys.Key) bool { return k.Name == keyName })
			if i < 0 {
				f.err.Set(locales.HostKeyGone())
				return hosts.Host{}, hosts.Host{}, nil, false
			}
			keyID = a.keys[i].ID
		}
		if auth == hosts.AuthKey && keyID == "" {
			f.err.Set(locales.HostKeyRequired())
			return hosts.Host{}, hosts.Host{}, nil, false
		}
	}

	editing := f.editing.Peek()
	copyOf := f.copyOf.Peek()
	name := strings.TrimSpace(f.name.Peek())
	if name == "" {
		name = address
	}
	if requireUniqueName && a.nameTaken(name, editing) {
		f.err.Set(locales.HostNameTaken(name))
		return hosts.Host{}, hosts.Host{}, nil, false
	}
	group := strings.TrimSpace(f.group.Peek())
	if group == "" {
		group = defaultGroup
	}
	proxyID, legacyProxy, err := a.formProxy(f)
	if err != nil {
		f.err.Set(err.Error())
		return hosts.Host{}, hosts.Host{}, nil, false
	}
	var jumps []string
	if f.showJumps.Peek() && protoIdx == 0 {
		for i, j := range f.jumps.Peek() {
			if j == pickHost() || strings.TrimSpace(j) == "" {
				f.err.Set(locales.RouteJumpMissing(i + 1))
				return hosts.Host{}, hosts.Host{}, nil, false
			}
			jumps = append(jumps, j)
		}
	}

	dataBits, _ := strconv.Atoi(f.dataBitsText.Peek())
	if dataBits < 5 || dataBits > 8 {
		dataBits = 8
	}
	stopBits, _ := strconv.Atoi(f.stopBitsText.Peek())
	if stopBits != 2 {
		stopBits = 1
	}
	parity := parseParityOption(f.parityText.Peek())

	h := hosts.Host{
		Name: name, Address: address, Port: port, User: user, Auth: auth, IdentityID: identityID, KeyID: keyID,
		Group: group, Production: f.production.Peek(), ReadOnlyOnConnect: f.readOnlyOnConnect.Peek(), ForwardAgent: f.forwardAgent.Peek(),
		ProxyJump: strings.Join(jumps, ","), ProxyID: proxyID, Proxy: legacyProxy,
		Distro:        f.distro.Peek(),
		TerminalTheme: strings.TrimSpace(f.terminalTheme.Peek()),
		Protocol:      proto, BaudRate: baudRate,
		DataBits: dataBits, Parity: parity, StopBits: stopBits,
		Tags:        parseTags(f.tagsText.Peek()),
		LogonScript: strings.TrimRight(f.logonScript.Peek(), "\r\n "),
		AIPolicy:    aiPolicyFromIdx(f.aiPolicyIdx.Peek()),
		AINote:      strings.TrimSpace(f.aiNote.Peek()),
	}
	// 密码：新输入的覆盖；要求清除的清除；密码以外的登录方式也保留已有密码（自动模式会用到），
	// 只有“私钥”模式用不上密码，清掉。复制来的主机沿用来源的密码。
	var previous hosts.Host
	if editing != "" {
		previous, _ = a.hostByID(editing)
	} else if copyOf != "" {
		previous, _ = a.hostByID(copyOf)
	}
	pw := f.password.Peek()
	switch {
	case useIdentity || proto != hosts.ProtocolSSH || auth == hosts.AuthKey || f.clearPassword.Peek():
		h.Password = ""
	case pw != "":
		h.Password = pw
	default:
		h.Password = previous.Password
	}
	totpInput := f.totp.Peek()
	switch {
	case useIdentity || proto != hosts.ProtocolSSH || f.clearTOTP.Peek():
		h.TOTPSecret, h.TOTPDigits, h.TOTPPeriod, h.TOTPAlgorithm = "", 0, 0, ""
	case strings.TrimSpace(totpInput) != "":
		parsed, err := totp.Parse(totpInput)
		if err != nil {
			f.showSSHAdv.Set(true)
			f.err.Set(err.Error())
			return hosts.Host{}, hosts.Host{}, nil, false
		}
		h.TOTPSecret, h.TOTPDigits, h.TOTPPeriod, h.TOTPAlgorithm = parsed.Secret, parsed.Digits, parsed.Period, parsed.Algorithm
	default:
		h.TOTPSecret, h.TOTPDigits, h.TOTPPeriod, h.TOTPAlgorithm = previous.TOTPSecret, previous.TOTPDigits, previous.TOTPPeriod, previous.TOTPAlgorithm
	}
	if editing != "" {
		h.ID = editing
		h.SortOrder = previous.SortOrder
		h.Bookmarks = slices.Clone(previous.Bookmarks)
	} else {
		h.ID = vault.NewID()
	}
	all := slices.DeleteFunc(slices.Clone(a.hosts), func(x hosts.Host) bool { return x.ID == h.ID })
	// 保存或测试前就把链路完整解析一遍：写错的地址、互相引用成环，在这里说清楚，
	// 而不是等到正式打开终端时才失败。
	if _, err := hosts.ResolveRoute(h, append(all, h), a.localUser); err != nil {
		f.err.Set(locales.RouteJumpError(err.Error()))
		return hosts.Host{}, hosts.Host{}, nil, false
	}
	return h, previous, all, true
}

// saveForm 校验表单并保存主机。表单里填了密码而保险库还没有主密码时，先设置主密码。
func (a *app) saveForm() {
	f := &a.form
	f.err.Set("")
	h, previous, all, ok := a.buildHostFromForm(true)
	if !ok {
		return
	}
	editing := f.editing.Peek()
	changes := []vault.Change{hostChange(h)}
	if editing != "" && previous.Name != "" && previous.Name != h.Name {
		for i := range all {
			if updated, ok := hosts.RenameJump(all[i].ProxyJump, previous.Name, h.Name); ok {
				all[i].ProxyJump = updated
				changes = append(changes, hostChange(all[i]))
			}
		}
	}
	if (h.Password != "" || h.TOTPSecret != "") && a.vault.State() == vault.Unprotected {
		a.requireProtection(a.saveForm)
		return
	}
	if err := a.apply(changes...); err != nil {
		f.err.Set(err.Error())
		return
	}
	// 主机地址/端口/代理等配置修改后，清除旧的连通性缓存，避免沿用修改前的状态。
	delete(a.health, h.ID)
	a.healthSig(h.ID).Set(hostHealth{})
	a.healthRev.Update(func(n int) int { return n + 1 })
	if f.tempHostID != "" {
		for _, tab := range a.tabs {
			if tab.host.ID == f.tempHostID {
				tab.setHost(h)
			}
		}
		a.refreshTerminals()
	}
	title := locales.HostAdded(h.Name)
	if editing != "" {
		title = locales.HostSaved(h.Name)
	}
	a.closeHostForm()
	a.toast(ui.Toast{Title: title})
}

// testHostConnection 在后台用表单当前配置执行一次真实连接探测并在表单内展示结果。
func (a *app) testHostConnection() {
	f := &a.form
	if f.testCancel != nil {
		f.testCancel()
		f.testCancel = nil
	}
	f.err.Set("")
	f.testMsg.Set("")
	f.testOK.Set(false)
	h, _, _, ok := a.buildHostFromForm(false)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	f.testSeq++
	seq := f.testSeq
	f.testBusy.Set(true)
	f.testCancel = cancel
	start := time.Now()

	finish := func(ok bool, msg string) {
		if !a.post(func() {
			cancel()
			if !f.open.Peek() || f.testSeq != seq {
				return
			}
			f.testBusy.Set(false)
			f.testCancel = nil
			f.testOK.Set(ok)
			f.testMsg.Set(msg)
		}) {
			cancel()
		}
	}

	switch h.EffectiveProtocol() {
	case hosts.ProtocolSerial:
		stopBits := serial.StopBits1
		if h.EffectiveStopBits() == 2 {
			stopBits = serial.StopBits2
		}
		cfg := serial.Config{
			Name:     h.Address,
			BaudRate: h.EffectiveBaudRate(),
			DataBits: h.EffectiveDataBits(),
			Parity:   serial.Parity(h.EffectiveParity()),
			StopBits: stopBits,
		}
		go func() {
			port, err := serial.Open(cfg)
			if err != nil {
				finish(false, friendlySerialError(err, h.Address))
				return
			}
			_ = port.Close()
			finish(true, locales.HostTestSerialOK())
		}()
	case hosts.ProtocolTelnet:
		port := h.Port
		if port <= 0 {
			port = 23
		}
		addr := net.JoinHostPort(h.Address, strconv.Itoa(port))
		go func() {
			conn, err := telnet.DialContext(ctx, addr)
			if err != nil {
				if ctx.Err() != nil {
					finish(false, locales.HostTestTelnetTimeout())
					return
				}
				finish(false, friendlyTelnetError(err))
				return
			}
			_ = conn.Close()
			finish(true, locales.HostTestTelnetOK(formatLatency(time.Since(start))))
		}()
	default:
		cfg, route, _, _, err := a.prepareDialConfigForHost(ctx, h, nil, false)
		if err != nil {
			cancel()
			f.testBusy.Set(false)
			f.testCancel = nil
			f.testOK.Set(false)
			f.testMsg.Set(err.Error())
			return
		}
		go func() {
			client, err := sshconn.Dial(ctx, cfg)
			if err == nil {
				_ = client.Close()
				finish(true, locales.HostTestSSHOK(formatLatency(time.Since(start))))
				return
			}
			who := h
			var hopErr *sshconn.HopError
			if errors.As(err, &hopErr) && hopErr.Hop < len(route) {
				who = route[hopErr.Hop]
			}
			var changed *sshconn.HostKeyChangedError
			switch {
			case errors.As(err, &changed):
				finish(false, locales.AppHostKeyMismatch(who.Name, changed.Host))
			case errors.Is(err, sshconn.ErrHostKeyRejected):
				finish(false, locales.AppHostKeyNotTrusted(who.Name))
			case errors.Is(err, sshconn.ErrNoAuthMethod):
				finish(true, locales.HostTestSSHNoAuth(who.Name, formatLatency(time.Since(start))))
			case errors.Is(err, sshconn.ErrAuthFailed), errors.Is(err, sshconn.ErrBadPassphrase), errors.Is(err, sshconn.ErrKeyEncrypted):
				finish(false, locales.HostTestSSHAuthFailed(who.Name))
			case errors.Is(err, sshconn.ErrAgentUnavailable):
				finish(false, locales.HostTestAgentUnavailable(who.Name))
			default:
				finish(false, friendlySSHConnectError(who.Name, err))
			}
		}()
	}
}

// askDelete 请用户确认删除主机。
func (a *app) askDelete(h hosts.Host) { a.deleting.Set(&h) }

func dependentsFrom(hostList []hosts.Host, h hosts.Host) []string {
	var names []string
	for _, other := range hostList {
		if other.ID != h.ID && slices.Contains(hosts.SplitJumps(other.ProxyJump), h.Name) {
			names = append(names, other.Name)
		}
	}
	return names
}

// dependents 返回经 h 跳转的主机名称。
func (a *app) dependents(h hosts.Host) []string {
	return dependentsFrom(a.hosts, h)
}

func (a *app) renamingJumpCountFrom(hostList []hosts.Host, editing, nameInput, addressInput string) int {
	if editing == "" {
		return 0
	}
	idx := slices.IndexFunc(hostList, func(h hosts.Host) bool { return h.ID == editing })
	if idx < 0 || hostList[idx].Name == "" {
		return 0
	}
	previous := hostList[idx]
	next := strings.TrimSpace(nameInput)
	if next == "" {
		next = strings.TrimSpace(addressInput)
	}
	if next == "" || next == previous.Name {
		return 0
	}
	return len(dependentsFrom(hostList, previous))
}

// deleteHost 删除主机（连同保存的密码）。已打开的会话不受影响。
func (a *app) deleteHost(h hosts.Host) {
	if err := a.apply(vault.Change{ID: h.ID, Delete: true}); err != nil {
		a.notice.Set(err.Error())
		return
	}
	a.removeRecentHost(h.ID)
	a.toast(ui.Toast{Title: locales.HostDeleted(h.Name)})
}

// hostMenu 是主机的右键菜单，侧栏行尾的“更多”按钮打开同一个菜单。
func (a *app) hostMenu(h hosts.Host) func(m *ui.Menu) {
	c := ui.Current()
	return func(m *ui.Menu) {
		styleGlassMenu(m)
		m.Item(locales.Connect()).OnClick(func() { a.open(h) })
		m.Item(locales.ConnectNewTab()).OnClick(func() { a.connect(h, nil) })
		if h.EffectiveProtocol() == hosts.ProtocolSSH {
			m.Item(locales.HostMenuSplitRight()).OnClick(func() { a.openSplit(h, false) })
			m.Item(locales.HostMenuSplitDown()).OnClick(func() { a.openSplit(h, true) })
			m.Item(locales.HostMenuSFTPOnly()).OnClick(func() { a.openFilesForHost(h) })
		}
		m.Separator()
		m.Item(locales.Edit()).OnClick(func() { a.openEdit(h) })
		m.Item(locales.HostDuplicate()).OnClick(func() { a.openDuplicate(h) })
		if h.EffectiveProtocol() == hosts.ProtocolSSH {
			m.Item(locales.HostMenuCopySSH()).OnClick(func() {
				effAll := make([]hosts.Host, len(a.hosts))
				for i, x := range a.hosts {
					effAll[i] = a.effectiveHost(x)
				}
				cmd := sshCommandForHost(a.effectiveHost(h), effAll, a.localUser)
				c.WriteClipboard(cmd)
				a.toast(ui.Toast{ID: "copy", Title: locales.HostMenuCopiedSSH(), Description: cmd})
			})
		}
		if h.EffectiveProtocol() == hosts.ProtocolSSH && len(a.keys) > 0 {
			m.Submenu(locales.HostMenuDeployKey(), func(sub *ui.Menu) {
				for _, k := range a.keys {
					key := k
					sub.Item(key.Name).OnClick(func() { a.deployKeyToHost(h, key) })
				}
			})
		}
		m.Item(locales.HostMenuCheckConn()).OnClick(func() { a.probeOneHost(h) })
		groupHosts := a.allHostsInGroup(h.Group)
		idx := slices.IndexFunc(groupHosts, func(x hosts.Host) bool { return x.ID == h.ID })
		if len(groupHosts) > 1 {
			m.Separator()
			m.Item(locales.HostMoveUp()).Disabled(idx <= 0).OnClick(func() {
				if err := a.moveHostStep(h, -1); err != nil {
					a.notice.Set(locales.ViewReorderHostsFailed() + err.Error())
				}
			})
			m.Item(locales.HostMoveDown()).Disabled(idx < 0 || idx >= len(groupHosts)-1).OnClick(func() {
				if err := a.moveHostStep(h, 1); err != nil {
					a.notice.Set(locales.ViewReorderHostsFailed() + err.Error())
				}
			})
		}
		otherGroups := slices.DeleteFunc(slices.Clone(a.groups()), func(g string) bool { return g == h.Group })
		if len(otherGroups) > 0 {
			m.Submenu(locales.HostMoveToGroup(), func(sub *ui.Menu) {
				for _, groupName := range otherGroups {
					g := groupName
					sub.Item(g).OnClick(func() {
						if err := a.moveHostToGroup(h, g); err != nil {
							a.notice.Set(locales.ViewMoveGroupFailed() + err.Error())
						}
					})
				}
			})
		}
		// 服务器重装、换了密钥时用。没有信任记录时没什么可重置的。
		m.Item(locales.HostResetKey()).Disabled(!a.hasTrustRecord(h)).OnClick(func() {
			a.resetHostKey(h)
		})
		m.Separator()
		m.Item(locales.Delete()).Danger().OnClick(func() { a.askDelete(h) })
	}
}

func aiPolicyToIdx(p string) int {
	switch p {
	case hosts.AIPolicyReadOnly:
		return 1
	case hosts.AIPolicyDisabled:
		return 2
	case hosts.AIPolicyLocalOnly:
		return 3
	default:
		return 0
	}
}

func aiPolicyFromIdx(idx int) string {
	switch idx {
	case 1:
		return hosts.AIPolicyReadOnly
	case 2:
		return hosts.AIPolicyDisabled
	case 3:
		return hosts.AIPolicyLocalOnly
	default:
		return hosts.AIPolicyDefault
	}
}

func keySelectChoices(keyList []keys.Key) (values, labels []string) {
	values = []string{noKey()}
	labels = []string{noKey()}
	for _, k := range keyList {
		values = append(values, k.Name)
		labels = append(labels, fmt.Sprintf("%s (%s)", k.Name, k.Label()))
	}
	return values, labels
}

func identitySelectChoices(list []hosts.Identity) (values, labels []string) {
	values = []string{noIdentity()}
	labels = []string{noIdentity()}
	for _, ident := range list {
		values = append(values, ident.Name)
		labels = append(labels, fmt.Sprintf("%s (%s)", ident.Name, ident.User))
	}
	return values, labels
}

// parseHostAddressPaste 解析在主机地址栏输入/粘贴的 [ssh[://]]user@host[:port]。
// 仅当文本里显式包含端口时才返回非空的 portStr，避免覆盖用户已选协议的默认端口或现有端口。
func parseHostAddressPaste(raw string) (user, addr, portStr string, ok bool) {
	s := strings.TrimSpace(raw)
	for _, pfx := range []string{"ssh://", "ssh "} {
		if len(s) > len(pfx) && strings.EqualFold(s[:len(pfx)], pfx) {
			s = strings.TrimSpace(s[len(pfx):])
			break
		}
	}
	user, addr, port, ok := parseQuickConnect(s)
	if !ok {
		return "", "", "", false
	}
	at := strings.LastIndex(s, "@")
	if at >= 0 && addr != s[at+1:] {
		portStr = strconv.Itoa(port)
	}
	return user, addr, portStr, true
}
