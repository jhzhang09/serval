package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"serval/core/vault"
	"serval/locales"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// appBootstrapOptions 定义跨端（桌面 / 移动端）共享的应用初始化参数，
// 避免 core 之外的引导逻辑硬编码桌面专属的 os.UserConfigDir 或 ~/.ssh/known_hosts。
type appBootstrapOptions struct {
	ConfigDir      string
	KnownHosts     []string
	Device         deviceStore
	LocalUser      string
	RestoreSession bool
	ProbeHosts     bool
}

// bootstrapApp 创建 app 实例并完成保险库打开、本机设置加载与自动解锁尝试。
// 调用方（桌面 main 或未来移动端入口）只需传入平台专属的目录、安全存储与参数。
func bootstrapApp(opts appBootstrapOptions) (*app, error) {
	a := newApp()
	if len(opts.KnownHosts) > 0 {
		a.knownHosts = append([]string(nil), opts.KnownHosts...)
	}
	// 全部用户数据在保险库里（见 docs/storage.md）。系统安全存储只用来“在这台设备上记住”保险库密钥。
	device, err := vault.DeviceID(filepath.Join(opts.ConfigDir, "device-id"))
	if err != nil {
		return nil, fmt.Errorf("%s", locales.MainCreateDeviceIDFailed(err.Error()))
	}
	if a.vault, err = vault.Open(filepath.Join(opts.ConfigDir, "vault.json"), device); err != nil {
		// 打不开时不能新建一个空保险库覆盖它，宁可不启动。
		return nil, fmt.Errorf("%s", locales.MainOpenVaultFailed(err.Error()))
	}
	a.syncAIAuditLogPath()
	a.devicePath = filepath.Join(opts.ConfigDir, "device.json")
	a.device = opts.Device
	a.probeDeviceSecrets()
	a.loadLocal()
	if !a.unlockWithRemembered() {
		a.reload() // 未加密时直接读出；锁定时 reload 什么都读不到，界面显示解锁页面
	} else {
		a.migrateAIKey()
	}
	a.unlock.remember.Set(a.deviceAvailable())
	a.localUser = opts.LocalUser
	return a, nil
}

// startAppLifecycle 在窗口/界面就绪后挂载主线程派发函数并启动后台任务。
func startAppLifecycle(a *app, post func(func()), idleTime func() time.Duration, opts appBootstrapOptions) {
	// 后台任务的结果都通过 post 回到主线程，再修改界面状态。
	a.setPost(post)
	a.idleTime = idleTime
	if a.updater != nil {
		if ver := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(a.updater.RolledBack()), "v"), "V"); ver != "" {
			a.toast(ui.Toast{
				ID:          "update-rollback",
				Title:       locales.UpdateRolledBackTitle(ver),
				Description: locales.UpdateRolledBackDesc(),
				Type:        "error",
				Timeout:     10 * time.Second,
			})
		}
	}
	a.startAutoLock()
	a.onVaultReady()
	if a.vault.State() != vault.Locked {
		if opts.RestoreSession {
			a.restoreSession()
		}
	} else if a.canBiometricUnlock() {
		a.unlockWithBiometric()
	}
	if opts.ProbeHosts {
		a.probeAllHosts(false)
	}
}

// shutdownApp 停止后台循环、刷新未落盘的 AI 会话并关闭活动终端连接。
func shutdownApp(a *app) {
	a.stopAutoLock()
	a.stopSyncLoop()
	a.stopSyncDir()
	a.flushAIConversationsOnExit()
	a.flushCmdHistory(false)
	a.stopAllRecordings()
	a.castPlay.reset()
	a.stopSSHAgent()
	a.teardownDesktopIntegration()
	a.releaseKeepAwake()
	a.releaseKeepRunning()
	a.clearProgressBar()
	a.resetVaultContext()
	a.setPost(nil)
	termsClosed := a.closeAllNotify()
	select {
	case <-termsClosed:
	case <-time.After(1500 * time.Millisecond):
	}
	terminal.WaitClosed(2500 * time.Millisecond)
}

// mygoDeviceStore 适配 mygo.Secrets 到 deviceStore / presenceDeviceStore 接口。
type mygoDeviceStore struct{}

func (mygoDeviceStore) Get(key string) ([]byte, error)   { return mygo.Secrets.Get(key) }
func (mygoDeviceStore) Set(key string, val []byte) error { return mygo.Secrets.Set(key, val) }
func (mygoDeviceStore) Delete(key string) error          { return mygo.Secrets.Delete(key) }

func (mygoDeviceStore) SetWithPresence(key string, val []byte) error {
	return mygo.Secrets.Set(key, val, mygo.SecretOptions{
		ThisDeviceOnly: true,
		Presence:       mygo.SecretPresenceUser,
	})
}

func (mygoDeviceStore) GetWithPrompt(key, reason string) ([]byte, error) {
	return mygo.Secrets.Prompt(reason).Get(key)
}
