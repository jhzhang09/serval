//go:build android || ios

// Serval 移动端入口（Android / iOS）。
// 使用沙盒目录 mygo.App.Path(mygo.PathUserData) 存放保险库与本机配置，
// 不依赖桌面专属的 os.UserConfigDir、~/.ssh/known_hosts、系统托盘或本地 PTY。
package main

import (
	"log"
	"os"
	"path/filepath"
	"sync/atomic"

	"serval/design"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func mobileConfigDir() string {
	if dir, err := mygo.App.Path(mygo.PathUserData); err == nil && dir != "" {
		return dir
	}
	return filepath.Join(os.TempDir(), "Serval")
}

// installMobilePlatformHooks 接入移动端电源、网络、后台保活（KeepRunning）与触感反馈钩子。
func installMobilePlatformHooks(a *app) func() {
	a.keepAwake = mygo.Power.KeepAwake
	a.keepRunning = mygo.Power.KeepRunning
	a.openURL = mygo.Shell.OpenExternal
	a.hapticLight = mygo.Haptics.Light
	a.hapticSelection = mygo.Haptics.Selection

	var netOnline atomic.Bool
	netOnline.Store(mygo.Network.Status().Online)
	offLock := mygo.Power.OnLockScreen(func() { a.post(a.handleSystemLockOrSuspend) })
	offSuspend := mygo.Power.OnSuspend(func() { a.post(a.handleSystemLockOrSuspend) })
	offResume := mygo.Power.OnResume(func() { a.post(a.handleNetworkOrResume) })
	offNet := mygo.Network.OnChanged(func(st mygo.NetworkStatus) {
		prev := netOnline.Swap(st.Online)
		if !prev && st.Online {
			a.post(a.handleNetworkOrResume)
		}
	})
	return func() {
		offLock()
		offSuspend()
		offResume()
		offNet()
		a.releaseKeepAwake()
		a.releaseKeepRunning()
		a.keepAwake = nil
		a.keepRunning = nil
		a.hapticLight = nil
		a.hapticSelection = nil
	}
}

func main() {
	design.RegisterFonts()

	mygo.App.WhenReady(func() {
		opts := appBootstrapOptions{
			ConfigDir:      mobileConfigDir(),
			KnownHosts:     nil,
			Device:         mygoDeviceStore{},
			LocalUser:      "",
			RestoreSession: false,
			ProbeHosts:     false,
		}
		a, err := bootstrapApp(opts)
		if err != nil {
			log.Fatal(err)
		}
		a.mobileMode = true

		win := mygo.NewWindow(mygo.WindowOptions{
			Title:   "Serval",
			Content: ui.View(a.mobileView),
		})
		stopPlatform := installMobilePlatformHooks(a)
		startAppLifecycle(a, win.Update, nil, opts)
		win.OnClosed(func() {
			stopPlatform()
			shutdownApp(a)
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
