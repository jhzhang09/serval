package main

import (
	"errors"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"os"
	"path/filepath"
	"serval/core/hosts"
	"serval/core/keys"
	"serval/core/serial"
	"serval/core/vault"
	"serval/design"
	"serval/locales"
	"slices"
	"strings"
)

// deleteDialog 确认删除。和主机指纹确认一样用系统风格的警告框，默认按钮是“取消”。
func (a *app) deleteDialog() {
	confirmDeleteDialog(a.deleting,
		func(h hosts.Host) string { return locales.HostDeleteTitle(h.Name) },
		func(h hosts.Host) string {
			message := locales.HostDeleteBody()
			if names := a.dependents(h); len(names) > 0 {
				message += locales.HostDeleteJumps(strings.Join(names, locales.NameSeparator()))
			}
			return message
		},
		locales.Delete(), locales.Cancel(),
		func(h hosts.Host) { a.deleteHost(h) },
	)
}

var (
	chipIdleStyle     = style.Of(style.Background(design.ColorChip), style.Hover(style.Background(design.ColorHover)))
	chipSelectedStyle = style.Of(style.Background(style.Palette.Accent.Alpha(0.14)), style.Hover(style.Background(style.Palette.Accent.Alpha(0.18))))
)

func formChipButton(key, label, text string, selected func() bool, onClick func()) {
	fg := func() style.Color {
		if selected() {
			return style.Palette.Accent
		}
		return style.Palette.TextMuted
	}
	ui.ButtonBase().Key(key).Label(label).
		Style(
			style.Height(22), style.Padding(0, 8), style.Radius(design.RadiusChip), style.Align(style.Center),
			design.Hover,
			chipIdleStyle,
			style.When(selected, chipSelectedStyle),
		).
		Children(func() {
			ui.Text(text).Style(style.FontSize(design.TextSmall-1), style.FontWeight(500), style.TextColor(fg), style.SingleLine(true))
		}).
		OnClick(onClick)
}

// importKeyFromHostForm 在添加/编辑主机时直接从文件导入一把私钥并自动选中。
func (a *app) importKeyFromHostForm() {
	pick := a.chooseKeyFile
	if pick == nil {
		a.keyPanel.reset()
		a.keyPanel.page.Set(keyAdd)
		a.keyPanel.savePassphrase.Set(true)
		a.keyPanel.fromHostForm = true
		a.keyPanel.open.Set(true)
		return
	}
	go func() {
		filePath, err := pick()
		var data []byte
		var encrypted bool
		var parsed keys.Key
		var parseErr error
		if err == nil && filePath != "" {
			var info os.FileInfo
			info, err = os.Stat(filePath)
			if err == nil && info.Size() > maxKeyFile {
				err = errors.New(locales.KeyFileTooLarge(filepath.Base(filePath)))
			}
			if err == nil {
				data, err = os.ReadFile(filePath)
			}
			if err == nil {
				encrypted = keys.Encrypted(data)
				if !encrypted {
					parsed, parseErr = keys.Parse("", data, "")
				}
			}
		}
		a.post(func() {
			if !a.vaultOpen() || !a.form.open.Peek() {
				return
			}
			if err != nil {
				a.form.err.Set(err.Error())
				return
			}
			if filePath == "" {
				return
			}
			base := strings.TrimSuffix(filepath.Base(filePath), filepath.Ext(filePath))
			name := a.defaultKeyName(base)
			if encrypted {
				a.keyPanel.reset()
				a.keyPanel.page.Set(keyAdd)
				a.keyPanel.name.Set(name)
				a.keyPanel.pem.Set(string(data))
				a.keyPanel.savePassphrase.Set(true)
				a.keyPanel.fromHostForm = true
				a.keyPanel.open.Set(true)
				return
			}
			if parseErr != nil {
				a.keyPanel.reset()
				a.keyPanel.page.Set(keyAdd)
				a.keyPanel.name.Set(name)
				a.keyPanel.pem.Set(string(data))
				a.keyPanel.savePassphrase.Set(true)
				a.keyPanel.fromHostForm = true
				a.keyPanel.err.Set(parseErr.Error())
				a.keyPanel.open.Set(true)
				return
			}
			k := parsed
			k.Name = name
			k.ID = vault.NewID()
			a.requireProtection(func() {
				if err := a.apply(keyChange(k)); err != nil {
					a.form.err.Set(err.Error())
					return
				}
				a.form.keyName.Set(k.Name)
				if a.form.auth.Peek() == 1 {
					a.form.auth.Set(0)
				}
				a.form.err.Set("")
				a.toast(ui.Toast{Title: locales.KeyAdded(k.Name)})
			})
		})
	}()
}

// hostDialog 是添加、编辑、复制主机的表单面板。设置主密码的面板或密钥/代理子面板打开时让位，表单内容保留。
func (a *app) hostDialog() {
	f := &a.form
	f.init()
	ui.Watch(f.open.Get, func(cur, prev bool) {
		if prev && !cur {
			a.closeHostForm()
		}
	})
	ui.Show(func() bool {
		return !a.setup.open.Get() && !a.proxyPanel.open.Get() && !a.identityPanel.open.Get() && !a.keyPanel.open.Get() &&
			!a.auth.open.Get() && a.promptsHead.Get() == nil && a.challengesHead.Get() == nil &&
			(a.sshAgentAsksHead == nil || a.sshAgentAsksHead.Get() == nil)
	}, func() {
		showSheetBase(f.open, []style.Attr{style.Width(508), style.Padding(22)}, func() {
			a.hostDialogBody(f)
		})
	})
}

func (a *app) hostDialogBody(f *hostForm) {
	c := ui.Current()
	winSize := c.Size()
	title := func() string {
		if f.editing.Get() != "" {
			return locales.HostEdit()
		}
		if f.copyOf.Get() != "" {
			return locales.HostDuplicateTitle()
		}
		return locales.AddHost()
	}
	submit := func() string {
		if f.editing.Get() != "" {
			return locales.Save()
		}
		return locales.Add()
	}
	half := func(fn func()) { ui.Column().Style(style.Grow(1), style.Basis(0), style.MinWidth(0)).Children(fn) }

	ui.Column().Style(style.Gap(12)).Children(func() {
		panelTitle("server", title)
		panelScroll().Key("hostFormScroll").Style(style.MaxHeight(func() float32 {
			return max(winSize.Get().Height-180, 120)
		})).Children(func() {
			ui.Column().Style(design.ConfigGroup).Children(func() {
				ui.Field(locales.HostProtocol(), func() {
					configChoice(f.protoIdx, "SSH", "Telnet", locales.ProtoSerial()).OnChange(func() {
						f.err.Set("")
						f.testMsg.Set("")
					}).Key("addProtocol")
				})

				ui.Show(func() bool { return f.protoIdx.Get() == 1 }, func() {
					ui.Text(locales.ProtoTelnetWarning()).
						Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorDanger))
				})

				ui.Show(func() bool { return f.protoIdx.Get() == 2 }, func() {
					portOptsFn := func() []string {
						return append([]string{serialManualInput()}, f.serialPorts.Get()...)
					}
					ui.Row().Style(style.Gap(8), style.Align(style.End)).Children(func() {
						ui.Column().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
							ui.Field(locales.HostAvailablePorts(), func() {
								ui.Select(f.serialPortPick, portOptsFn).Key("addSerialPortPick").OnChange(func() {
									if pick := f.serialPortPick.Peek(); pick != serialManualInput() {
										f.address.Set(pick)
									}
								})
							})
						})
						design.Button(locales.HostRefreshPorts()).Key("refreshSerialPorts").OnClick(func() {
							ports := serial.ListPorts()
							f.serialPorts.Set(ports)
							if !slices.Contains(ports, f.serialPortPick.Peek()) {
								f.serialPortPick.Set(serialManualInput())
							}
						})
					})
					ui.Row().Style(style.Gap(10)).Children(func() {
						ui.Column().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
							ui.Field(locales.HostDevicePath(), func() {
								ui.TextInput(f.address).Keyboard(ui.KeyboardASCII).InputMethod(false).Placeholder(locales.HostDevicePathPlaceholder()).OnSubmit(a.saveForm).OnChange(func() {
									f.err.Set("")
									f.testMsg.Set("")
								}).Key("addAddress").AutoFocus()
							})
						})
						ui.Column().Style(style.Width(104)).Children(func() {
							ui.Field(locales.HostBaudRate(), func() {
								ui.Select(f.baudRateText, serialBaudRates).Key("addBaudRate").Style(style.MinWidth(0))
							})
						})
					})
					configDisclosure(nil, "toggleSerialAdv", "settings", locales.HostSerialAdv(), f.showSerialAdv, func() {
						ui.Row().Style(style.Gap(8)).Children(func() {
							ui.Column().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
								ui.Field(locales.HostDataBits(), func() {
									ui.Select(f.dataBitsText, serialDataBits).Key("addDataBits").Style(style.MinWidth(0))
								})
							})
							ui.Column().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
								ui.Field(locales.HostParity(), func() {
									ui.Select(f.parityText, serialParities).Key("addParity").Style(style.MinWidth(0))
								})
							})
							ui.Column().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
								ui.Field(locales.HostStopBits(), func() {
									ui.Select(f.stopBitsText, serialStopBits).Key("addStopBits").Style(style.MinWidth(0))
								})
							})
						})
					})
				}, func() {
					// 网络协议 (SSH 或 Telnet)
					ui.Row().Style(style.Gap(10)).Children(func() {
						ui.Column().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
							ui.Field(locales.Address(), func() {
								ui.TextInput(f.address).Keyboard(ui.KeyboardASCII).InputMethod(false).Placeholder(locales.HostAddrPlaceholder()).OnSubmit(a.saveForm).OnChange(func() {
									f.err.Set("")
									f.testMsg.Set("")
									if user, addr, portStr, ok := parseHostAddressPaste(f.address.Peek()); ok {
										f.address.Set(addr)
										f.user.Set(user)
										if portStr != "" {
											f.port.Set(portStr)
										}
									}
								}).Key("addAddress").AutoFocus()
							})
						})
						ui.Column().Style(style.Width(76)).Children(func() {
							ui.Field(locales.Port(), func() {
								ui.TextInput(f.port).Keyboard(ui.KeyboardNumber).InputMethod(false).Placeholder(func() string {
									if f.protoIdx.Get() == 1 {
										return "23"
									}
									return "22"
								}).OnSubmit(a.saveForm).OnChange(func() {
									f.err.Set("")
									f.testMsg.Set("")
								}).Key("addPort")
							})
						})
					})
					usingIdentity := func() bool {
						return f.protoIdx.Get() == 0 && f.identityName.Get() != "" && f.identityName.Get() != noIdentity()
					}
					ui.Show(func() bool { return !usingIdentity() }, func() {
						ui.Field(locales.HostUsername(), func() {
							ui.TextInput(f.user).Keyboard(ui.KeyboardASCII).InputMethod(false).Placeholder(func() string {
								if f.protoIdx.Get() == 1 {
									return locales.HostOptional()
								}
								return "deploy"
							}).OnSubmit(a.saveForm).Key("addUser")
						})
					})
				})

				ui.Row().Style(style.Gap(10)).Children(func() {
					half(func() {
						ui.Field(locales.Name(), func() {
							ui.TextInput(f.name).Placeholder(locales.HostNamePlaceholder()).OnSubmit(a.saveForm).Key("addName")
						}).Description(func() string {
							if n := a.renamingJumpCountFrom(a.hostsSig.Get(), f.editing.Get(), f.name.Get(), f.address.Get()); n > 0 {
								return locales.HostRenameJumps(n)
							}
							return ""
						})
					})
					half(func() {
						ui.Field(locales.HostGroup(), func() {
							ui.TextInput(f.group).Placeholder(defaultGroup).OnSubmit(a.saveForm).Key("addGroup")
						})
					})
				})
				nonEmptyGroups := func() []string {
					var out []string
					for _, g := range a.groupsMemo.Get() {
						if g != "" {
							out = append(out, g)
						}
					}
					return out
				}
				ui.Show(func() bool { return len(nonEmptyGroups()) > 0 }, func() {
					ui.Row().Style(style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
						ui.Text(locales.HostExistingGroups()).Style(style.FontSize(design.TextSmall-1), style.TextColor(design.ColorTextFaint))
						ui.For(nonEmptyGroups, func(g string) string { return g }, func(groupName string) {
							formChipButton("formGroupChip:"+groupName, locales.HostPickGroupLabel(groupName), groupName,
								func() bool { return strings.TrimSpace(f.group.Get()) == groupName },
								func() { f.group.Set(groupName) },
							)
						})
					})
				})
				ui.Field(locales.HostTags(), func() {
					ui.TextInput(f.tagsText).Placeholder(locales.HostTagsPlaceholder()).OnSubmit(a.saveForm).Key("addTags")
				}).Description(locales.HostTagsHint())
				ui.Show(func() bool { return len(a.allTagsMemo.Get()) > 0 }, func() {
					ui.Row().Style(style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
						ui.For(a.allTagsMemo.Get, func(tag string) string { return tag }, func(tagName string) {
							formChipButton("formTagChip:"+tagName, locales.HostTagLabel(tagName), "#"+tagName,
								func() bool { return slices.Contains(parseTags(f.tagsText.Get()), tagName) },
								func() {
									next := parseTags(f.tagsText.Peek())
									if idx := slices.Index(next, tagName); idx >= 0 {
										next = slices.Delete(next, idx, idx+1)
									} else {
										next = append(next, tagName)
									}
									f.tagsText.Set(formatTags(next))
								},
							)
						})
					})
				})

				usingIdentity := func() bool {
					return f.protoIdx.Get() == 0 && f.identityName.Get() != "" && f.identityName.Get() != noIdentity()
				}
				ui.Show(func() bool { return f.protoIdx.Get() == 0 }, func() {
					a.identityField(f)
					ui.Show(func() bool { return !usingIdentity() }, func() {
						descriptions := []string{
							locales.HostAuthAutoHint(),
							locales.HostAuthPasswordHint(),
							locales.HostAuthKeyHint(),
						}
						ui.Field(locales.HostAuth(), func() {
							configChoice(f.auth, locales.HostAuthAuto(), locales.Password(), locales.PrivateKey()).Key("addAuth")
						}).Description(func() string {
							if idx := f.auth.Get(); idx >= 0 && idx < len(descriptions) {
								return descriptions[idx]
							}
							return ""
						})
						ui.Show(func() bool { return f.auth.Get() != 1 }, func() {
							a.keyField(f)
						})
						ui.Show(func() bool { return f.auth.Get() != 2 }, func() {
							a.passwordField(f)
						})
					})
					a.routeFields(f)
					ui.Column().Style(style.Gap(2)).Children(func() {
						ui.Checkbox(f.production, locales.HostProduction()).Key("addProduction")
						ui.Text(locales.HostProductionHint()).
							Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
						ui.Checkbox(f.readOnlyOnConnect, locales.HostReadOnlyOnConnect()).Key("addReadOnlyOnConnect")
					})
				})

				configDisclosure(nil, "addSSHAdvToggle", "settings", locales.HostAdvSettings(), f.showSSHAdv, func() {
					a.distroField(f)
					a.terminalThemeField(f)
					ui.Show(func() bool { return f.protoIdx.Get() == 0 }, func() {
						ui.Show(func() bool { return !usingIdentity() }, func() {
							a.totpField(f)
						})
						ui.Checkbox(f.forwardAgent, locales.HostForwardAgent()).Key("addForwardAgent")
						ui.Show(f.forwardAgent, func() {
							ui.Text(locales.HostForwardAgentWarn()).
								Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorDanger))
						})
						ui.Field(locales.HostLogonScript(), func() {
							ui.TextArea(f.logonScript).
								Placeholder(locales.HostLogonScriptPlaceholder()).
								Key("addLogonScript").
								Style(style.Height(68), style.Font(design.FontTerminal), style.FontSize(design.TextSmall))
						}).Description(locales.HostLogonScriptHint())
					})
					ui.Field(locales.HostAIPolicy(), func() {
						policyOpts := []string{locales.HostAIPolicyDefault(), locales.HostAIPolicyReadOnly(), locales.HostAIPolicyDisabled(), locales.HostAIPolicyLocalOnly()}
						initIdx := f.aiPolicyIdx.Peek()
						if initIdx < 0 || initIdx >= len(policyOpts) {
							initIdx = 0
						}
						curPolicy := ui.NewSignal(policyOpts[initIdx])
						ui.Watch(f.aiPolicyIdx.Get, func(idx, _ int) {
							if idx >= 0 && idx < len(policyOpts) {
								curPolicy.Set(policyOpts[idx])
							}
						})
						ui.Select(curPolicy, policyOpts).Key("addAIPolicy").OnChange(func() {
							if i := slices.Index(policyOpts, curPolicy.Peek()); i >= 0 {
								f.aiPolicyIdx.Set(i)
							}
						})
					})
					ui.Field(locales.HostAINote(), func() {
						ui.TextArea(f.aiNote).
							Placeholder(locales.HostAINotePlaceholder()).
							Key("addAINote").
							Style(style.Height(56), style.FontSize(design.TextSmall))
					})
				})
			})
		})
		ui.Show(func() bool { return f.err.Get() != "" }, func() {
			ui.Text(f.err).Key("addError").Style(style.TextColor(style.Palette.Danger))
		})
		ui.Show(func() bool { return f.testMsg.Get() != "" }, func() {
			ui.Text(f.testMsg).Key("addTestResult").Style(
				style.FontSize(design.TextSmall),
				style.TextColor(func() style.Color {
					if f.testOK.Get() {
						return design.ColorLive
					}
					return style.Palette.Danger
				}),
			)
		})
		ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
			testLabel := func() string {
				if f.testBusy.Get() {
					return locales.HostTestingConn()
				}
				return locales.HostTestConn()
			}
			loadingButton("addTestConn", testLabel, false, f.testBusy, a.testHostConnection)
			ui.Spacer()
			design.Button(locales.Cancel()).Key("addCancel").OnClick(a.closeHostForm)
			design.PrimaryButton(submit).Key("addSubmit").OnClick(a.saveForm)
		})
	})
}

// identityField 是从身份库里选复用身份的下拉框，同时支持新建或编辑当前所选身份。
func (a *app) identityField(f *hostForm) {
	ui.Column().Style(style.Gap(8)).Children(func() {
		ui.DynamicOn(func() bool { return len(a.identitiesSig.Get()) == 0 }, func(empty bool) {
			if empty {
				ui.Field(locales.IdentityReuseLabel(), func() {
					ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
						ui.Text(locales.IdentityEmptyTitle()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.Grow(1))
						design.Button(locales.IdentityNew()).Key("addHostNewIdentity").OnClick(func() { a.openIdentityAdd(true) })
					})
				})
				return
			}
			initVals, initLabels := identitySelectChoices(a.identitiesSig.Peek())
			selectedLabel := ui.NewSignal(initLabels[indexOr(initVals, f.identityName.Peek(), 0)])
			ui.Watch(func() string {
				vals, lbls := identitySelectChoices(a.identitiesSig.Get())
				return lbls[indexOr(vals, f.identityName.Get(), 0)]
			}, func(cur, _ string) {
				selectedLabel.Set(cur)
			})
			optionsFn := func() []string {
				_, lbls := identitySelectChoices(a.identitiesSig.Get())
				return lbls
			}
			ui.Field(locales.IdentityReuseLabel(), func() {
				ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
					ui.Column().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
						ui.Select(selectedLabel, optionsFn).Key("addIdentity").OnChange(func() {
							vals, lbls := identitySelectChoices(a.identitiesSig.Peek())
							if idx := slices.Index(lbls, selectedLabel.Peek()); idx >= 0 {
								f.identityName.Set(vals[idx])
								f.err.Set("")
							}
						})
					})
					design.Button(locales.IdentityNew()).Key("addHostNewIdentity").OnClick(func() { a.openIdentityAdd(true) })
				})
			}).Description(locales.IdentityReuseHint())
		})

		selectedIdentity := func() (hosts.Identity, bool) {
			name := f.identityName.Get()
			if name == "" || name == noIdentity() {
				return hosts.Identity{}, false
			}
			for _, ident := range a.identitiesSig.Get() {
				if ident.Name == name {
					return ident, true
				}
			}
			return hosts.Identity{}, false
		}
		ui.Show(func() bool { _, ok := selectedIdentity(); return ok }, func() {
			ui.Row().Key("addIdentitySummary").Style(
				style.Gap(10), style.Padding(10, 12), style.Radius(design.RadiusRow),
				style.Background(design.ColorChip), style.Align(style.Center),
			).Children(func() {
				ui.Icon(design.Icon("user-round")).Style(style.FontSize(16), style.TextColor(style.Palette.TextMuted))
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
					ui.Text(func() string {
						if ident, ok := selectedIdentity(); ok {
							return ident.Name
						}
						return ""
					}).Style(style.FontWeight(500), style.SingleLine(true), style.Ellipsis("…"))
					ui.Text(func() string {
						_ = a.keysSig.Get()
						if ident, ok := selectedIdentity(); ok {
							return a.identitySummary(ident)
						}
						return ""
					}).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"))
				})
				design.Button(locales.Edit()).Key("addHostEditIdentity").OnClick(func() {
					if ident, ok := selectedIdentity(); ok {
						a.openIdentityEdit(ident, true)
					}
				})
			})
		})
	})
}

// keyField 是从密钥库里选私钥的下拉框，同时支持直接从文件导入私钥。
func (a *app) keyField(f *hostForm) {
	ui.DynamicOn(func() bool { return len(a.keysSig.Get()) == 0 }, func(empty bool) {
		if empty {
			ui.Field(locales.PrivateKey(), func() {
				ui.Column().Style(style.Gap(6)).Children(func() {
					ui.Text(locales.HostNoPrivateKey()).
						Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
					ui.Row().Children(func() {
						design.Button(locales.HostImportKeyFromFile()).Key("addHostImportKey").OnClick(a.importKeyFromHostForm)
					})
				})
			})
			return
		}
		initVals, initLabels := keySelectChoices(a.keysSig.Peek())
		selectedLabel := ui.NewSignal(initLabels[indexOr(initVals, f.keyName.Peek(), 0)])
		ui.Watch(func() string {
			vals, lbls := keySelectChoices(a.keysSig.Get())
			return lbls[indexOr(vals, f.keyName.Get(), 0)]
		}, func(cur, _ string) {
			selectedLabel.Set(cur)
		})
		optionsFn := func() []string {
			_, lbls := keySelectChoices(a.keysSig.Get())
			return lbls
		}
		ui.Field(locales.PrivateKey(), func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
					ui.Select(selectedLabel, optionsFn).Key("addKey").OnChange(func() {
						vals, lbls := keySelectChoices(a.keysSig.Peek())
						if idx := slices.Index(lbls, selectedLabel.Peek()); idx >= 0 {
							f.keyName.Set(vals[idx])
						}
					})
				})
				design.Button(locales.HostImportBtn()).Key("addHostImportKey").OnClick(a.importKeyFromHostForm)
			})
		})
	})
}

// totpField 是验证码密钥。输入用密码框遮住（可点眼睛临时查看），保存后不再回显，和登录密码一样。
func (a *app) totpField(f *hostForm) {
	secretClearField("addTOTP", "addTOTPClear", locales.HostTOTP(), locales.HostTOTP(),
		locales.HostTOTPPlaceholder(), locales.IdentityClearTOTPPending(), locales.HostPasswordUnchanged(),
		locales.HostTOTPClear(), locales.HostTOTPUndoClear(), locales.HostTOTPHint(),
		f.totp, f.showTOTP, f.clearTOTP, f.totpSaved.Get, a.saveForm)
}

// passwordField 是密码输入框。已保存密码时，留空表示保持不变，并可以清除。
func (a *app) passwordField(f *hostForm) {
	secretClearField("addPassword", "addPasswordClear", locales.Password(), locales.Password(),
		locales.HostPasswordPrompt(), locales.HostClearPasswordPending(), locales.HostPasswordUnchanged(),
		locales.Clear(), locales.HostUndoClear(), "",
		f.password, f.showPassword, f.clearPassword, f.passwordSaved.Get, a.saveForm)
}

// distroField 是操作系统或发行版下拉选择框。
func (a *app) distroField(f *hostForm) {
	options := hosts.SupportedDistros()
	labels := make([]string, len(options))
	distroLabel := func(key string) string {
		for _, opt := range options {
			if opt.Key == key {
				return opt.Label
			}
		}
		return options[0].Label
	}
	for i, opt := range options {
		labels[i] = opt.Label
	}
	selectedLabel := ui.NewSignal(distroLabel(f.distro.Peek()))
	ui.Watch(f.distro.Get, func(cur, _ string) {
		selectedLabel.Set(distroLabel(cur))
	})
	ui.Field(locales.HostDistroLabel(), func() {
		ui.Select(selectedLabel, labels).Key("addDistro").OnChange(func() {
			lbl := selectedLabel.Peek()
			for _, opt := range options {
				if opt.Label == lbl {
					f.distro.Set(opt.Key)
					break
				}
			}
		})
	}).Description(locales.HostDistroHint())
}

// terminalThemeField 是单主机手动覆盖终端配色的下拉框，空值跟随全局主题。
func (a *app) terminalThemeField(f *hostForm) {
	vals, labels := hostTerminalThemeChoices(f.terminalTheme.Peek())
	selectedLabel := ui.NewSignal(labels[indexOr(vals, f.terminalTheme.Peek(), 0)])
	ui.Watch(f.terminalTheme.Get, func(cur, _ string) {
		vs, ls := hostTerminalThemeChoices(cur)
		selectedLabel.Set(ls[indexOr(vs, cur, 0)])
	})
	optionsFn := func() []string {
		_, ls := hostTerminalThemeChoices(f.terminalTheme.Get())
		return ls
	}
	ui.Field(locales.HostTerminalThemeLabel(), func() {
		ui.Select(selectedLabel, optionsFn).Key("addTerminalTheme").OnChange(func() {
			vs, ls := hostTerminalThemeChoices(f.terminalTheme.Peek())
			if idx := slices.Index(ls, selectedLabel.Peek()); idx >= 0 {
				f.terminalTheme.Set(vs[idx])
			}
		})
	}).Description(locales.HostTerminalThemeHint())
}
