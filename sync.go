package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"
	"time"

	"serval/core/syncer"
	"serval/core/vault"
	"serval/design"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"serval/locales"
)

type syncGuideLink struct {
	Label string
	URL   string
}

type s3VendorMeta struct {
	Name                string
	DefaultRegion       string
	RegionPlaceholder   string
	BucketPlaceholder   string
	EndpointPlaceholder string
	EndpointHint        string
	AccessIDPlaceholder string
	SecretHint          string
	Summary             string
	Steps               []string
	Links               []syncGuideLink
}

// Canonical stored values persisted in device.json and matched by tests.
const (
	syncKindWebDAVCanonical = "WebDAV"
	syncKindS3Canonical     = "S3 兼容存储"

	syncVendorCustomCanonical     = "自定义"
	syncVendorJianguoyunCanonical = "坚果云"
	syncVendorNextcloudCanonical  = "Nextcloud"
	syncVendorSynologyCanonical   = "群晖 NAS"

	s3VendorAWSCanonical    = "AWS S3"
	s3VendorMinioCanonical  = "MinIO"
	s3VendorR2Canonical     = "Cloudflare R2"
	s3VendorOSSCanonical    = "阿里云 OSS"
	s3VendorCOSCanonical    = "腾讯云 COS"
	s3VendorOBSCanonical    = "华为云 OBS"
	s3VendorCustomCanonical = "S3 兼容服务（自定义）"
)

func syncKindOptions() []string {
	return []string{syncKindWebDAVCanonical, locales.SyncKindS3()}
}

func webdavVendors() []string {
	return []string{locales.SyncVendorCustom(), locales.SyncVendorJianguoyun(), syncVendorNextcloudCanonical, locales.SyncVendorSynology()}
}

func s3Vendors() []string {
	return []string{
		s3VendorAWSCanonical,
		s3VendorMinioCanonical,
		s3VendorR2Canonical,
		locales.SyncVendorAliyunOSS(),
		locales.SyncVendorTencentCOS(),
		locales.SyncVendorHuaweiOBS(),
		locales.SyncVendorS3Custom(),
	}
}

func isS3SyncKind(k string) bool {
	k = strings.TrimSpace(k)
	return k == syncKindS3Canonical || k == locales.SyncKindS3()
}

func syncKindDisplay(stored string) string {
	if isS3SyncKind(stored) {
		return locales.SyncKindS3()
	}
	return syncKindWebDAVCanonical
}

func syncKindCanonical(display string) string {
	if isS3SyncKind(display) {
		return syncKindS3Canonical
	}
	return syncKindWebDAVCanonical
}

func webdavVendorDisplay(stored string) string {
	switch webdavVendorCanonical(stored) {
	case syncVendorJianguoyunCanonical:
		return locales.SyncVendorJianguoyun()
	case syncVendorNextcloudCanonical:
		return syncVendorNextcloudCanonical
	case syncVendorSynologyCanonical:
		return locales.SyncVendorSynology()
	default:
		return locales.SyncVendorCustom()
	}
}

func webdavVendorCanonical(v string) string {
	v = strings.TrimSpace(v)
	switch v {
	case syncVendorJianguoyunCanonical, locales.SyncVendorJianguoyun(), locales.In("zh-Hans").SyncVendorJianguoyun(), locales.In("en").SyncVendorJianguoyun():
		return syncVendorJianguoyunCanonical
	case syncVendorNextcloudCanonical:
		return syncVendorNextcloudCanonical
	case syncVendorSynologyCanonical, locales.SyncVendorSynology(), locales.In("zh-Hans").SyncVendorSynology(), locales.In("en").SyncVendorSynology():
		return syncVendorSynologyCanonical
	case syncVendorCustomCanonical, locales.SyncVendorCustom(), locales.In("zh-Hans").SyncVendorCustom(), locales.In("en").SyncVendorCustom():
		return syncVendorCustomCanonical
	default:
		return v
	}
}

func s3VendorDisplay(stored string) string {
	switch s3VendorCanonical(stored) {
	case s3VendorMinioCanonical:
		return s3VendorMinioCanonical
	case s3VendorR2Canonical:
		return s3VendorR2Canonical
	case s3VendorOSSCanonical:
		return locales.SyncVendorAliyunOSS()
	case s3VendorCOSCanonical:
		return locales.SyncVendorTencentCOS()
	case s3VendorOBSCanonical:
		return locales.SyncVendorHuaweiOBS()
	case s3VendorCustomCanonical:
		return locales.SyncVendorS3Custom()
	default:
		return s3VendorAWSCanonical
	}
}

func s3VendorCanonical(v string) string {
	v = strings.TrimSpace(v)
	switch v {
	case s3VendorAWSCanonical, s3VendorMinioCanonical, s3VendorR2Canonical:
		return v
	case s3VendorOSSCanonical, locales.SyncVendorAliyunOSS(), locales.In("zh-Hans").SyncVendorAliyunOSS(), locales.In("en").SyncVendorAliyunOSS():
		return s3VendorOSSCanonical
	case s3VendorCOSCanonical, locales.SyncVendorTencentCOS(), locales.In("zh-Hans").SyncVendorTencentCOS(), locales.In("en").SyncVendorTencentCOS():
		return s3VendorCOSCanonical
	case s3VendorOBSCanonical, locales.SyncVendorHuaweiOBS(), locales.In("zh-Hans").SyncVendorHuaweiOBS(), locales.In("en").SyncVendorHuaweiOBS():
		return s3VendorOBSCanonical
	case s3VendorCustomCanonical, locales.SyncVendorS3Custom(), locales.In("zh-Hans").SyncVendorS3Custom(), locales.In("en").SyncVendorS3Custom():
		return s3VendorCustomCanonical
	default:
		return v
	}
}

func syncVendorCanonical(kind, vendor string) string {
	if isS3SyncKind(kind) {
		return s3VendorCanonical(vendor)
	}
	return webdavVendorCanonical(vendor)
}

func s3VendorMetas() []s3VendorMeta {
	return []s3VendorMeta{
		{
			Name:                s3VendorAWSCanonical,
			DefaultRegion:       "us-east-1",
			RegionPlaceholder:   locales.S3AWSRegionPH(),
			BucketPlaceholder:   locales.S3AWSBucketPH(),
			EndpointPlaceholder: locales.S3AWSEndpointPH(),
			EndpointHint:        locales.S3AWSEndpointHint(),
			AccessIDPlaceholder: locales.S3AWSAccessIDPH(),
			SecretHint:          locales.S3AWSSecretHint(),
			Summary:             locales.S3AWSSummary(),
			Steps:               []string{locales.S3AWSStep1(), locales.S3AWSStep2(), locales.S3AWSStep3()},
			Links: []syncGuideLink{
				{Label: locales.S3AWSLinkConsole(), URL: "https://s3.console.aws.amazon.com/"},
				{Label: locales.S3AWSLinkIAM(), URL: "https://console.aws.amazon.com/iam/"},
			},
		},
		{
			Name:                s3VendorR2Canonical,
			DefaultRegion:       "auto",
			RegionPlaceholder:   locales.S3R2RegionPH(),
			BucketPlaceholder:   locales.S3BucketPH(),
			EndpointPlaceholder: locales.S3R2EndpointPH(),
			EndpointHint:        locales.S3R2EndpointHint(),
			AccessIDPlaceholder: locales.S3R2AccessIDPH(),
			SecretHint:          locales.S3R2SecretHint(),
			Summary:             locales.S3R2Summary(),
			Steps:               []string{locales.S3R2Step1(), locales.S3R2Step2(), locales.S3R2Step3()},
			Links: []syncGuideLink{
				{Label: locales.S3R2LinkConsole(), URL: "https://dash.cloudflare.com/?to=/:account/r2"},
			},
		},
		{
			Name:                s3VendorMinioCanonical,
			DefaultRegion:       "us-east-1",
			RegionPlaceholder:   locales.S3MinioRegionPH(),
			BucketPlaceholder:   locales.S3BucketPH(),
			EndpointPlaceholder: locales.S3MinioEndpointPH(),
			EndpointHint:        locales.S3MinioEndpointHint(),
			AccessIDPlaceholder: locales.S3MinioAccessIDPH(),
			SecretHint:          locales.S3MinioSecretHint(),
			Summary:             locales.S3MinioSummary(),
			Steps:               []string{locales.S3MinioStep1(), locales.S3MinioStep2(), locales.S3MinioStep3()},
			Links: []syncGuideLink{
				{Label: locales.S3MinioLinkDocs(), URL: "https://min.io/docs/minio/linux/index.html"},
			},
		},
		{
			Name:                s3VendorOSSCanonical,
			DefaultRegion:       "oss-cn-hangzhou",
			RegionPlaceholder:   locales.S3OSSRegionPH(),
			BucketPlaceholder:   locales.S3BucketPH(),
			EndpointPlaceholder: locales.S3OSSEndpointPH(),
			EndpointHint:        locales.S3OSSEndpointHint(),
			AccessIDPlaceholder: locales.S3OSSAccessIDPH(),
			SecretHint:          locales.S3OSSSecretHint(),
			Summary:             locales.S3OSSSummary(),
			Steps:               []string{locales.S3OSSStep1(), locales.S3OSSStep2(), locales.S3OSSStep3()},
			Links: []syncGuideLink{
				{Label: locales.S3OSSLinkConsole(), URL: "https://oss.console.aliyun.com/"},
				{Label: locales.S3OSSLinkRAM(), URL: "https://ram.console.aliyun.com/"},
			},
		},
		{
			Name:                s3VendorCOSCanonical,
			DefaultRegion:       "ap-guangzhou",
			RegionPlaceholder:   locales.S3COSRegionPH(),
			BucketPlaceholder:   locales.S3COSBucketPH(),
			EndpointPlaceholder: locales.S3COSEndpointPH(),
			EndpointHint:        locales.S3COSEndpointHint(),
			AccessIDPlaceholder: locales.S3COSAccessIDPH(),
			SecretHint:          locales.S3COSSecretHint(),
			Summary:             locales.S3COSSummary(),
			Steps:               []string{locales.S3COSStep1(), locales.S3COSStep2(), locales.S3COSStep3()},
			Links: []syncGuideLink{
				{Label: locales.S3COSLinkConsole(), URL: "https://console.cloud.tencent.com/cos"},
				{Label: locales.S3COSLinkCAM(), URL: "https://console.cloud.tencent.com/cam"},
			},
		},
		{
			Name:                s3VendorOBSCanonical,
			DefaultRegion:       "cn-north-4",
			RegionPlaceholder:   locales.S3OBSRegionPH(),
			BucketPlaceholder:   locales.S3BucketPH(),
			EndpointPlaceholder: locales.S3OBSEndpointPH(),
			EndpointHint:        locales.S3OBSEndpointHint(),
			AccessIDPlaceholder: locales.S3OBSAccessIDPH(),
			SecretHint:          locales.S3OBSSecretHint(),
			Summary:             locales.S3OBSSummary(),
			Steps:               []string{locales.S3OBSStep1(), locales.S3OBSStep2(), locales.S3OBSStep3()},
			Links: []syncGuideLink{
				{Label: locales.S3OBSLinkConsole(), URL: "https://console.huaweicloud.com/obs/"},
				{Label: locales.S3OBSLinkCred(), URL: "https://console.huaweicloud.com/home/?locale=zh-cn#/kps/myCredential"},
			},
		},
		{
			Name:                s3VendorCustomCanonical,
			DefaultRegion:       "us-east-1",
			RegionPlaceholder:   locales.S3CustomRegionPH(),
			BucketPlaceholder:   locales.S3BucketPH(),
			EndpointPlaceholder: locales.S3CustomEndpointPH(),
			EndpointHint:        locales.S3CustomEndpointHint(),
			AccessIDPlaceholder: locales.S3CustomAccessIDPH(),
			SecretHint:          locales.S3CustomSecretHint(),
			Summary:             locales.S3CustomSummary(),
			Steps:               []string{locales.S3CustomStep1(), locales.S3CustomStep2()},
		},
	}
}

func s3MetaFor(vendor string) s3VendorMeta {
	canon := s3VendorCanonical(vendor)
	metas := s3VendorMetas()
	for _, m := range metas {
		if m.Name == canon {
			return m
		}
	}
	return metas[0]
}

// inferS3Region 尝试从常见云厂商的 Endpoint 域名中自动提取 Region，降低配置出错率。
func inferS3Region(vendor, endpoint string) string {
	ep := strings.TrimSpace(endpoint)
	if ep == "" {
		return ""
	}
	if !strings.HasPrefix(ep, "http://") && !strings.HasPrefix(ep, "https://") {
		ep = "https://" + ep
	}
	u, err := url.Parse(ep)
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case strings.HasSuffix(host, ".r2.cloudflarestorage.com"):
		return "auto"
	case strings.HasSuffix(host, ".aliyuncs.com"):
		first, _, _ := strings.Cut(host, ".")
		if strings.HasPrefix(first, "oss-") {
			return first
		}
	case strings.HasSuffix(host, ".myqcloud.com"):
		parts := strings.Split(host, ".")
		for _, part := range parts {
			if strings.HasPrefix(part, "ap-") || strings.HasPrefix(part, "na-") || strings.HasPrefix(part, "eu-") || strings.HasPrefix(part, "sa-") {
				return part
			}
		}
	case strings.HasSuffix(host, ".myhuaweicloud.com"):
		parts := strings.Split(host, ".")
		if len(parts) >= 3 && parts[0] == "obs" {
			return parts[1]
		}
	case strings.HasSuffix(host, ".amazonaws.com"):
		parts := strings.Split(host, ".")
		if len(parts) >= 4 && parts[0] == "s3" && parts[1] != "amazonaws" {
			return parts[1]
		}
	}
	if s3VendorCanonical(vendor) == s3VendorR2Canonical {
		return "auto"
	}
	return ""
}

type webdavFieldKeys struct {
	vendor, server, user, password, subDir string
}

type s3FieldKeys struct {
	vendor, region, bucket, accessID, secret, endpoint, subDir string
}

var guideLinkBtnStyle = style.Of(style.Background(style.Palette.Accent.Alpha(0.12)), style.Hover(style.Background(style.Palette.Accent.Alpha(0.20))))

func (a *app) syncGuideCard(keyPrefix, summary string, expanded *ui.Signal[bool], steps []string, links []syncGuideLink) {
	// 摘要与服务商链接始终可用，展开只影响操作步骤。
	ui.Column().Style(style.Gap(6)).Children(func() {
		ui.Text(summary).Style(design.TextSmallStyle, design.TextMutedStyle)
		if len(links) > 0 {
			ui.Row().Style(style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
				for i, item := range links {
					link := item
					ui.ButtonBase().Key(fmt.Sprintf("%sGuideLink:%d", keyPrefix, i)).
						Label(link.Label).
						Style(style.Height(22), style.Padding(0, 8), style.Gap(4), style.Radius(design.RadiusRow), style.Align(style.Center), design.Hover, guideLinkBtnStyle).
						Children(func() {
							ui.Icon(design.Icon("external-link")).Style(style.FontSize(12), style.TextColor(style.Palette.Accent))
							ui.Text(link.Label).Style(style.FontSize(design.TextSmall), style.FontWeight(500), style.TextColor(style.Palette.Accent), style.NoWrap(true))
						}).
						OnClick(func() {
							if a.openURL != nil {
								_ = a.openURL(link.URL)
							}
						})
				}
			})
		}
		if len(steps) > 0 && expanded != nil {
			configDisclosure(nil, keyPrefix+"GuideToggle", "info", locales.SyncGuideSteps(), expanded, func() {
				for _, step := range steps {
					ui.Text(step).Style(design.TextSmallStyle, design.TextMutedStyle)
				}
			})
		}
	})
}

func webdavGuideForVendor(vendor string) (placeholder, summary string, steps []string, links []syncGuideLink) {
	placeholder = "https://example.com/dav/"

	switch webdavVendorCanonical(vendor) {
	case syncVendorJianguoyunCanonical:
		placeholder = "https://dav.jianguoyun.com/dav/"
		summary = locales.SyncWebdavJgySummary()
		steps = []string{
			locales.SyncWebdavJgyStep1(),
			locales.SyncWebdavJgyStep2(),
		}
		links = []syncGuideLink{{Label: locales.SyncWebdavJgyLink(), URL: "https://www.jianguoyun.com/"}}
	case "Nextcloud":
		placeholder = "https://your-domain.com/remote.php/dav/files/username/"
		summary = locales.SyncWebdavNCSummary()
		steps = []string{
			locales.SyncWebdavNCStep1(),
			locales.SyncWebdavNCStep2(),
		}
	case syncVendorSynologyCanonical:
		placeholder = "https://nas-ip:5006/home/"
		summary = locales.SyncWebdavSynSummary()
		steps = []string{
			locales.SyncWebdavSynStep1(),
			locales.SyncWebdavSynStep2(),
		}
	}
	return
}

func (a *app) webdavConfigFields(keys webdavFieldKeys,
	vendor, server, user, password *ui.Signal[string], showPassword *ui.Signal[bool], subDir *ui.Signal[string], showGuide *ui.Signal[bool],
	passwordPlaceholder, subDirPlaceholder string, fillDefaultDir bool, onDirty func(),
) {
	touch := func() {
		if onDirty != nil {
			onDirty()
		}
	}
	ui.Field(locales.SyncVendorField(), func() {
		ui.Select(vendor, webdavVendors()).Key(keys.vendor).OnChange(func() {
			if webdavVendorCanonical(vendor.Peek()) == syncVendorJianguoyunCanonical && server.Peek() == "" {
				server.Set("https://dav.jianguoyun.com/dav/")
			}
			touch()
		})
	})

	ui.DynamicOn(vendor.Get, func(curVendor string) {
		_, summary, steps, links := webdavGuideForVendor(curVendor)
		if summary != "" {
			a.syncGuideCard(keys.vendor, summary, showGuide, steps, links)
		}
	})

	ui.Field(locales.SyncWebdavURLField(), func() {
		ui.TextInput(server).
			Keyboard(ui.KeyboardURL).
			InputMethod(false).
			Placeholder(func() string {
				ph, _, _, _ := webdavGuideForVendor(vendor.Get())
				return ph
			}).
			OnChange(touch).
			Key(keys.server)
	}).Description(locales.SyncWebdavURLDesc())

	ui.Field(locales.SyncWebdavUserField(), func() {
		ui.TextInput(user).Keyboard(ui.KeyboardASCII).InputMethod(false).Placeholder(locales.SyncWebdavUserPH()).OnChange(touch).Key(keys.user)
	})

	ui.Field(locales.SyncWebdavPwField(), func() {
		passwordInput(keys.password, locales.SyncWebdavPwField(), password, showPassword, func(el *ui.TextInputElement) {
			el.Placeholder(passwordPlaceholder).OnChange(touch)
		})
	}).Description(locales.SyncCredsDeviceOnly())

	dirDesc := locales.SyncWebdavDirDesc()
	if !fillDefaultDir {
		dirDesc = locales.SyncWebdavRestoreDirDesc()
	}
	ui.Field(locales.SyncRemoteRootField(), func() {
		ui.TextInput(subDir).Placeholder(subDirPlaceholder).OnChange(touch).Key(keys.subDir)
	}).Description(dirDesc)
}

func (a *app) s3ConfigFields(keys s3FieldKeys,
	vendor *ui.Signal[string], lastVendor, lastEndpoint *string,
	region, bucket, accessID, secret *ui.Signal[string], showSecret *ui.Signal[bool],
	endpoint, subDir *ui.Signal[string], showGuide *ui.Signal[bool], secretPlaceholder string, onDirty func(),
) {
	touch := func() {
		if onDirty != nil {
			onDirty()
		}
	}
	applyVendor := func(curVendor string) {
		meta := s3MetaFor(curVendor)
		curCanon := s3VendorCanonical(curVendor)
		if s3VendorCanonical(*lastVendor) != curCanon {
			prevMeta := s3MetaFor(*lastVendor)
			if region.Peek() == "" || region.Peek() == prevMeta.DefaultRegion {
				region.Set(meta.DefaultRegion)
			}
			*lastVendor = curCanon
		}
		if region.Peek() == "" && meta.DefaultRegion != "" {
			region.Set(meta.DefaultRegion)
		}
	}
	applyEndpoint := func(curEndpoint string) {
		curVendor := vendor.Peek()
		meta := s3MetaFor(curVendor)
		if curEndpoint != *lastEndpoint {
			prevInferred := inferS3Region(curVendor, *lastEndpoint)
			if inferred := inferS3Region(curVendor, curEndpoint); inferred != "" &&
				(region.Peek() == "" || region.Peek() == meta.DefaultRegion || region.Peek() == prevInferred) {
				region.Set(inferred)
			}
			*lastEndpoint = curEndpoint
		}
	}
	ui.Watch(vendor.Get, func(curVendor, _ string) {
		applyVendor(curVendor)
	})
	ui.Watch(endpoint.Get, func(curEndpoint, _ string) {
		applyEndpoint(curEndpoint)
	})

	ui.Field(locales.SyncVendorField(), func() {
		ui.Select(vendor, s3Vendors()).Key(keys.vendor).OnChange(func() {
			applyVendor(vendor.Peek())
			touch()
		})
	})

	ui.DynamicOn(vendor.Get, func(curVendor string) {
		meta := s3MetaFor(curVendor)
		a.syncGuideCard(keys.vendor, meta.Summary, showGuide, meta.Steps, meta.Links)
	})

	ui.Field(locales.S3EndpointField(), func() {
		ui.TextInput(endpoint).
			Keyboard(ui.KeyboardURL).
			InputMethod(false).
			Placeholder(func() string { return s3MetaFor(vendor.Get()).EndpointPlaceholder }).
			OnChange(func() {
				applyEndpoint(endpoint.Peek())
				touch()
			}).
			Key(keys.endpoint)
	}).Description(func() string { return s3MetaFor(vendor.Get()).EndpointHint })

	ui.Field(locales.S3RegionField(), func() {
		ui.TextInput(region).
			Keyboard(ui.KeyboardASCII).
			InputMethod(false).
			Placeholder(func() string { return s3MetaFor(vendor.Get()).RegionPlaceholder }).
			OnChange(touch).
			Key(keys.region)
	})

	ui.Field(locales.S3BucketField(), func() {
		ui.TextInput(bucket).
			Keyboard(ui.KeyboardASCII).
			InputMethod(false).
			Placeholder(func() string { return s3MetaFor(vendor.Get()).BucketPlaceholder }).
			OnChange(touch).
			Key(keys.bucket)
	})

	ui.Field("Access Key ID", func() {
		ui.TextInput(accessID).
			Keyboard(ui.KeyboardASCII).
			InputMethod(false).
			Placeholder(func() string { return s3MetaFor(vendor.Get()).AccessIDPlaceholder }).
			OnChange(touch).
			Key(keys.accessID)
	})

	ui.Field("Secret Access Key", func() {
		passwordInput(keys.secret, "Secret Access Key", secret, showSecret, func(el *ui.TextInputElement) {
			el.Placeholder(secretPlaceholder).OnChange(touch)
		})
	}).Description(func() string {
		if hint := s3MetaFor(vendor.Get()).SecretHint; hint != "" {
			return hint
		}
		return locales.S3SecretDeviceOnly()
	})

	ui.Field(locales.SyncRemoteRootField(), func() {
		ui.TextInput(subDir).Placeholder(locales.SetSubDirDefaultPlaceholder()).OnChange(touch).Key(keys.subDir)
	}).Description(locales.S3DirDesc())
}

// syncSecretName 是系统安全存储里 WebDAV 密码的名字。地址和账号在 device.json，密码不进文件。
const syncSecretName = "sync-password"

// 自动同步的默认节奏。测试可以改 app.syncDelay 和 app.syncEvery。
const (
	defaultSyncDelay = 3 * time.Second
	defaultSyncEvery = 5 * time.Minute
)

func (a *app) syncConfigured() bool {
	return a.local.SyncOn && strings.TrimSpace(a.local.SyncURL) != ""
}

func (a *app) vaultOpen() bool {
	return a.vault != nil && a.vault.State() != vault.Locked
}

// normalizeSyncURL 规范化用户填写的 WebDAV 或 S3 同步目标地址。
func normalizeSyncURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New(locales.SyncErrNeedURL())
	}
	if syncer.IsS3URL(s) {
		target, err := syncer.ParseS3URL(s)
		if err != nil {
			return "", err
		}
		return target.FormatURL(), nil
	}
	return syncer.FileURL(s)
}

// newSyncRemote 根据地址与凭据构造 Remote 客户端。
func newSyncRemote(fileURL, user, password string) (syncer.Remote, error) {
	if syncer.IsS3URL(fileURL) {
		return syncer.NewS3ClientFromURL(fileURL, user, password)
	}
	return &syncer.Client{URL: fileURL, User: user, Password: password}, nil
}

// probeSyncRemote 测试远端是否能连接。
func probeSyncRemote(ctx context.Context, fileURL, user, password string) error {
	remote, err := newSyncRemote(fileURL, user, password)
	if err != nil {
		return err
	}
	if probeable, ok := remote.(interface{ Probe(context.Context) error }); ok {
		return probeable.Probe(ctx)
	}
	_, _, err = remote.Download(ctx)
	if errors.Is(err, syncer.ErrNotFound) {
		return nil
	}
	return err
}

func (d *syncDraft) buildS3FileURL() (string, error) {
	bucket := strings.TrimSpace(d.s3Bucket.Peek())
	if bucket == "" {
		return "", errors.New(locales.SyncErrNeedBucket())
	}
	cleanSub := strings.Trim(strings.TrimSpace(d.syncSubDir.Peek()), "/")
	key := "vault.json"
	if cleanSub != "" {
		key = cleanSub + "/vault.json"
	}
	return syncer.S3Target{
		Endpoint: strings.TrimSpace(d.s3Endpoint.Peek()),
		Region:   strings.TrimSpace(d.s3Region.Peek()),
		Bucket:   bucket,
		Key:      key,
	}.FormatURL(), nil
}

// buildSyncURLFromDraft 根据草稿面板字段构建规范的同步地址及账号、密码。
func (p *settingsPanel) buildDraftConfig() (fileURL string, user string, password string, err error) {
	subDir := strings.TrimSpace(p.syncSubDir.Peek())
	kind := strings.TrimSpace(p.syncKind.Peek())
	if isS3SyncKind(kind) || syncer.IsS3URL(p.syncURL.Peek()) {
		fileURL, err = p.buildS3FileURL()
		if err != nil {
			return "", "", "", err
		}
		user = strings.TrimSpace(p.s3AccessID.Peek())
		password = p.s3Secret.Peek()
		return fileURL, user, password, nil
	}

	// WebDAV
	server := strings.TrimSpace(p.webdavServer.Peek())
	if server == "" {
		server = strings.TrimSpace(p.syncURL.Peek())
	}
	if server == "" {
		return "", "", "", errors.New(locales.SyncErrNeedWebdavURL())
	}
	fileURL, err = syncer.FileURLWithDir(server, subDir)
	if err != nil {
		return "", "", "", err
	}
	user = strings.TrimSpace(p.webdavUser.Peek())
	if user == "" {
		user = strings.TrimSpace(p.syncUser.Peek())
	}
	password = p.webdavPassword.Peek()
	if password == "" {
		password = p.syncPassword.Peek()
	}
	return fileURL, user, password, nil
}

func (a *app) configureSyncWithMeta(rawURL, user, password string, enabled bool, kind, vendor, subDir string) error {
	var fileURL string
	if strings.TrimSpace(rawURL) != "" {
		var err error
		fileURL, err = normalizeSyncURL(rawURL)
		if err != nil {
			return err
		}
	} else if enabled {
		return errors.New(locales.SyncErrNeedURL())
	}
	if password != "" {
		if !a.deviceAvailable() {
			return errors.New(locales.SyncErrNoDeviceStore())
		}
		if err := a.device.Set(syncSecretName, []byte(password)); err != nil {
			if errors.Is(err, errors.ErrUnsupported) {
				a.deviceSupported = false
				return errors.New(locales.SyncErrNoDeviceStore())
			}
			return errors.New(locales.SyncErrStorePasswordFailed())
		}
		a.syncPassCached = true
		a.syncPassValue = password
		a.syncPassDev = a.device
	}
	next := a.local
	next.SyncURL = fileURL
	next.SyncUser = strings.TrimSpace(user)
	next.SyncOn = enabled
	next.SyncSubDir = strings.TrimSpace(subDir)
	next.SyncKind = syncKindCanonical(kind)
	next.SyncVendor = syncVendorCanonical(kind, vendor)
	if err := a.saveLocal(next); err != nil {
		return err
	}
	if enabled && a.vaultOpen() && a.post != nil {
		a.onVaultReady()
	} else if !enabled {
		a.stopSyncLoop()
	}
	a.emitSync()
	return nil
}

// configureSync 保存本机的同步设置。password 为空时保留安全存储里已有的密码。
// 地址会规范成 vault.json 的 URL。开启并且保险库未锁定、窗口已就绪时立刻同步一次。
func (a *app) configureSync(rawURL, user, password string, enabled bool) error {
	return a.configureSyncWithMeta(rawURL, user, password, enabled,
		a.settingsPanel.syncKind.Peek(), a.settingsPanel.syncVendor.Peek(), a.settingsPanel.syncSubDir.Peek())
}

// saveSyncSettings 把设置页里的草稿写入本机。密码留空时不覆盖系统安全存储里已有的密码。
// 已有数据的设备第一次开启同步时，先说明会按记录合并，不会整份覆盖。
func (a *app) saveSyncSettings() {
	p := &a.settingsPanel
	p.probeMsg.Set("")
	syncOn := p.syncOn.Peek()
	if syncOn && !a.local.SyncOn && a.vault != nil && !a.vault.Empty() && !p.allowMerge {
		p.askSyncMerge.Set(true)
		return
	}
	p.allowMerge = false

	fileURL, user, password, err := p.buildDraftConfig()
	if err != nil && syncOn {
		p.err.Set(err.Error())
		return
	}
	if err == nil {
		p.syncURL.Set(fileURL)
		p.syncUser.Set(user)
		if password != "" {
			p.syncPassword.Set(password)
		}
	}

	if err := a.configureSync(p.syncURL.Peek(), p.syncUser.Peek(), p.syncPassword.Peek(), syncOn); err != nil {
		p.err.Set(err.Error())
		return
	}
	p.err.Set("")
	p.syncPassword.Set("")
	p.webdavPassword.Set("")
	p.s3Secret.Set("")
	p.showSyncPassword.Set(false)
	p.showS3Secret.Set(false)
	p.syncURL.Set(a.local.SyncURL)
	p.syncUser.Set(a.local.SyncUser)
	p.syncOn.Set(a.local.SyncOn)
	a.toast(ui.Toast{Title: locales.SyncSavedToast()})
}

// commitSyncDraft 在离开同步分页或关闭设置面板时，若用户填写/修改了有效的同步配置草稿则自动持久化。
// 若从关闭改为开启同步且本机保险库已有数据、尚未确认合并，仅保存服务器与凭据草稿而不跳过合并确认。
func (a *app) commitSyncDraft() {
	p := &a.settingsPanel
	if p.askSyncMerge.Peek() {
		return
	}
	fileURL, user, password, err := p.buildDraftConfig()
	if err != nil {
		return
	}
	user = strings.TrimSpace(user)
	wantOn := p.syncOn.Peek()
	if wantOn && !a.local.SyncOn && a.vault != nil && !a.vault.Empty() && !p.allowMerge {
		wantOn = false
	}
	changed := fileURL != a.local.SyncURL ||
		user != a.local.SyncUser ||
		password != "" ||
		wantOn != a.local.SyncOn ||
		(a.local.SyncVendor != "" && syncVendorCanonical(p.syncKind.Peek(), p.syncVendor.Peek()) != a.local.SyncVendor) ||
		(a.local.SyncKind != "" && syncKindCanonical(p.syncKind.Peek()) != a.local.SyncKind) ||
		(a.local.SyncURL != "" && strings.TrimSpace(p.syncSubDir.Peek()) != a.local.SyncSubDir)
	if !changed {
		return
	}
	if err := a.configureSync(fileURL, user, password, wantOn); err != nil {
		p.err.Set(err.Error())
		return
	}
	p.syncURL.Set(a.local.SyncURL)
	p.syncUser.Set(a.local.SyncUser)
	p.syncOn.Set(a.local.SyncOn)
	p.syncPassword.Set("")
	p.webdavPassword.Set("")
	p.s3Secret.Set("")
	p.showSyncPassword.Set(false)
	p.showS3Secret.Set(false)
}

// testSyncFromPanel 用当前草稿试一次连接，不保存、不上传。密码留空时用已保存的密码。
func (a *app) testSyncFromPanel() {
	p := &a.settingsPanel
	if p.probeBusy.Peek() {
		return
	}
	fileURL, user, password, err := p.buildDraftConfig()
	if err != nil {
		// 回退兼容老字段
		rawURL := strings.TrimSpace(p.syncURL.Peek())
		if rawURL != "" {
			fileURL, err = normalizeSyncURL(rawURL)
			user = strings.TrimSpace(p.syncUser.Peek())
			password = p.syncPassword.Peek()
		}
	}
	if err != nil {
		p.probeOK.Set(false)
		p.probeMsg.Set(err.Error())
		p.err.Set("")
		return
	}
	if password == "" {
		password = a.syncPassword()
	}
	if a.post == nil {
		p.probeOK.Set(false)
		p.probeMsg.Set(locales.SyncWindowNotReady())
		return
	}
	p.probeBusy.Set(true)
	p.probeOK.Set(false)
	p.probeMsg.Set("")
	p.err.Set("")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := probeSyncRemote(ctx, fileURL, user, password)
		msg := locales.SyncTestOK()
		ok := err == nil
		if err != nil {
			msg = syncUserMessage(err)
		}
		a.post(func() {
			if !a.settingsPanel.open.Peek() {
				return
			}
			a.settingsPanel.probeBusy.Set(false)
			a.settingsPanel.probeOK.Set(ok)
			a.settingsPanel.probeMsg.Set(msg)
		})
	}()
}

func formatSyncTime(t time.Time) string {
	return t.Local().Format("2006-01-02 15:04")
}

func (a *app) openRestore() {
	a.settingsPanel.reset()
	a.restore.reset()
	a.restore.syncKind.Set("WebDAV")
	a.restore.syncVendor.Set(locales.SyncVendorCustom())
	a.restore.lastS3Vendor = "AWS S3"
	a.restore.s3Region.Set("us-east-1")
	a.restore.open.Set(true)
}

// restoreDialog 让空设备下载已有的保险库，再用原来的主密码解锁。
func (a *app) restoreDialog() {
	c := ui.Current()
	p := &a.restore
	size := c.Size()
	maxH := func() float32 {
		if h := size.Get().Height; h > 0 {
			return max(h-240, 220)
		}
		return 360
	}
	ui.Watch(p.open.Get, func(cur, prev bool) {
		if prev && !cur {
			if p.busy.Peek() {
				p.open.Set(true)
				return
			}
			p.reset()
		}
	})
	ui.Show(func() bool { return !a.setup.open.Get() }, func() {
		showSheetBase(p.open, []style.Attr{style.Width(520), style.Padding(22)}, func() {
			ui.Column().Style(style.Gap(12)).Children(func() {
				panelTitle("cloud", locales.SyncRestoreTitle())
				ui.Text(locales.SyncRestoreSubtitle()).
					Style(style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
				ui.Field(locales.SetSyncKindField(), func() {
					ui.Select(p.syncKind, syncKindOptions()).Key("restoreKind").OnChange(func() {
						if isS3SyncKind(p.syncKind.Peek()) && p.syncSubDir.Peek() == "" && p.lastS3Vendor == "AWS S3" && p.s3Bucket.Peek() == "" && p.s3Endpoint.Peek() == "" {
							p.syncSubDir.Set("serval")
						}
					})
				})
				panelScroll().Key("restoreScroll").Style(style.MaxHeight(maxH)).Children(func() {
					ui.Column().Style(design.ConfigGroup).Children(func() {
						ui.DynamicOn(func() bool { return isS3SyncKind(p.syncKind.Get()) }, func(isS3 bool) {
							if isS3 {
								a.s3ConfigFields(s3FieldKeys{
									vendor:   "restoreS3Vendor",
									region:   "restoreS3Region",
									bucket:   "restoreS3Bucket",
									accessID: "restoreS3AccessID",
									secret:   "restoreS3Secret",
									endpoint: "restoreS3Endpoint",
									subDir:   "restoreS3SubDir",
								}, p.syncVendor, &p.lastS3Vendor, &p.lastS3Endpoint,
									p.s3Region, p.s3Bucket, p.user, p.password, p.showPassword, p.s3Endpoint, p.syncSubDir,
									p.showSyncGuide, locales.SyncRestoreSecretPH(), nil)
							} else {
								a.webdavConfigFields(webdavFieldKeys{
									vendor:   "restoreWebdavVendor",
									server:   "restoreURL",
									user:     "restoreUser",
									password: "restorePassword",
									subDir:   "restoreSubDir",
								}, p.syncVendor, p.url, p.user, p.password, p.showPassword, p.syncSubDir,
									p.showSyncGuide, locales.SyncRestorePwPH(), locales.SyncRestoreDirPH(), false, nil)
							}
						})
					})
				})
				ui.Show(func() bool { return p.err.Get() != "" }, func() {
					ui.Text(p.err).Key("restoreError").Style(style.FontSize(design.TextSmall), style.TextColor(design.ColorDanger)).Selectable()
				})
				ui.Row().Style(style.Justify(style.End), style.Gap(8)).Children(func() {
					design.Button(locales.Cancel()).Key("restoreCancel").Disabled(p.busy).OnClick(func() {
						p.reset()
					})
					design.PrimaryButton(func() string {
						if p.busy.Get() {
							return locales.SyncRestoreBusy()
						}
						return locales.SyncRestoreSubmit()
					}).Key("restoreSubmit").Disabled(p.busy).OnClick(a.submitRestore)
				})
			})
		})
	})
}

// syncMergeDialog 在已有数据的设备开启同步前说明合并规则。默认按钮是取消。
func (a *app) syncMergeDialog() {
	p := &a.settingsPanel
	ui.DynamicOn(p.askSyncMerge.Get, func(asking bool) {
		if !asking {
			return
		}
		open := ui.NewSignal(true)
		handled := false
		dismiss := func() {
			if handled {
				return
			}
			handled = true
			p.askSyncMerge.Set(false)
		}
		ui.Watch(open.Get, func(cur, prev bool) {
			if prev && !cur {
				dismiss()
			}
		})
		ui.AlertDialog(open, locales.SyncMergeTitle(),
			locales.SyncMergeBody(),
			ui.AlertButton{Label: locales.SyncMergeConfirm(), OnClick: func() {
				if handled {
					return
				}
				handled = true
				p.askSyncMerge.Set(false)
				p.allowMerge = true
				a.saveSyncSettings()
			}},
			ui.AlertButton{Label: locales.Cancel(), OnClick: dismiss},
		)
	})
}

// syncOverwriteDialog 在远端是另一个保险库时询问是否覆盖。默认按钮是取消。
func (a *app) syncOverwriteDialog() {
	ui.DynamicOn(a.syncOverwriteAskSig.Get, func(asking bool) {
		if !asking {
			return
		}
		open := ui.NewSignal(true)
		handled := false
		dismiss := func() {
			if handled {
				return
			}
			handled = true
			a.syncOverwriteAsk = false
			a.emitSync()
		}
		ui.Watch(open.Get, func(cur, prev bool) {
			if prev && !cur {
				dismiss()
			}
		})
		ui.AlertDialog(open, locales.SyncOverwriteTitle(),
			locales.SyncOverwriteBody(),
			ui.AlertButton{Label: locales.SyncOverwriteConfirm(), Destructive: true, OnClick: func() {
				if handled {
					return
				}
				handled = true
				a.syncOverwriteAsk = false
				a.emitSync()
				a.overwriteRemote()
			}},
			ui.AlertButton{Label: locales.Cancel(), OnClick: dismiss},
		)
	})
}

// overwriteRemote 用当前本地的保险库强制覆盖远端。
func (a *app) overwriteRemote() {
	if !a.vaultOpen() || !a.syncConfigured() || a.syncing {
		return
	}
	v := a.vault
	vctx := a.vaultContext()
	fileURL, user, pass := a.local.SyncURL, a.local.SyncUser, a.syncPassword()
	a.syncing = true
	a.syncErr = ""
	a.syncDifferentVault = false
	a.emitSync()
	go func() {
		ctx, cancel := context.WithTimeout(vctx, 45*time.Second)
		defer cancel()
		remote, err := newSyncRemote(fileURL, user, pass)
		if err != nil {
			a.post(func() {
				a.syncing = false
				a.syncErr = syncUserMessage(err)
				a.emitSync()
			})
			return
		}
		local, err := v.Bytes()
		if err != nil {
			a.post(func() {
				a.syncing = false
				a.syncErr = err.Error()
				a.emitSync()
			})
			return
		}
		_, etag, _ := remote.Download(ctx)
		_, err = remote.Upload(ctx, local, etag)
		a.post(func() {
			a.syncing = false
			if !a.vaultOpen() || a.vault != v {
				a.emitSync()
				return
			}
			if err != nil {
				a.syncErr = syncUserMessage(err)
				a.toast(ui.Toast{Title: locales.SyncOverwriteFailed(), Description: a.syncErr, Type: "error"})
			} else {
				a.syncErr = ""
				a.syncDifferentVault = false
				a.lastSync = time.Now()
				a.reload()
				a.toast(ui.Toast{Title: locales.SyncOverwriteDone()})
			}
			a.emitSync()
		})
	}()
}

func (p *restorePanel) buildRestoreTarget() (fileURL, fallbackURL, kind, vendor, subDir string, err error) {
	rawURL := strings.TrimSpace(p.url.Peek())
	subDir = strings.TrimSpace(p.syncSubDir.Peek())
	kind = strings.TrimSpace(p.syncKind.Peek())
	if kind == "" {
		kind = "WebDAV"
	}
	vendor = strings.TrimSpace(p.syncVendor.Peek())

	// 兼容直接在 url 填入 s3://... 的快捷恢复或测试场景
	if syncer.IsS3URL(rawURL) && strings.TrimSpace(p.s3Bucket.Peek()) == "" {
		fileURL, err = normalizeSyncURL(rawURL)
		if err != nil {
			return "", "", "", "", "", err
		}
		target, parseErr := syncer.ParseS3URL(fileURL)
		if parseErr == nil {
			if dir := path.Dir(target.Key); dir != "." && dir != "/" {
				subDir = dir
			} else {
				subDir = ""
			}
		}
		return fileURL, "", syncKindS3Canonical, s3VendorCanonical(vendor), subDir, nil
	}

	if isS3SyncKind(kind) {
		bucket := strings.TrimSpace(p.s3Bucket.Peek())
		if bucket == "" {
			return "", "", "", "", "", errors.New(locales.SyncErrNeedBucket())
		}
		cleanSub := strings.Trim(subDir, "/")
		key := "vault.json"
		if cleanSub != "" {
			key = cleanSub + "/vault.json"
		}
		reg := strings.TrimSpace(p.s3Region.Peek())
		if reg == "" {
			if inferred := inferS3Region(vendor, p.s3Endpoint.Peek()); inferred != "" {
				reg = inferred
			} else {
				reg = s3MetaFor(vendor).DefaultRegion
			}
		}
		target := syncer.S3Target{
			Endpoint: strings.TrimSpace(p.s3Endpoint.Peek()),
			Region:   reg,
			Bucket:   bucket,
			Key:      key,
		}
		fileURL = target.FormatURL()
		// 若填写了默认子目录却未找到，再回退检查桶根目录（或反之）
		if cleanSub != "" {
			rootTarget := target
			rootTarget.Key = "vault.json"
			fallbackURL = rootTarget.FormatURL()
		} else {
			servalTarget := target
			servalTarget.Key = "serval/vault.json"
			fallbackURL = servalTarget.FormatURL()
		}
		return fileURL, fallbackURL, kind, vendor, cleanSub, nil
	}

	if rawURL == "" {
		return "", "", "", "", "", errors.New(locales.SyncErrNeedURL())
	}
	fileURL, err = syncer.FileURLWithDir(rawURL, subDir)
	if err != nil {
		return "", "", "", "", "", err
	}
	// 原设备常按默认子目录 serval 上传，但恢复时用户常只贴根目录地址：找不到时自动尝试 serval/vault.json
	if subDir == "" && !strings.HasSuffix(strings.ToLower(rawURL), ".json") {
		if fb, fbErr := syncer.FileURLWithDir(rawURL, "serval"); fbErr == nil && fb != fileURL {
			fallbackURL = fb
		}
	}
	return fileURL, fallbackURL, "WebDAV", vendor, subDir, nil
}

// submitRestore 下载远端保险库。本地是空的才整份换上；已有数据时拒绝覆盖。
func (a *app) submitRestore() {
	p := &a.restore
	if p.busy.Peek() {
		return
	}
	fileURL, fallbackURL, kind, vendor, subDir, err := p.buildRestoreTarget()
	if err != nil {
		p.err.Set(err.Error())
		return
	}
	if a.vault == nil || !a.vault.Empty() {
		p.err.Set(locales.SyncRestoreHasLocalData())
		return
	}
	if a.post == nil {
		p.err.Set(locales.SyncWindowNotReady())
		return
	}
	user, password := strings.TrimSpace(p.user.Peek()), p.password.Peek()
	p.busy.Set(true)
	p.err.Set("")
	v := a.vault
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		usedURL := fileURL
		usedSubDir := subDir
		remote, err := newSyncRemote(fileURL, user, password)
		if err != nil {
			a.post(func() {
				if a.vault == v && p.open.Peek() {
					p.busy.Set(false)
					p.err.Set(err.Error())
				}
			})
			return
		}
		body, _, err := remote.Download(ctx)
		if errors.Is(err, syncer.ErrNotFound) && fallbackURL != "" {
			if fbRemote, fbErr := newSyncRemote(fallbackURL, user, password); fbErr == nil {
				if fbBody, _, dlErr := fbRemote.Download(ctx); dlErr == nil {
					body = fbBody
					err = nil
					usedURL = fallbackURL
					if syncer.IsS3URL(usedURL) {
						if target, parseErr := syncer.ParseS3URL(usedURL); parseErr == nil {
							if d := path.Dir(target.Key); d != "." && d != "/" {
								usedSubDir = d
							} else {
								usedSubDir = ""
							}
						}
					} else if usedSubDir == "" {
						usedSubDir = "serval"
					}
				}
			}
		}
		a.post(func() {
			p := &a.restore
			p.busy.Set(false)
			if a.vault != v || !p.open.Peek() {
				return
			}
			if err != nil {
				if errors.Is(err, syncer.ErrNotFound) {
					p.err.Set(locales.SyncRestoreNoRemote())
					return
				}
				p.err.Set(syncUserMessage(err))
				return
			}
			if err := v.Adopt(body); err != nil {
				p.err.Set(err.Error())
				return
			}
			if err := a.configureSyncWithMeta(usedURL, user, password, true, kind, vendor, usedSubDir); err != nil {
				p.err.Set(err.Error())
				return
			}
			a.restore.reset()
			a.hosts, a.keys, a.proxies = nil, nil, nil
			a.settings = settings{}
			a.emitVaultData()
			if a.vault.State() == vault.Locked {
				a.unlock.reset(a.deviceAvailable())
				a.vaultLocked.Set(true)
				a.toast(ui.Toast{Title: locales.SyncRestoreDownloadedTitle(), Description: locales.SyncRestoreDownloadedDesc()})
				return
			}
			a.reload()
			a.toast(ui.Toast{Title: locales.SyncRestoreSuccess()})
		})
	}()
}

func (a *app) syncPassword() string {
	if a.device == nil {
		return ""
	}
	if a.syncPassCached && a.syncPassDev == a.device {
		return a.syncPassValue
	}
	b, err := a.device.Get(syncSecretName)
	a.syncPassCached = true
	a.syncPassDev = a.device
	if err != nil {
		a.syncPassValue = ""
		return ""
	}
	a.syncPassValue = string(b)
	return a.syncPassValue
}

// onVaultReady 在保险库解锁并且本机设置已经加载后调用：开了同步就先对齐一次，之后每几分钟再对齐。
func (a *app) onVaultReady() {
	if !a.vaultOpen() || a.post == nil {
		return
	}
	if a.syncConfigured() {
		a.startSyncLoop()
		a.syncNow(false)
	}
	a.startSyncDir()
	if !a.local.DisableAutoCheckUpdate {
		a.checkForUpdates(false)
	}
}

// aiChatSyncURL 根据主 vault.json 的同步 URL 推导出同目录下独立 AI 会话分片（aichat.vault.json）的同步 URL。
func aiChatSyncURL(vaultFileURL string) (string, error) {
	if syncer.IsS3URL(vaultFileURL) {
		target, err := syncer.ParseS3URL(vaultFileURL)
		if err != nil {
			return "", err
		}
		dir := path.Dir(strings.TrimPrefix(target.Key, "/"))
		if dir == "." || dir == "/" || dir == "" {
			target.Key = "aichat.vault.json"
		} else {
			target.Key = dir + "/aichat.vault.json"
		}
		return target.FormatURL(), nil
	}
	u, err := url.Parse(vaultFileURL)
	if err != nil {
		return "", err
	}
	dir := path.Dir(u.Path)
	if dir == "." || dir == "/" {
		u.Path = "/aichat.vault.json"
	} else {
		u.Path = dir + "/aichat.vault.json"
	}
	return u.String(), nil
}

// syncAIChatShard 在开启「同步 AI 会话」时同步独立的 aichat.vault.json 分片。
// 若本地分片尚无任何记录且远端也不存在，则不上传空分片。
func syncAIChatShard(ctx context.Context, aiV *vault.Vault, aiRemote syncer.Remote) error {
	if aiV == nil || aiV.State() != vault.Unlocked {
		return nil
	}
	if !aiV.HasRecords() {
		body, _, err := aiRemote.Download(ctx)
		if errors.Is(err, syncer.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if len(strings.TrimSpace(string(body))) == 0 {
			return nil
		}
		_, err = aiV.Merge(body)
		return err
	}
	return syncer.Sync(ctx, aiV, aiRemote)
}

// noteVaultChanged 在本地写入成功后调用。短时间里的连续修改合成一次同步。
func (a *app) noteVaultChanged() {
	if !a.vaultOpen() {
		return
	}
	a.exportSyncDir()
	if !a.syncConfigured() {
		return
	}
	delay := a.syncDelay
	if delay <= 0 {
		delay = defaultSyncDelay
	}
	if a.syncTimer != nil {
		a.syncTimer.Stop()
	}
	a.syncTimer = time.AfterFunc(delay, func() {
		if a.post == nil {
			return
		}
		a.post(func() { a.syncNow(false) })
	})
}

// noteAIVaultChanged 在独立 AI 会话分片写入成功后调用；仅当开启「同步 AI 会话」时触发同步。
func (a *app) noteAIVaultChanged() {
	if !a.vaultOpen() || !a.local.SyncAIChats {
		return
	}
	a.noteVaultChanged()
}

func (a *app) startSyncLoop() {
	if a.syncLoopStop != nil {
		return
	}
	every := a.syncEvery
	if every <= 0 {
		every = defaultSyncEvery
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.syncLoopStop = cancel
	go func() {
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if a.post == nil {
					continue
				}
				a.post(func() { a.syncNow(false) })
			}
		}
	}()
}

func (a *app) stopSyncLoop() {
	if a.syncTimer != nil {
		a.syncTimer.Stop()
		a.syncTimer = nil
	}
	if a.syncLoopStop != nil {
		a.syncLoopStop()
		a.syncLoopStop = nil
	}
	a.syncAgain = false
	a.syncManual = false
}

// syncNow 立刻同步一次。manual 为真时把结果告诉用户；自动同步失败只记下错误，避免反复弹窗。
func (a *app) syncNow(manual bool) {
	if !a.vaultOpen() {
		if manual {
			a.toast(ui.Toast{Title: locales.SyncLockedTitle(), Description: locales.SyncLockedDesc()})
		}
		return
	}
	if !a.syncConfigured() {
		if manual {
			a.toast(ui.Toast{Title: locales.SyncNotConfiguredTitle(), Description: locales.SyncNotConfiguredDesc()})
		}
		return
	}
	if a.post == nil {
		return
	}
	if a.syncing {
		a.syncAgain = true
		if manual {
			a.syncManual = true
		}
		return
	}
	a.syncing = true
	a.emitSync()
	fileURL, user, pass := a.local.SyncURL, a.local.SyncUser, a.syncPassword()
	syncAI := a.local.SyncAIChats
	v := a.vault
	aiV := a.aiVault
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		remote, err := newSyncRemote(fileURL, user, pass)
		mainSynced := false
		if err == nil {
			err = syncer.Sync(ctx, v, remote)
			if err == nil {
				mainSynced = true
			}
		}
		var aiErr error
		if mainSynced && syncAI && aiV != nil && aiV.State() == vault.Unlocked {
			if aiURL, urlErr := aiChatSyncURL(fileURL); urlErr != nil {
				aiErr = urlErr
			} else if aiRemote, rErr := newSyncRemote(aiURL, user, pass); rErr != nil {
				aiErr = rErr
			} else {
				aiErr = syncAIChatShard(ctx, aiV, aiRemote)
			}
		}
		a.post(func() {
			a.syncing = false
			if !a.vaultOpen() || a.vault != v {
				a.emitSync()
				return
			}
			if err != nil {
				a.syncErr = syncUserMessage(err)
				a.syncDifferentVault = errors.Is(err, vault.ErrDifferentVault)
				if a.syncDifferentVault && a.vault.Empty() {
					a.syncErr = locales.SyncDiffVaultEmptyDevice()
				}
				if manual {
					a.toast(ui.Toast{Title: locales.SyncFailedTitle(), Description: a.syncErr, Type: "error"})
				}
			} else {
				a.syncDifferentVault = false
				a.lastSync = time.Now()
				a.reload()
				if aiErr != nil {
					a.syncErr = locales.SyncAIShardFailedPrefix(syncUserMessage(aiErr))
					if manual {
						a.toast(ui.Toast{Title: locales.SyncAIShardFailedTitle(), Description: a.syncErr, Type: "error"})
					}
				} else {
					a.syncErr = ""
					if manual {
						a.toast(ui.Toast{Title: locales.SyncDoneToast()})
					}
				}
			}
			a.emitSync()
			if a.syncAgain {
				againManual := a.syncManual
				a.syncAgain, a.syncManual = false, false
				a.syncNow(againManual)
			}
		})
	}()
}

func syncUserMessage(err error) string {
	switch {
	case errors.Is(err, syncer.ErrAuth):
		detail := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(err.Error(), syncer.ErrAuth.Error()), ":"))
		if detail != "" {
			return detail
		}
		return locales.SyncErrAuth()
	case errors.Is(err, syncer.ErrUnavailable):
		s := err.Error()
		prefix := locales.SyncErrUnavailable()
		if strings.HasPrefix(s, syncer.ErrUnavailable.Error()) {
			return prefix + strings.TrimPrefix(s, syncer.ErrUnavailable.Error())
		}
		if !strings.HasPrefix(s, prefix) {
			return prefix + ": " + s
		}
		return s
	case errors.Is(err, syncer.ErrConflict):
		return locales.SyncErrConflict()
	case errors.Is(err, syncer.ErrNoFolder):
		detail := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(err.Error(), syncer.ErrNoFolder.Error()), ":"))
		if detail != "" {
			return detail
		}
		return locales.SyncErrNoFolder()
	case errors.Is(err, syncer.ErrNoETag):
		return locales.SyncErrNoETag()
	case errors.Is(err, vault.ErrDifferentVault):
		return locales.SyncErrDiffVault()
	case errors.Is(err, vault.ErrLocked):
		return locales.SyncErrLocked()
	default:
		msg := strings.TrimSpace(err.Error())
		if msg != "" {
			return msg
		}
		return locales.SyncErrDefault()
	}
}
