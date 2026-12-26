package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/egoist/mygo/ui"
	"os"
	"os/user"
	"path/filepath"
	"serval/core/hosts"
	"serval/core/keys"
	"serval/core/vault"
	"serval/locales"
	"slices"
	"strings"
	"time"
)

// 密钥面板的页面。
const (
	keyList = iota
	keyAdd
	keyDetail
	keyDeploy
)

// 查看、复制或导出敏感密钥材料前待执行的操作类型。
const (
	keyActionNone = iota
	keyActionRevealPrivate
	keyActionCopyPrivate
	keyActionExportPrivate
	keyActionRevealPass
	keyActionCopyPass
)

type keyDeployState int

const (
	deployQueued keyDeployState = iota
	deployRunning
	deployAdded
	deployExists
	deployFailed
	deployCanceled
)

type keyDeployItem struct {
	HostID   string
	HostName string
	State    keyDeployState
	Err      string
}

type keyGenOption struct {
	index int
	kind  string
	key   string
	title string
	badge string
	desc  string
}

func keyGenOptions() []keyGenOption {
	return []keyGenOption{
		{
			index: 0,
			kind:  keys.Ed25519,
			key:   "keyType:ed25519",
			title: "Ed25519",
			badge: locales.KeyGenBadgeRecommended(),
			desc:  locales.KeyGenDescEd25519(),
		},
		{
			index: 1,
			kind:  keys.MLDSA44Ed25519,
			key:   "keyType:mldsa44-ed25519",
			title: "ML-DSA-44 + Ed25519",
			badge: locales.KeyGenBadgePQRecommended(),
			desc:  locales.KeyGenDescMLDSA44(),
		},
		{
			index: 2,
			kind:  keys.MLDSA87,
			key:   "keyType:mldsa-87",
			title: "ML-DSA-87",
			badge: "NIST L5",
			desc:  locales.KeyGenDescMLDSA87(),
		},
		{
			index: 3,
			kind:  keys.RSA4096,
			key:   "keyType:rsa4096",
			title: "RSA 4096",
			badge: locales.KeyGenBadgeLegacy(),
			desc:  locales.KeyGenDescRSA4096(),
		},
	}
}

func keyGenKind(idx int) string {
	for _, opt := range keyGenOptions() {
		if opt.index == idx {
			return opt.kind
		}
	}
	return keys.Ed25519
}

const (
	deployGroupAll       = "__all__"
	deployGroupUngrouped = "__none__"
)

// maxKeyFile 是私钥文件的大小上限。正常的私钥只有几 KB，选错了大文件时直接拒绝。
const maxKeyFile = 64 << 10

// keyPanel 是“密钥”面板：管理保险库里的私钥、查看导出与批量部署公钥。
type keyPanel struct {
	open *ui.Signal[bool]
	page *ui.Signal[int]

	// 添加页
	genIndex       *ui.Signal[int] // 生成类型：0 Ed25519，1 ML-DSA-44+Ed25519，2 ML-DSA-87，3 RSA 4096
	name           *ui.Signal[string]
	pem            *ui.Signal[string]
	cert           *ui.Signal[string]
	addCertOpen    *ui.Signal[bool]
	passphrase     *ui.Signal[string]
	showPassphrase *ui.Signal[bool]
	savePassphrase *ui.Signal[bool]
	busy           *ui.Signal[bool] // 正在后台生成密钥
	err            *ui.Signal[string]

	// 详情页与敏感材料核验
	detail          *ui.Signal[string] // 正在查看的私钥 ID
	rename          *ui.Signal[string]
	detailCert      *ui.Signal[string]
	detailCertOpen  *ui.Signal[bool]
	deleting        *ui.Signal[*keys.Key]
	addingMode      *ui.Signal[int] // Segmented 的选中项：0 导入已有私钥，1 生成新密钥
	privateUnlocked *ui.Signal[bool]
	showSavedPass   *ui.Signal[bool]
	verifyOpen      *ui.Signal[bool]
	verifyPassword  *ui.Signal[string]
	verifyShowPass  *ui.Signal[bool]
	verifyBusy      *ui.Signal[bool]
	verifyErr       *ui.Signal[string]
	exportBusy      *ui.Signal[bool]
	// fromHostForm 表示从主机表单行内发起导入，保存后自动选中并返回主机表单。
	fromHostForm        bool
	pendingSecretAction int
	revealTimer         *time.Timer
	revealGen           uint64
	genSeq              uint64

	// 批量部署页
	deployKeyID      *ui.Signal[string]
	deploySearch     *ui.Signal[string]
	deployGroup      *ui.Signal[string]
	deploySelected   *ui.Set[string]
	deployBindHost   *ui.Signal[bool]
	deployRunning    *ui.Signal[bool]
	deployStates     *ui.Signal[[]keyDeployItem]
	deployReturnPage int
	deployGen        uint64
	deployCancel     context.CancelFunc
}

func (p *keyPanel) init() {
	if p.open != nil {
		return
	}
	p.open = ui.NewSignal(false)
	p.page = ui.NewSignal(keyList)
	p.genIndex = ui.NewSignal(0)
	p.name = ui.NewSignal("")
	p.pem = ui.NewSignal("")
	p.cert = ui.NewSignal("")
	p.addCertOpen = ui.NewSignal(false)
	p.passphrase = ui.NewSignal("")
	p.showPassphrase = ui.NewSignal(false)
	p.savePassphrase = ui.NewSignal(true)
	p.busy = ui.NewSignal(false)
	p.err = ui.NewSignal("")
	p.detail = ui.NewSignal("")
	p.rename = ui.NewSignal("")
	p.detailCert = ui.NewSignal("")
	p.detailCertOpen = ui.NewSignal(false)
	p.deleting = ui.NewSignalFunc[*keys.Key](nil, func(x, y *keys.Key) bool { return x == y })
	p.addingMode = ui.NewSignal(0)
	p.privateUnlocked = ui.NewSignal(false)
	p.showSavedPass = ui.NewSignal(false)
	p.verifyOpen = ui.NewSignal(false)
	p.verifyPassword = ui.NewSignal("")
	p.verifyShowPass = ui.NewSignal(false)
	p.verifyBusy = ui.NewSignal(false)
	p.verifyErr = ui.NewSignal("")
	p.exportBusy = ui.NewSignal(false)
	p.deployKeyID = ui.NewSignal("")
	p.deploySearch = ui.NewSignal("")
	p.deployGroup = ui.NewSignal(deployGroupAll)
	p.deploySelected = ui.NewSet[string]()
	p.deployBindHost = ui.NewSignal(false)
	p.deployRunning = ui.NewSignal(false)
	p.deployStates = ui.NewSignalFunc([]keyDeployItem(nil), slices.Equal)
}

// stopTimers 停止私钥展示倒计时并取消进行中的批量部署；对零值结构体保持空指针安全。
func (p *keyPanel) stopTimers() {
	p.revealGen++
	if p.revealTimer != nil {
		p.revealTimer.Stop()
		p.revealTimer = nil
	}
	if p.deployCancel != nil {
		p.deployCancel()
		p.deployCancel = nil
	}
	p.deployGen++
}

func (p *keyPanel) clearSecretView() {
	p.revealGen++
	if p.revealTimer != nil {
		p.revealTimer.Stop()
		p.revealTimer = nil
	}
	p.pendingSecretAction = keyActionNone
	if p.open == nil {
		return
	}
	p.privateUnlocked.Set(false)
	p.showSavedPass.Set(false)
	p.verifyOpen.Set(false)
	p.verifyPassword.Set("")
	p.verifyShowPass.Set(false)
	p.verifyBusy.Set(false)
	p.verifyErr.Set("")
}

func (p *keyPanel) resetDeploy() {
	if p.deployCancel != nil {
		p.deployCancel()
		p.deployCancel = nil
	}
	p.deployGen++
	if p.open == nil {
		return
	}
	p.deployKeyID.Set("")
	p.deployReturnPage = keyList
	p.deploySearch.Set("")
	p.deployGroup.Set(deployGroupAll)
	p.deploySelected.Clear()
	p.deployBindHost.Set(false)
	p.deployRunning.Set(false)
	p.deployStates.Set(nil)
}

func (p *keyPanel) resetFields() {
	p.init()
	p.genSeq++
	p.clearSecretView()
	p.resetDeploy()
	p.page.Set(keyList)
	p.genIndex.Set(0)
	p.name.Set("")
	p.pem.Set("")
	p.cert.Set("")
	p.addCertOpen.Set(false)
	p.passphrase.Set("")
	p.showPassphrase.Set(false)
	p.savePassphrase.Set(true)
	p.busy.Set(false)
	p.err.Set("")
	p.detail.Set("")
	p.rename.Set("")
	p.detailCert.Set("")
	p.detailCertOpen.Set(false)
	p.addingMode.Set(0)
	p.exportBusy.Set(false)
	p.fromHostForm = false
}

func (p *keyPanel) reset() {
	p.resetFields()
	p.open.Set(false)
	p.deleting.Set(nil)
}

func (p *keyPanel) isGenerate() bool {
	return p.addingMode != nil && p.addingMode.Peek() == 1
}

// openKeys 打开密钥面板。
func (a *app) openKeys() {
	a.keyPanel.reset()
	a.keyPanel.open.Set(true)
}

func (a *app) startAddKey() {
	p := &a.keyPanel
	p.clearSecretView()
	p.resetDeploy()
	p.page.Set(keyAdd)
	p.err.Set("")
	p.name.Set("")
	p.pem.Set("")
	p.cert.Set("")
	p.addCertOpen.Set(false)
	p.passphrase.Set("")
	p.showPassphrase.Set(false)
	p.savePassphrase.Set(true)
	p.addingMode.Set(0)
	p.genIndex.Set(0)
}

func (a *app) showKey(id string) {
	p := &a.keyPanel
	p.clearSecretView()
	k, _ := a.keyByID(id)
	p.page.Set(keyDetail)
	p.detail.Set(id)
	p.rename.Set(k.Name)
	p.detailCert.Set("")
	p.detailCertOpen.Set(false)
	p.err.Set("")
}

func (a *app) showKeyForPrivate(id string) {
	a.showKey(id)
	if k, ok := a.keyByID(id); ok {
		a.requestKeySecretAction(k, keyActionRevealPrivate)
	}
}

func (a *app) resetKeyRevealTimer() {
	p := &a.keyPanel
	p.revealGen++
	gen := p.revealGen
	if p.revealTimer != nil {
		p.revealTimer.Stop()
		p.revealTimer = nil
	}
	if !a.hasPost() {
		return
	}
	p.revealTimer = time.AfterFunc(a.effectiveSecretRevealTTL(), func() {
		a.post(func() {
			if a.keyPanel.revealGen != gen {
				return
			}
			a.keyPanel.clearSecretView()
		})
	})
}

func (a *app) requestKeySecretAction(k keys.Key, action int) {
	p := &a.keyPanel
	if a.vault == nil || a.vault.State() == vault.Unprotected || p.privateUnlocked.Peek() {
		p.privateUnlocked.Set(true)
		a.resetKeyRevealTimer()
		a.executeKeySecretAction(k, action)
		return
	}
	p.pendingSecretAction = action
	p.verifyPassword.Set("")
	p.verifyShowPass.Set(false)
	p.verifyErr.Set("")
	p.verifyBusy.Set(false)
	p.verifyOpen.Set(true)
}

func (a *app) submitVerifyMasterForKey() {
	p := &a.keyPanel
	if p.verifyBusy.Peek() {
		return
	}
	pw := p.verifyPassword.Peek()
	if pw == "" {
		p.verifyErr.Set(locales.KeyVerifyEmpty())
		return
	}
	if a.vault == nil {
		return
	}
	keyID := p.detail.Peek()
	action := p.pendingSecretAction
	v := a.vault
	vctx := a.vaultContext()
	p.verifyBusy.Set(true)
	p.verifyErr.Set("")
	go func() {
		err := v.VerifyPassword(pw)
		a.post(func() {
			kp := &a.keyPanel
			if kp.verifyBusy == nil {
				return
			}
			kp.verifyBusy.Set(false)
			if !a.vaultOpen() || vctx.Err() != nil || !kp.open.Peek() || kp.page.Peek() != keyDetail || kp.detail.Peek() != keyID {
				kp.verifyPassword.Set("")
				return
			}
			if err != nil {
				kp.verifyPassword.Set("")
				kp.verifyErr.Set(locales.KeyVerifyWrong())
				return
			}
			kp.verifyPassword.Set("")
			kp.verifyErr.Set("")
			kp.verifyOpen.Set(false)
			kp.pendingSecretAction = keyActionNone
			kp.privateUnlocked.Set(true)
			a.resetKeyRevealTimer()
			if cur, ok := a.keyByID(keyID); ok {
				a.executeKeySecretAction(cur, action)
			}
		})
	}()
}

func (a *app) executeKeySecretAction(k keys.Key, action int) {
	switch action {
	case keyActionRevealPrivate:
		// 私钥已解锁并启动自动隐藏计时器。
	case keyActionCopyPrivate:
		a.copySecretToClipboard(k.PrivateKey, locales.KeyCopiedPrivate())
	case keyActionExportPrivate:
		a.exportKeyFile(k, false)
	case keyActionRevealPass:
		a.keyPanel.showSavedPass.Set(true)
	case keyActionCopyPass:
		a.copySecretToClipboard(k.Passphrase, locales.KeyCopiedPassphrase())
	}
}

func safeExportKeyFilename(k keys.Key, public bool) string {
	var b strings.Builder
	prevUnderscore := false
	for _, r := range strings.TrimSpace(k.Name) {
		isASCIIAlphaNum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if isASCIIAlphaNum || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
			prevUnderscore = false
			continue
		}
		if !prevUnderscore {
			b.WriteByte('_')
			prevUnderscore = true
		}
	}
	base := strings.Trim(b.String(), "._")
	if base == "" {
		base = "serval_key"
	}
	if public {
		if strings.HasSuffix(base, ".pub") {
			return base
		}
		return base + ".pub"
	}
	return base
}

func writePublicKeyFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".serval-pub-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// exportKeyFile 通过系统保存对话框导出公钥（0644）或私钥（0600），不泄露密钥内容到日志或提示。
func (a *app) exportKeyFile(k keys.Key, public bool) {
	p := &a.keyPanel
	if p.exportBusy.Peek() {
		return
	}
	pick := a.chooseKeySavePath
	if pick == nil {
		a.toast(ui.Toast{Title: locales.KeyExportFailed(), Description: locales.KeyExportNoDialog(), Type: "error"})
		return
	}
	var content string
	if public {
		content = strings.TrimSpace(k.PublicKey)
		if content == "" {
			a.toast(ui.Toast{Title: locales.KeyExportNoPublic(), Description: locales.KeyExportNoPublicDesc(), Type: "error"})
			return
		}
		content += "\n"
	} else {
		content = strings.TrimRight(k.PrivateKey, "\r\n")
		if content == "" {
			a.toast(ui.Toast{Title: locales.KeyExportNoPrivate(), Description: locales.KeyExportNoPrivateDesc(), Type: "error"})
			return
		}
		content += "\n"
	}

	defaultName := safeExportKeyFilename(k, public)
	vctx := a.vaultContext()
	p.exportBusy.Set(true)
	go func() {
		path, err := pick(defaultName)
		if err == nil && path != "" {
			// 锁库后确认保存框绝不能再把明文私钥写入磁盘。
			if vctx.Err() != nil {
				path = ""
			} else if mkErr := os.MkdirAll(filepath.Dir(path), 0o700); mkErr != nil {
				err = mkErr
			} else if public {
				err = writePublicKeyFile(path, []byte(content))
			} else {
				err = writePrivateFile(path, []byte(content))
			}
		}
		a.post(func() {
			if a.keyPanel.exportBusy != nil {
				a.keyPanel.exportBusy.Set(false)
			}
			if !a.vaultOpen() || vctx.Err() != nil {
				return
			}
			if err != nil {
				a.toast(ui.Toast{Title: locales.KeyExportFailed(), Description: err.Error(), Type: "error"})
				return
			}
			if path == "" {
				return
			}
			if public {
				a.toast(ui.Toast{Title: locales.KeyExportedPublic(), Description: filepath.Base(path)})
				return
			}
			a.toast(ui.Toast{Title: locales.KeyExportedPrivate(), Description: filepath.Base(path)})
		})
	}()
}

// pickKeyFile 弹出系统的文件选择框（默认在 ~/.ssh），把选中的私钥读进输入框。
// 选择框会阻塞，放在后台，结果回到主线程。
func (a *app) pickKeyFile() {
	pick := a.chooseKeyFile
	go func() {
		path, err := pick()
		var data, certData []byte
		var autoCertName string
		if err == nil && path != "" {
			var info os.FileInfo
			info, err = os.Stat(path)
			if err == nil && info.Size() > maxKeyFile {
				err = errors.New(locales.KeyFileTooLarge(filepath.Base(path)))
			}
			if err == nil {
				data, err = os.ReadFile(path)
			}
			if err == nil {
				certPath := path + "-cert.pub"
				if cInfo, cErr := os.Stat(certPath); cErr == nil && !cInfo.IsDir() && cInfo.Size() <= maxKeyFile {
					if raw, rErr := os.ReadFile(certPath); rErr == nil && len(strings.TrimSpace(string(raw))) > 0 {
						certData = raw
						autoCertName = filepath.Base(certPath)
					}
				}
			}
		}
		a.post(func() {
			p := &a.keyPanel
			if !a.vaultOpen() || !p.open.Peek() || p.page.Peek() != keyAdd || p.isGenerate() {
				return
			}
			if err != nil {
				p.err.Set(err.Error())
				return
			}
			if path == "" {
				return // 用户取消
			}
			p.pem.Set(string(data))
			p.err.Set("")
			if strings.TrimSpace(p.name.Peek()) == "" {
				p.name.Set(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
			}
			if len(certData) > 0 && strings.TrimSpace(p.cert.Peek()) == "" {
				p.cert.Set(strings.TrimSpace(string(certData)))
				p.addCertOpen.Set(true)
				a.toast(ui.Toast{Title: locales.KeyCertAutoLoaded(autoCertName)})
			}
		})
	}()
}

func (a *app) pickCertFile(forDetail bool) {
	pick := a.chooseCertFile
	go func() {
		path, err := pick()
		var data []byte
		if err == nil && path != "" {
			var info os.FileInfo
			info, err = os.Stat(path)
			if err == nil && info.Size() > maxKeyFile {
				err = errors.New(locales.KeyFileTooLarge(filepath.Base(path)))
			}
			if err == nil {
				data, err = os.ReadFile(path)
			}
		}
		a.post(func() {
			p := &a.keyPanel
			wantPage := keyAdd
			if forDetail {
				wantPage = keyDetail
			}
			if !a.vaultOpen() || !p.open.Peek() || p.page.Peek() != wantPage {
				return
			}
			if err != nil {
				p.err.Set(err.Error())
				return
			}
			if path == "" {
				return
			}
			if forDetail {
				p.detailCert.Set(strings.TrimSpace(string(data)))
			} else {
				p.cert.Set(strings.TrimSpace(string(data)))
				p.addCertOpen.Set(true)
			}
			p.err.Set("")
		})
	}()
}

func friendlyCertError(err error) string {
	switch {
	case errors.Is(err, keys.ErrNotUserCertificate):
		return locales.KeyCertNotUser()
	case errors.Is(err, keys.ErrCertificateKeyMismatch):
		return locales.KeyCertMismatch()
	case errors.Is(err, keys.ErrInvalidCertificate):
		return locales.KeyCertInvalid()
	default:
		return err.Error()
	}
}

func formatCertValidity(info keys.CertInfo) string {
	if info.IsForever() {
		if info.ValidAfter > 0 {
			return time.Unix(int64(info.ValidAfter), 0).Local().Format("2006-01-02 15:04") + " → " + locales.KeyCertForever()
		}
		return locales.KeyCertForever()
	}
	from := ""
	if info.ValidAfter > 0 {
		from = time.Unix(int64(info.ValidAfter), 0).Local().Format("2006-01-02 15:04")
	}
	to := time.Unix(int64(info.ValidBefore), 0).Local().Format("2006-01-02 15:04")
	if from == "" {
		return to
	}
	return from + " → " + to
}

// defaultPickFile 用系统文件选择框选私钥，默认打开 ~/.ssh 并显示隐藏文件。
func defaultPickFile(open func(dir string) ([]string, error)) func() (string, error) {
	return func() (string, error) {
		dir, _ := expandHome("~/.ssh")
		paths, err := open(dir)
		if err != nil || len(paths) == 0 {
			return "", err
		}
		return paths[0], nil
	}
}

func (a *app) keyNameTaken(name, exceptID string) bool {
	return slices.ContainsFunc(a.keys, func(k keys.Key) bool { return k.Name == name && k.ID != exceptID })
}

// defaultKeyName 是没填名称时的名称。
func (a *app) defaultKeyName(base string) string {
	if base == "" {
		base = locales.PrivateKey()
	}
	name := base
	for i := 2; a.keyNameTaken(name, ""); i++ {
		name = fmt.Sprintf("%s %d", base, i)
	}
	return name
}

// submitAddKey 导入或生成私钥。私钥是秘密，保险库还没有主密码时先设置。
func (a *app) submitAddKey() {
	p := &a.keyPanel
	name := strings.TrimSpace(p.name.Peek())
	if name != "" && a.keyNameTaken(name, "") {
		p.err.Set(locales.KeyNameTaken(name))
		return
	}
	if !p.isGenerate() {
		k, err := keys.Parse(name, []byte(p.pem.Peek()), p.passphrase.Peek())
		switch {
		case errors.Is(err, keys.ErrPassphraseNeeded):
			p.err.Set(locales.KeyPassphraseNeeded())
			return
		case err != nil:
			p.err.Set(err.Error())
			return
		}
		if certRaw := strings.TrimSpace(p.cert.Peek()); certRaw != "" {
			norm, _, err := keys.ParseCertificate(certRaw, k.PublicKey)
			if err != nil {
				p.err.Set(friendlyCertError(err))
				return
			}
			k.Certificate = norm
		}
		if k.Name == "" {
			k.Name = a.defaultKeyName(strings.ToLower(k.Label()))
		}
		if !p.savePassphrase.Peek() {
			k.Passphrase = "" // 不保存口令：连接时再询问
		}
		k.ID = vault.NewID()
		a.requireProtection(func() { a.storeNewKey(k, false) })
		return
	}

	kind := keyGenKind(p.genIndex.Peek())
	if name == "" {
		name = a.defaultKeyName(map[string]string{
			keys.Ed25519:        "ed25519",
			keys.MLDSA44Ed25519: "mldsa44-ed25519",
			keys.MLDSA87:        "mldsa87",
			keys.RSA4096:        "rsa",
		}[kind])
	}
	passphrase := p.passphrase.Peek()
	if !keys.SupportsPassphrase(kind) {
		passphrase = ""
	}
	comment := a.keyComment()
	// 先确保有主密码再生成，免得生成完了用户取消设置，白等一场。
	a.requireProtection(func() {
		vctx := a.vaultContext()
		a.keyPanel.genSeq++
		seq := a.keyPanel.genSeq
		a.keyPanel.busy.Set(true)
		a.keyPanel.err.Set("")
		go func() {
			k, err := keys.Generate(kind, name, comment, passphrase)
			a.post(func() {
				if a.keyPanel.genSeq != seq {
					return
				}
				a.keyPanel.busy.Set(false)
				if !a.vaultOpen() || vctx.Err() != nil || !a.keyPanel.open.Peek() || a.keyPanel.page.Peek() != keyAdd {
					return
				}
				if err != nil {
					a.keyPanel.err.Set(err.Error())
					return
				}
				k.ID = vault.NewID()
				a.storeNewKey(k, true)
			})
		}()
	})
}

// keyComment 是写在新公钥末尾的说明，和 ssh-keygen 一样是“用户@主机名”，
// 方便在服务器的 authorized_keys 里认出这把钥匙。
func (a *app) keyComment() string {
	name := a.localUser
	if u, err := user.Current(); name == "" && err == nil {
		name = u.Username
	}
	if host, err := os.Hostname(); err == nil {
		return name + "@" + strings.TrimSuffix(host, ".local")
	}
	return name
}

func (a *app) storeNewKey(k keys.Key, generated bool) {
	if err := a.apply(keyChange(k)); err != nil {
		a.keyPanel.err.Set(err.Error())
		return
	}
	a.keyPanel.pem.Set("")
	a.keyPanel.passphrase.Set("")
	a.keyPanel.cert.Set("")
	a.keyPanel.showPassphrase.Set(false)
	a.toast(ui.Toast{Title: locales.KeyAdded(k.Name)})
	if a.form.open.Peek() {
		a.form.keyName.Set(k.Name)
		if a.form.auth.Peek() == 1 {
			a.form.auth.Set(0)
		}
		if a.keyPanel.fromHostForm {
			a.keyPanel.reset()
			return
		}
	}
	if generated {
		a.showKey(k.ID) // 新生成的钥匙要先把公钥放到服务器上，直接打开详情方便复制或部署
		return
	}
	a.keyPanel.page.Set(keyList)
}

// usedBy 返回选用了这把私钥的主机。
func (a *app) usedBy(id string) []hosts.Host {
	var out []hosts.Host
	for _, h := range a.hosts {
		if h.KeyID == id {
			out = append(out, h)
		}
	}
	return out
}

func (a *app) saveKeyDetail() {
	p := &a.keyPanel
	k, ok := a.keyByID(p.detail.Peek())
	if !ok {
		p.clearSecretView()
		p.page.Set(keyList)
		return
	}
	name := strings.TrimSpace(p.rename.Peek())
	if name == "" {
		p.err.Set(locales.KeyNameRequired())
		return
	}
	if a.keyNameTaken(name, k.ID) {
		p.err.Set(locales.KeyNameTakenShort(name))
		return
	}
	if name != k.Name {
		k.Name = name
		if err := a.apply(keyChange(k)); err != nil {
			p.err.Set(err.Error())
			return
		}
	}
	p.clearSecretView()
	p.page.Set(keyList)
	p.err.Set("")
}

func (a *app) clearPassphrase(id string) {
	if k, ok := a.keyByID(id); ok {
		k.Passphrase = ""
		if err := a.apply(keyChange(k)); err != nil {
			a.keyPanel.err.Set(err.Error())
			return
		}
		a.keyPanel.showSavedPass.Set(false)
	}
}

func (a *app) saveKeyCert(id string) {
	p := &a.keyPanel
	k, ok := a.keyByID(id)
	if !ok {
		return
	}
	raw := strings.TrimSpace(p.detailCert.Peek())
	if raw == "" {
		p.err.Set(locales.KeyCertEmpty())
		return
	}
	norm, _, err := keys.ParseCertificate(raw, k.PublicKey)
	if err != nil {
		p.err.Set(friendlyCertError(err))
		return
	}
	k.Certificate = norm
	if err := a.apply(keyChange(k)); err != nil {
		p.err.Set(err.Error())
		return
	}
	p.detailCert.Set("")
	p.detailCertOpen.Set(false)
	p.err.Set("")
	a.toast(ui.Toast{Title: locales.KeyCertSaved()})
}

func (a *app) clearKeyCert(id string) {
	p := &a.keyPanel
	k, ok := a.keyByID(id)
	if !ok {
		return
	}
	k.Certificate = ""
	if err := a.apply(keyChange(k)); err != nil {
		p.err.Set(err.Error())
		return
	}
	p.detailCert.Set("")
	p.detailCertOpen.Set(false)
	p.err.Set("")
	a.toast(ui.Toast{Title: locales.KeyCertCleared()})
}

// deleteKey 删除私钥。选用它的主机与身份一并改回“自动”认证，同一次写入，不会出现指向不存在私钥的记录。
func (a *app) deleteKey(k keys.Key) {
	changes := []vault.Change{{ID: k.ID, Delete: true}}
	for _, h := range a.usedBy(k.ID) {
		h.KeyID = ""
		if h.Auth == hosts.AuthKey {
			h.Auth = hosts.AuthAuto
		}
		changes = append(changes, hostChange(h))
	}
	for _, ident := range a.identitiesUsingKey(k.ID) {
		ident.KeyID = ""
		if ident.Auth == hosts.AuthKey {
			ident.Auth = hosts.AuthAuto
		}
		changes = append(changes, identityChange(ident))
	}
	if err := a.apply(changes...); err != nil {
		a.keyPanel.err.Set(err.Error())
		return
	}
	a.keyPanel.clearSecretView()
	if a.keyPanel.deployKeyID.Peek() == k.ID {
		a.keyPanel.resetDeploy()
	}
	a.keyPanel.page.Set(keyList)
	a.toast(ui.Toast{Title: locales.KeyDeleted(k.Name)})
}

func (a *app) copyPublicKey(k keys.Key) {
	c := ui.Current()
	c.WriteClipboard(k.PublicKey)
	a.toast(ui.Toast{ID: "copy", Title: locales.KeyCopied(k.Name)})
}
