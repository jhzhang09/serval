package main

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"time"

	"serval/core/sshconn"
	"serval/design"
	"serval/locales"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type filePropsState struct {
	open       *ui.Signal[bool]
	local      bool
	tab        *tab
	name       *ui.Signal[string]
	path       *ui.Signal[string]
	kind       *ui.Signal[string]
	sizeText   *ui.Signal[string]
	modeOctal  *ui.Signal[string]
	modeSym    *ui.Signal[string]
	ownerText  *ui.Signal[string]
	linkTarget *ui.Signal[string]
	modTime    *ui.Signal[string]
	rawMode    fs.FileMode
	gen        int
	err        *ui.Signal[string]
}

func (p *filePropsState) init() {
	if p.open != nil {
		return
	}
	p.open = ui.NewSignal(false)
	p.name = ui.NewSignal("")
	p.path = ui.NewSignal("")
	p.kind = ui.NewSignal("")
	p.sizeText = ui.NewSignal("")
	p.modeOctal = ui.NewSignal("")
	p.modeSym = ui.NewSignal("")
	p.ownerText = ui.NewSignal("")
	p.linkTarget = ui.NewSignal("")
	p.modTime = ui.NewSignal("")
	p.err = ui.NewSignal("")
}

func (p *filePropsState) reset() {
	p.init()
	p.gen++
	p.open.Set(false)
	p.local = false
	p.tab = nil
	p.err.Set("")
	p.linkTarget.Set("")
	p.ownerText.Set("")
}

func (a *app) openLocalProps(localPath, name string) {
	st := &a.fileProps
	st.init()
	st.gen++
	gen := st.gen
	st.local = true
	st.tab = nil
	st.name.Set(name)
	st.path.Set(localPath)
	st.kind.Set("")
	st.sizeText.Set("")
	st.modeOctal.Set("")
	st.modeSym.Set("")
	st.ownerText.Set("")
	st.linkTarget.Set("")
	st.modTime.Set("")
	st.err.Set("")
	st.open.Set(true)
	go func() {
		info, err := os.Lstat(localPath)
		var target string
		if err == nil && info.Mode()&fs.ModeSymlink != 0 {
			target, _ = os.Readlink(localPath)
		}
		a.post(func() {
			if gen != st.gen {
				return
			}
			if err != nil {
				st.err.Set(transferReason(err))
				return
			}
			st.rawMode = info.Mode()
			st.modeOctal.Set(sshconn.FormatOctalMode(info.Mode()))
			st.modeSym.Set(info.Mode().Perm().String())
			st.modTime.Set(info.ModTime().Format("2006-01-02 15:04:05"))
			switch {
			case info.Mode()&fs.ModeSymlink != 0:
				st.kind.Set(locales.PropsKindSymlink())
				st.linkTarget.Set(target)
				st.sizeText.Set(formatSize(info.Size()))
			case info.IsDir():
				st.kind.Set(locales.PropsKindDir())
				st.sizeText.Set(locales.PropsDirSizeHint())
			default:
				st.kind.Set(locales.PropsKindFile())
				st.sizeText.Set(formatSize(info.Size()))
			}
		})
	}()
}

func (a *app) openRemoteProps(t *tab, remotePath, name string) {
	if t == nil || t.local || t.files == nil {
		return
	}
	st := &a.fileProps
	st.init()
	st.gen++
	gen := st.gen
	st.local = false
	st.tab = t
	st.name.Set(name)
	st.path.Set(remotePath)
	st.kind.Set("")
	st.sizeText.Set(locales.PropsLoading())
	st.modeOctal.Set("")
	st.modeSym.Set("")
	st.ownerText.Set("")
	st.linkTarget.Set("")
	st.modTime.Set("")
	st.err.Set("")
	st.open.Set(true)
	files := t.files
	client := t.client
	go func() {
		det, err := files.DetailedStat(remotePath)
		var duSize, ownerName string
		if err == nil && client != nil {
			qPath := sshconn.ShellQuote(remotePath)
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			if det.IsDir {
				if res, duErr := client.ExecContext(ctx, "du -sh -- "+qPath+" 2>/dev/null", 8<<10); duErr == nil {
					duSize = sshconn.ParseDuOutput(res.Stdout)
				}
			}
			if res, oErr := client.ExecContext(ctx, "stat -c '%U:%G' -- "+qPath+" 2>/dev/null || stat -f '%Su:%Sg' -- "+qPath+" 2>/dev/null", 4<<10); oErr == nil {
				if u, g, ok := sshconn.ParseStatOwnerOutput(res.Stdout); ok {
					ownerName = u + ":" + g
				}
			}
			cancel()
		}
		a.post(func() {
			if gen != st.gen || !slices.Contains(a.tabs, t) {
				return
			}
			if err != nil {
				st.err.Set(transferReason(err))
				return
			}
			st.rawMode = det.Mode
			st.modeOctal.Set(sshconn.FormatOctalMode(det.Mode))
			st.modeSym.Set(det.Mode.Perm().String())
			st.modTime.Set(det.ModTime.Format("2006-01-02 15:04:05"))
			switch {
			case det.IsSymlink:
				st.kind.Set(locales.PropsKindSymlink())
				target := det.LinkTarget
				if det.TargetMissing && target != "" {
					target += " (" + locales.PropsBrokenLink() + ")"
				}
				st.linkTarget.Set(target)
				if det.IsDir && duSize != "" {
					st.sizeText.Set(duSize)
				} else {
					st.sizeText.Set(formatSize(det.Size))
				}
			case det.IsDir:
				st.kind.Set(locales.PropsKindDir())
				if duSize != "" {
					st.sizeText.Set(duSize)
				} else {
					st.sizeText.Set(locales.PropsDirSizeHint())
				}
			default:
				st.kind.Set(locales.PropsKindFile())
				st.sizeText.Set(fmt.Sprintf("%s (%d B)", formatSize(det.Size), det.Size))
			}
			switch {
			case ownerName != "" && det.HasOwnerID:
				st.ownerText.Set(fmt.Sprintf("%s (%s)", ownerName, sshconn.ParseUIDGID(det.UID, det.GID)))
			case ownerName != "":
				st.ownerText.Set(ownerName)
			case det.HasOwnerID:
				st.ownerText.Set(sshconn.ParseUIDGID(det.UID, det.GID))
			}
		})
	}()
}

func (a *app) filePropsDialog() {
	c := ui.Current()
	st := &a.fileProps
	st.init()
	a.sheet(st.open, 440, 20, st.reset, func() {
		ui.Column().Style(style.Gap(12)).Children(func() {
			panelTitle("info", locales.PropsTitle())
			ui.Show(func() bool { return st.err.Get() != "" }, func() {
				ui.Text(st.err).Style(style.TextColor(design.ColorDanger), style.FontSize(design.TextSmall))
			}, func() {
				ui.Column().Style(design.ConfigGroup, style.Gap(8)).Children(func() {
					propsRow(locales.Name(), st.name)
					propsRow(locales.PropsPath(), st.path)
					propsRow(locales.PropsKind(), st.kind)
					propsRow(locales.PropsSize(), st.sizeText)
					propsRow(locales.PropsMode(), func() string {
						if st.modeOctal.Get() == "" {
							return ""
						}
						return st.modeOctal.Get() + " · " + st.modeSym.Get()
					})
					ui.Show(func() bool { return st.ownerText.Get() != "" }, func() {
						propsRow(locales.PropsOwner(), st.ownerText)
					})
					ui.Show(func() bool { return st.linkTarget.Get() != "" }, func() {
						propsRow(locales.PropsLinkTarget(), st.linkTarget)
					})
					propsRow(locales.PropsModTime(), st.modTime)
				})
			})
			ui.Row().Style(style.Gap(8), style.Justify(style.End)).Children(func() {
				design.Button(locales.ViewCopyPath()).Key("propsCopyPath").OnClick(func() {
					c.WriteClipboard(st.path.Peek())
					a.toast(ui.Toast{Title: locales.ViewPathCopied()})
				})
				if !st.local && st.tab != nil {
					design.Button(locales.ChangeMode()).Key("propsChmod").OnClick(func() {
						tb, p, n, m := st.tab, st.path.Peek(), st.name.Peek(), st.rawMode
						st.reset()
						a.openPermissions(tb, p, n, m)
					})
				}
				design.PrimaryButton(locales.Done()).Key("propsClose").OnClick(st.reset)
			})
		})
	})
}

func propsRow[V ui.StringValue](label string, val V) {
	ui.Row().Style(style.Gap(12), style.Align(style.Start)).Children(func() {
		ui.Text(label).Style(style.Width(84), style.NoShrink(true), style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
		ui.Text(val).Style(style.Grow(1), style.MinWidth(0), style.FontSize(design.TextSmall), style.Font(design.FontTerminal)).Selectable()
	})
}
