package syncer

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"serval/core/vault"

	"golang.org/x/net/webdav"
)

func init() {
	// 测试里用很低的派生成本，正式参数见 vault.DefaultKDF。
	vault.DefaultKDF = vault.KDF{Alg: "argon2id", Time: 1, MemoryKiB: 1024, Threads: 1}
}

const syncPassword = "correct horse"

func twoDevices(t *testing.T) (*vault.Vault, *vault.Vault) {
	t.Helper()
	dir := t.TempDir()
	a, err := vault.Open(filepath.Join(dir, "a.json"), "device-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Protect(syncPassword); err != nil {
		t.Fatal(err)
	}
	if err := a.Put("host", "seed", []byte(`{"name":"seed"}`)); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "a.json"))
	if err != nil {
		t.Fatal(err)
	}
	pathB := filepath.Join(dir, "b.json")
	if err := os.WriteFile(pathB, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := vault.Open(pathB, "device-b")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Unlock(syncPassword); err != nil {
		t.Fatal(err)
	}
	return a, b
}

func hostIDs(t *testing.T, v *vault.Vault) map[string]bool {
	t.Helper()
	list, err := v.List("host")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, r := range list {
		out[r.ID] = true
	}
	return out
}

func mustHave(t *testing.T, v *vault.Vault, ids ...string) {
	t.Helper()
	got := hostIDs(t, v)
	for _, id := range ids {
		if !got[id] {
			t.Fatalf("缺少主机 %s，现有 %v", id, got)
		}
	}
}

func TestProbe(t *testing.T) {
	url, client := webdavServer(t, "alice", "s3cret")
	ctx := context.Background()
	ok := &Client{URL: url, User: "alice", Password: "s3cret", HTTP: client}
	if err := ok.Probe(ctx); err != nil {
		t.Fatalf("文件还不存在时也应能连上: %v", err)
	}
	bad := &Client{URL: url, User: "alice", Password: "nope", HTTP: client}
	if err := bad.Probe(ctx); !errors.Is(err, ErrAuth) {
		t.Fatalf("密码错误应返回 ErrAuth，得到 %v", err)
	}
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL + "/vault.json"
	closedClient := closed.Client()
	closed.Close()
	if err := (&Client{URL: closedURL, HTTP: closedClient}).Probe(ctx); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("连不上时应返回 ErrUnavailable，得到 %v", err)
	}
}

func TestFileURL(t *testing.T) {
	got, err := FileURL("https://dav.example/remote/")
	if err != nil || got != "https://dav.example/remote/vault.json" {
		t.Fatalf("目录地址 = %q %v", got, err)
	}
	got, err = FileURL("http://127.0.0.1:9/vault.json")
	if err != nil || got != "http://127.0.0.1:9/vault.json" {
		t.Fatalf("文件地址 = %q %v", got, err)
	}
	if _, err := FileURL("https://user:secret@dav.example/a"); err == nil {
		t.Fatal("地址里的账号密码应被拒绝")
	}
	if _, err := FileURL("ftp://dav.example/a"); err == nil {
		t.Fatal("只接受 http 和 https")
	}
}

func TestWebDAVTwoDevicesConverge(t *testing.T) {
	a, b := twoDevices(t)
	if err := a.Put("host", "from-a", []byte(`{"name":"from-a"}`)); err != nil {
		t.Fatal(err)
	}
	if err := b.Put("host", "from-b", []byte(`{"name":"from-b"}`)); err != nil {
		t.Fatal(err)
	}
	url, client := webdavServer(t, "alice", "s3cret")
	ctx := context.Background()
	ca := &Client{URL: url, User: "alice", Password: "s3cret", HTTP: client}
	cb := &Client{URL: url, User: "alice", Password: "s3cret", HTTP: client}
	if err := Sync(ctx, a, ca); err != nil {
		t.Fatal(err)
	}
	if err := Sync(ctx, b, cb); err != nil {
		t.Fatal(err)
	}
	if err := Sync(ctx, a, ca); err != nil {
		t.Fatal(err)
	}
	mustHave(t, a, "seed", "from-a", "from-b")
	mustHave(t, b, "seed", "from-a", "from-b")

	wrong := &Client{URL: url, User: "alice", Password: "nope", HTTP: client}
	if err := Sync(ctx, a, wrong); !errors.Is(err, ErrAuth) {
		t.Fatalf("密码错误应返回 ErrAuth，得到 %v", err)
	}
}

func TestSyncRetriesWhenRemoteChanges(t *testing.T) {
	a, b := twoDevices(t)
	if err := b.Put("host", "from-b", []byte(`{"name":"from-b"}`)); err != nil {
		t.Fatal(err)
	}
	first, err := b.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Put("host", "from-b2", []byte(`{"name":"from-b2"}`)); err != nil {
		t.Fatal(err)
	}
	second, err := b.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Put("host", "from-a", []byte(`{"name":"from-a"}`)); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(&swapOnce{body: first, sneak: second})
	t.Cleanup(srv.Close)
	if err := Sync(context.Background(), a, &Client{URL: srv.URL}); err != nil {
		t.Fatal(err)
	}
	mustHave(t, a, "seed", "from-a", "from-b", "from-b2")
	remote := openSnapshot(t, srv.Config.Handler.(*swapOnce).snapshot(), a.Key())
	mustHave(t, remote, "seed", "from-a", "from-b", "from-b2")
}

func TestSyncOfflineKeepsLocalChanges(t *testing.T) {
	a, _ := twoDevices(t)
	dir := t.TempDir()
	handler := webdavHandler(dir)
	srv := httptest.NewServer(handler)
	client := srv.Client()
	url := srv.URL + "/vault.json"
	if err := Sync(context.Background(), a, &Client{URL: url, HTTP: client}); err != nil {
		t.Fatal(err)
	}
	srv.Close()
	if err := a.Put("host", "offline", []byte(`{"name":"offline"}`)); err != nil {
		t.Fatal(err)
	}
	err := Sync(context.Background(), a, &Client{URL: url, HTTP: client})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("断网应返回 ErrUnavailable，得到 %v", err)
	}
	mustHave(t, a, "seed", "offline")

	srv = httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	if err := Sync(context.Background(), a, &Client{URL: srv.URL + "/vault.json", HTTP: srv.Client()}); err != nil {
		t.Fatal(err)
	}
	remote := openSnapshot(t, mustRead(t, filepath.Join(dir, "vault.json")), a.Key())
	mustHave(t, remote, "seed", "offline")
}

func TestSyncRejectsDifferentVault(t *testing.T) {
	a, _ := twoDevices(t)
	other, err := vault.Open(filepath.Join(t.TempDir(), "other.json"), "other")
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Protect(syncPassword); err != nil {
		t.Fatal(err)
	}
	if err := other.Put("host", "foreign", []byte(`{"name":"foreign"}`)); err != nil {
		t.Fatal(err)
	}
	foreign, err := other.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(&swapOnce{body: foreign})
	t.Cleanup(srv.Close)
	err = Sync(context.Background(), a, &Client{URL: srv.URL})
	if !errors.Is(err, vault.ErrDifferentVault) {
		t.Fatalf("另一个保险库应拒绝合并，得到 %v", err)
	}
	if !bytes.Equal(srv.Config.Handler.(*swapOnce).snapshot(), foreign) {
		t.Fatal("拒绝合并后不应覆盖远端")
	}
	if hostIDs(t, a)["foreign"] {
		t.Fatal("本机不应出现另一个保险库的主机")
	}
}

func TestUploadNeedsParentFolder(t *testing.T) {
	a, _ := twoDevices(t)
	dir := t.TempDir()
	srv := httptest.NewServer(webdavHandler(dir))
	t.Cleanup(srv.Close)
	err := Sync(context.Background(), a, &Client{URL: srv.URL + "/missing/vault.json", HTTP: srv.Client()})
	if !errors.Is(err, ErrNoFolder) {
		t.Fatalf("上一级目录不存在应返回 ErrNoFolder，得到 %v", err)
	}
	mustHave(t, a, "seed")
}

func TestConcurrentSyncConverges(t *testing.T) {
	a, b := twoDevices(t)
	if err := a.Put("host", "from-a", []byte(`{"name":"from-a"}`)); err != nil {
		t.Fatal(err)
	}
	if err := b.Put("host", "from-b", []byte(`{"name":"from-b"}`)); err != nil {
		t.Fatal(err)
	}
	url, httpClient := webdavServer(t, "alice", "s3cret")
	ctx := context.Background()
	var wg sync.WaitGroup
	var errA, errB error
	wg.Add(2)
	go func() {
		defer wg.Done()
		errA = Sync(ctx, a, &Client{URL: url, User: "alice", Password: "s3cret", HTTP: httpClient})
	}()
	go func() {
		defer wg.Done()
		errB = Sync(ctx, b, &Client{URL: url, User: "alice", Password: "s3cret", HTTP: httpClient})
	}()
	wg.Wait()
	if errA != nil || errB != nil {
		t.Fatalf("并发同步: a=%v b=%v", errA, errB)
	}
	// 并发时后上传的那份才在服务器上。再轮流同步两轮，先同步的那台才能拿到后一台刚传上去的合并结果。
	ca := &Client{URL: url, User: "alice", Password: "s3cret", HTTP: httpClient}
	for range 2 {
		if err := Sync(ctx, a, ca); err != nil {
			t.Fatal(err)
		}
		if err := Sync(ctx, b, ca); err != nil {
			t.Fatal(err)
		}
	}
	mustHave(t, a, "seed", "from-a", "from-b")
	mustHave(t, b, "seed", "from-a", "from-b")
}

func webdavHandler(dir string) http.Handler {
	return &etagGuard{next: &webdav.Handler{
		FileSystem: webdav.Dir(dir),
		LockSystem: webdav.NewMemLS(),
	}}
}

func webdavServer(t *testing.T, user, pass string) (string, *http.Client) {
	t.Helper()
	dir := t.TempDir()
	srv := httptest.NewServer(basicAuth(user, pass, webdavHandler(dir)))
	t.Cleanup(srv.Close)
	return srv.URL + "/vault.json", srv.Client()
}

// etagGuard 让测试用的 WebDAV 遵守 If-Match 和 If-None-Match。
// golang.org/x/net/webdav 会返回 ETag，但不会检查这两个请求头。
type etagGuard struct {
	next http.Handler
	mu   sync.Mutex
}

func (e *etagGuard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		e.next.ServeHTTP(w, r)
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	head := r.Clone(r.Context())
	head.Method = http.MethodHead
	head.Body = nil
	head.ContentLength = 0
	rec := httptest.NewRecorder()
	e.next.ServeHTTP(rec, head)
	exists := rec.Code == http.StatusOK
	etag := rec.Header().Get("ETag")
	if match := r.Header.Get("If-Match"); match != "" && (!exists || etag != match) {
		http.Error(w, "precondition failed", http.StatusPreconditionFailed)
		return
	}
	if r.Header.Get("If-None-Match") == "*" && exists {
		http.Error(w, "precondition failed", http.StatusPreconditionFailed)
		return
	}
	e.next.ServeHTTP(w, r)
}

func basicAuth(user, pass string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != user || p != pass {
			w.Header().Set("WWW-Authenticate", `Basic realm="serval"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// swapOnce 第一次带 If-Match 的上传一律拒绝，并把内容换成 sneak，用来逼出重试。
type swapOnce struct {
	mu      sync.Mutex
	body    []byte
	sneak   []byte
	etag    int
	sneaked bool
}

func (s *swapOnce) snapshot() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.body...)
}

func (s *swapOnce) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if s.body == nil {
			http.NotFound(w, r)
			return
		}
		if s.etag == 0 {
			s.etag = 1
		}
		w.Header().Set("ETag", etagText(s.etag))
		if r.Method == http.MethodGet {
			w.Write(s.body)
		}
	case http.MethodPut:
		data, err := io.ReadAll(io.LimitReader(r.Body, maxVaultBytes+1))
		if err != nil || len(data) > maxVaultBytes {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		ifMatch := r.Header.Get("If-Match")
		if s.body == nil {
			if ifMatch != "" {
				http.Error(w, "precondition failed", http.StatusPreconditionFailed)
				return
			}
			s.body = data
			s.etag = 1
			w.Header().Set("ETag", etagText(s.etag))
			w.WriteHeader(http.StatusCreated)
			return
		}
		if s.etag == 0 {
			s.etag = 1
		}
		if ifMatch != etagText(s.etag) {
			http.Error(w, "precondition failed", http.StatusPreconditionFailed)
			return
		}
		if !s.sneaked && s.sneak != nil {
			s.sneaked = true
			s.body = append([]byte(nil), s.sneak...)
			s.etag++
			http.Error(w, "precondition failed", http.StatusPreconditionFailed)
			return
		}
		s.body = data
		s.etag++
		w.Header().Set("ETag", etagText(s.etag))
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

func etagText(n int) string {
	return `"` + itoa(n) + `"`
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [16]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func openSnapshot(t *testing.T, raw, key []byte) *vault.Vault {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vault.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	v, err := vault.Open(path, "reader")
	if err != nil {
		t.Fatal(err)
	}
	if err := v.UnlockWithKey(key); err != nil {
		t.Fatal(err)
	}
	return v
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestWebDAVRetryOn502AndStreamError(t *testing.T) {
	var count int
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count++
		if count == 1 {
			// 第一次返回 502 Bad Gateway
			w.WriteHeader(http.StatusBadGateway)
			w.Write([]byte("bad gateway"))
			return
		}
		// 第二次返回正常
		w.Header().Set("ETag", `"v1"`)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"vault":"test"}`))
	}))
	defer ts.Close()

	c := &Client{
		URL:  ts.URL + "/vault.json",
		HTTP: ts.Client(),
	}

	// Probe 应在重试后成功
	count = 0
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("Probe 遇到 502 后重试应该成功，得到: %v", err)
	}

	// Download 应在重试后成功
	count = 0
	data, etag, err := c.Download(context.Background())
	if err != nil {
		t.Fatalf("Download 遇到 502 后重试应该成功，得到: %v", err)
	}
	if string(data) != `{"vault":"test"}` || etag != `"v1"` {
		t.Fatalf("Download 得到非预期数据: %s, etag: %s", string(data), etag)
	}
}

type canceledDownload struct {
	Remote
	cancel context.CancelFunc
	body   []byte
}

func (r canceledDownload) Download(context.Context) ([]byte, string, error) {
	r.cancel()
	return r.body, "etag", nil
}

func TestCanceledDownloadDoesNotMerge(t *testing.T) {
	a, b := twoDevices(t)
	if err := b.Put("host", "late", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	body, err := b.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := Sync(ctx, a, canceledDownload{cancel: cancel, body: body}); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消结果异常: %v", err)
	}
	if _, ok, err := a.Get("late"); err != nil || ok {
		t.Fatal("取消后仍合并了旧目标数据")
	}
}

func TestWebDAVRedirectBlockedAndETagTOCTOU(t *testing.T) {
	// 1. 重定向拦截与 FileURLWithDir/strongETag 边界。
	if _, err := FileURLWithDir("https://dav.example.com", "../escape"); err == nil {
		t.Fatal("FileURLWithDir 应拒绝 ..")
	}
	if got := strongETag("*"); got != "" {
		t.Fatalf("strongETag(*) 应返回空，got %q", got)
	}
	check := newSafeRedirectCheck()
	rHTTPS, _ := http.NewRequest(http.MethodGet, "https://dav.example.com/vault.json", nil)
	rHTTP, _ := http.NewRequest(http.MethodGet, "http://dav.example.com/vault.json", nil)
	rOther, _ := http.NewRequest(http.MethodGet, "https://evil.example.com/vault.json", nil)
	if err := check(rHTTP, []*http.Request{rHTTPS}); err == nil {
		t.Fatal("应拒绝 https -> http 降级重定向")
	}
	if err := check(rOther, []*http.Request{rHTTPS}); err == nil {
		t.Fatal("应拒绝跨主机重定向")
	}
	if isTransientErr(errRedirectBlocked) {
		t.Fatal("拦截重定向不应被当成瞬态错误重试")
	}

	// 2. GET 无 ETag 头时：先变后稳的双 PROPFIND 校验应自动重试直到一致。
	var propCount, getCount int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case "PROPFIND":
			propCount++
			etag := `"v2"`
			if propCount == 1 {
				etag = `"v1"`
			}
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = w.Write([]byte(`<D:multistatus xmlns:D="DAV:"><D:response><D:propstat><D:prop><D:getetag>` + etag + `</D:getetag></D:prop></D:propstat></D:response></D:multistatus>`))
		case http.MethodGet:
			getCount++
			body := `{"v":1}`
			if getCount >= 3 {
				body = `{"v":2}`
			}
			_, _ = w.Write([]byte(body))
		}
	}))
	defer srv.Close()
	c := &Client{URL: srv.URL + "/vault.json", HTTP: srv.Client()}
	data, etag, err := c.Download(context.Background())
	if err != nil {
		t.Fatalf("双 PROPFIND 重试后应成功，got %v", err)
	}
	if string(data) != `{"v":2}` || etag != `"v2"` {
		t.Fatalf("期望得到一致的 v2 快照，got data=%q etag=%q", data, etag)
	}

	// 3. 端到端 HTTP 302 跨主机重定向必须被拦截。
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("不应该跟随跨主机重定向到 evil 服务器")
		w.WriteHeader(http.StatusOK)
	}))
	defer evil.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evil.URL+"/steal", http.StatusFound)
	}))
	defer redir.Close()
	rc := &Client{URL: redir.URL + "/vault.json", User: "u", Password: "p"}
	if _, _, err := rc.Download(context.Background()); err == nil || !errors.Is(err, errRedirectBlocked) {
		t.Fatalf("端到端跨主机重定向应返回 errRedirectBlocked，got %v", err)
	}

	// 4. gzip 上传/下载回环与解压体积炸弹拦截。
	plain := []byte(`{"format":1,"vaultId":"gz","records":[]}`)
	gz, err := compressGzip(plain)
	if err != nil {
		t.Fatal(err)
	}
	got, err := readLimited(bytes.NewReader(gz))
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("gzip 解压回环失败: got=%q err=%v", got, err)
	}
	var bomb bytes.Buffer
	zw := gzip.NewWriter(&bomb)
	chunk := make([]byte, 1<<20)
	for range 33 {
		if _, err := zw.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	_ = zw.Close()
	if _, err := readLimited(bytes.NewReader(bomb.Bytes())); err == nil || !errors.Is(err, errPermanent) {
		t.Fatalf("超限 gzip 炸弹应返回 errPermanent，got %v", err)
	}
}
