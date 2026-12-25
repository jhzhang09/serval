package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"serval/core/engine"
	"serval/core/hosts"
	"serval/design"
	"serval/locales"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type tailscaleState struct {
	open       *ui.Signal[bool]
	loading    *ui.Signal[bool]
	err        *ui.Signal[string]
	filter     *ui.Signal[string]
	onlineOnly *ui.Signal[bool]
	username   *ui.Signal[string]
	peers      *ui.Signal[[]engine.TailscalePeer]
	gen        int
}

func (s *tailscaleState) init() {
	if s.open != nil {
		return
	}
	s.open = ui.NewSignal(false)
	s.loading = ui.NewSignal(false)
	s.err = ui.NewSignal("")
	s.filter = ui.NewSignal("")
	s.onlineOnly = ui.NewSignal(true)
	s.username = ui.NewSignal("")
	s.peers = ui.NewSignalFunc[[]engine.TailscalePeer](nil, nil)
}

func (s *tailscaleState) reset() {
	s.init()
	s.gen++
	s.open.Set(false)
	s.loading.Set(false)
	s.err.Set("")
	s.filter.Set("")
	s.peers.Set(nil)
}

func (a *app) openTailscale() {
	s := &a.tailscale
	s.init()
	if strings.TrimSpace(s.username.Peek()) == "" {
		s.username.Set(a.localUser)
	}
	s.filter.Set("")
	s.err.Set("")
	s.open.Set(true)
	a.refreshTailscale()
}

func (a *app) refreshTailscale() {
	s := &a.tailscale
	s.init()
	s.gen++
	gen := s.gen
	s.loading.Set(true)
	s.err.Set("")
	runner := a.runTailscaleStatus
	if runner == nil {
		runner = engine.RunTailscaleStatus
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		raw, err := runner(ctx)
		cancel()
		var status engine.TailscaleStatus
		if err == nil {
			status, err = engine.ParseTailscaleStatusJSON(raw)
		}
		a.post(func() {
			if gen != s.gen || !s.open.Peek() {
				return
			}
			s.loading.Set(false)
			if err != nil {
				s.peers.Set(nil)
				switch {
				case errors.Is(err, engine.ErrTailscaleNotInstalled):
					s.err.Set(locales.TailscaleNotInstalled())
				case errors.Is(err, engine.ErrTailscaleNotRunning):
					s.err.Set(locales.TailscaleNotRunning())
				default:
					s.err.Set(locales.TailscaleLoadFailed(err.Error()))
				}
				return
			}
			if status.BackendState != "" && !strings.EqualFold(status.BackendState, "Running") {
				s.peers.Set(status.Peers)
				s.err.Set(locales.TailscaleBackendNotRunning(status.BackendState))
				return
			}
			s.peers.Set(status.Peers)
		})
	}()
}

func (a *app) hostFromTailscalePeer(peer engine.TailscalePeer) hosts.Host {
	name := strings.TrimSpace(peer.HostName)
	if name == "" {
		name = peer.TailscaleIP
	}
	user := strings.TrimSpace(a.tailscale.username.Peek())
	if user == "" {
		user = a.localUser
	}
	return hosts.Host{
		ID:      "temp:ts:" + peer.ID,
		Name:    name,
		Address: peer.TailscaleIP,
		Port:    22,
		User:    user,
		Group:   "Tailscale",
		Distro:  peer.Distro,
	}
}

func (a *app) tailscaleDialog() {
	s := &a.tailscale
	s.init()
	winSize := ui.Current().Size()
	a.sheet(s.open, 560, 20, s.reset, func() {
		ui.Column().Style(style.Gap(12), style.MaxHeight(func() float32 {
			return max(min(winSize.Get().Height-100, 560), 260)
		})).Children(func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Icon(design.Icon("radar")).Style(style.FontSize(16), style.TextColor(style.Palette.Accent))
				ui.Text(locales.TailscaleTitle()).Style(style.FontWeight(600), style.FontSize(design.TextHeading), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
				iconButton("refresh-cw", locales.ViewRefresh(), a.refreshTailscale)
				iconButton("x", locales.Done(), s.reset)
			})
			ui.Text(locales.TailscaleDesc()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.TextInput(s.filter).Search().Placeholder(locales.TailscaleFilterPlaceholder()).Key("tailscaleFilter").Style(style.Grow(1), style.MinWidth(0))
				ui.Row().Style(style.Gap(6), style.Align(style.Center), style.NoShrink(true)).Children(func() {
					ui.Text(locales.TailscaleUserLabel()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
					ui.TextInput(s.username).Placeholder(a.localUser).Key("tailscaleUser").Style(style.Width(104))
				})
			})
			ui.Checkbox(s.onlineOnly, locales.TailscaleOnlineOnly()).Key("tailscaleOnlineOnly")
			ui.Show(s.loading, func() {
				ui.Text(locales.TailscaleLoading()).Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
			})
			ui.Show(func() bool { return s.err.Get() != "" }, func() {
				ui.Box().Key("tailscaleError").Style(style.Padding(10, 12), style.Radius(design.RadiusRow), style.Background(design.ColorDangerSoft)).Children(func() {
					ui.Text(s.err).Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorDanger))
				})
			})
			filtered := ui.NewMemoFunc(func() []engine.TailscalePeer {
				q := strings.ToLower(strings.TrimSpace(s.filter.Get()))
				onlyOn := s.onlineOnly.Get()
				var out []engine.TailscalePeer
				for _, peer := range s.peers.Get() {
					if onlyOn && !peer.Online {
						continue
					}
					if q != "" &&
						!strings.Contains(strings.ToLower(peer.HostName), q) &&
						!strings.Contains(strings.ToLower(peer.DNSName), q) &&
						!strings.Contains(strings.ToLower(peer.TailscaleIP), q) &&
						!strings.Contains(strings.ToLower(peer.OS), q) {
						continue
					}
					out = append(out, peer)
				}
				return out
			}, nil)
			ui.ScrollView().Key("tailscaleScroll").Style(style.Grow(1), style.MinHeight(120)).Children(func() {
				ui.Show(func() bool { return !s.loading.Get() && len(filtered.Get()) == 0 && s.err.Get() == "" }, func() {
					ui.Text(locales.TailscaleEmpty()).Key("tailscaleEmpty").Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted), style.Padding(12, 4))
				})
				ui.Column().Style(style.Gap(4)).Children(func() {
					ui.For(filtered, func(p engine.TailscalePeer) string { return p.ID }, func(peer engine.TailscalePeer) {
						dotColor := design.ColorTextFaint
						if peer.Online {
							dotColor = design.ColorLive
						}
						sub := peer.TailscaleIP
						if peer.DNSName != "" {
							sub = fmt.Sprintf("%s · %s", peer.TailscaleIP, peer.DNSName)
						}
						ui.Row().Key("tsPeer:"+peer.ID).
							Style(style.Padding(8, 10), style.Gap(8), style.Align(style.Center), style.Radius(design.RadiusRow), design.Hover, hoverBgAttr).
							Children(func() {
								ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(dotColor), style.NoShrink(true))
								ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
									ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
										ui.Text(peer.HostName).Style(style.FontWeight(600), style.FontSize(design.TextSmall), style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0))
										if peer.OS != "" {
											chip(peer.OS, style.Palette.TextMuted, design.ColorChip)
										}
									})
									ui.Text(sub).Tooltip(sub).Style(style.Font(design.FontTerminal), style.FontSize(design.TextSmall-1), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Ellipsis("…"))
								})
								design.Button(locales.TailscaleSaveHost()).Key("tsSave:"+peer.ID).
									Style(style.Height(24), style.Padding(0, 8), style.NoShrink(true)).
									OnClick(func() {
										h := a.hostFromTailscalePeer(peer)
										s.reset()
										a.openSaveHost(h)
									})
								design.PrimaryButton(locales.TailscaleConnect()).Key("tsConnect:"+peer.ID).
									Style(style.Height(24), style.Padding(0, 10), style.NoShrink(true)).
									OnClick(func() {
										h := a.hostFromTailscalePeer(peer)
										s.reset()
										a.open(h)
									})
							})
					})
				})
			})
		})
	})
}
