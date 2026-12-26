package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"serval/core/sshconn"
	"serval/locales"

	"github.com/egoist/mygo/ui"
)

func selectedRemoteNames(t *tab) []string {
	entries := selectedRemoteEntries(t)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name)
	}
	return names
}

func randomPackSuffix() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func (a *app) packRemoteItems(t *tab, names []string, format sshconn.ArchiveFormat, downloadAfter bool) {
	if t == nil || t.local || t.client == nil || t.dir == "" || len(names) == 0 {
		return
	}
	if a.isTabReadOnly(t) {
		a.notifyReadOnlyBlocked(readOnlyPaneInTab(t))
		return
	}
	if downloadAfter && t.files == nil {
		return
	}
	base := "archive"
	if len(names) == 1 {
		base = names[0]
	}
	ext := ".tar.gz"
	if format == sshconn.ArchiveZip {
		ext = ".zip"
	}
	displayName := fmt.Sprintf("%s%s", base, ext)
	archiveName := displayName
	if downloadAfter {
		archiveName = fmt.Sprintf(".serval-pack-%s%s", randomPackSuffix(), ext)
	}
	dir := t.dir
	archivePath := path.Join(dir, archiveName)
	if downloadAfter {
		archivePath = path.Join("/tmp", archiveName)
	}
	cmd, err := sshconn.BuildPackCommand(dir, names, archivePath, format)
	if err != nil {
		a.toast(ui.Toast{Title: locales.ArchivePackFailed(), Description: locales.ArchiveInvalidCommand(), Type: "error"})
		return
	}
	if downloadAfter {
		cmd = "umask 077 && " + cmd
		if a.chooseSavePath == nil {
			return
		}
		go func() {
			chosen, err := a.chooseSavePath(displayName)
			a.post(func() {
				if err != nil || strings.TrimSpace(chosen) == "" || !slices.Contains(a.tabs, t) || t.client == nil || t.files == nil {
					return
				}
				a.runRemotePack(t, dir, archivePath, displayName, cmd, chosen)
			})
		}()
		return
	}
	a.runRemotePack(t, dir, archivePath, displayName, cmd, "")
}

func (a *app) runRemotePack(t *tab, dir, archivePath, displayName, cmd, localDst string) {
	if a.isTabReadOnly(t) {
		a.notifyReadOnlyBlocked(readOnlyPaneInTab(t))
		return
	}
	client := t.client
	files := t.files
	vctx := a.vaultContext()
	a.toast(ui.Toast{Title: locales.ArchivePacking(displayName)})
	go func() {
		ctx, cancel := context.WithTimeout(vctx, 2*time.Minute)
		res, err := client.ExecContext(ctx, cmd, 64<<10)
		cancel()
		if err != nil || res.ExitCode != 0 {
			if localDst != "" && files != nil {
				_ = files.Remove(archivePath)
			}
			a.post(func() {
				if !a.vaultOpen() || !slices.Contains(a.tabs, t) {
					return
				}
				desc := strings.TrimSpace(res.Stderr)
				if desc == "" {
					if err != nil {
						desc = friendlySSHConnectReason(err)
					} else {
						desc = locales.ArchiveRemoteExitCode(res.ExitCode)
					}
				}
				a.toast(ui.Toast{Title: locales.ArchivePackFailed(), Description: desc, Type: "error"})
			})
			return
		}
		if localDst != "" && files != nil {
			dlCtx, dlCancel := context.WithTimeout(vctx, 5*time.Minute)
			dlErr := files.Download(dlCtx, archivePath, localDst, nil)
			dlCancel()
			_ = files.Remove(archivePath)
			a.post(func() {
				if !a.vaultOpen() || !slices.Contains(a.tabs, t) {
					return
				}
				if dlErr != nil {
					a.toast(ui.Toast{Title: locales.ArchivePackFailed(), Description: transferReason(dlErr), Type: "error"})
					return
				}
				a.toast(ui.Toast{Title: locales.ArchivePackDownloaded(filepath.Base(localDst))})
			})
			return
		}
		a.post(func() {
			if !a.vaultOpen() || !slices.Contains(a.tabs, t) {
				return
			}
			a.toast(ui.Toast{Title: locales.ArchivePackDone(displayName)})
			if t.dir == dir {
				a.refreshRemoteDir(t)
			}
		})
	}()
}

func (a *app) extractRemoteArchive(t *tab, dir, name string) {
	if t == nil || t.local || t.client == nil || dir == "" || name == "" {
		return
	}
	if a.isTabReadOnly(t) {
		a.notifyReadOnlyBlocked(readOnlyPaneInTab(t))
		return
	}
	cmd, err := sshconn.BuildExtractCommand(dir, name)
	if err != nil {
		a.toast(ui.Toast{Title: locales.ArchiveExtractFailed(), Description: locales.ArchiveInvalidCommand(), Type: "error"})
		return
	}
	client := t.client
	vctx := a.vaultContext()
	a.toast(ui.Toast{Title: locales.ArchiveExtracting(name)})
	go func() {
		ctx, cancel := context.WithTimeout(vctx, 2*time.Minute)
		res, err := client.ExecContext(ctx, cmd, 64<<10)
		cancel()
		a.post(func() {
			if !a.vaultOpen() || !slices.Contains(a.tabs, t) {
				return
			}
			if err != nil || res.ExitCode != 0 {
				desc := strings.TrimSpace(res.Stderr)
				if strings.Contains(desc, "unsafe archive path") {
					desc = locales.ArchiveUnsafePath()
				} else if desc == "" {
					if err != nil {
						desc = friendlySSHConnectReason(err)
					} else {
						desc = locales.ArchiveRemoteExitCode(res.ExitCode)
					}
				}
				a.toast(ui.Toast{Title: locales.ArchiveExtractFailed(), Description: desc, Type: "error"})
				return
			}
			a.toast(ui.Toast{Title: locales.ArchiveExtractDone(name)})
			if t.dir == dir {
				a.refreshRemoteDir(t)
			}
		})
	}()
}
