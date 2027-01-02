//go:build !android && !ios

// Serval 是一个轻量的原生 SSH 客户端。main 只负责组装窗口和应用状态。
package main

import (
	"log"
	"os"
	"os/user"
	"path/filepath"
	"sync/atomic"

	"serval/design"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// configDir 返回配置目录。SERVAL_CONFIG_DIR 用于测试，避免把测试主机写入真实配置。
func configDir() string {
	if dir := os.Getenv("SERVAL_CONFIG_DIR"); dir != "" {
		return dir
	}
	base, err := os.UserConfigDir()
	if err != nil {
		log.Fatal(err)
	}
	return filepath.Join(base, "Serval")
}

// vibrancyFor 返回窗口应使用的毛玻璃材质。系统开启“减少透明度”时完全不用毛玻璃：
// 这个设置是给需要更高对比度、看半透明背景吃力的用户准备的。
// MyGo 的控件主题不会自动跟随这个设置，所以要自己处理。
func vibrancyFor(reduceTransparency bool) mygo.Vibrancy {
	if reduceTransparency {
		return mygo.VibrancyNone
	}
	return mygo.VibrancySidebar
}

// installPlatformHooks 接入同步目录监听、防休眠、任务栏/Dock 进度条、锁屏/休眠自动锁定以及网络恢复探测。
func installPlatformHooks(a *app, win *mygo.Window) func() {
	a.watchSyncDir = mygoWatchSyncDir
	a.keepAwake = mygo.Power.KeepAwake
	if win != nil {
		a.setProgressBar = win.SetProgressBar
	}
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
		a.clearProgressBar()
		a.watchSyncDir = nil
		a.keepAwake = nil
		a.setProgressBar = nil
	}
}

func main() {
	mygo.Updater.JudgeStart()
	design.RegisterFonts()

	var knownHosts []string
	if home, err := os.UserHomeDir(); err == nil {
		knownHosts = []string{filepath.Join(home, ".ssh", "known_hosts")}
	}
	localUser := ""
	if u, err := user.Current(); err == nil {
		localUser = u.Username
	}
	opts := appBootstrapOptions{
		ConfigDir:      configDir(),
		KnownHosts:     knownHosts,
		Device:         mygoDeviceStore{},
		LocalUser:      localUser,
		RestoreSession: true,
		ProbeHosts:     true,
	}
	a, err := bootstrapApp(opts)
	if err != nil {
		log.Fatal(err)
	}
	installSystemDialogs(a)
	a.updater = mygoAppUpdater{}

	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:         "Serval",
			Width:         1180,
			Height:        720,
			MinWidth:      760,
			MinHeight:     420,
			StateKey:      "main",
			TitleBarStyle: mygo.TitleBarHidden,
			// 侧栏和标签栏透出系统的毛玻璃；不支持的平台上看到的是窗口的底色渐变。
			Vibrancy: vibrancyFor(mygo.Theme.Preferences().ReduceTransparency),
			Content:  ui.View(a.view),
		})
		installWindowDragHooks(a, win)
		// 用户在系统设置里切换“减少透明度”时立刻跟着变，不用重启应用。
		stop := mygo.Theme.OnUpdated(func() {
			win.SetVibrancy(vibrancyFor(mygo.Theme.Preferences().ReduceTransparency))
		})
		stopPlatform := installPlatformHooks(a, win)
		startAppLifecycle(a, win.Update, mygo.Power.IdleTime, opts)
		stopDesktop := installDesktopIntegration(a, win)
		win.OnClosed(func() {
			stopPlatform()
			stopDesktop()
			stop()
			shutdownApp(a)
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
