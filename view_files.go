package main

import (
	"fmt"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"serval/core/sshconn"
	"serval/design"
	"serval/locales"
	"slices"
)

func (a *app) filesDrawer(t *tab, widthFn, maxWFn func() float32) {
	ui.Watch(func() string {
		p := t.focusSig.Get()
		if p == nil {
			return ""
		}
		_, dir := panePromptDisplay(t, p)
		return dir
	}, func(_, _ string) {
		a.ensureFiles(t)
		a.ensureLocalList()
		a.followCwd(t)
	})
	clampedMaxW := func() float32 {
		return max(300, maxWFn())
	}

	// 终端与文件抽屉之间的拖动分隔条：负外边距贴在两张卡片之间的空隙里，不改变卡片间距；
	// 拖动改变抽屉宽度，双击或 Enter/Space 恢复默认宽度。
	verticalResizeHandle(resizeHandleConfig{
		key:          "drawerResize",
		label:        locales.ViewResizeFilesDrawer(),
		width:        8,
		margin:       style.Margin(design.Gap/2, -4),
		justify:      style.Center,
		lineWidth:    1,
		lineMarginV:  8,
		defaultWidth: 560,
		minWidth:     300,
		maxWidth:     clampedMaxW,
		step:         20,
		invertDrag:   true,
		getWidth:     widthFn,
		setWidth:     func(w float32) { a.filesWidth.Set(w) },
		onCommit: func() {
			if a.devicePath != "" {
				next := a.local
				next.FilesWidth = a.filesWidth.Peek()
				_ = a.saveLocal(next)
			}
		},
	})

	// 两栏并排，支持拖动调整抽屉总宽和内部左右栏比例；不做宽度动画，避免终端连续收到几十次 SIGWINCH。
	// 抽屉的宽度一步到位，终端只改一次尺寸；内容从右侧滑入。
	// 之前用 Collapse 让宽度从 0 长大，会让终端逐帧改尺寸，已改掉。
	raised(ui.Column().Key("drawer").Style(style.Width(widthFn), style.NoShrink(true), style.Margin(design.Gap/2), style.Overflow(style.Clip), design.SlideIn(18)), design.RadiusCard).Children(func() {
		ui.Row().Key("filesHeader").Style(design.PanelHeader, style.Height(28), style.NoShrink(true), style.Padding(0, 6, 0, 10), style.Gap(6), style.Align(style.Center), style.BorderColor(design.ColorHairline), style.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Icon(design.Icon("folder")).Style(style.FontSize(13), style.TextColor(style.Palette.Accent))
			ui.Text(locales.ViewFileManager()).Style(style.FontSize(design.TextSmall), style.FontWeight(600), style.SingleLine(true))
			ui.Show(func() bool { return t.hostSig.Get().Target() != "" }, func() {
				ui.Box().Style(style.Padding(1, 6), style.Radius(design.RadiusChip), style.Background(design.ColorChip), style.Shrink(1), style.MinWidth(0)).Children(func() {
					ui.Text(func() string { return t.hostSig.Get().Target() }).
						Style(style.FontSize(design.TextSmall-1), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…")).
						TooltipTruncated()
				})
			})
			ui.Spacer()
			ui.ButtonBase().Key("filesCompare").
				Label(locales.CompareDirTitle()).Tooltip(locales.CompareDirTitle()).
				Style(
					style.Width(24), style.Height(24), style.Align(style.Center), style.Justify(style.Center),
					style.Radius(design.RadiusRow-2), style.NoShrink(true), design.Hover, hoverBgAttr,
					style.When(func() bool { return t.compareMode != nil && t.compareMode.Get() }, accentSoftAttr),
				).
				OnClick(func() { a.toggleDirCompare(t) }).
				Children(func() {
					ui.Icon(design.Icon("columns-2")).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted))
				})
			iconButton("x", locales.ViewCloseFilesDrawer(), a.toggleFiles).Tooltip(locales.ViewCloseFilesDrawerTip(shortcutText("J")))
		})
		ui.Show(func() bool { return !t.local && t.compareMode != nil && t.compareMode.Get() }, func() {
			a.dirCompareBar(t)
		})
		ui.SplitPercent(a.filesSplit, func() {
			ui.DynamicOn(func() *tab { return a.sftpPeerTabTracked(t) }, func(peer *tab) {
				if peer != nil {
					a.peerRemoteColumn(t, peer)
					return
				}
				a.localColumn(t)
			})
		}, func() {
			a.remoteColumn(t)
		}).Reset(50).Limits(ui.SplitLimits{FirstMin: 120, SecondMin: 120}).
			Key("filesSplit").
			Style(style.Grow(1), style.MinHeight(0))
		ui.Show(func() bool {
			return len(t.transfersSig.Get()) > 0
		}, func() {
			ui.Divider()
			a.transferQueueView(t)
		})
	})
}

// floatingTransferQueue 在文件抽屉未展开时，于终端右下角悬浮展示当前传输队列。
func (a *app) floatingTransferQueue(t *tab, aiW func() float32, hasAI func() bool) {
	c := ui.Current()
	queueW := func() float32 {
		windowW := c.Size().Get().Width
		var sideW float32
		if a.sidebarOpen.Get() {
			sideW = a.effectiveSidebarWidth()
		}
		var aiUsed float32
		if hasAI() {
			aiUsed = aiW()
		}
		availW := max(float32(240), windowW-sideW-aiUsed-24)
		return min(float32(340), max(float32(220), availW-24))
	}
	ui.Column().Key("floatingTransfers").
		Style(
			style.Position(style.Absolute),
			style.Right(14),
			style.Bottom(14),
			style.Width(queueW),
			style.Radius(design.RadiusCard),
			style.BorderWidth(1),
			style.BorderColor(design.ColorCardBorder),
			style.Shadow(style.BoxShadow{X: 0, Y: 14, Blur: 36, Spread: -10, Color: design.ColorCardShadow}),
			style.Overflow(style.Clip),
			design.SlideIn(18),
		).
		Material(glass.Glass{}).
		Children(func() {
			a.transferQueueView(t)
		})
}

// transferQueueView 展示传输队列面板。
func (a *app) transferQueueView(t *tab) {
	transferCounts := func() (activeCount, pausedCount, failedCount int, hasFinished bool) {
		_ = t.transferRev.Get()
		for _, tr := range t.transfers {
			if tr.done.Load() {
				if tr.paused.Load() {
					pausedCount++
					continue
				}
				hasFinished = true
				if tr.err != "" && tr.err != locales.FileCancelled() && tr.err != "已取消" {
					failedCount++
				}
			} else {
				activeCount++
			}
		}
		return activeCount, pausedCount, failedCount, hasFinished
	}
	reversedTransfers := func() []*fileTransfer {
		transfers := t.transfersSig.Get()
		out := make([]*fileTransfer, len(transfers))
		for i, tr := range transfers {
			out[len(transfers)-1-i] = tr
		}
		return out
	}

	ui.Column().Key("transfers").Style(style.Padding(6, 10, 8, 10), style.Gap(6)).Children(func() {
		ui.Row().Style(style.Height(22), style.Gap(6), style.Align(style.Center)).Children(func() {
			ui.Text(locales.ViewTransferQueue()).Style(style.FontSize(design.TextSmall), style.FontWeight(600), style.TextColor(style.Palette.TextMuted))
			ui.Show(func() bool {
				active, _, _, _ := transferCounts()
				return active > 0
			}, func() {
				chip(func() string {
					active, _, _, _ := transferCounts()
					return locales.ViewTransfersActive(active)
				}, style.Palette.Accent, style.Palette.Accent.Alpha(0.14))
			})
			ui.Show(func() bool {
				_, paused, _, _ := transferCounts()
				return paused > 0
			}, func() {
				chip(func() string {
					_, paused, _, _ := transferCounts()
					return locales.ViewTransfersPaused(paused)
				}, style.Palette.TextMuted, design.ColorChip)
			})
			ui.Show(func() bool {
				_, _, failed, _ := transferCounts()
				return failed > 0
			}, func() {
				chip(func() string {
					_, _, failed, _ := transferCounts()
					return locales.ViewTransfersFailed(failed)
				}, design.ColorDanger, design.ColorDangerSoft)
			})
			ui.Spacer()
			ui.Show(func() bool {
				active, _, _, _ := transferCounts()
				return active > 0
			}, func() {
				ui.ButtonBase().Key("cancelAllTransfers").Label(locales.ViewCancelAllTransfers()).
					Style(
						style.Height(20), style.Padding(0, 6), style.Radius(design.RadiusRow-2),
						style.Align(style.Center), design.Hover,
						style.Hover(style.Background(design.ColorHover)),
					).
					OnClick(func() { a.cancelAllTransfers(t) }).
					Children(func() {
						ui.Text(locales.ViewCancelAllTransfers()).Style(style.FontSize(design.TextSmall-1), style.TextColor(design.ColorDanger), style.NoWrap(true))
					})
			})
			ui.Show(func() bool {
				_, _, _, hasFinished := transferCounts()
				return hasFinished
			}, func() {
				ui.ButtonBase().Key("clearTransfers").Label(locales.ViewClearCompletedTransfers()).
					Style(
						style.Height(20), style.Padding(0, 6), style.Radius(design.RadiusRow-2),
						style.Align(style.Center), design.Hover,
						style.Hover(style.Background(design.ColorHover)),
					).
					OnClick(func() { a.clearFinishedTransfers(t) }).
					Children(func() {
						ui.Text(locales.ViewClearCompletedTransfers()).Style(style.FontSize(design.TextSmall-1), style.TextColor(style.Palette.TextMuted), style.NoWrap(true))
					})
			})
		})
		ui.ScrollView().Key("transfersScroll").Style(style.MaxHeight(140), style.PaddingRight(design.ScrollGutter)).Children(func() {
			ui.Column().Style(style.Gap(4)).Children(func() {
				ui.For(reversedTransfers, func(item *fileTransfer) int { return item.id }, func(item *fileTransfer) {
					canResumeItem := func() bool {
						_ = t.filesBusySig.Get()
						_ = t.dirSig.Get()
						_ = a.tabsSig.Get()
						if item.kind == transferRemoteToRemote {
							return item.srcTab != nil && item.dstTab != nil && item.srcTab.files != nil && item.dstTab.files != nil
						}
						return t.files != nil
					}
					ui.Column().Key(fmt.Sprintf("tr:%d", item.id)).Style(style.Gap(3), style.Padding(5, 6), style.Radius(design.RadiusRow-2), style.Background(design.ColorHover)).Children(func() {
						ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
							icon := "arrow-down"
							switch item.kind {
							case transferUpload:
								icon = "arrow-up"
							case transferRemoteToRemote:
								icon = "arrow-left-right"
							}
							if item.folder {
								icon = "folder"
							}
							ui.Icon(design.Icon(icon)).Style(style.FontSize(12), style.TextColor(style.Palette.Accent))
							ui.Text(item.fileName).Style(style.FontSize(design.TextSmall), style.FontWeight(500), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).Tooltip(item.fileName)
							ui.Show(func() bool {
								_ = t.transferRev.Get()
								return !item.done.Load()
							}, func() {
								if !item.folder && !item.promised {
									iconButton("pause", locales.TransferPauseNamed(item.fileName), func() { a.pauseTransfer(t, item) }).
										Key(fmt.Sprintf("trPause:%d", item.id)).
										Tooltip(locales.TransferPause())
								}
								iconButton("x", locales.ViewCancelTransfer(), func() { a.cancelTransfer(item) }).
									Key(fmt.Sprintf("trCancel:%d", item.id))
							}, func() {
								ui.Show(func() bool {
									_ = t.transferRev.Get()
									return item.paused.Load()
								}, func() {
									iconButton("play", locales.TransferResumeNamed(item.fileName), func() { a.resumeTransfer(t, item) }).
										Key(fmt.Sprintf("trResume:%d", item.id)).
										Tooltip(locales.TransferResume()).
										Disabled(func() bool { return !canResumeItem() })
								}, func() {
									ui.Show(func() bool {
										_ = t.transferRev.Get()
										return item.err != "" && !item.promised
									}, func() {
										hasCP := !item.folder && item.checkpoint != nil
										btnText := locales.DualRetry()
										if hasCP {
											btnText = locales.TransferResumeShort()
										}
										ui.ButtonBase().Key(fmt.Sprintf("trRetry:%d", item.id)).
											Label(locales.ViewRetryNamed(item.fileName)).
											Style(
												style.Height(20), style.Padding(0, 6), style.Radius(design.RadiusChip),
												style.Align(style.Center), style.Background(design.ColorCard),
												style.BorderWidth(1), style.BorderColor(design.ColorCardBorder),
												design.Hover, style.Hover(style.Background(style.Palette.Accent.Alpha(0.14))),
											).
											Disabled(func() bool { return !canResumeItem() }).
											OnClick(func() { a.retryTransfer(t, item) }).
											Children(func() {
												ui.Text(btnText).Style(style.FontSize(design.TextSmall-1), style.FontWeight(500), style.TextColor(style.Palette.Accent), style.NoWrap(true))
											})
									})
								})
								iconButton("x", locales.ViewDismissTransferNamed(item.fileName), func() { a.dismissTransfer(t, item.id) }).
									Key(fmt.Sprintf("trDismiss:%d", item.id)).
									Tooltip(locales.ViewDismissTransferTip())
							})
						})
						ui.Show(func() bool {
							_ = t.transferRev.Get()
							return !item.done.Load() || item.paused.Load()
						}, func() {
							ui.ProgressBar(func() float64 {
								_ = t.transferRev.Get()
								total := item.total.Load()
								if total > 0 {
									return min(max(float64(item.transferred.Load())/float64(total), 0), 1)
								}
								if item.folder {
									if filesTotal := item.filesTotal.Load(); filesTotal > 0 {
										return min(max(float64(item.filesDone.Load())/float64(filesTotal), 0), 1)
									}
								}
								return -1
							}).Style(style.Height(3))
						})
						ui.Row().Children(func() {
							infoFn := func() string {
								_ = t.transferRev.Get()
								route := ""
								if item.kind == transferRemoteToRemote && item.srcHostName != "" && item.dstHostName != "" {
									route = locales.DualS2SRoute(item.srcHostName, item.dstHostName) + " · "
								}
								if item.paused.Load() {
									progress := fmt.Sprintf("%s / %s", formatSize(item.transferred.Load()), formatSize(item.total.Load()))
									return route + locales.TransferPausedProgress(progress)
								}
								if item.done.Load() {
									if item.err != "" {
										return route + locales.ViewTransferFailed(item.err)
									}
									return route + locales.ViewTransferDone()
								}
								speed := item.speed.Load()
								speedStr := ""
								if speed > 0 {
									speedStr = " · " + formatSize(speed) + "/s"
								}
								info := fmt.Sprintf("%s / %s%s", formatSize(item.transferred.Load()), formatSize(item.total.Load()), speedStr)
								if item.folder {
									return route + locales.ViewFolderProgress(int(item.filesDone.Load()), int(item.filesTotal.Load()), info)
								}
								return route + info
							}
							ui.Text(infoFn).
								Style(
									style.FontSize(design.TextSmall-1),
									style.TextColor(func() style.Color {
										_ = t.transferRev.Get()
										if item.err != "" {
											return design.ColorDanger
										}
										return design.ColorTextFaint
									}),
									style.FontFeatures("tnum"),
									style.SingleLine(true),
									style.Ellipsis("…"),
								).
								Tooltip(infoFn)
						})
					})
				})
			})
		})
	})
}

// fileRow 显示右侧远程栏的一项文件。
func (a *app) fileRow(t *tab, entry sshconn.Entry, diffMemo *ui.Memo[dirDiffSummary]) {
	c := ui.Current()
	menu := func(m *ui.Menu) {
		styleGlassMenu(m)
		peer := a.sftpPeerTab(t)
		if t.remoteSelected.PeekHas(entry.Path) && t.remoteSelected.PeekLen() > 1 {
			n := t.remoteSelected.PeekLen()
			if peer != nil {
				m.Item(locales.DualBatchCopyLeftCount(n)).Disabled(peer.files == nil || peer.dir == "").OnClick(func() {
					a.batchRemoteToRemote(t, t, peer)
				})
			} else {
				m.Item(locales.DualBatchDownloadCount(n)).Disabled(a.localDir == "").OnClick(func() {
					a.batchDownloadRemote(t)
				})
			}
			m.Item(locales.DualBatchChmodCount(n)).OnClick(func() { a.openBatchPermissions(t) })
			m.Submenu(locales.ArchivePackMenu(), func(sub *ui.Menu) {
				sub.Item(locales.ArchivePackTarGz()).OnClick(func() { a.packRemoteItems(t, selectedRemoteNames(t), sshconn.ArchiveTarGz, false) })
				sub.Item(locales.ArchivePackZip()).OnClick(func() { a.packRemoteItems(t, selectedRemoteNames(t), sshconn.ArchiveZip, false) })
				sub.Item(locales.ArchivePackAndDownload()).OnClick(func() { a.packRemoteItems(t, selectedRemoteNames(t), sshconn.ArchiveTarGz, true) })
			})
			m.Separator()
			m.Item(locales.DualBatchDeleteCount(n)).Danger().OnClick(func() { a.askBatchDeleteRemote(t) })
			return
		}
		if entry.IsDir {
			m.Item(locales.ViewOpen()).OnClick(func() { a.openDir(t, entry.Path) })
			if peer != nil {
				m.Item(locales.DualCopyFolderToLeft()).Disabled(peer.files == nil || peer.dir == "").OnClick(func() {
					a.startRemoteToRemote(t, t, peer, entry.Path, peer.dir, entry.Name, true)
				})
			} else {
				m.Item(locales.ViewDownloadFolder()).OnClick(func() { a.startDownloadFolder(t, entry.Path, entry.Name) })
				m.Item(locales.ViewDownloadToLocal()).Disabled(a.localDir == "").OnClick(func() {
					a.acceptPaneDrop(t, t, true, a.localDir, paneDrag{local: false, srcTab: t, path: entry.Path, name: entry.Name, dir: true})
				})
			}
		} else {
			m.Item(locales.Edit()).OnClick(func() { a.openEditor(t, entry.Path, entry.Name) })
			if peer != nil {
				if le, ok := a.hasMatchingRemoteFile(peer, entry.Name); ok {
					m.Item(locales.DiffCompareSameName()).OnClick(func() {
						a.openFileDiffRemoteVsRemote(peer, t, le.Path, entry.Path, entry.Name)
					})
				}
				m.Item(locales.DualCopyToLeft()).Disabled(peer.files == nil || peer.dir == "").OnClick(func() {
					a.startRemoteToRemote(t, t, peer, entry.Path, peer.dir, entry.Name, false)
				})
			} else {
				if le, ok := a.hasMatchingLocalFile(entry.Name); ok {
					m.Item(locales.DiffCompareSameName()).OnClick(func() {
						a.openFileDiffLocalVsRemote(t, le.Path, entry.Path, entry.Name)
					})
				}
				m.Item(locales.Download()).OnClick(func() { a.startDownload(t, entry.Path, entry.Name) })
				m.Item(locales.ViewDownloadToLocal()).Disabled(a.localDir == "").OnClick(func() {
					a.acceptPaneDrop(t, t, true, a.localDir, paneDrag{local: false, srcTab: t, path: entry.Path, name: entry.Name, dir: false})
				})
			}
		}
		m.Separator()
		packTargets := []string{entry.Name}
		if sel := selectedRemoteNames(t); len(sel) > 1 && slices.Contains(sel, entry.Name) {
			packTargets = sel
		}
		m.Submenu(locales.ArchivePackMenu(), func(sub *ui.Menu) {
			sub.Item(locales.ArchivePackTarGz()).OnClick(func() { a.packRemoteItems(t, packTargets, sshconn.ArchiveTarGz, false) })
			sub.Item(locales.ArchivePackZip()).OnClick(func() { a.packRemoteItems(t, packTargets, sshconn.ArchiveZip, false) })
			sub.Item(locales.ArchivePackAndDownload()).OnClick(func() { a.packRemoteItems(t, packTargets, sshconn.ArchiveTarGz, true) })
		})
		if !entry.IsDir && sshconn.IsSupportedArchive(entry.Name) {
			m.Item(locales.ArchiveExtractHere()).OnClick(func() { a.extractRemoteArchive(t, t.dir, entry.Name) })
		}
		m.Separator()
		m.Item(locales.Rename()).OnClick(func() { a.openRenameFile(t, entry.Path, entry.Name) })
		m.Item(locales.ChangeMode()).OnClick(func() { a.openPermissions(t, entry.Path, entry.Name, entry.Mode) })
		m.Item(locales.PropsMenuItem()).OnClick(func() { a.openRemoteProps(t, entry.Path, entry.Name) })
		m.Item(locales.ViewCopyPath()).OnClick(func() {
			c.WriteClipboard(entry.Path)
			a.toast(ui.Toast{Title: locales.ViewPathCopied()})
		})
		m.Separator()
		m.Item(locales.Delete()).Danger().OnClick(func() { a.askDeleteFile(t, entry.Path, entry.Name, entry.IsDir) })
	}

	ui.Row().Key("remoteLine:"+entry.Path).
		Group().
		Style(
			style.Align(style.Center),
			style.Radius(design.RadiusRow-2),
			style.Padding(0, 2, 0, 0),
			style.Hover(style.Background(design.ColorHover)),
		).
		Children(func() {
			dropOver := ui.NewSignal(false)
			dragReadyFn := func() bool {
				_ = a.dragReadyRev.Get()
				_, ok := a.dragReady(t, entry)
				return ok
			}
			ui.DynamicOn(dragReadyFn, func(dragPrepared bool) {
				suppressNextClick := false
				row := ui.ButtonBase().Key(entry.Path).Label(entry.Name).Tooltip(entry.Name).
					Style(
						style.Height(28), style.Grow(1), style.MinWidth(0),
						style.Padding(0, 6, 0, 8), style.Gap(6),
						style.Justify(style.Start), style.Align(style.Center),
						style.Radius(design.RadiusRow-2),
						style.Background(func() style.Color {
							if dropOver.Get() || t.remoteSelected.Has(entry.Path) {
								return style.Palette.Accent.Alpha(0.14)
							}
							return style.Transparent
						}),
					).
					PopoverMenu(menu)
				// 窗口内拖动交给另一栏。拖到桌面要等副本下好：准备好之后才声明系统拖放，
				// 否则这次手势会变成系统拖动，本机栏收不到。松手在窗口外才开始下那份副本。
				row.Drag(paneDrag{srcTab: t, path: entry.Path, name: entry.Name, dir: entry.IsDir})
				if entry.IsDir {
					row.OnDrop(func(item paneDrag, _ ui.Point) {
						dropOver.Set(false)
						a.acceptPaneDrop(t, t, false, entry.Path, item)
					})
					row.OnDragOver(func(v paneDrag, over bool) {
						a.notePaneDragTarget(v, over)
						dropOver.Set(over && v.path != entry.Path)
					})
				}
				row.OnDragMissed(func(at ui.Point) {
					a.handleRemoteDragMissed(c, t, entry, at)
				})
				if dragPrepared {
					a.bindDragOut(row, t, entry)
				} else {
					row.OnDragging(func(active bool) {
						a.setPaneDragging(c, active, paneDrag{srcTab: t, path: entry.Path, name: entry.Name, dir: entry.IsDir})
					})
				}
				row.OnPointer(func(ev ui.PointerEvent) {
					if ev.Kind != ui.PointerPress || ev.Button != 0 {
						return
					}
					if ev.Mods&(ui.Cmd|ui.Ctrl|ui.Shift) != 0 {
						applyPaneSelection(orderedRemotePaths(t), entry.Path, ev.Mods, t.remoteSelected, &t.remoteAnchor)
						suppressNextClick = true
						return
					}
					if ev.Clicks >= 2 && !entry.IsDir {
						a.openEditor(t, entry.Path, entry.Name)
						return
					}
					if !t.remoteSelected.PeekHas(entry.Path) {
						applyPaneSelection(orderedRemotePaths(t), entry.Path, 0, t.remoteSelected, &t.remoteAnchor)
					}
				})
				row.OnClick(func() {
					if suppressNextClick {
						suppressNextClick = false
						return
					}
					applyPaneSelection(orderedRemotePaths(t), entry.Path, 0, t.remoteSelected, &t.remoteAnchor)
					if entry.IsDir {
						a.openDir(t, entry.Path)
					}
				})
				row.Children(func() {
					icon := "file"
					color := design.ColorTextFaint
					if entry.IsDir {
						icon, color = "folder", style.Palette.Accent
					}
					ui.Icon(design.Icon(icon)).Style(style.FontSize(14), style.TextColor(color), style.NoShrink(true))
					ui.Text(entry.Name).Style(style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
					renderDiffBadge(diffMemo, entry.Name, false)
					if dragPrepared {
						chip(locales.ViewDraggableChip(), style.Palette.Accent, style.Palette.Accent.Alpha(0.14))
					}
					if !entry.IsDir {
						ui.Text(formatSize(entry.Size)).Style(style.FontSize(design.TextSmall-1), style.TextColor(design.ColorTextFaint), style.FontFeatures("tnum"), style.NoShrink(true))
					}
					if !entry.ModTime.IsZero() {
						ui.Show(func() bool { return a.paneWidth(false) >= 240 }, func() {
							ui.Text(formatShortTime(entry.ModTime)).Style(style.FontSize(design.TextSmall-1), style.TextColor(design.ColorTextFaint), style.FontFeatures("tnum"), style.NoShrink(true))
						})
					}
				})
			})
			ui.ButtonBase().Key("remoteFileMore:"+entry.Path).Label(locales.ViewMoreRemoteActions(entry.Name)).Tooltip(locales.MoreActions()).
				Style(
					style.Width(22), style.Height(22),
					style.Align(style.Center), style.Justify(style.Center),
					style.Radius(4), style.NoShrink(true),
					style.Opacity(0),
					style.GroupHover(style.Opacity(1)),
					style.Hover(style.Background(design.ColorHover)),
					style.FocusVisible(style.Opacity(1)),
				).
				PopoverMenuButton(menu, menuButtonOptions()).
				Children(func() {
					ui.Icon(design.Icon("ellipsis")).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted))
				})
		})
}
