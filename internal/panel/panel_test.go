package panel

import (
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestHandler(t *testing.T) {
	h := newHandler(fstest.MapFS{
		"index.html":       {Data: []byte("<title>panel</title>")},
		"assets/app-1.js":  {Data: []byte("1")},
		"assets/x/app.css": {Data: []byte("2")},
	}, []string{"https://img.test", "https://vid.test"})
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	for _, path := range []string{"/", "/pengaturan"} {
		w := get(path)
		csp := w.Header().Get("Content-Security-Policy")
		if w.Code != 200 || !strings.Contains(w.Body.String(), "panel") || w.Header().Get("Cache-Control") != "no-cache" ||
			!strings.Contains(csp, "img-src 'self' https://img.test") || !strings.Contains(csp, "frame-ancestors 'none'") || strings.Contains(csp, "unsafe") {
			t.Errorf("%s: %d, %v", path, w.Code, w.Header())
		}
	}
	if w := get("/assets/app-1.js"); w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") ||
		!strings.Contains(w.Header().Get("Content-Type"), "javascript") {
		t.Errorf("aset: %d, %v", w.Code, w.Header())
	}
	for _, path := range []string{"/assets/", "/assets/x", "/assets/tidak-ada.js"} {
		if w := get(path); w.Code != 404 || strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
			t.Errorf("%s: %d, %v", path, w.Code, w.Header())
		}
	}
	h = newHandler(fstest.MapFS{}, nil)
	if w := get("/"); w.Code != 503 {
		t.Errorf("tanpa hasil build: %d", w.Code)
	}
}
