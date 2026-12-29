package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/repository"
	"github.com/Arifzyn19/AR-CDN/internal/service"
	"github.com/Arifzyn19/AR-CDN/internal/storage/local"
)

const (
	png     = "\x89PNG\r\n\x1a\n"
	maxSize = 1 << 20
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type env struct {
	t      *testing.T
	srv    *httptest.Server
	token  string
	tmp    string
	stored string
	repo   *repository.Repository
	log    *syncBuffer
}

func newEnv(t *testing.T, uploadTimeout time.Duration) *env {
	t.Helper()
	dir := t.TempDir()
	e := &env{t: t, tmp: filepath.Join(dir, "tmp"), stored: filepath.Join(dir, "storage"), log: &syncBuffer{}}
	log := slog.New(slog.NewJSONHandler(e.log, nil))
	var err error
	if e.repo, err = repository.Open(context.Background(), filepath.Join(dir, "db")); err != nil {
		t.Fatal(err)
	}
	driver, err := local.New(e.stored)
	if err != nil {
		t.Fatal(err)
	}
	files, err := service.NewFiles(e.repo, e.tmp, maxSize, log, driver)
	if err != nil {
		t.Fatal(err)
	}
	tokens := service.NewTokens(e.repo)
	if _, e.token, err = tokens.Create(context.Background(), "test"); err != nil {
		t.Fatal(err)
	}
	e.srv = httptest.NewServer(New(Options{Files: files, Tokens: tokens, Log: log, MaxFileSize: maxSize,
		RequestTimeout: 5 * time.Second, UploadTimeout: uploadTimeout}))
	t.Cleanup(func() {
		e.srv.Close() // menunggu semua handler selesai
		if entries, err := os.ReadDir(e.tmp); err != nil || len(entries) != 0 {
			t.Errorf("file sementara tersisa: %v, %v", entries, err)
		}
		if strings.Contains(e.log.String(), e.token) {
			t.Error("API token bocor ke log")
		}
		driver.Close()
		e.repo.Close()
	})
	return e
}

type response struct {
	status int
	header http.Header
	File   struct {
		ID, Name, MIME, SHA256, URL, Folder string
		Size                                int64
	}
	Files       []struct{ ID, Name string }
	Total       int
	Duplicate   bool
	NeedsReview int `json:"needs_review"`
	Error       struct {
		Code, Message string
		RequestID     string `json:"request_id"`
	}
}

func (e *env) do(method, path, contentType string, body io.Reader) response {
	e.t.Helper()
	req, err := http.NewRequest(method, e.srv.URL+path, body)
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+e.token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return e.send(req)
}

func (e *env) send(req *http.Request) response {
	e.t.Helper()
	res, err := e.srv.Client().Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	out := response{status: res.StatusCode, header: res.Header}
	b, err := io.ReadAll(res.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	if len(b) > 0 {
		if err := json.Unmarshal(b, &out); err != nil {
			e.t.Fatalf("respons bukan JSON: %q", b)
		}
	}
	return out
}

func form(t *testing.T, field, name, content string) (string, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile(field, name)
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(part, content)
	w.Close()
	return w.FormDataContentType(), &buf
}

func (e *env) upload(name, content string) response {
	e.t.Helper()
	ct, body := form(e.t, "file", name, content)
	return e.do("POST", "/api/v1/files", ct, body)
}

func (e *env) wantError(r response, status int, code string) {
	e.t.Helper()
	if r.status != status || r.Error.Code != code || r.Error.Message == "" {
		e.t.Errorf("status %d, error %+v; harusnya %d %s", r.status, r.Error, status, code)
	}
	if r.Error.RequestID == "" || r.Error.RequestID != r.header.Get("X-Request-ID") {
		e.t.Errorf("request ID tidak konsisten: %q", r.Error.RequestID)
	}
}

func TestFileLifecycle(t *testing.T) {
	e := newEnv(t, time.Minute)
	first := e.upload("foto.png", png+"1")
	if first.status != 201 || first.Duplicate || first.File.MIME != "image/png" || first.File.Name != "foto.png" || first.File.Size != 9 {
		t.Fatalf("upload: %+v", first)
	}
	again := e.upload("lain.png", png+"1")
	if again.status != 200 || !again.Duplicate || again.File.ID != first.File.ID {
		t.Fatalf("upload ulang: %+v", again)
	}
	path := "/api/v1/files/" + first.File.ID
	if got := e.do("GET", path, "", nil); got.status != 200 || got.File.SHA256 != first.File.SHA256 {
		t.Fatalf("detail: %+v", got)
	}
	if got := e.do("DELETE", path, "", nil); got.status != 204 {
		t.Fatalf("hapus: %+v", got)
	}
	e.wantError(e.do("GET", path, "", nil), 404, "file_not_found")
	e.wantError(e.do("DELETE", path, "", nil), 404, "file_not_found")
	if left, _ := filepath.Glob(filepath.Join(e.stored, "*", "*")); len(left) != 0 {
		t.Fatalf("isi file tertinggal: %v", left)
	}
}

func TestListPaginationAndSearch(t *testing.T) {
	e := newEnv(t, time.Minute)
	if got := e.do("GET", "/api/v1/files", "", nil); got.status != 200 || got.Files == nil || got.Total != 0 {
		t.Fatalf("daftar kosong: %+v", got)
	}
	for i := range 5 {
		e.upload(fmt.Sprintf("foto-%d.png", i), png+fmt.Sprint(i))
	}
	got := e.do("GET", "/api/v1/files?page=2&per_page=2", "", nil)
	if got.Total != 5 || len(got.Files) != 2 || got.Files[0].Name != "foto-2.png" {
		t.Fatalf("halaman 2: %+v", got)
	}
	if got := e.do("GET", "/api/v1/files?q=FOTO-3", "", nil); got.Total != 1 || got.Files[0].Name != "foto-3.png" {
		t.Fatalf("pencarian: %+v", got)
	}
	e.wantError(e.do("GET", "/api/v1/files?page=0", "", nil), 400, "invalid_page")
	e.wantError(e.do("GET", "/api/v1/files?per_page=101", "", nil), 400, "invalid_per_page")
}

func TestUploadRejections(t *testing.T) {
	e := newEnv(t, time.Minute)
	e.wantError(e.upload("gambar.png", "<!DOCTYPE html><script>alert(1)</script>"), 415, "unsupported_type")
	e.wantError(e.upload("a.svg", `<svg xmlns="http://www.w3.org/2000/svg"/>`), 415, "unsupported_type")
	e.wantError(e.upload("a.png", ""), 400, "file_empty")
	// Di atas batas file, tapi masih di bawah batas body.
	e.wantError(e.upload("a.png", png+strings.Repeat("x", maxSize)), 413, "file_too_large")

	ct, body := form(t, "salah", "a.png", png)
	e.wantError(e.do("POST", "/api/v1/files", ct, body), 400, "file_required")
	e.wantError(e.do("POST", "/api/v1/files", "application/json", strings.NewReader("{}")), 415, "multipart_required")

	ct, body = form(t, "file", "a.png", png+"terpotong")
	body.Truncate(body.Len() - 20)
	e.wantError(e.do("POST", "/api/v1/files", ct, body), 400, "invalid_body")

	if got := e.do("GET", "/api/v1/files", "", nil); got.Total != 0 {
		t.Fatalf("ada %d file tercatat", got.Total)
	}
}

func TestBodyLimitWithoutContentLength(t *testing.T) {
	e := newEnv(t, time.Minute)
	// Field lain sebelum "file" ikut dihitung dalam batas body.
	ct, body := form(t, "sampah", "x", strings.Repeat("x", maxSize+multipartOverhead))
	e.wantError(e.do("POST", "/api/v1/files", ct, io.MultiReader(body)), 413, "file_too_large")
}

func TestSlowUploadTimesOut(t *testing.T) {
	e := newEnv(t, 200*time.Millisecond)
	conn, err := net.Dial("tcp", e.srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(conn, "POST /api/v1/files HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\n"+
		"Content-Type: multipart/form-data; boundary=B\r\nContent-Length: 1000\r\n\r\n"+
		"--B\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.png\"\r\n\r\n%s", e.token, png)
	got, err := io.ReadAll(conn)
	if err != nil || !strings.HasPrefix(string(got), "HTTP/1.1 408 ") {
		t.Fatalf("respons %q, %v", got, err)
	}
}

func TestAuthentication(t *testing.T) {
	e := newEnv(t, time.Minute)
	for _, header := range []string{"", "Bearer", "Bearer salah", "Bearer arcdn_salah", "Basic " + e.token} {
		for _, route := range [][2]string{{"GET", "/api/v1/files"}, {"POST", "/api/v1/files"}, {"GET", "/api/v1/files/x"}, {"DELETE", "/api/v1/files/x"}} {
			req, _ := http.NewRequest(route[0], e.srv.URL+route[1], nil)
			if header != "" {
				req.Header.Set("Authorization", header)
			}
			got := e.send(req)
			e.wantError(got, 401, "unauthorized")
			if got.header.Get("WWW-Authenticate") != "Bearer" {
				t.Error("header WWW-Authenticate tidak ada")
			}
		}
	}
}

func TestUnknownRoutes(t *testing.T) {
	e := newEnv(t, time.Minute)
	e.wantError(e.do("GET", "/tidak-ada", "", nil), 404, "not_found")
	e.wantError(e.do("PUT", "/api/v1/files", "", nil), 405, "method_not_allowed")
}

func TestHealthAndInternalErrorsHideDetails(t *testing.T) {
	e := newEnv(t, time.Minute)
	res, err := http.Get(e.srv.URL + "/healthz") // tanpa token
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("status %d", res.StatusCode)
	}
	e.repo.Close()
	got := e.do("GET", "/healthz", "", nil)
	e.wantError(got, 503, "unavailable")
	if strings.Contains(got.Error.Message, "sql") {
		t.Errorf("detail bocor: %q", got.Error.Message)
	}
	got = e.do("GET", "/api/v1/files", "", nil)
	e.wantError(got, 500, "internal")
	if !strings.Contains(e.log.String(), got.Error.RequestID) {
		t.Error("request ID tidak ada di log")
	}
}
