package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/Arifzyn19/AR-CDN/internal/cache"
	"github.com/Arifzyn19/AR-CDN/internal/repository"
	"github.com/Arifzyn19/AR-CDN/internal/service"
	"github.com/Arifzyn19/AR-CDN/internal/storage/local"
	"github.com/Arifzyn19/AR-CDN/internal/storage/s3"
	"github.com/Arifzyn19/AR-CDN/internal/storage/s3/s3test"
)

const password = "kuda baterai staples"

type panelEnv struct {
	t      *testing.T
	h      http.Handler
	log    *syncBuffer
	token  string
	cookie *http.Cookie
	repo   *repository.Repository
}

func newPanelEnv(t *testing.T) *panelEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	e := &panelEnv{t: t, log: &syncBuffer{}}
	log := slog.New(slog.NewJSONHandler(e.log, nil))
	var err error
	if e.repo, err = repository.Open(ctx, filepath.Join(dir, "db")); err != nil {
		t.Fatal(err)
	}
	driver, err := local.New(filepath.Join(dir, "storage"))
	if err != nil {
		t.Fatal(err)
	}
	files, err := service.NewFiles(e.repo, filepath.Join(dir, "tmp"), maxSize, log, driver)
	if err != nil {
		t.Fatal(err)
	}
	c, err := cache.Open(filepath.Join(dir, "cache"), 10*maxSize, log)
	if err != nil {
		t.Fatal(err)
	}
	files.UseCache(c)
	tokens := service.NewTokens(e.repo)
	if _, e.token, err = tokens.Create(ctx, "test"); err != nil {
		t.Fatal(err)
	}
	e.h = New(Options{Files: files, Tokens: tokens, Sessions: service.NewSessions(e.repo, hashFor(t, password)),
		Log: log, MaxFileSize: maxSize, RequestTimeout: 5 * time.Second, UploadTimeout: 5 * time.Second,
		ImageBaseURL: "https://img.test", VideoBaseURL: "https://vid.test"})
	t.Cleanup(func() {
		if strings.Contains(e.log.String(), password) || (e.cookie != nil && strings.Contains(e.log.String(), e.cookie.Value)) {
			t.Error("password atau sesi bocor ke log")
		}
		driver.Close()
		e.repo.Close()
	})
	return e
}

func hashFor(t *testing.T, password string) string {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return string(hash)
}

// call mengirim JSON dengan cookie sesi, kalau sudah login. Hasilnya dibaca ke out.
func (e *panelEnv) call(method, path, body string, out any, headers ...string) *http.Response {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if e.cookie != nil {
		req.AddCookie(e.cookie)
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	return e.send(req, out)
}

func (e *panelEnv) send(req *http.Request, out any) *http.Response {
	e.t.Helper()
	w := httptest.NewRecorder()
	e.h.ServeHTTP(recorder{w}, req)
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%s %s: %d %q", req.Method, req.URL, w.Code, w.Body)
		}
	}
	return w.Result()
}

// recorder menerima pengaturan batas waktu, yang tidak dikenal ResponseRecorder.
type recorder struct{ *httptest.ResponseRecorder }

func (recorder) SetReadDeadline(time.Time) error  { return nil }
func (recorder) SetWriteDeadline(time.Time) error { return nil }

func (e *panelEnv) want(res *http.Response, status int) {
	e.t.Helper()
	if res.StatusCode != status {
		b, _ := io.ReadAll(res.Body)
		e.t.Errorf("status %d, harusnya %d: %s", res.StatusCode, status, b)
	}
}

func (e *panelEnv) login() {
	e.t.Helper()
	res := e.call("POST", "/api/v1/session", `{"password":"`+password+`"}`, nil)
	e.want(res, 200)
	if len(res.Cookies()) != 1 {
		e.t.Fatal("tidak ada cookie")
	}
	e.cookie = res.Cookies()[0]
}

func TestLoginSession(t *testing.T) {
	e := newPanelEnv(t)
	e.want(e.call("GET", "/api/v1/session", "", nil), 401)
	e.want(e.call("POST", "/api/v1/session", `{"password":"salah"}`, nil), 401)
	e.want(e.call("POST", "/api/v1/session", `bukan json`, nil), 400)
	e.login()
	c := e.cookie
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Domain != "" || c.MaxAge != 30*24*3600 || !strings.HasPrefix(c.Name, "__Host-") {
		t.Errorf("cookie: %+v", c)
	}
	e.want(e.call("GET", "/api/v1/session", "", nil), 200)
	e.want(e.call("GET", "/api/v1/files", "", nil), 200)
	// Token yang salah tidak boleh jatuh kembali ke sesi.
	e.want(e.call("GET", "/api/v1/files", "", nil, "Authorization", "Bearer arcdn_salah"), 401)

	// Sesi gugur kalau password diganti atau waktunya habis.
	ctx := context.Background()
	if err := service.NewSessions(e.repo, hashFor(t, "password yang baru")).Verify(ctx, c.Value); err == nil {
		t.Error("sesi lama berlaku setelah password diganti")
	}
	if err := e.repo.CreateSession(ctx, "h", "c", time.Now().Add(-time.Hour), time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if ok, _ := e.repo.SessionActive(ctx, "h", "c", time.Now()); ok {
		t.Error("sesi kedaluwarsa masih berlaku")
	}

	res := e.call("DELETE", "/api/v1/session", "", nil)
	e.want(res, 204)
	if got := res.Cookies(); len(got) != 1 || got[0].MaxAge >= 0 {
		t.Errorf("cookie tidak dihapus: %v", got)
	}
	e.want(e.call("GET", "/api/v1/files", "", nil), 401) // cookie lama tidak berlaku lagi
}

func TestLoginIsRateLimited(t *testing.T) {
	e := newPanelEnv(t)
	attempt := func(ip, password string) *http.Response {
		req := httptest.NewRequest("POST", "/api/v1/session", strings.NewReader(`{"password":"`+password+`"}`))
		req.RemoteAddr = ip
		return e.send(req, nil)
	}
	for range loginAttempts {
		e.want(attempt("10.0.0.1:1", "salah"), 401)
	}
	res := attempt("10.0.0.1:2", password) // password benar pun ditahan
	e.want(res, 429)
	if res.Header.Get("Retry-After") == "" {
		t.Error("Retry-After tidak ada")
	}
	e.want(attempt("10.0.0.2:1", password), 200)

	l := newLoginLimiter()
	now := time.Now()
	l.now = func() time.Time { return now }
	key := netip.MustParsePrefix("10.0.0.1/32")
	for range loginAttempts {
		l.take(key)
	}
	if l.take(key) != loginWindow {
		t.Error("batas tidak berlaku")
	}
	now = now.Add(loginWindow)
	if l.take(key) != 0 {
		t.Error("jatah tidak kembali setelah jendela waktu habis")
	}
}

func TestClientKey(t *testing.T) {
	for addr, want := range map[string]string{
		"10.0.0.1:80": "10.0.0.1/32", "[::ffff:10.0.0.1]:80": "10.0.0.1/32", "[2001:db8:1:2:3::4]:80": "2001:db8:1:2::/64",
	} {
		if got := clientKey(&http.Request{RemoteAddr: addr}).String(); got != want {
			t.Errorf("%s = %s, harusnya %s", addr, got, want)
		}
	}
}

func TestCrossOriginRequestsAreRejected(t *testing.T) {
	e := newPanelEnv(t)
	e.login()
	for name, headers := range map[string][]string{
		"situs lain":       {"Sec-Fetch-Site", "cross-site"},
		"subdomain lain":   {"Sec-Fetch-Site", "same-site"},
		"browser lama":     {"Sec-Fetch-Site", "", "Origin", "https://jahat.test"},
		"login situs lain": {"Sec-Fetch-Site", "cross-site"},
	} {
		path, body := "/api/v1/folders", `{"name":"x"}`
		if strings.HasPrefix(name, "login") {
			path, body = "/api/v1/session", `{"password":"`+password+`"}`
		}
		if res := e.call("POST", path, body, nil, headers...); res.StatusCode != 403 {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	e.want(e.call("POST", "/api/v1/folders", `{"name":"x"}`, nil), 201)
	// Klien bukan browser dengan API token tetap bisa.
	req := httptest.NewRequest("POST", "/api/v1/folders", strings.NewReader(`{"name":"y"}`))
	req.Header.Set("Authorization", "Bearer "+e.token)
	e.want(e.send(req, nil), 201)
}

func TestTokensAreManagedFromPanelOnly(t *testing.T) {
	e := newPanelEnv(t)
	for _, route := range [][2]string{{"GET", "/tokens"}, {"POST", "/tokens"}, {"DELETE", "/tokens/1"}, {"GET", "/status"}} {
		if res := e.call(route[0], "/api/v1"+route[1], `{"name":"x"}`, nil, "Authorization", "Bearer "+e.token); res.StatusCode != 401 {
			t.Errorf("%v dengan API token: %d", route, res.StatusCode)
		}
	}
	e.login()
	var created struct {
		ID    int64
		Token string
	}
	e.want(e.call("POST", "/api/v1/tokens", `{"name":" ponsel "}`, &created), 201)
	bearer := []string{"Authorization", "Bearer " + created.Token}
	e.want(e.call("GET", "/api/v1/files", "", nil, bearer...), 200)

	var raw json.RawMessage
	e.call("GET", "/api/v1/tokens", "", &raw)
	if s := string(raw); !strings.Contains(s, `"ponsel"`) || strings.Contains(s, created.Token) {
		t.Errorf("daftar token: %s", s)
	}
	path := fmt.Sprintf("/api/v1/tokens/%d", created.ID)
	e.want(e.call("DELETE", path, "", nil), 204)
	e.want(e.call("DELETE", path, "", nil), 404)
	e.want(e.call("GET", "/api/v1/files", "", nil, bearer...), 401)
	e.want(e.call("POST", "/api/v1/tokens", `{"name":" "}`, nil), 400)
	if strings.Contains(e.log.String(), created.Token) {
		t.Error("token bocor ke log")
	}
}

func (e *panelEnv) upload(query, name, content string) response {
	e.t.Helper()
	ct, body := form(e.t, "file", name, content)
	var out response
	res := e.call("POST", "/api/v1/files"+query, body.String(), &out, "Content-Type", ct)
	out.status = res.StatusCode
	return out
}

func TestFoldersAndFilters(t *testing.T) {
	e := newPanelEnv(t)
	e.login()
	var folder struct {
		Folder struct{ ID int64 }
	}
	e.want(e.call("POST", "/api/v1/folders", `{"name":"Liburan"}`, &folder), 201)
	e.want(e.call("POST", "/api/v1/folders", `{"name":"liburan"}`, nil), 409)
	e.want(e.call("POST", "/api/v1/folders", `{"name":"`+strings.Repeat("x", 61)+`"}`, nil), 400)
	id := folder.Folder.ID

	image := e.upload("", "a.png", png+"1").File.ID
	inFolder := e.upload(fmt.Sprintf("?folder_id=%d", id), "b.png", png+"2")
	if inFolder.status != 201 || inFolder.File.Folder != "Liburan" {
		t.Errorf("upload ke folder: %+v", inFolder)
	}
	e.upload("", "c.mp4", mp4Head)
	for _, bad := range []string{"999", "0", "x"} {
		if got := e.upload("?folder_id="+bad, "z.png", png+"z"); got.status != 404 {
			t.Errorf("folder %s: %d", bad, got.status)
		}
	}

	count := func(query string) int {
		t.Helper()
		var out struct{ Total int }
		e.want(e.call("GET", "/api/v1/files?"+query, "", &out), 200)
		return out.Total
	}
	check := func(want map[string]int) {
		t.Helper()
		for q, n := range want {
			if got := count(q); got != n {
				t.Errorf("%q: %d file, harusnya %d", q, got, n)
			}
		}
	}
	this := fmt.Sprintf("folder=%d", id)
	check(map[string]int{"": 3, "type=image": 2, "type=video": 1, "folder=none": 2, this: 1, this + "&type=video": 0, "folder=none&type=image&q=a": 1})
	for _, bad := range []string{"type=audio", "folder=0", "folder=-1", "folder=x"} {
		e.want(e.call("GET", "/api/v1/files?"+bad, "", nil), 400)
	}

	var moved struct{ Moved int }
	e.want(e.call("PATCH", "/api/v1/files", fmt.Sprintf(`{"ids":[%q,"tidakada"],"folder_id":%d}`, image, id), &moved), 200)
	if moved.Moved != 1 {
		t.Errorf("dipindah %d file", moved.Moved)
	}
	check(map[string]int{this: 2})
	e.want(e.call("PATCH", "/api/v1/files", fmt.Sprintf(`{"ids":[%q],"folder_id":null}`, image), nil), 200)
	check(map[string]int{this: 1, "folder=none": 2})
	e.want(e.call("PATCH", "/api/v1/files", fmt.Sprintf(`{"ids":[%q],"folder_id":999}`, image), nil), 404)
	e.want(e.call("PATCH", "/api/v1/files", `{"ids":[],"folder_id":null}`, nil), 400)

	path := fmt.Sprintf("/api/v1/folders/%d", id)
	e.want(e.call("PATCH", path, `{"name":"LIBURAN"}`, nil), 204) // ganti huruf besar kecil saja
	var list struct {
		Folders []struct {
			Name  string
			Files int
		}
	}
	e.call("GET", "/api/v1/folders", "", &list)
	if len(list.Folders) != 1 || list.Folders[0].Name != "LIBURAN" || list.Folders[0].Files != 1 {
		t.Errorf("folder: %+v", list)
	}
	e.want(e.call("DELETE", path, "", nil), 204)
	e.want(e.call("DELETE", path, "", nil), 404)
	check(map[string]int{"": 3, "folder=none": 3}) // file tidak ikut terhapus
}

func TestStatus(t *testing.T) {
	e := newPanelEnv(t)
	e.login()
	e.upload("", "a.png", png+"1")
	var s struct {
		Files    int
		Bytes    int64
		CacheMax int64 `json:"cache_max"`
		Storage  []struct {
			Driver      string
			Primary, OK bool
		}
	}
	e.want(e.call("GET", "/api/v1/status", "", &s), 200)
	if s.Files != 1 || s.Bytes != 9 || s.CacheMax != 10*maxSize || len(s.Storage) != 1 || !s.Storage[0].OK || !s.Storage[0].Primary {
		t.Errorf("%+v", s)
	}
}

func TestSecondCopyInAPI(t *testing.T) {
	second := s3test.New()
	defer second.Close()
	e := newPanelEnv(t)
	e.login()
	id := e.upload("", "a.png", png+"1").File.ID
	copyPath := "/api/v1/files/" + id + "/copy"

	var one struct{ File struct{ Copy *string } }
	e.want(e.call("GET", "/api/v1/files/"+id, "", &one), 200)
	if one.File.Copy != nil {
		t.Errorf("copy = %q saat fitur mati", *one.File.Copy)
	}
	e.want(e.call("POST", copyPath, "", nil), 409)

	driver, err := s3.New(s3.Options{Endpoint: second.URL, Region: s3test.Region, Bucket: s3test.Bucket, AccessKey: s3test.AccessKey,
		SecretKey: s3test.SecretKey, PartSize: s3.DefaultPartSize, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	disk, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	files, err := service.NewFiles(e.repo, t.TempDir(), maxSize, slog.New(slog.DiscardHandler), disk, driver)
	if err != nil {
		t.Fatal(err)
	}
	if err := files.EnableCopies("s3"); err != nil {
		t.Fatal(err)
	}
	e.h = New(Options{Files: files, Tokens: service.NewTokens(e.repo), Sessions: service.NewSessions(e.repo, hashFor(t, password)),
		Log: slog.New(slog.DiscardHandler), MaxFileSize: maxSize, RequestTimeout: 5 * time.Second, UploadTimeout: 5 * time.Second})
	e.login()

	state := func(want string) {
		t.Helper()
		e.want(e.call("GET", "/api/v1/files/"+id, "", &one), 200)
		if one.File.Copy == nil || *one.File.Copy != want {
			t.Errorf("copy = %v, harusnya %s", one.File.Copy, want)
		}
	}
	state("missing")
	e.want(e.call("POST", copyPath, "", nil), 202)
	state("waiting")
	e.want(e.call("POST", "/api/v1/files/tidakada/copy", "", nil), 404)

	var s struct {
		Storage []struct {
			Driver     string
			Copies, OK bool
		}
		Copies struct{ Waiting int }
	}
	e.want(e.call("GET", "/api/v1/status", "", &s), 200)
	if len(s.Storage) != 2 || !s.Storage[1].Copies || !s.Storage[1].OK || s.Copies.Waiting != 1 {
		t.Errorf("%+v", s)
	}
}
