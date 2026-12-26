package main

import (
	"slices"
	"strings"

	"serval/core/hosts"
	"serval/core/keys"
	"serval/core/totp"
	"serval/core/vault"
	"serval/design"
	"serval/locales"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// identityPanel 是“身份”面板：集中管理可复用的用户名、私钥、密码与验证码。
// 多台主机可以引用同一条身份，改密码或换钥匙只需改一处。
type identityPanel struct {
	open *ui.Signal[bool]
	// editing 为真时显示编辑页；id 为空表示新建。
	editing *ui.Signal[bool]
	id      *ui.Signal[string]
	// fromForm 表示从主机表单里打开的“新建身份”：保存后回到表单并选中它。
	fromForm bool

	name          *ui.Signal[string]
	user          *ui.Signal[string]
	auth          *ui.Signal[int] // authModes 下标
	keyName       *ui.Signal[string]
	password      *ui.Signal[string]
	showPassword  *ui.Signal[bool]
	passwordSaved *ui.Signal[bool]
	clearPassword *ui.Signal[bool]
	totp          *ui.Signal[string]
	showTOTP      *ui.Signal[bool]
	totpSaved     *ui.Signal[bool]
	clearTOTP     *ui.Signal[bool]
	err           *ui.Signal[string]

	deleting *ui.Signal[*hosts.Identity]
}

func (p *identityPanel) init() {
	if p.open != nil {
		return
	}
	p.open = ui.NewSignal(false)
	p.editing = ui.NewSignal(false)
	p.id = ui.NewSignal("")
	p.name = ui.NewSignal("")
	p.user = ui.NewSignal("")
	p.auth = ui.NewSignal(0)
	p.keyName = ui.NewSignal(noKey())
	p.password = ui.NewSignal("")
	p.showPassword = ui.NewSignal(false)
	p.passwordSaved = ui.NewSignal(false)
	p.clearPassword = ui.NewSignal(false)
	p.totp = ui.NewSignal("")
	p.showTOTP = ui.NewSignal(false)
	p.totpSaved = ui.NewSignal(false)
	p.clearTOTP = ui.NewSignal(false)
	p.err = ui.NewSignal("")
	p.deleting = ui.NewSignalFunc[*hosts.Identity](nil, func(x, y *hosts.Identity) bool { return x == y })
}

func (p *identityPanel) resetFields() {
	p.init()
	p.editing.Set(false)
	p.id.Set("")
	p.fromForm = false
	p.name.Set("")
	p.user.Set("")
	p.auth.Set(0)
	p.keyName.Set(noKey())
	p.password.Set("")
	p.showPassword.Set(false)
	p.passwordSaved.Set(false)
	p.clearPassword.Set(false)
	p.totp.Set("")
	p.showTOTP.Set(false)
	p.totpSaved.Set(false)
	p.clearTOTP.Set(false)
	p.err.Set("")
}

func (p *identityPanel) reset() {
	p.resetFields()
	p.open.Set(false)
	p.deleting.Set(nil)
}

func (a *app) openIdentities() {
	a.identityPanel.reset()
	a.identityPanel.open.Set(true)
}

// openIdentityAdd 打开新建身份页。fromForm 为真时保存或返回后回到主机表单。
func (a *app) openIdentityAdd(fromForm bool) {
	a.identityPanel.reset()
	a.identityPanel.editing.Set(true)
	a.identityPanel.fromForm = fromForm
	a.identityPanel.open.Set(true)
}

// openIdentityEdit 打开编辑身份页。fromForm 为真时保存或返回后回到主机表单并同步选中名称。
func (a *app) openIdentityEdit(ident hosts.Identity, fromForm bool) {
	a.identityPanel.reset()
	a.identityPanel.fromForm = fromForm
	a.editIdentity(ident)
	a.identityPanel.open.Set(true)
}

func (a *app) editIdentity(ident hosts.Identity) {
	p := &a.identityPanel
	p.editing.Set(true)
	p.id.Set(ident.ID)
	p.err.Set("")
	p.name.Set(ident.Name)
	p.user.Set(ident.User)
	p.auth.Set(max(slices.Index(authModes, ident.Auth), 0))
	if k, ok := a.keyByID(ident.KeyID); ok {
		p.keyName.Set(k.Name)
	} else {
		p.keyName.Set(noKey())
	}
	p.password.Set("")
	p.showPassword.Set(false)
	p.passwordSaved.Set(ident.Password != "")
	p.clearPassword.Set(false)
	p.totp.Set("")
	p.showTOTP.Set(false)
	p.totpSaved.Set(ident.TOTPSecret != "")
	p.clearTOTP.Set(false)
}

func (a *app) identityUsers(id string) []hosts.Host {
	if id == "" {
		return nil
	}
	var out []hosts.Host
	for _, h := range a.hosts {
		if h.IdentityID == id {
			out = append(out, h)
		}
	}
	return out
}

func (a *app) identitiesUsingKey(keyID string) []hosts.Identity {
	if keyID == "" {
		return nil
	}
	var out []hosts.Identity
	for _, ident := range a.identities {
		if ident.KeyID == keyID {
			out = append(out, ident)
		}
	}
	return out
}

func (a *app) closeIdentityEdit() {
	if a.identityPanel.fromForm {
		a.identityPanel.reset()
		return
	}
	p := &a.identityPanel
	p.editing.Set(false)
	p.id.Set("")
	p.err.Set("")
	p.password.Set("")
	p.showPassword.Set(false)
	p.totp.Set("")
	p.showTOTP.Set(false)
}

// saveIdentity 校验并保存可复用身份。含密码或验证码而保险库尚未加密时，先设置主密码。
func (a *app) saveIdentity() {
	p := &a.identityPanel
	p.err.Set("")
	name := strings.TrimSpace(p.name.Peek())
	if name == "" {
		p.err.Set(locales.IdentityNameRequired())
		return
	}
	user := strings.TrimSpace(p.user.Peek())
	if user == "" {
		p.err.Set(locales.IdentityUserRequired())
		return
	}
	id := p.id.Peek()
	if slices.ContainsFunc(a.identities, func(x hosts.Identity) bool { return x.Name == name && x.ID != id }) {
		p.err.Set(locales.IdentityNameTaken(name))
		return
	}
	auth := authModes[p.auth.Peek()]
	keyName := p.keyName.Peek()
	keyID := ""
	if auth != hosts.AuthPassword && keyName != noKey() {
		i := slices.IndexFunc(a.keys, func(k keys.Key) bool { return k.Name == keyName })
		if i < 0 {
			p.err.Set(locales.HostKeyGone())
			return
		}
		keyID = a.keys[i].ID
	}
	if auth == hosts.AuthKey && keyID == "" {
		p.err.Set(locales.HostKeyRequired())
		return
	}

	ident := hosts.Identity{
		ID:    id,
		Name:  name,
		User:  user,
		Auth:  auth,
		KeyID: keyID,
	}
	previous, _ := a.identityByID(id)
	pw := p.password.Peek()
	switch {
	case auth == hosts.AuthKey || p.clearPassword.Peek():
		ident.Password = ""
	case pw != "":
		ident.Password = pw
	default:
		ident.Password = previous.Password
	}
	totpInput := p.totp.Peek()
	switch {
	case p.clearTOTP.Peek():
		ident.TOTPSecret, ident.TOTPDigits, ident.TOTPPeriod, ident.TOTPAlgorithm = "", 0, 0, ""
	case strings.TrimSpace(totpInput) != "":
		parsed, err := totp.Parse(totpInput)
		if err != nil {
			p.err.Set(err.Error())
			return
		}
		ident.TOTPSecret, ident.TOTPDigits, ident.TOTPPeriod, ident.TOTPAlgorithm = parsed.Secret, parsed.Digits, parsed.Period, parsed.Algorithm
	default:
		ident.TOTPSecret, ident.TOTPDigits, ident.TOTPPeriod, ident.TOTPAlgorithm = previous.TOTPSecret, previous.TOTPDigits, previous.TOTPPeriod, previous.TOTPAlgorithm
	}
	if ident.ID == "" {
		ident.ID = vault.NewID()
		p.id.Set(ident.ID)
	}
	if ident.HasSecrets() && a.vault.State() == vault.Unprotected {
		a.requireProtection(a.saveIdentity)
		return
	}
	if err := a.apply(identityChange(ident)); err != nil {
		p.err.Set(err.Error())
		return
	}
	a.toast(ui.Toast{Title: locales.IdentitySaved(name)})
	if p.fromForm {
		a.form.identityName.Set(name)
	}
	a.closeIdentityEdit()
}

// deleteIdentity 删除身份，并在同一次写入中解除所有关联主机的引用并保留非秘密用户名。
func (a *app) deleteIdentity(ident hosts.Identity) {
	changes := []vault.Change{{ID: ident.ID, Delete: true}}
	for _, h := range a.identityUsers(ident.ID) {
		h.IdentityID = ""
		if h.User == "" {
			h.User = ident.User
		}
		changes = append(changes, hostChange(h))
	}
	if err := a.apply(changes...); err != nil {
		a.identityPanel.err.Set(err.Error())
		return
	}
	a.toast(ui.Toast{Title: locales.IdentityDeleted(ident.Name)})
}

func (a *app) identitySummary(ident hosts.Identity) string {
	parts := []string{ident.User}
	switch ident.Auth {
	case hosts.AuthPassword:
		parts = append(parts, locales.Password())
	case hosts.AuthKey:
		if k, ok := a.keyByID(ident.KeyID); ok {
			parts = append(parts, k.Name)
		} else {
			parts = append(parts, locales.PrivateKey())
		}
	default:
		if k, ok := a.keyByID(ident.KeyID); ok {
			parts = append(parts, k.Name)
		} else {
			parts = append(parts, locales.IdentityAuthAuto())
		}
	}
	if ident.Password != "" {
		parts = append(parts, locales.IdentityHasPassword())
	}
	if ident.TOTPSecret != "" {
		parts = append(parts, locales.IdentityHasTOTP())
	}
	return strings.Join(parts, " · ")
}

func (a *app) identitiesDialog() {
	p := &a.identityPanel
	a.sheet(p.open, 480, 22, p.resetFields, func() {
		ui.Show(p.editing, a.identityEditPage, a.identityListPage)
	})
	a.identityDeleteDialog()
}

func (a *app) identityListPage() {
	p := &a.identityPanel
	listSheet(listSheetConfig{
		icon:       "user-round",
		title:      locales.Identity(),
		addKey:     "identitiesAdd",
		addLabel:   locales.AddIdentity(),
		onAdd:      func() { a.openIdentityAdd(false) },
		empty:      func() bool { return len(a.identitiesSig.Get()) == 0 },
		emptyTitle: locales.IdentityEmptyTitle(),
		emptyBody:  locales.IdentityEmptyBody(),
		scrollKey:  "identitiesListScroll",
		maxHCap:    340,
		renderRows: func() {
			ui.For(a.identitiesSig, func(ident hosts.Identity) string { return ident.ID }, func(ident hosts.Identity) {
				a.identityRow(ident)
			})
		},
		errText:    p.err,
		closeKey:   "identitiesClose",
		closeLabel: locales.Done(),
		onClose:    p.reset,
	})
}

func (a *app) identityRow(ident hosts.Identity) {
	menu := func(m *ui.Menu) {
		styleGlassMenu(m)
		m.Item(locales.Edit()).OnClick(func() { a.editIdentity(ident) })
		m.Separator()
		m.Item(locales.Delete()).Danger().OnClick(func() {
			del := ident
			a.identityPanel.deleting.Set(&del)
		})
	}
	ui.Row().Key("identityline:"+ident.ID).Style(
		s.Align(s.Center), s.Gap(6), s.Radius(design.RadiusRow),
		design.Hover, s.Hover(s.Background(design.ColorHover)),
	).Children(func() {
		ui.ButtonBase().Key("identity:"+ident.ID).Label(ident.Name).Tooltip(ident.Name+" · "+a.identitySummary(ident)).
			Style(s.Grow(1), s.MinWidth(0), s.Padding(8, 10), s.Gap(10), s.Justify(s.Start), s.Align(s.Center)).
			Children(func() {
				ui.Icon(design.Icon("user-round")).Style(s.FontSize(18), s.TextColor(s.Palette.TextMuted))
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text(ident.Name).Style(s.FontWeight(500), s.SingleLine(true), s.Ellipsis("…"))
					ui.Text(func() string {
						_ = a.hostsSig.Get()
						_ = a.keysSig.Get()
						sub := a.identitySummary(ident)
						if n := len(a.identityUsers(ident.ID)); n > 0 {
							sub = locales.IdentityHostsUsing(sub, n)
						}
						return sub
					}).Style(s.FontSize(design.TextSmall), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
				})
			}).OnClick(func() { a.editIdentity(ident) }).PopoverMenu(menu)
		ui.ButtonBase().Key("identityMore:"+ident.ID).Label(locales.MoreActions()).Tooltip(locales.MoreActions()).
			Style(s.Width(26), s.Height(26), s.Radius(6), s.NoShrink(true), design.Hover, s.Hover(s.Background(design.ColorHover))).
			Children(func() {
				ui.Icon(design.Icon("ellipsis")).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
			}).PopoverMenuButton(menu, menuButtonOptions())
	})
}

func (a *app) identityEditPage() {
	p := &a.identityPanel
	editingSaved := func() bool {
		id := p.id.Get()
		_ = a.identitiesSig.Get()
		if id == "" {
			return false
		}
		_, ok := a.identityByID(id)
		return ok
	}
	titleFn := func() string {
		if editingSaved() {
			return locales.IdentityEdit()
		}
		return locales.AddIdentity()
	}
	submitFn := func() string {
		if editingSaved() {
			return locales.Save()
		}
		return locales.Add()
	}
	ui.Column().Style(s.Gap(12)).Children(func() {
		panelTitle("user-round", titleFn)
		size := ui.Current().Size()
		panelScroll().Key("identityEditScroll").Style(s.MaxHeight(func() float32 { return max(size.Get().Height-180, 120) })).Children(func() {
			ui.Column().Style(design.ConfigGroup).Children(func() {
				ui.Field(locales.Name(), func() {
					ui.TextInput(p.name).Placeholder(locales.IdentityNamePlaceholder()).OnSubmit(a.saveIdentity).Key("identityName").AutoFocus()
				})
				ui.Field(locales.HostUsername(), func() {
					ui.TextInput(p.user).Keyboard(ui.KeyboardASCII).InputMethod(false).Placeholder("deploy").OnSubmit(a.saveIdentity).Key("identityUser")
				})
				ui.Field(locales.HostAuth(), func() {
					configChoice(p.auth, locales.HostAuthAuto(), locales.Password(), locales.PrivateKey()).Key("identityAuth")
				})
				ui.Show(func() bool { return p.auth.Get() != 1 }, func() {
					a.identityKeyField(p)
				})
				ui.Show(func() bool { return p.auth.Get() != 2 }, func() {
					secretClearField("identityPassword", "identityPasswordClear", locales.Password(), locales.Password(),
						locales.HostPasswordPrompt(), locales.IdentityClearPasswordPending(), locales.IdentityPasswordUnchanged(),
						locales.IdentityClearPassword(), locales.IdentityUndoClear(), "",
						p.password, p.showPassword, p.clearPassword, p.passwordSaved.Get, a.saveIdentity)
				})
				secretClearField("identityTOTP", "identityTOTPClear", locales.IdentityHasTOTP(), locales.IdentityHasTOTP(),
					"otpauth://...", locales.IdentityClearTOTPPending(), locales.IdentityPasswordUnchanged(),
					locales.Clear(), locales.IdentityUndoClearTOTP(), "",
					p.totp, p.showTOTP, p.clearTOTP, p.totpSaved.Get, a.saveIdentity)
			})
		})
		ui.Show(func() bool { return p.err.Get() != "" }, func() {
			ui.Text(p.err).Key("identityError").Style(s.TextColor(s.Palette.Danger))
		})
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			design.Button(locales.Back()).Key("identityBack").OnClick(a.closeIdentityEdit)
			design.PrimaryButton(submitFn).Key("identitySubmit").OnClick(a.saveIdentity)
		})
	})
}

func (a *app) identityKeyField(p *identityPanel) {
	ui.DynamicOn(func() bool { return len(a.keysSig.Get()) == 0 }, func(empty bool) {
		if empty {
			ui.Field(locales.PrivateKey(), func() {
				ui.Text(locales.HostNoPrivateKey()).Style(s.FontSize(design.TextSmall), s.TextColor(s.Palette.TextMuted))
			})
			return
		}
		initVals, initLabels := keySelectChoices(a.keysSig.Peek())
		selectedLabel := ui.NewSignal(initLabels[indexOr(initVals, p.keyName.Peek(), 0)])
		ui.Watch(func() string {
			vals, lbls := keySelectChoices(a.keysSig.Get())
			return lbls[indexOr(vals, p.keyName.Get(), 0)]
		}, func(cur, _ string) {
			selectedLabel.Set(cur)
		})
		optionsFn := func() []string {
			_, lbls := keySelectChoices(a.keysSig.Get())
			return lbls
		}
		ui.Field(locales.PrivateKey(), func() {
			ui.Select(selectedLabel, optionsFn).Key("identityKey").OnChange(func() {
				vals, lbls := keySelectChoices(a.keysSig.Peek())
				if idx := slices.Index(lbls, selectedLabel.Peek()); idx >= 0 {
					p.keyName.Set(vals[idx])
				}
			})
		})
	})
}

func (a *app) identityDeleteDialog() {
	confirmDeleteDialog(a.identityPanel.deleting,
		func(ident hosts.Identity) string { return locales.IdentityDeleteTitle(ident.Name) },
		func(ident hosts.Identity) string {
			msg := locales.IdentityDeleteBody()
			if used := a.identityUsers(ident.ID); len(used) > 0 {
				msg += locales.IdentityDeleteInUse(hostNames(used))
			}
			return msg
		},
		locales.Delete(), locales.Cancel(),
		a.deleteIdentity,
	)
}
