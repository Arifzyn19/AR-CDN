// Package panel menanam hasil build panel web ke dalam binary.
package panel

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

// Folder dist diisi oleh "make panel". Tanpa itu isinya hanya .gitkeep, supaya
// kode Go tetap bisa di-build dan dites sendiri.
//
//go:embed all:dist
var embedded embed.FS

// Handler menyajikan panel. mediaOrigins adalah alamat gambar dan video yang
// boleh ditampilkan di sana.
func Handler(mediaOrigins ...string) http.Handler {
	dist, err := fs.Sub(embedded, "dist")
	if err != nil {
		panic(err) // nama folder ditetapkan saat build
	}
	return newHandler(dist, mediaOrigins)
}

func newHandler(dist fs.FS, mediaOrigins []string) http.Handler {
	media := strings.Join(mediaOrigins, " ")
	csp := strings.Join([]string{
		"default-src 'none'", "script-src 'self'", "style-src 'self'", "font-src 'self'", "connect-src 'self'",
		"img-src 'self' " + media, "media-src 'self' " + media,
		"base-uri 'none'", "form-action 'self'", "frame-ancestors 'none'",
	}, "; ")
	files := http.FileServerFS(dist)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			info, err := fs.Stat(dist, strings.TrimPrefix(r.URL.Path, "/"))
			if err != nil || info.IsDir() {
				h.Set("Cache-Control", "no-store")
				http.NotFound(w, r)
				return
			}
			// Nama aset memuat hash isinya.
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
			files.ServeHTTP(w, r)
			return
		}

		index, err := fs.ReadFile(dist, "index.html")
		if err != nil {
			http.Error(w, "Panel belum dibangun. Jalankan \"make build\".", http.StatusServiceUnavailable)
			return
		}
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-cache")
		h.Set("Content-Security-Policy", csp)
		h.Set("Referrer-Policy", "same-origin")
		_, _ = w.Write(index)
	})
}
