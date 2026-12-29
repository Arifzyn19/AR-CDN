package httpapi

import (
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
	"github.com/Arifzyn19/AR-CDN/internal/media"
)

const (
	publicPrefix = "/f/"
	// Isi sebuah URL tidak pernah berubah.
	cacheForever = "public, max-age=31536000, immutable"
	// Koneksi diputus kalau klien tidak menerima data apa pun selama ini.
	// Unduhan yang lambat tapi tetap berjalan tidak dibatasi.
	writeIdleTimeout = time.Minute
	// Waktu menunggu isi file sampai bisa mulai dikirim. Sedikit lebih lama dari
	// batas pengambilan di cache.
	contentTimeout = 6 * time.Minute
)

var publicIDFormat = regexp.MustCompile(`^[a-z2-7]{26,64}$`)

// publicURL menyusun URL dari konfigurasi, tidak pernah dari header Host.
func (a *api) publicURL(f domain.File) string {
	base := a.ImageBaseURL
	if strings.HasPrefix(f.MIME, "video/") {
		base = a.VideoBaseURL
	}
	return base + publicPrefix + f.PublicID + "." + media.Extension(f.MIME)
}

// serveFile menyajikan file publik untuk GET dan HEAD.
func (a *api) serveFile(w http.ResponseWriter, r *http.Request) {
	id, ext, _ := strings.Cut(chi.URLParam(r, "name"), ".")
	if !publicIDFormat.MatchString(id) {
		a.fail(w, r, domain.ErrNotFound)
		return
	}

	// WriteTimeout server dihitung sejak request diterima, padahal pengambilan
	// pertama dari storage bisa lebih lama dari itu.
	ctl := http.NewResponseController(w)
	if err := ctl.SetWriteDeadline(time.Now().Add(contentTimeout)); err != nil {
		a.fail(w, r, err)
		return
	}

	file, err := a.Files.Get(r.Context(), id)
	if err == nil && ext != media.Extension(file.MIME) {
		err = domain.ErrNotFound // satu file hanya punya satu URL
	}
	if err != nil {
		a.failPublic(w, r, err)
		return
	}

	etag := `"` + file.SHA256 + `"`
	match := strings.TrimPrefix(strings.TrimSpace(r.Header.Get("If-None-Match")), "W/")
	var content io.ReadSeeker
	if r.Method == http.MethodHead || match == etag {
		// Hanya header yang dikirim, jadi storage tidak perlu dihubungi.
		content = io.NewSectionReader(noContent{}, 0, file.Size)
	} else {
		body, err := a.Files.Content(r.Context(), file)
		if err != nil {
			a.failPublic(w, r, err)
			return
		}
		defer body.Close()
		content = body
	}

	h := w.Header()
	h.Set("Content-Type", file.MIME)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", cacheForever)
	h.Set("ETag", etag)
	http.ServeContent(&idleWriter{ResponseWriter: w, ctl: ctl}, r, "", file.CreatedAt, content)
}

// failPublic tidak mencatat error kalau pengunjung sudah pergi.
func (a *api) failPublic(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		a.Log.DebugContext(r.Context(), "pengunjung memutus koneksi", "request_id", requestIDFrom(r.Context()))
		return
	}
	a.fail(w, r, err)
}

type noContent struct{}

func (noContent) ReadAt([]byte, int64) (int, error) {
	return 0, errors.New("isi file tidak dibuka")
}

// idleWriter memperpanjang batas waktu setiap kali ada data yang dikirim.
type idleWriter struct {
	http.ResponseWriter
	ctl *http.ResponseController
}

func (w *idleWriter) Write(p []byte) (int, error) {
	if err := w.ctl.SetWriteDeadline(time.Now().Add(writeIdleTimeout)); err != nil {
		return 0, err
	}
	return w.ResponseWriter.Write(p)
}

// cors mengizinkan situs lain membaca file publik. origins berisi "*", daftar
// origin, atau kosong untuk mematikannya.
func cors(origins []string) func(http.Handler) http.Handler {
	everyone := slices.Contains(origins, "*")
	return func(next http.Handler) http.Handler {
		if len(origins) == 0 {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			allowed := everyone
			if everyone {
				h.Set("Access-Control-Allow-Origin", "*")
			} else {
				h.Add("Vary", "Origin")
				if origin := r.Header.Get("Origin"); slices.Contains(origins, origin) {
					h.Set("Access-Control-Allow-Origin", origin)
					allowed = true
				}
			}
			if allowed {
				h.Set("Access-Control-Expose-Headers", "Accept-Ranges, Content-Length, Content-Range, ETag")
			}
			if allowed && r.Method == http.MethodOptions {
				h.Set("Access-Control-Allow-Methods", "GET, HEAD")
				h.Set("Access-Control-Allow-Headers", "Range, If-Range, If-None-Match")
				h.Set("Access-Control-Max-Age", "86400")
			}
			next.ServeHTTP(w, r)
		})
	}
}

func preflight(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Allow", "GET, HEAD, OPTIONS")
	w.WriteHeader(http.StatusNoContent)
}
