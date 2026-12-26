package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"serval/core/vault"
	"serval/design"
	"serval/locales"
)

type localShellPreset struct {
	Label   string
	Command []string
}

func cloneLocalProfile(p *localProfile) *localProfile {
	if p == nil {
		return nil
	}
	cp := *p
	cp.Command = slices.Clone(p.Command)
	cp.Env = slices.Clone(p.Env)
	return &cp
}

// splitCommandArgs 解析命令行与参数字符串，支持单引号、双引号及双引号内 \" 转义，
// 同时保留 Windows 路径中的普通反斜杠。
func splitCommandArgs(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var args []string
	var cur strings.Builder
	inToken := false
	quote := rune(0)
	runes := []rune(raw)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch quote {
		case '\'':
			if r == '\'' {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case '"':
			if r == '\\' && i+1 < len(runes) && runes[i+1] == '"' {
				cur.WriteRune('"')
				i++
				continue
			}
			if r == '"' {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		default:
			switch {
			case r == '\'' || r == '"':
				quote = r
				inToken = true
			case r == ' ' || r == '\t' || r == '\r' || r == '\n':
				if inToken {
					args = append(args, cur.String())
					cur.Reset()
					inToken = false
				}
			default:
				cur.WriteRune(r)
				inToken = true
			}
		}
	}
	if quote != 0 {
		return nil, errors.New(locales.LocalProfileCmdUnclosedQuote())
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args, nil
}

func formatCommandArgs(args []string) string {
	if len(args) == 0 {
		return ""
	}
	out := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == "" || strings.ContainsAny(arg, " \t\r\n\"'") {
			escaped := strings.ReplaceAll(arg, `"`, `\"`)
			out = append(out, `"`+escaped+`"`)
		} else {
			out = append(out, arg)
		}
	}
	return strings.Join(out, " ")
}

// parseProfileEnv 解析多行 KEY=VALUE 环境变量，跳过空行与 # 注释行，保留值中的等号。
func parseProfileEnv(raw string) ([]string, error) {
	lines := strings.Split(normalizeNewlines(raw), "\n")
	var env []string
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, val, ok := strings.Cut(trimmed, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" || strings.ContainsAny(key, " \t=") {
			return nil, errors.New(locales.LocalProfileEnvInvalidLine(i + 1))
		}
		env = append(env, key+"="+val)
	}
	return env, nil
}

func formatProfileEnv(env []string) string {
	return strings.Join(env, "\n")
}

// detectLocalShellPresets 探测当前设备上可用的常见 Shell，用于设置页一键填入命令。
func detectLocalShellPresets() []localShellPreset {
	var presets []localShellPreset
	seen := map[string]bool{}
	add := func(label string, cmd []string) {
		if len(cmd) == 0 || seen[label] {
			return
		}
		seen[label] = true
		presets = append(presets, localShellPreset{Label: label, Command: cmd})
	}
	if runtime.GOOS == "windows" {
		for _, c := range []struct {
			label string
			bin   string
			args  []string
		}{
			{"PowerShell 7", "pwsh.exe", nil},
			{"Windows PowerShell", "powershell.exe", nil},
			{"WSL", "wsl.exe", nil},
			{"Git Bash", "bash.exe", []string{"--login", "-i"}},
			{"Command Prompt", "cmd.exe", nil},
		} {
			if p, err := exec.LookPath(c.bin); err == nil {
				add(c.label, append([]string{p}, c.args...))
			}
		}
		if !seen["Git Bash"] {
			for _, candidate := range []string{
				filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "bash.exe"),
				filepath.Join(os.Getenv("ProgramFiles(x86)"), "Git", "bin", "bash.exe"),
			} {
				if candidate != "" {
					if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
						add("Git Bash", []string{candidate, "--login", "-i"})
						break
					}
				}
			}
		}
		return presets
	}
	for _, c := range []struct {
		label string
		bin   string
	}{
		{"zsh", "zsh"},
		{"bash", "bash"},
		{"fish", "fish"},
		{"pwsh", "pwsh"},
		{"nu", "nu"},
	} {
		if p, err := exec.LookPath(c.bin); err == nil {
			add(c.label, []string{p})
		}
	}
	return presets
}

// applyLocalProfileOptions 将本机终端 Profile 应用到 MyGo terminal.Options。
// 若配置了工作目录，会先展开 ~/ 并确认目录存在且不是普通文件。
func applyLocalProfileOptions(opts *terminal.Options, prof *localProfile) error {
	if opts == nil || prof == nil {
		return nil
	}
	if len(prof.Command) > 0 {
		opts.Command = slices.Clone(prof.Command)
	}
	if dir := strings.TrimSpace(prof.Dir); dir != "" {
		expanded, err := expandHome(dir)
		if err != nil {
			return errors.New(locales.LocalProfileDirInvalid(dir))
		}
		info, err := os.Stat(expanded)
		if err != nil || !info.IsDir() {
			return errors.New(locales.LocalProfileDirInvalid(dir))
		}
		opts.Dir = expanded
	}
	if len(prof.Env) > 0 {
		opts.Env = slices.Clone(prof.Env)
	}
	return nil
}

func localProfileSummary(p localProfile) string {
	var parts []string
	if len(p.Command) > 0 {
		parts = append(parts, formatCommandArgs(p.Command))
	} else {
		parts = append(parts, locales.LocalProfileSystemDefault())
	}
	if d := strings.TrimSpace(p.Dir); d != "" {
		parts = append(parts, d)
	}
	if len(p.Env) > 0 {
		parts = append(parts, locales.LocalProfileEnvCount(len(p.Env)))
	}
	return strings.Join(parts, " · ")
}

func (a *app) localProfileByID(id string) (localProfile, bool) {
	if id == "" {
		return localProfile{}, false
	}
	for _, p := range a.local.LocalProfiles {
		if p.ID == id {
			return *cloneLocalProfile(&p), true
		}
	}
	return localProfile{}, false
}

func (a *app) defaultLocalProfile() *localProfile {
	p, ok := a.localProfileByID(a.local.DefaultLocalProfileID)
	if !ok {
		return nil
	}
	return &p
}

func (a *app) startAddLocalProfile() {
	p := &a.settingsPanel
	p.lpID.Set("")
	p.lpName.Set("")
	p.lpCmd.Set("")
	p.lpDir.Set("")
	p.lpEnv.Set("")
	p.lpErr.Set("")
	p.lpEditing.Set(true)
}

func (a *app) editLocalProfile(prof localProfile) {
	p := &a.settingsPanel
	p.lpID.Set(prof.ID)
	p.lpName.Set(prof.Name)
	p.lpCmd.Set(formatCommandArgs(prof.Command))
	p.lpDir.Set(prof.Dir)
	p.lpEnv.Set(formatProfileEnv(prof.Env))
	p.lpErr.Set("")
	p.lpEditing.Set(true)
}

func (a *app) cancelLocalProfileEdit() {
	p := &a.settingsPanel
	p.lpEditing.Set(false)
	p.lpID.Set("")
	p.lpName.Set("")
	p.lpCmd.Set("")
	p.lpDir.Set("")
	p.lpEnv.Set("")
	p.lpErr.Set("")
}

func (a *app) saveLocalProfile() {
	p := &a.settingsPanel
	p.lpErr.Set("")
	id := strings.TrimSpace(p.lpID.Peek())
	name := strings.TrimSpace(p.lpName.Peek())
	if name == "" {
		p.lpErr.Set(locales.LocalProfileNameRequired())
		return
	}
	for _, existing := range a.local.LocalProfiles {
		if existing.ID != id && strings.EqualFold(existing.Name, name) {
			p.lpErr.Set(locales.LocalProfileNameTaken(name))
			return
		}
	}
	cmd, err := splitCommandArgs(p.lpCmd.Peek())
	if err != nil {
		p.lpErr.Set(err.Error())
		return
	}
	dir := strings.TrimSpace(p.lpDir.Peek())
	if dir != "" {
		expanded, expErr := expandHome(dir)
		if expErr != nil {
			p.lpErr.Set(locales.LocalProfileDirInvalid(dir))
			return
		}
		info, statErr := os.Stat(expanded)
		if statErr != nil || !info.IsDir() {
			p.lpErr.Set(locales.LocalProfileDirInvalid(dir))
			return
		}
	}
	env, err := parseProfileEnv(p.lpEnv.Peek())
	if err != nil {
		p.lpErr.Set(err.Error())
		return
	}

	next := a.local
	profiles := slices.Clone(next.LocalProfiles)
	isNew := id == ""
	if isNew {
		id = vault.NewID()
	}
	entry := localProfile{
		ID:      id,
		Name:    name,
		Command: cmd,
		Dir:     dir,
		Env:     env,
	}
	replaced := false
	for i := range profiles {
		if profiles[i].ID == id {
			profiles[i] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		profiles = append(profiles, entry)
	}
	next.LocalProfiles = profiles
	if err := a.saveLocal(next); err != nil {
		p.lpErr.Set(err.Error())
		return
	}
	a.cancelLocalProfileEdit()
	if isNew {
		a.toast(ui.Toast{Title: locales.LocalProfileAdded(name)})
	} else {
		a.toast(ui.Toast{Title: locales.LocalProfileSaved(name)})
	}
}

func (a *app) deleteLocalProfile(id string) {
	next := a.local
	removedName := ""
	profiles := make([]localProfile, 0, len(next.LocalProfiles))
	for _, prof := range next.LocalProfiles {
		if prof.ID == id {
			removedName = prof.Name
			continue
		}
		profiles = append(profiles, prof)
	}
	if removedName == "" {
		return
	}
	next.LocalProfiles = profiles
	if next.DefaultLocalProfileID == id {
		next.DefaultLocalProfileID = ""
	}
	if err := a.saveLocal(next); err != nil {
		a.settingsPanel.err.Set(err.Error())
		return
	}
	if a.settingsPanel.lpID.Peek() == id {
		a.cancelLocalProfileEdit()
	}
	a.toast(ui.Toast{Title: locales.LocalProfileDeleted(removedName)})
}

func (a *app) setDefaultLocalProfile(id string) {
	next := a.local
	next.DefaultLocalProfileID = id
	if err := a.saveLocal(next); err != nil {
		a.settingsPanel.err.Set(err.Error())
	}
}

func (a *app) pickLocalProfileDir() {
	p := &a.settingsPanel
	if a.chooseProfileDir == nil || p.lpPickingDir {
		return
	}
	p.lpPickingDir = true
	choose := a.chooseProfileDir
	vctx := a.vaultContext()
	go func() {
		dir, err := choose()
		a.post(func() {
			p.lpPickingDir = false
			if vctx.Err() != nil || !a.vaultOpen() || !p.open.Peek() {
				return
			}
			if err != nil {
				p.lpErr.Set(locales.LocalProfilePickDirFailed())
				return
			}
			dir = strings.TrimSpace(dir)
			if dir == "" {
				return
			}
			info, statErr := os.Stat(dir)
			if statErr != nil || !info.IsDir() {
				p.lpErr.Set(locales.LocalProfileDirInvalid(dir))
				return
			}
			p.lpErr.Set("")
			p.lpDir.Set(dir)
		})
	}()
}

// localProfileMenu 构造新建本机终端 Profile 快捷菜单（供标签栏下拉与侧栏 + 菜单复用）。
func (a *app) localProfileMenu(m *ui.Menu) {
	styleGlassMenu(m)
	defID := a.local.DefaultLocalProfileID
	sysLabel := locales.LocalProfileSystemDefault()
	if defID == "" {
		sysLabel = "✓ " + sysLabel
	}
	m.Item(sysLabel).OnClick(func() {
		a.openLocalTerminalWithProfile(nil)
	})
	for _, prof := range a.local.LocalProfiles {
		cp := *cloneLocalProfile(&prof)
		label := cp.Name
		if cp.ID == defID {
			label = "✓ " + label
		}
		m.Item(label).OnClick(func() {
			a.openLocalTerminalWithProfile(&cp)
		})
	}
	m.Separator()
	m.Item(locales.LocalProfileManage()).OnClick(func() {
		a.openSettingsAt(settingsTabTerminal, false)
	})
}

func (a *app) settingsLocalProfilesSection() {
	p := &a.settingsPanel
	presets := detectLocalShellPresets()
	profilesMemo := ui.NewMemoFunc(func() []localProfile {
		return slices.Clone(a.localSig.Get().LocalProfiles)
	}, nil)
	defaultChoices := func(list []localProfile) (ids, labels []string) {
		ids = make([]string, 0, len(list)+1)
		labels = make([]string, 0, len(list)+1)
		ids = append(ids, "")
		labels = append(labels, locales.LocalProfileSystemDefault())
		for _, prof := range list {
			ids = append(ids, prof.ID)
			labels = append(labels, prof.Name)
		}
		return ids, labels
	}

	ui.Column().Style(design.ConfigGroup, style.Gap(10)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
				ui.Text(locales.LocalProfileSectionTitle()).Style(style.FontWeight(600))
				ui.Text(locales.LocalProfileSectionDesc()).Style(design.TextMutedStyle, design.TextSmallStyle)
			})
			design.Button(locales.LocalProfileAdd()).Key("lpAddBtn").OnClick(a.startAddLocalProfile)
		})

		ui.Show(func() bool { return len(profilesMemo.Get()) > 0 }, func() {
			initIDs, initLabels := defaultChoices(a.localSig.Peek().LocalProfiles)
			selectedLabel := ui.NewSignal(initLabels[indexOr(initIDs, a.localSig.Peek().DefaultLocalProfileID, 0)])
			ui.Watch(func() string {
				ids, lbls := defaultChoices(profilesMemo.Get())
				return lbls[indexOr(ids, a.localSig.Get().DefaultLocalProfileID, 0)]
			}, func(cur, _ string) {
				selectedLabel.Set(cur)
			})
			optionsFn := func() []string {
				_, lbls := defaultChoices(profilesMemo.Get())
				return lbls
			}
			ui.Field(locales.LocalProfileDefaultLabel(), func() {
				ui.Select(selectedLabel, optionsFn).Key("lpDefaultSelect").OnChange(func() {
					ids, lbls := defaultChoices(a.localSig.Peek().LocalProfiles)
					if idx := slices.Index(lbls, selectedLabel.Peek()); idx >= 0 {
						a.setDefaultLocalProfile(ids[idx])
					}
				})
			}).Description(locales.LocalProfileDefaultHint())

			ui.Column().Style(style.Gap(4)).Children(func() {
				ui.For(profilesMemo, func(prof localProfile) string { return prof.ID }, func(prof localProfile) {
					profID := prof.ID
					currentProfile := func() localProfile {
						for _, x := range profilesMemo.Get() {
							if x.ID == profID {
								return x
							}
						}
						return prof
					}
					peekProfile := func() localProfile {
						if x, ok := a.localProfileByID(profID); ok {
							return x
						}
						return prof
					}
					isDefault := func() bool { return a.localSig.Get().DefaultLocalProfileID == profID }
					ui.Row().Key("lpRow:"+profID).Style(
						style.Align(style.Center), style.Gap(6), style.Padding(6, 8),
						style.Radius(design.RadiusRow), style.Background(design.ColorRailControl),
					).Children(func() {
						ui.Icon(design.Icon("terminal")).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
							ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
								ui.Text(func() string { return currentProfile().Name }).Style(style.FontWeight(500), style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0))
								ui.Show(isDefault, func() {
									chip(locales.LocalProfileDefaultBadge(), style.Palette.Accent, design.ColorAccentSoft)
								})
							})
							ui.Text(func() string { return localProfileSummary(currentProfile()) }).Style(style.FontSize(design.TextSmall-0.5), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"))
						})
						design.Button(locales.LocalProfileOpenBtn()).Key("lpOpen:"+profID).
							Label(func() string { return locales.LocalProfileOpenNamed(currentProfile().Name) }).
							Tooltip(func() string { return locales.LocalProfileOpenNamed(currentProfile().Name) }).
							Style(style.Height(24), style.PaddingX(8), style.FontSize(design.TextSmall-0.5)).
							OnClick(func() {
								cp := peekProfile()
								a.openLocalTerminalWithProfile(&cp)
							})
						ui.ButtonBase().Key("lpEdit:"+profID).
							Label(func() string { return locales.LocalProfileEditNamed(currentProfile().Name) }).Tooltip(locales.Edit()).
							Style(style.Width(24), style.Height(24), style.Align(style.Center), style.Justify(style.Center), style.Radius(4), design.Hover, style.Hover(style.Background(design.ColorHover))).
							OnClick(func() { a.editLocalProfile(peekProfile()) }).
							Children(func() {
								ui.Icon(design.Icon("pencil")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
							})
						ui.ButtonBase().Key("lpDelete:"+profID).
							Label(func() string { return locales.LocalProfileDeleteNamed(currentProfile().Name) }).Tooltip(locales.Delete()).
							Style(style.Width(24), style.Height(24), style.Align(style.Center), style.Justify(style.Center), style.Radius(4), design.Hover, style.Hover(style.Background(design.ColorDangerSoft))).
							OnClick(func() { a.deleteLocalProfile(profID) }).
							Children(func() {
								ui.Icon(design.Icon("trash-2")).Style(style.FontSize(12), style.TextColor(design.ColorDanger))
							})
					})
				})
			})
		}, func() {
			ui.Show(func() bool { return !p.lpEditing.Get() }, func() {
				ui.Text(locales.LocalProfileEmptyHint()).Style(design.TextMutedStyle, design.TextSmallStyle)
			})
		})

		ui.Show(p.lpEditing, func() {
			ui.Column().Key("lpEditor").Style(style.Gap(10), style.Padding(12), style.Radius(design.RadiusRow), style.Background(design.ColorHover)).Children(func() {
				ui.Text(func() string {
					if p.lpID.Get() != "" {
						return locales.LocalProfileEditTitle()
					}
					return locales.LocalProfileAddTitle()
				}).Style(style.FontWeight(600))
				ui.Field(locales.LocalProfileNameLabel(), func() {
					ui.TextInput(p.lpName).Placeholder(locales.LocalProfileNamePlaceholder()).OnSubmit(a.saveLocalProfile).Key("lpNameInput")
				})
				if len(presets) > 0 {
					ui.Field(locales.LocalProfilePresetsLabel(), func() {
						ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
							for _, preset := range presets {
								pr := preset
								formChipButton("lpPreset:"+pr.Label, pr.Label, pr.Label,
									func() bool { return strings.TrimSpace(p.lpCmd.Get()) == formatCommandArgs(pr.Command) },
									func() {
										p.lpCmd.Set(formatCommandArgs(pr.Command))
										if strings.TrimSpace(p.lpName.Peek()) == "" {
											p.lpName.Set(pr.Label)
										}
									},
								)
							}
						})
					})
				}
				ui.Field(locales.LocalProfileCmdLabel(), func() {
					ui.TextInput(p.lpCmd).Placeholder(locales.LocalProfileCmdPlaceholder()).OnSubmit(a.saveLocalProfile).Key("lpCmdInput").
						Style(style.Font(design.FontTerminal), style.FontSize(design.TextSmall))
				}).Description(locales.LocalProfileCmdHint())
				ui.Field(locales.LocalProfileDirLabel(), func() {
					ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
						ui.TextInput(p.lpDir).Placeholder(locales.LocalProfileDirPlaceholder()).OnSubmit(a.saveLocalProfile).Key("lpDirInput").
							Style(style.Grow(1), style.MinWidth(0))
						design.Button(locales.LocalProfilePickDir()).Key("lpPickDirBtn").OnClick(a.pickLocalProfileDir)
					})
				})
				ui.Field(locales.LocalProfileEnvLabel(), func() {
					ui.TextArea(p.lpEnv).Placeholder(locales.LocalProfileEnvPlaceholder()).Key("lpEnvInput").
						Style(style.Height(64), style.Font(design.FontTerminal), style.FontSize(design.TextSmall))
				}).Description(locales.LocalProfileEnvHint())
				ui.Show(func() bool { return p.lpErr.Get() != "" }, func() {
					ui.Text(p.lpErr).Key("lpErr").Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.Danger))
				})
				ui.Row().Style(style.Gap(8), style.Justify(style.End)).Children(func() {
					design.Button(locales.LocalProfileCancelEdit()).Key("lpCancelBtn").OnClick(a.cancelLocalProfileEdit)
					design.PrimaryButton(locales.LocalProfileSave()).Key("lpSaveBtn").OnClick(a.saveLocalProfile)
				})
			})
		})
	})
}
