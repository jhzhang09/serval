package main

import (
	"fmt"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"serval/design"
	"serval/locales"
)

type webdavFieldKeys struct {
	vendor, server, user, password, subDir string
}

type s3FieldKeys struct {
	vendor, region, bucket, accessID, secret, endpoint, subDir string
}

var guideLinkBtnStyle = style.Of(style.Background(style.Palette.Accent.Alpha(0.12)), style.Hover(style.Background(style.Palette.Accent.Alpha(0.20))))

func (a *app) syncGuideCard(keyPrefix, summary string, expanded *ui.Signal[bool], steps []string, links []syncGuideLink) {
	// 摘要与服务商链接始终可用，展开只影响操作步骤。
	ui.Column().Style(style.Gap(6)).Children(func() {
		ui.Text(summary).Style(design.TextSmallStyle, design.TextMutedStyle)
		if len(links) > 0 {
			ui.Row().Style(style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
				for i, item := range links {
					link := item
					ui.ButtonBase().Key(fmt.Sprintf("%sGuideLink:%d", keyPrefix, i)).
						Label(link.Label).
						Style(style.Height(22), style.Padding(0, 8), style.Gap(4), style.Radius(design.RadiusRow), style.Align(style.Center), design.Hover, guideLinkBtnStyle).
						Children(func() {
							ui.Icon(design.Icon("external-link")).Style(style.FontSize(12), style.TextColor(style.Palette.Accent))
							ui.Text(link.Label).Style(style.FontSize(design.TextSmall), style.FontWeight(500), style.TextColor(style.Palette.Accent), style.NoWrap(true))
						}).
						OnClick(func() {
							if a.openURL != nil {
								_ = a.openURL(link.URL)
							}
						})
				}
			})
		}
		if len(steps) > 0 && expanded != nil {
			configDisclosure(nil, keyPrefix+"GuideToggle", "info", locales.SyncGuideSteps(), expanded, func() {
				for _, step := range steps {
					ui.Text(step).Style(design.TextSmallStyle, design.TextMutedStyle)
				}
			})
		}
	})
}

func webdavGuideForVendor(vendor string) (placeholder, summary string, steps []string, links []syncGuideLink) {
	placeholder = "https://example.com/dav/"

	switch webdavVendorCanonical(vendor) {
	case syncVendorJianguoyunCanonical:
		placeholder = "https://dav.jianguoyun.com/dav/"
		summary = locales.SyncWebdavJgySummary()
		steps = []string{
			locales.SyncWebdavJgyStep1(),
			locales.SyncWebdavJgyStep2(),
		}
		links = []syncGuideLink{{Label: locales.SyncWebdavJgyLink(), URL: "https://www.jianguoyun.com/"}}
	case "Nextcloud":
		placeholder = "https://your-domain.com/remote.php/dav/files/username/"
		summary = locales.SyncWebdavNCSummary()
		steps = []string{
			locales.SyncWebdavNCStep1(),
			locales.SyncWebdavNCStep2(),
		}
	case syncVendorSynologyCanonical:
		placeholder = "https://nas-ip:5006/home/"
		summary = locales.SyncWebdavSynSummary()
		steps = []string{
			locales.SyncWebdavSynStep1(),
			locales.SyncWebdavSynStep2(),
		}
	}
	return
}

func (a *app) webdavConfigFields(keys webdavFieldKeys,
	vendor, server, user, password *ui.Signal[string], showPassword *ui.Signal[bool], subDir *ui.Signal[string], showGuide *ui.Signal[bool],
	passwordPlaceholder, subDirPlaceholder string, fillDefaultDir bool, onDirty func(),
) {
	touch := func() {
		if onDirty != nil {
			onDirty()
		}
	}
	ui.Field(locales.SyncVendorField(), func() {
		ui.Select(vendor, webdavVendors()).Key(keys.vendor).OnChange(func() {
			if webdavVendorCanonical(vendor.Peek()) == syncVendorJianguoyunCanonical && server.Peek() == "" {
				server.Set("https://dav.jianguoyun.com/dav/")
			}
			touch()
		})
	})

	ui.DynamicOn(vendor.Get, func(curVendor string) {
		_, summary, steps, links := webdavGuideForVendor(curVendor)
		if summary != "" {
			a.syncGuideCard(keys.vendor, summary, showGuide, steps, links)
		}
	})

	ui.Field(locales.SyncWebdavURLField(), func() {
		ui.TextInput(server).
			Keyboard(ui.KeyboardURL).
			InputMethod(false).
			Placeholder(func() string {
				ph, _, _, _ := webdavGuideForVendor(vendor.Get())
				return ph
			}).
			OnChange(touch).
			Key(keys.server)
	}).Description(locales.SyncWebdavURLDesc())

	ui.Field(locales.SyncWebdavUserField(), func() {
		ui.TextInput(user).Keyboard(ui.KeyboardASCII).InputMethod(false).Placeholder(locales.SyncWebdavUserPH()).OnChange(touch).Key(keys.user)
	})

	ui.Field(locales.SyncWebdavPwField(), func() {
		passwordInput(keys.password, locales.SyncWebdavPwField(), password, showPassword, func(el *ui.TextInputElement) {
			el.Placeholder(passwordPlaceholder).OnChange(touch)
		})
	}).Description(locales.SyncCredsDeviceOnly())

	dirDesc := locales.SyncWebdavDirDesc()
	if !fillDefaultDir {
		dirDesc = locales.SyncWebdavRestoreDirDesc()
	}
	ui.Field(locales.SyncRemoteRootField(), func() {
		ui.TextInput(subDir).Placeholder(subDirPlaceholder).OnChange(touch).Key(keys.subDir)
	}).Description(dirDesc)
}

func (a *app) s3ConfigFields(keys s3FieldKeys,
	vendor *ui.Signal[string], lastVendor, lastEndpoint *string,
	region, bucket, accessID, secret *ui.Signal[string], showSecret *ui.Signal[bool],
	endpoint, subDir *ui.Signal[string], showGuide *ui.Signal[bool], secretPlaceholder string, onDirty func(),
) {
	touch := func() {
		if onDirty != nil {
			onDirty()
		}
	}
	applyVendor := func(curVendor string) {
		meta := s3MetaFor(curVendor)
		curCanon := s3VendorCanonical(curVendor)
		if s3VendorCanonical(*lastVendor) != curCanon {
			prevMeta := s3MetaFor(*lastVendor)
			if region.Peek() == "" || region.Peek() == prevMeta.DefaultRegion {
				region.Set(meta.DefaultRegion)
			}
			*lastVendor = curCanon
		}
		if region.Peek() == "" && meta.DefaultRegion != "" {
			region.Set(meta.DefaultRegion)
		}
	}
	applyEndpoint := func(curEndpoint string) {
		curVendor := vendor.Peek()
		meta := s3MetaFor(curVendor)
		if curEndpoint != *lastEndpoint {
			prevInferred := inferS3Region(curVendor, *lastEndpoint)
			if inferred := inferS3Region(curVendor, curEndpoint); inferred != "" &&
				(region.Peek() == "" || region.Peek() == meta.DefaultRegion || region.Peek() == prevInferred) {
				region.Set(inferred)
			}
			*lastEndpoint = curEndpoint
		}
	}
	ui.Watch(vendor.Get, func(curVendor, _ string) {
		applyVendor(curVendor)
	})
	ui.Watch(endpoint.Get, func(curEndpoint, _ string) {
		applyEndpoint(curEndpoint)
	})

	ui.Field(locales.SyncVendorField(), func() {
		ui.Select(vendor, s3Vendors()).Key(keys.vendor).OnChange(func() {
			applyVendor(vendor.Peek())
			touch()
		})
	})

	ui.DynamicOn(vendor.Get, func(curVendor string) {
		meta := s3MetaFor(curVendor)
		a.syncGuideCard(keys.vendor, meta.Summary, showGuide, meta.Steps, meta.Links)
	})

	ui.Field(locales.S3EndpointField(), func() {
		ui.TextInput(endpoint).
			Keyboard(ui.KeyboardURL).
			InputMethod(false).
			Placeholder(func() string { return s3MetaFor(vendor.Get()).EndpointPlaceholder }).
			OnChange(func() {
				applyEndpoint(endpoint.Peek())
				touch()
			}).
			Key(keys.endpoint)
	}).Description(func() string { return s3MetaFor(vendor.Get()).EndpointHint })

	ui.Field(locales.S3RegionField(), func() {
		ui.TextInput(region).
			Keyboard(ui.KeyboardASCII).
			InputMethod(false).
			Placeholder(func() string { return s3MetaFor(vendor.Get()).RegionPlaceholder }).
			OnChange(touch).
			Key(keys.region)
	})

	ui.Field(locales.S3BucketField(), func() {
		ui.TextInput(bucket).
			Keyboard(ui.KeyboardASCII).
			InputMethod(false).
			Placeholder(func() string { return s3MetaFor(vendor.Get()).BucketPlaceholder }).
			OnChange(touch).
			Key(keys.bucket)
	})

	ui.Field("Access Key ID", func() {
		ui.TextInput(accessID).
			Keyboard(ui.KeyboardASCII).
			InputMethod(false).
			Placeholder(func() string { return s3MetaFor(vendor.Get()).AccessIDPlaceholder }).
			OnChange(touch).
			Key(keys.accessID)
	})

	ui.Field("Secret Access Key", func() {
		passwordInput(keys.secret, "Secret Access Key", secret, showSecret, func(el *ui.TextInputElement) {
			el.Placeholder(secretPlaceholder).OnChange(touch)
		})
	}).Description(func() string {
		if hint := s3MetaFor(vendor.Get()).SecretHint; hint != "" {
			return hint
		}
		return locales.S3SecretDeviceOnly()
	})

	ui.Field(locales.SyncRemoteRootField(), func() {
		ui.TextInput(subDir).Placeholder(locales.SetSubDirDefaultPlaceholder()).OnChange(touch).Key(keys.subDir)
	}).Description(locales.S3DirDesc())
}

func (a *app) openRestore() {
	a.settingsPanel.reset()
	a.restore.reset()
	a.restore.syncKind.Set("WebDAV")
	a.restore.syncVendor.Set(locales.SyncVendorCustom())
	a.restore.lastS3Vendor = "AWS S3"
	a.restore.s3Region.Set("us-east-1")
	a.restore.open.Set(true)
}

// restoreDialog 让空设备下载已有的保险库，再用原来的主密码解锁。
func (a *app) restoreDialog() {
	c := ui.Current()
	p := &a.restore
	size := c.Size()
	maxH := func() float32 {
		if h := size.Get().Height; h > 0 {
			return max(h-240, 220)
		}
		return 360
	}
	ui.Watch(p.open.Get, func(cur, prev bool) {
		if prev && !cur {
			if p.busy.Peek() {
				p.open.Set(true)
				return
			}
			p.reset()
		}
	})
	ui.Show(func() bool { return !a.setup.open.Get() }, func() {
		showSheetBase(p.open, []style.Attr{style.Width(520), style.Padding(22)}, func() {
			ui.Column().Style(style.Gap(12)).Children(func() {
				panelTitle("cloud", locales.SyncRestoreTitle())
				ui.Text(locales.SyncRestoreSubtitle()).
					Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
				ui.Field(locales.SetSyncKindField(), func() {
					ui.Select(p.syncKind, syncKindOptions()).Key("restoreKind").OnChange(func() {
						if isS3SyncKind(p.syncKind.Peek()) && p.syncSubDir.Peek() == "" && p.lastS3Vendor == "AWS S3" && p.s3Bucket.Peek() == "" && p.s3Endpoint.Peek() == "" {
							p.syncSubDir.Set("serval")
						}
					})
				})
				panelScroll().Key("restoreScroll").Style(style.MaxHeight(maxH)).Children(func() {
					ui.Column().Style(design.ConfigGroup).Children(func() {
						ui.DynamicOn(func() bool { return isS3SyncKind(p.syncKind.Get()) }, func(isS3 bool) {
							if isS3 {
								a.s3ConfigFields(s3FieldKeys{
									vendor:   "restoreS3Vendor",
									region:   "restoreS3Region",
									bucket:   "restoreS3Bucket",
									accessID: "restoreS3AccessID",
									secret:   "restoreS3Secret",
									endpoint: "restoreS3Endpoint",
									subDir:   "restoreS3SubDir",
								}, p.syncVendor, &p.lastS3Vendor, &p.lastS3Endpoint,
									p.s3Region, p.s3Bucket, p.user, p.password, p.showPassword, p.s3Endpoint, p.syncSubDir,
									p.showSyncGuide, locales.SyncRestoreSecretPH(), nil)
							} else {
								a.webdavConfigFields(webdavFieldKeys{
									vendor:   "restoreWebdavVendor",
									server:   "restoreURL",
									user:     "restoreUser",
									password: "restorePassword",
									subDir:   "restoreSubDir",
								}, p.syncVendor, p.url, p.user, p.password, p.showPassword, p.syncSubDir,
									p.showSyncGuide, locales.SyncRestorePwPH(), locales.SyncRestoreDirPH(), false, nil)
							}
						})
					})
				})
				ui.Show(func() bool { return p.err.Get() != "" }, func() {
					ui.Text(p.err).Key("restoreError").Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorDanger)).Selectable()
				})
				ui.Row().Style(style.Justify(style.End), style.Gap(8)).Children(func() {
					design.Button(locales.Cancel()).Key("restoreCancel").Disabled(p.busy).OnClick(func() {
						p.reset()
					})
					design.PrimaryButton(func() string {
						if p.busy.Get() {
							return locales.SyncRestoreBusy()
						}
						return locales.SyncRestoreSubmit()
					}).Key("restoreSubmit").Disabled(p.busy).OnClick(a.submitRestore)
				})
			})
		})
	})
}

// syncMergeDialog 在已有数据的设备开启同步前说明合并规则。默认按钮是取消。
func (a *app) syncMergeDialog() {
	p := &a.settingsPanel
	ui.DynamicOn(p.askSyncMerge.Get, func(asking bool) {
		if !asking {
			return
		}
		open := ui.NewSignal(true)
		handled := false
		dismiss := func() {
			if handled {
				return
			}
			handled = true
			p.askSyncMerge.Set(false)
		}
		ui.Watch(open.Get, func(cur, prev bool) {
			if prev && !cur {
				dismiss()
			}
		})
		ui.AlertDialog(open, locales.SyncMergeTitle(),
			locales.SyncMergeBody(),
			ui.AlertButton{Label: locales.SyncMergeConfirm(), OnClick: func() {
				if handled {
					return
				}
				handled = true
				p.askSyncMerge.Set(false)
				p.allowMerge = true
				a.saveSyncSettings()
			}},
			ui.AlertButton{Label: locales.Cancel(), OnClick: dismiss},
		)
	})
}

// syncOverwriteDialog 在远端是另一个保险库时询问是否覆盖。默认按钮是取消。
func (a *app) syncOverwriteDialog() {
	ui.DynamicOn(a.syncOverwriteAskSig.Get, func(asking bool) {
		if !asking {
			return
		}
		open := ui.NewSignal(true)
		handled := false
		dismiss := func() {
			if handled {
				return
			}
			handled = true
			a.syncOverwriteAsk = false
			a.emitSync()
		}
		ui.Watch(open.Get, func(cur, prev bool) {
			if prev && !cur {
				dismiss()
			}
		})
		ui.AlertDialog(open, locales.SyncOverwriteTitle(),
			locales.SyncOverwriteBody(),
			ui.AlertButton{Label: locales.SyncOverwriteConfirm(), Destructive: true, OnClick: func() {
				if handled {
					return
				}
				handled = true
				a.syncOverwriteAsk = false
				a.emitSync()
				a.overwriteRemote()
			}},
			ui.AlertButton{Label: locales.Cancel(), OnClick: dismiss},
		)
	})
}
