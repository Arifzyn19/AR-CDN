// Package httpapi menyajikan API lewat HTTP.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
	"github.com/Arifzyn19/AR-CDN/internal/service"
)

const (
	// Ruang untuk boundary dan header multipart di luar isi file.
	multipartOverhead = 1 << 20
	defaultPerPage    = 50
	maxPerPage        = 100
	maxPage           = 1_000_000
)

type Options struct {
	Files          *service.Files
	Tokens         *service.Tokens
	Sessions       *service.Sessions
	Panel          http.Handler
	Log            *slog.Logger
	MaxFileSize    int64
	RequestTimeout time.Duration
	UploadTimeout  time.Duration
	ImageBaseURL   string // tanpa garis miring di akhir
	VideoBaseURL   string
	CORSOrigins    []string
	TrustedProxies []netip.Prefix // boleh menyebut IP asli pengunjung
}

type api struct {
	Options
	limiter *loginLimiter
}

// New merakit seluruh route.
func New(opts Options) http.Handler {
	a := &api{Options: opts, limiter: newLoginLimiter()}
	r := chi.NewRouter()
	r.Use(realIP(a.TrustedProxies), requestID, a.logRequests, a.recoverPanics)
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, http.StatusNotFound, "not_found", "Alamat tidak ditemukan.")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "Metode tidak didukung.")
	})

	short := withTimeout(a.RequestTimeout)
	r.With(short).Get("/healthz", a.health)
	public := r.With(cors(a.CORSOrigins))
	public.Get(publicPrefix+"{name}", a.serveFile)
	public.Head(publicPrefix+"{name}", a.serveFile)
	public.Options(publicPrefix+"{name}", preflight)
	r.Route("/api/v1", func(r chi.Router) {
		r.Use(a.rejectCrossOrigin)
		r.With(short).Post("/session", a.login)
		r.With(short).Delete("/session", a.logout)

		// Bisa dipakai lewat API token maupun panel.
		r.Group(func(r chi.Router) {
			r.Use(a.authenticate)
			r.With(withTimeout(a.UploadTimeout)).Post("/files", a.upload)
			r.With(short).Get("/files", a.list)
			r.With(short).Patch("/files", a.moveFiles)
			r.With(short).Get("/files/{id}", a.get)
			r.With(short).Delete("/files/{id}", a.delete)
			r.With(short).Post("/files/{id}/copy", a.copyFile)
			r.With(short).Get("/folders", a.listFolders)
			r.With(short).Post("/folders", a.createFolder)
			r.With(short).Patch("/folders/{id}", a.renameFolder)
			r.With(short).Delete("/folders/{id}", a.deleteFolder)
		})

		// Hanya lewat panel, supaya API token yang bocor tidak bisa membuat token lain.
		r.Group(func(r chi.Router) {
			r.Use(short, a.requireSession)
			r.Get("/session", a.session)
			r.Get("/status", a.status)
			r.Get("/tokens", a.listTokens)
			r.Post("/tokens", a.createToken)
			r.Delete("/tokens/{id}", a.revokeToken)
		})
	})
	if a.Panel != nil {
		for _, path := range []string{"/", "/pengaturan", "/assets/*"} {
			r.Method(http.MethodGet, path, a.Panel)
			r.Method(http.MethodHead, path, a.Panel)
		}
	}
	return r
}

type fileResponse struct {
	ID        string    `json:"id"`
	URL       string    `json:"url"`
	Name      string    `json:"name"`
	MIME      string    `json:"mime"`
	Size      int64     `json:"size"`
	SHA256    string    `json:"sha256"`
	FolderID  *int64    `json:"folder_id"`
	Folder    *string   `json:"folder"`
	CreatedAt time.Time `json:"created_at"`
	// Keadaan salinan kedua: done, waiting, failing, missing, atau null kalau mati.
	Copy *string `json:"copy"`
}

func (a *api) toResponse(f domain.File) fileResponse {
	res := fileResponse{ID: f.PublicID, URL: a.publicURL(f), Name: f.Name, MIME: f.MIME, Size: f.Size, SHA256: f.SHA256, CreatedAt: f.CreatedAt}
	if f.FolderID != 0 {
		res.FolderID, res.Folder = &f.FolderID, &f.Folder
	}
	if state := a.Files.CopyState(f); state != "" {
		res.Copy = &state
	}
	return res
}

func (a *api) health(w http.ResponseWriter, r *http.Request) {
	if err := a.Files.Check(r.Context()); err != nil {
		a.Log.ErrorContext(r.Context(), "health check gagal", "request_id", requestIDFrom(r.Context()), "error", err)
		writeError(w, r, http.StatusServiceUnavailable, "unavailable", "Layanan sedang tidak siap.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// upload membaca field multipart "file" langsung dari koneksi. Folder dipilih
// lewat query folder_id.
func (a *api) upload(w http.ResponseWriter, r *http.Request) {
	var folder int64
	if raw := r.URL.Query().Get("folder_id"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			a.fail(w, r, domain.ErrFolderNotFound)
			return
		}
		folder = id
	}
	limit := a.MaxFileSize + multipartOverhead
	if r.ContentLength > limit {
		a.fail(w, r, domain.ErrFileTooLarge)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)

	// Batas waktu bawaan server terlalu pendek untuk upload dari jaringan lambat.
	deadline := time.Now().Add(a.UploadTimeout)
	ctl := http.NewResponseController(w)
	if err := errors.Join(ctl.SetReadDeadline(deadline), ctl.SetWriteDeadline(deadline.Add(a.RequestTimeout))); err != nil {
		a.fail(w, r, err)
		return
	}

	part, err := filePart(r)
	if err != nil {
		a.failUpload(w, r, err)
		return
	}
	defer part.Close()

	body := &trackingReader{r: part}
	file, created, err := a.Files.Upload(r.Context(), fileName(part), folder, body)
	if err != nil {
		if body.err != nil {
			a.failUpload(w, r, body.err)
			return
		}
		a.fail(w, r, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, struct {
		File      fileResponse `json:"file"`
		Duplicate bool         `json:"duplicate"`
	}{a.toResponse(file), !created})
}

var errNoFile = errors.New("field file tidak ada")

func filePart(r *http.Request) (*multipart.Part, error) {
	reader, err := r.MultipartReader()
	if err != nil {
		return nil, err
	}
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			return nil, errNoFile
		}
		if err != nil {
			return nil, err
		}
		if part.FormName() == "file" {
			return part, nil
		}
	}
}

// fileName mengambil nama apa adanya. Pembersihan dilakukan di service.
func fileName(part *multipart.Part) string {
	_, params, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
	if err != nil {
		return ""
	}
	return params["filename"]
}

// trackingReader mengingat error dari sisi klien supaya bisa dibedakan dari
// error internal.
type trackingReader struct {
	r   io.Reader
	err error
}

func (t *trackingReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		t.err = err
	}
	return n, err
}

// failUpload menangani error saat membaca body dari klien.
func (a *api) failUpload(w http.ResponseWriter, r *http.Request, err error) {
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		a.fail(w, r, domain.ErrFileTooLarge)
	case errors.Is(err, os.ErrDeadlineExceeded):
		writeError(w, r, http.StatusRequestTimeout, "upload_timeout", "Upload terlalu lama.")
	case errors.Is(err, errNoFile):
		writeError(w, r, http.StatusBadRequest, "file_required", "Field \"file\" wajib diisi.")
	case errors.Is(err, http.ErrNotMultipart), errors.Is(err, http.ErrMissingBoundary):
		writeError(w, r, http.StatusUnsupportedMediaType, "multipart_required", "Kirim file sebagai multipart/form-data.")
	default:
		writeError(w, r, http.StatusBadRequest, "invalid_body", "Isi request tidak lengkap atau rusak.")
	}
}

func (a *api) list(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	page, ok := intParam(query.Get("page"), 1, maxPage)
	if !ok {
		writeError(w, r, http.StatusBadRequest, "invalid_page", "Parameter page tidak valid.")
		return
	}
	perPage, ok := intParam(query.Get("per_page"), defaultPerPage, maxPerPage)
	if !ok {
		writeError(w, r, http.StatusBadRequest, "invalid_per_page", "Parameter per_page harus antara 1 dan "+strconv.Itoa(maxPerPage)+".")
		return
	}
	kind := query.Get("type")
	if kind != "" && kind != "image" && kind != "video" {
		writeError(w, r, http.StatusBadRequest, "invalid_type", "Parameter type harus image atau video.")
		return
	}
	folder, ok := folderParam(query.Get("folder"))
	if !ok {
		writeError(w, r, http.StatusBadRequest, "invalid_folder", "Parameter folder harus berupa ID atau none.")
		return
	}
	files, total, err := a.Files.List(r.Context(), domain.FileQuery{
		Search: query.Get("q"), Kind: kind, Folder: folder, Limit: perPage, Offset: (page - 1) * perPage,
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	items := make([]fileResponse, len(files))
	for i, f := range files {
		items[i] = a.toResponse(f)
	}
	writeJSON(w, http.StatusOK, struct {
		Files   []fileResponse `json:"files"`
		Page    int            `json:"page"`
		PerPage int            `json:"per_page"`
		Total   int            `json:"total"`
	}{items, page, perPage, total})
}

func folderParam(raw string) (int64, bool) {
	switch raw {
	case "":
		return 0, true
	case "none":
		return domain.NoFolder, true
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	return id, err == nil && id > 0
}

func intParam(raw string, fallback, limit int) (int, bool) {
	if raw == "" {
		return fallback, true
	}
	n, err := strconv.Atoi(raw)
	return n, err == nil && n >= 1 && n <= limit
}

func (a *api) get(w http.ResponseWriter, r *http.Request) {
	file, err := a.Files.Get(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]fileResponse{"file": a.toResponse(file)})
}

func (a *api) delete(w http.ResponseWriter, r *http.Request) {
	needsReview, err := a.Files.Delete(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if needsReview > 0 {
		// File sudah hilang dari CDN, tapi pemilik perlu tahu ada sisa di storage.
		writeJSON(w, http.StatusOK, map[string]int{"needs_review": needsReview})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// copyFile meminta salinan kedua dibuat ulang di latar belakang.
func (a *api) copyFile(w http.ResponseWriter, r *http.Request) {
	file, err := a.Files.Copy(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]fileResponse{"file": a.toResponse(file)})
}

// fail menerjemahkan error menjadi respons. Detail error yang tidak dikenal
// hanya masuk log.
func (a *api) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, r, http.StatusNotFound, "file_not_found", "File tidak ditemukan.")
	case errors.Is(err, domain.ErrFolderNotFound):
		writeError(w, r, http.StatusNotFound, "folder_not_found", "Folder tidak ditemukan.")
	case errors.Is(err, domain.ErrFolderExists):
		writeError(w, r, http.StatusConflict, "folder_exists", "Nama folder sudah dipakai.")
	case errors.Is(err, domain.ErrCopiesDisabled):
		writeError(w, r, http.StatusConflict, "copies_disabled", "Salinan kedua tidak aktif di server.")
	case errors.Is(err, domain.ErrInvalidName):
		writeError(w, r, http.StatusBadRequest, "invalid_name", "Nama wajib diisi, maksimal 60 karakter.")
	case errors.Is(err, domain.ErrFileTooLarge):
		writeError(w, r, http.StatusRequestEntityTooLarge, "file_too_large",
			"Ukuran file melebihi batas "+strconv.FormatInt(a.MaxFileSize>>20, 10)+" MB.")
	case errors.Is(err, domain.ErrEmptyFile):
		writeError(w, r, http.StatusBadRequest, "file_empty", "File kosong.")
	case errors.Is(err, domain.ErrUnsupportedType):
		writeError(w, r, http.StatusUnsupportedMediaType, "unsupported_type",
			"Tipe file tidak diizinkan. Gunakan JPEG, PNG, WebP, GIF, AVIF, MP4, atau WebM.")
	case errors.Is(err, domain.ErrUnauthorized):
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, r, http.StatusUnauthorized, "unauthorized", "Belum login, atau API token tidak valid.")
	default:
		a.Log.ErrorContext(r.Context(), "request gagal", "request_id", requestIDFrom(r.Context()), "error", err)
		if errors.Is(err, domain.ErrStorageUnavailable) {
			writeError(w, r, http.StatusServiceUnavailable, "storage_unavailable", "Storage sedang terganggu. Coba lagi nanti.")
			return
		}
		if errors.Is(err, context.DeadlineExceeded) {
			writeError(w, r, http.StatusGatewayTimeout, "timeout", "Server terlalu lama memproses request.")
			return
		}
		writeError(w, r, http.StatusInternalServerError, "internal", "Terjadi kesalahan di server.")
	}
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	// Gagal di sini berarti koneksi putus, dan status sudah terkirim.
	_ = json.NewEncoder(w).Encode(body)
}

func writeError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	type detail struct {
		Code      string `json:"code"`
		Message   string `json:"message"`
		RequestID string `json:"request_id"`
	}
	writeJSON(w, status, map[string]detail{"error": {code, message, requestIDFrom(r.Context())}})
}
