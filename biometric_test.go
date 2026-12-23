package main

import (
	"errors"
	"sync"
	"testing"

	"serval/core/vault"
	"serval/locales"

	"github.com/egoist/mygo"
)

type presenceMemDevice struct {
	mu               sync.Mutex
	m                map[string][]byte
	getCalls         int
	promptCalls      int
	setPresenceCalls int
	setPresenceErr   error
	promptErr        error
	lastPromptReason string
}

func (s *presenceMemDevice) Get(key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if key != "serval-secrets-probe" {
		s.getCalls++
	}
	v, ok := s.m[key]
	if !ok {
		return nil, mygo.ErrSecretNotFound
	}
	return v, nil
}

func (s *presenceMemDevice) Set(key string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[key] = append([]byte(nil), value...)
	return nil
}

func (s *presenceMemDevice) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, key)
	return nil
}

func (s *presenceMemDevice) SetWithPresence(key string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setPresenceCalls++
	if s.setPresenceErr != nil {
		return s.setPresenceErr
	}
	s.m[key] = append([]byte(nil), value...)
	return nil
}

func (s *presenceMemDevice) GetWithPrompt(key, reason string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.promptCalls++
	s.lastPromptReason = reason
	if s.promptErr != nil {
		return nil, s.promptErr
	}
	v, ok := s.m[key]
	if !ok {
		return nil, mygo.ErrSecretNotFound
	}
	return v, nil
}

func (s *presenceMemDevice) counts() (gets, prompts, setPresence int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getCalls, s.promptCalls, s.setPresenceCalls
}

func TestBiometricUnlockLifecycleAndGuards(t *testing.T) {
	h := newHarness(t)
	pd := &presenceMemDevice{m: map[string][]byte{}}
	h.a.device = pd
	h.a.probeDeviceSecrets()
	h.a.rememberOnDevice(true)
	h.tt.Frame()

	// 1. 不支持用户验证时应优雅回滚并提示
	pd.setPresenceErr = errors.ErrUnsupported
	h.a.openSettingsAt(settingsTabSecurity, false)
	h.tt.Frame()
	h.click(locales.SetBiometricUnlock())
	h.tt.Frame()
	if h.a.local.BiometricUnlock || h.a.settingsPanel.biometricUnlock.Peek() {
		t.Fatal("ErrUnsupported 时生物识别解锁应回滚为关闭")
	}
	if !h.tt.HasText(locales.SetBiometricUnsupported()) {
		t.Fatalf("应展示不支持生物识别的提示: %q", h.tt.Texts())
	}

	// 2. 开启生物识别解锁并验证持久化
	pd.setPresenceErr = nil
	h.click(locales.SetBiometricUnlock())
	h.tt.Frame()
	if !h.a.local.BiometricUnlock {
		t.Fatal("生物识别解锁应已开启")
	}
	loaded, err := loadDeviceSettings(h.a.devicePath)
	if err != nil || !loaded.BiometricUnlock {
		t.Fatalf("BiometricUnlock 应持久化到 device.json: err=%v loaded=%+v", err, loaded)
	}
	_, _, spCalls := pd.counts()
	if spCalls != 2 {
		t.Fatalf("SetWithPresence 调用次数 = %d, want 2", spCalls)
	}

	// 3. 防误弹窗：重新打开设置与锁定保险库期间都不应调用 Get()
	getsBefore, promptsBefore, _ := pd.counts()
	h.a.openSettingsAt(settingsTabSecurity, false)
	h.tt.Frame()
	h.a.lockVault()
	h.tt.Frame()
	if h.a.vault.State() != vault.Locked {
		t.Fatal("保险库应处于锁定状态")
	}
	if h.a.unlockWithRemembered() {
		t.Fatal("启用生物识别时 unlockWithRemembered 不应直接自动解锁")
	}
	getsAfter, promptsAfter, _ := pd.counts()
	if getsAfter != getsBefore || promptsAfter != promptsBefore {
		t.Fatalf("探测/锁定/启动检查不应触发 Get 或 Prompt: before=(%d,%d) after=(%d,%d)", getsBefore, promptsBefore, getsAfter, promptsAfter)
	}

	// 4. 用户取消验证：保持锁定并显示温和提示
	pd.promptErr = mygo.ErrSecretCanceled
	h.click(locales.BiometricUnlockButton())
	h.pump("等待取消验证反馈", func() bool {
		return !h.a.unlock.busy.Peek() && h.a.unlock.err.Peek() == locales.BiometricUnlockCanceled()
	})
	if h.a.vault.State() != vault.Locked || !h.a.local.BiometricUnlock {
		t.Fatal("取消验证应保持锁定且不关闭生物识别设置")
	}

	// 5. 生物识别验证通过：异步解锁成功
	pd.promptErr = nil
	h.click(locales.BiometricUnlockButton())
	h.pump("生物识别异步解锁", func() bool {
		return h.a.vault.State() == vault.Unlocked && !h.a.unlock.busy.Peek()
	})
	if pd.lastPromptReason != locales.BiometricUnlockReason() {
		t.Fatalf("Prompt reason = %q, want %q", pd.lastPromptReason, locales.BiometricUnlockReason())
	}

	// 6. 凭据失效：删除损坏条目并关闭 BiometricUnlock，提示用主密码解锁
	h.a.lockVault()
	h.tt.Frame()
	pd.promptErr = mygo.ErrSecretInvalidated
	h.click(locales.BiometricUnlockButton())
	h.pump("生物识别凭据失效", func() bool {
		return !h.a.unlock.busy.Peek() && h.a.unlock.err.Peek() == locales.BiometricUnlockInvalidated()
	})
	if h.a.local.BiometricUnlock {
		t.Fatal("ErrSecretInvalidated 后应关闭 BiometricUnlock")
	}
	if _, exists := pd.m[rememberedKeyName(h.a.vault.ID())]; exists {
		t.Fatal("ErrSecretInvalidated 后应删除损坏的安全存储条目")
	}

	// 7. 取消“记住主密码”联动关闭 BiometricUnlock
	h.a.unlock.password.Set(masterPassword)
	h.a.submitUnlock()
	h.pump("主密码解锁", func() bool { return h.a.vault.State() == vault.Unlocked })
	h.a.rememberOnDevice(true)
	if !h.a.setBiometricUnlock(true) {
		t.Fatal("应能重新开启生物识别解锁")
	}
	h.a.rememberOnDevice(false)
	if h.a.local.BiometricUnlock {
		t.Fatal("取消记住主密码应联动关闭 BiometricUnlock")
	}
}
