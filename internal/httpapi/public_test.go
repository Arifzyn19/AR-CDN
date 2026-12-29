package httpapi

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/cache"
	"github.com/Arifzyn19/AR-CDN/internal/repository"
	"github.com/Arifzyn19/AR-CDN/internal/service"
	"github.com/Arifzyn19/AR-CDN/internal/storage/telegram"
	"github.com/Arifzyn19/AR-CDN/internal/storage/telegram/telegramtest"
)

const (
	mp4Head      = "\x00\x00\x00\x14ftypisom\x00\x00\x02\x00mp41"
	writeTimeout = 300 * time.Millisecond
)

type publicEnv struct {
	*env
	tg *telegramtest.Server
}

// newPublicEnv menyajikan file dari Telegram tiruan, dengan part 100 byte.
func newPublicEnv(t *testing.T, origins ...string) *publicEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	log := slog.New(slog.DiscardHandler)
	tg := telegramtest.New()
	t.Cleanup(tg.Close)
	repo, err := repository.Open(ctx, filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })
	driver, err := telegram.New(telegram.Options{APIURL: tg.URL, Token: telegramtest.Token,
		ChannelID: telegramtest.ChannelID, PartSize: 100, SendInterval: time.Nanosecond, Log: log})
	if err != nil {
		t.Fatal(err)
	}
	files, err := service.NewFiles(repo, filepath.Join(dir, "tmp"), maxSize, log, driver)
	if err != nil {
		t.Fatal(err)
	}
	c, err := cache.Open(filepath.Join(dir, "cache"), 10*maxSize, log)
	if err != nil {
		t.Fatal(err)
	}
	files.UseCache(c)
	tokens := service.NewTokens(repo)
	_, token, err := tokens.Create(ctx, "test")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(New(Options{Files: files, Tokens: tokens, Log: log, MaxFileSize: maxSize,
		RequestTimeout: 5 * time.Second, UploadTimeout: 5 * time.Second, CORSOrigins: origins,
		ImageBaseURL: "https://img.test", VideoBaseURL: "https://vid.test"}))
	srv.Config.ReadTimeout = writeTimeout
	srv.Config.WriteTimeout = writeTimeout
	srv.Start()
	t.Cleanup(srv.Close)
	return &publicEnv{env: &env{t: t, srv: srv, token: token, repo: repo}, tg: tg}
}

func (e *publicEnv) put(content string) (path string) {
	e.t.Helper()
	res := e.upload("nama asli.html", content)
	if res.status != 201 {
		e.t.Fatalf("upload: %+v", res)
	}
	_, path, _ = strings.Cut(strings.TrimPrefix(res.File.URL, "https://"), "/")
	return "/" + path
}

// fetch meminta tanpa token. headers berisi pasangan nama dan nilai.
func (e *publicEnv) fetch(method, path string, headers ...string) (*http.Response, string) {
	req, err := http.NewRequest(method, e.srv.URL+path, nil)
	if err != nil {
		e.t.Error(err)
		return &http.Response{Header: http.Header{}}, ""
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := e.srv.Client().Do(req)
	if err != nil {
		e.t.Error(err)
		return &http.Response{Header: http.Header{}}, ""
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		e.t.Error(err)
	}
	return res, string(body)
}

func TestURLComesFromConfigNotHost(t *testing.T) {
	e := newPublicEnv(t)
	image := e.upload("a", png)
	if want := "https://img.test/f/" + image.File.ID + ".png"; image.File.URL != want {
		t.Errorf("URL gambar %q", image.File.URL)
	}
	ct, body := form(t, "file", "a", mp4Head)
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/files", body)
	req.Host = "jahat.test"
	req.Header.Set("X-Forwarded-Host", "jahat.test")
	req.Header.Set("Content-Type", ct)
	req.Header.Set("Authorization", "Bearer "+e.token)
	video := e.send(req)
	if want := "https://vid.test/f/" + video.File.ID + ".mp4"; video.File.URL != want {
		t.Errorf("URL video %q", video.File.URL)
	}
}

func TestSecondAccessComesFromCache(t *testing.T) {
	e := newPublicEnv(t)
	content := png + strings.Repeat("x", 250)
	path := e.put(content)
	res, body := e.fetch("GET", path)
	if res.StatusCode != 200 || body != content {
		t.Fatalf("status %d, %d byte", res.StatusCode, len(body))
	}
	for name, want := range map[string]string{
		"Content-Type": "image/png", "X-Content-Type-Options": "nosniff", "Accept-Ranges": "bytes",
		"Cache-Control": "public, max-age=31536000, immutable", "Content-Length": "258",
	} {
		if got := res.Header.Get(name); got != want {
			t.Errorf("%s: %q", name, got)
		}
	}
	// Storage mati total.
	e.tg.FailWhen(func(string, int) *telegramtest.Failure { return &telegramtest.Failure{} })
	before := e.tg.Calls("download") + e.tg.Calls("getFile")
	if res, body := e.fetch("GET", path); res.StatusCode != 200 || body != content {
		t.Errorf("dari cache: status %d", res.StatusCode)
	}
	if after := e.tg.Calls("download") + e.tg.Calls("getFile"); after != before {
		t.Error("akses kedua memanggil storage")
	}
}

func TestFiftyConcurrentRequestsFetchOnce(t *testing.T) {
	e := newPublicEnv(t)
	content := png + "x"
	path := e.put(content)
	e.tg.FailWhen(func(m string, _ int) *telegramtest.Failure {
		if m == "download" {
			time.Sleep(200 * time.Millisecond) // beri waktu semua request berkumpul
		}
		return nil
	})
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			if res, body := e.fetch("GET", path); res.StatusCode != 200 || body != content {
				t.Errorf("status %d", res.StatusCode)
			}
		})
	}
	wg.Wait()
	if n := e.tg.Calls("download"); n != 1 {
		t.Errorf("%d pengambilan dari storage", n)
	}
}

func TestSlowFirstFetchOutlivesWriteTimeout(t *testing.T) {
	e := newPublicEnv(t)
	path := e.put(png)
	var failure *telegramtest.Failure
	slow := func(m string, _ int) *telegramtest.Failure {
		if m == "download" {
			time.Sleep(3 * writeTimeout)
			return failure
		}
		return nil
	}
	// Respons error juga harus sampai, bukan koneksi yang terputus.
	failure = &telegramtest.Failure{Code: 400}
	e.tg.FailWhen(slow)
	if res, _ := e.fetch("GET", path); res.StatusCode != 500 {
		t.Errorf("gagal: status %d", res.StatusCode)
	}
	failure = nil
	e.tg.FailWhen(slow)
	if res, body := e.fetch("GET", path); res.StatusCode != 200 || body != png {
		t.Errorf("berhasil: status %d, isi %q", res.StatusCode, body)
	}
}

func TestHeadAndNotModifiedSkipStorage(t *testing.T) {
	e := newPublicEnv(t)
	path := e.put(png)
	res, body := e.fetch("HEAD", path)
	etag := res.Header.Get("ETag")
	if res.StatusCode != 200 || body != "" || res.ContentLength != int64(len(png)) || etag == "" {
		t.Errorf("HEAD: %d, panjang %d, ETag %q", res.StatusCode, res.ContentLength, etag)
	}
	for _, match := range []string{etag, "W/" + etag} {
		if res, body := e.fetch("GET", path, "If-None-Match", match); res.StatusCode != 304 || body != "" || res.Header.Get("Cache-Control") != cacheForever {
			t.Errorf("If-None-Match %s: %d", match, res.StatusCode)
		}
	}
	if n := e.tg.Calls("download"); n != 0 {
		t.Errorf("storage dipanggil %d kali", n)
	}
	for match, want := range map[string]int{`"lain"`: 200, `"lain", ` + etag: 304, "*": 304, "x" + etag: 200} {
		if res, _ := e.fetch("GET", path, "If-None-Match", match); res.StatusCode != want {
			t.Errorf("If-None-Match %s: %d, harusnya %d", match, res.StatusCode, want)
		}
	}
}

func TestRange(t *testing.T) {
	e := newPublicEnv(t)
	content := mp4Head + strings.Repeat("0123456789", 28) // 300 byte, 3 part
	path := e.put(content)
	res, _ := e.fetch("HEAD", path)
	etag := res.Header.Get("ETag")
	for _, tt := range []struct {
		spec, want, contentRange string
	}{
		{"bytes=0-", content, "bytes 0-299/300"},
		{"bytes=95-204", content[95:205], "bytes 95-204/300"},
		{"bytes=-10", content[290:], "bytes 290-299/300"},
		{"bytes=290-999", content[290:], "bytes 290-299/300"},
	} {
		res, body := e.fetch("GET", path, "Range", tt.spec)
		if res.StatusCode != 206 || body != tt.want || res.Header.Get("Content-Range") != tt.contentRange || res.Header.Get("Content-Type") != "video/mp4" {
			t.Errorf("%s: %d, %s, %d byte", tt.spec, res.StatusCode, res.Header.Get("Content-Range"), len(body))
		}
	}
	if res, _ := e.fetch("GET", path, "Range", "bytes=0-1", "If-Range", etag); res.StatusCode != 206 {
		t.Errorf("If-Range cocok: %d", res.StatusCode)
	}
	if res, _ := e.fetch("GET", path, "Range", "bytes=0-1", "If-Range", `"lain"`); res.StatusCode != 200 {
		t.Errorf("If-Range beda: %d", res.StatusCode)
	}
	res, _ = e.fetch("GET", path, "Range", "bytes=300-")
	if res.StatusCode != 416 || res.Header.Get("Content-Range") != "bytes */300" || res.Header.Get("Cache-Control") != "" {
		t.Errorf("416: %d, %v", res.StatusCode, res.Header)
	}
}

func TestPublicErrorsAreNotCached(t *testing.T) {
	e := newPublicEnv(t)
	path := e.put(png)
	id := strings.TrimSuffix(path, ".png")
	for _, p := range []string{
		id, id + ".jpg", id + ".png.png", id + ".", path + "/", "/f/", "/f/x.png", "/f/" + strings.Repeat("a", 26) + ".png",
		"/f/..%2f..%2fdb.png", "/f/%2e%2e%2f" + strings.Repeat("a", 26) + ".png",
	} {
		if res, _ := e.fetch("GET", p); res.StatusCode != 404 || res.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d, %q", p, res.StatusCode, res.Header.Get("Cache-Control"))
		}
	}
	e.tg.FailWhen(func(string, int) *telegramtest.Failure { return &telegramtest.Failure{Code: 400} })
	if res, _ := e.fetch("GET", path); res.StatusCode != 500 || res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("ETag") != "" {
		t.Errorf("storage menolak: %d, %v", res.StatusCode, res.Header)
	}
	e.tg.FailWhen(nil)
	if res, _ := e.fetch("GET", path); res.StatusCode != 200 {
		t.Errorf("setelah pulih: %d", res.StatusCode)
	}
	if res := e.do("DELETE", "/api/v1/files/"+strings.TrimPrefix(id, "/f/"), "", nil); res.status != 204 {
		t.Fatalf("hapus: %+v", res)
	}
	if res, _ := e.fetch("GET", path); res.StatusCode != 404 {
		t.Errorf("file terhapus masih tersaji: %d", res.StatusCode)
	}
	if res, _ := e.fetch("POST", path); res.StatusCode != 405 {
		t.Errorf("POST: %d", res.StatusCode)
	}
}

func TestCORS(t *testing.T) {
	const good, bad = "https://situs.test", "https://lain.test"
	for _, tt := range []struct {
		name    string
		origins []string
		origin  string
		want    string
		vary    bool
	}{
		{"semua", []string{"*"}, bad, "*", false},
		{"terdaftar", []string{good}, good, good, true},
		{"tidak terdaftar", []string{good}, bad, "", true},
		{"tanpa Origin", []string{good}, "", "", true},
		{"mati", nil, good, "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newPublicEnv(t, tt.origins...)
			path := e.put(png)
			for _, method := range []string{"GET", "OPTIONS"} {
				res, _ := e.fetch(method, path, "Origin", tt.origin)
				h := res.Header
				if got := h.Get("Access-Control-Allow-Origin"); got != tt.want || (h.Get("Vary") == "Origin") != tt.vary {
					t.Errorf("%s: izin %q, Vary %q", method, got, h.Get("Vary"))
				}
				if method == "OPTIONS" && (res.StatusCode != 204 || (h.Get("Access-Control-Allow-Methods") != "") != (tt.want != "")) {
					t.Errorf("preflight: %d, %v", res.StatusCode, h)
				}
			}
			// API tidak pernah terbuka untuk situs lain.
			if res, _ := e.fetch("GET", "/api/v1/files", "Origin", good); res.Header.Get("Access-Control-Allow-Origin") != "" {
				t.Error("CORS aktif di API")
			}
		})
	}
}

func TestLargeFileIsIntact(t *testing.T) {
	e := newPublicEnv(t)
	content := png + string(bytes.Repeat([]byte("abcdefg"), 2000))
	if res, body := e.fetch("GET", e.put(content)); res.StatusCode != 200 || body != content {
		t.Errorf("status %d, %d byte", res.StatusCode, len(body))
	}
}
