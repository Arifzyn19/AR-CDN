package httpapi

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
	"github.com/Arifzyn19/AR-CDN/internal/service"
)

const (
	// Awalan __Host- membuat browser menolak cookie ini kalau tidak Secure atau
	// kalau dipasang oleh subdomain lain.
	sessionCookie = "__Host-arcdn_session"
	maxJSONBody   = 64 << 10
	maxMoveFiles  = 1000
)

func (a *api) setSession(w http.ResponseWriter, secret string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: secret, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
}

func (a *api) login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	key := clientKey(r)
	if wait := a.limiter.take(key); wait > 0 {
		seconds := int(math.Ceil(wait.Seconds()))
		w.Header().Set("Retry-After", strconv.Itoa(seconds))
		a.Log.WarnContext(r.Context(), "login dibatasi", "request_id", requestIDFrom(r.Context()), "remote", r.RemoteAddr)
		writeError(w, r, http.StatusTooManyRequests, "too_many_attempts",
			"Terlalu banyak percobaan. Coba lagi dalam "+strconv.Itoa((seconds+59)/60)+" menit.")
		return
	}
	secret, err := a.Sessions.Login(r.Context(), body.Password)
	if errors.Is(err, domain.ErrUnauthorized) {
		a.Log.WarnContext(r.Context(), "login gagal", "request_id", requestIDFrom(r.Context()), "remote", r.RemoteAddr)
		writeError(w, r, http.StatusUnauthorized, "wrong_password", "Password salah.")
		return
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.limiter.forget(key)
	a.setSession(w, secret, int(service.SessionLifetime.Seconds()))
	a.session(w, r)
}

// session juga memberi tahu panel batas yang berlaku.
func (a *api) session(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]int64{"max_file_size": a.MaxFileSize})
}

func (a *api) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if err := a.Sessions.Logout(r.Context(), c.Value); err != nil {
			a.fail(w, r, err)
			return
		}
	}
	a.setSession(w, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

func (a *api) listFolders(w http.ResponseWriter, r *http.Request) {
	folders, err := a.Files.Folders(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	items := make([]folderResponse, len(folders))
	for i, f := range folders {
		items[i] = folderResponse(f)
	}
	writeJSON(w, http.StatusOK, map[string][]folderResponse{"folders": items})
}

type folderResponse struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Files int    `json:"files"`
}

type nameRequest struct {
	Name string `json:"name"`
}

func (a *api) createFolder(w http.ResponseWriter, r *http.Request) {
	var body nameRequest
	if !readJSON(w, r, &body) {
		return
	}
	folder, err := a.Files.CreateFolder(r.Context(), body.Name)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]folderResponse{"folder": folderResponse(folder)})
}

func (a *api) renameFolder(w http.ResponseWriter, r *http.Request) {
	var body nameRequest
	if !readJSON(w, r, &body) {
		return
	}
	a.noContent(w, r, a.Files.RenameFolder(r.Context(), pathID(r), body.Name))
}

func (a *api) deleteFolder(w http.ResponseWriter, r *http.Request) {
	a.noContent(w, r, a.Files.DeleteFolder(r.Context(), pathID(r)))
}

// moveFiles memindahkan banyak file sekaligus. folder_id null berarti tanpa folder.
func (a *api) moveFiles(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs      []string `json:"ids"`
		FolderID *int64   `json:"folder_id"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if len(body.IDs) == 0 || len(body.IDs) > maxMoveFiles {
		writeError(w, r, http.StatusBadRequest, "invalid_ids", "Pilih 1 sampai "+strconv.Itoa(maxMoveFiles)+" file.")
		return
	}
	var folder int64
	if body.FolderID != nil {
		if folder = *body.FolderID; folder <= 0 {
			a.fail(w, r, domain.ErrFolderNotFound)
			return
		}
	}
	moved, err := a.Files.Move(r.Context(), body.IDs, folder)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"moved": moved})
}

type tokenResponse struct {
	ID        int64      `json:"id"`
	Name      string     `json:"name"`
	CreatedAt time.Time  `json:"created_at"`
	RevokedAt *time.Time `json:"revoked_at"`
}

func (a *api) listTokens(w http.ResponseWriter, r *http.Request) {
	tokens, err := a.Tokens.List(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	items := make([]tokenResponse, len(tokens))
	for i, t := range tokens {
		items[i] = tokenResponse(t)
	}
	writeJSON(w, http.StatusOK, map[string][]tokenResponse{"tokens": items})
}

func (a *api) createToken(w http.ResponseWriter, r *http.Request) {
	var body nameRequest
	if !readJSON(w, r, &body) {
		return
	}
	id, secret, err := a.Tokens.Create(r.Context(), body.Name)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		ID    int64  `json:"id"`
		Token string `json:"token"`
	}{id, secret})
}

func (a *api) revokeToken(w http.ResponseWriter, r *http.Request) {
	err := a.Tokens.Revoke(r.Context(), pathID(r))
	if errors.Is(err, domain.ErrNotFound) {
		writeError(w, r, http.StatusNotFound, "token_not_found", "Token tidak ditemukan atau sudah dicabut.")
		return
	}
	a.noContent(w, r, err)
}

func (a *api) status(w http.ResponseWriter, r *http.Request) {
	s, err := a.Files.Status(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	type storageResponse struct {
		Driver  string `json:"driver"`
		Primary bool   `json:"primary"`
		Copies  bool   `json:"copies"`
		OK      bool   `json:"ok"`
	}
	storage := make([]storageResponse, len(s.Storage))
	for i, d := range s.Storage {
		storage[i] = storageResponse{d.Driver, d.Primary, d.Copies, d.Err == nil}
		if d.Err != nil {
			a.Log.ErrorContext(r.Context(), "storage bermasalah", "request_id", requestIDFrom(r.Context()), "driver", d.Driver, "error", d.Err)
		}
	}
	type copiesResponse struct {
		Copied  int `json:"copied"`
		Waiting int `json:"waiting"`
		Failing int `json:"failing"`
		Missing int `json:"missing"`
	}
	var copies *copiesResponse
	if c := s.Copies; c != nil {
		copies = &copiesResponse{c.Copied, c.Waiting, c.Failing, c.Missing}
	}
	writeJSON(w, http.StatusOK, struct {
		Files      int               `json:"files"`
		Bytes      int64             `json:"bytes"`
		Leftovers  int               `json:"leftovers"`
		Storage    []storageResponse `json:"storage"`
		Copies     *copiesResponse   `json:"copies"`
		CacheUsed  int64             `json:"cache_used"`
		CacheMax   int64             `json:"cache_max"`
		CacheFiles int               `json:"cache_files"`
	}{s.Stats.Files, s.Stats.Bytes, s.Stats.Leftovers, storage, copies, s.CacheUsed, s.CacheMax, s.CacheFiles})
}

func (a *api) noContent(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// pathID bernilai 0 kalau bukan angka, dan 0 tidak pernah dipakai sebagai ID.
func pathID(r *http.Request) int64 {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	return id
}

func readJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	if err := json.NewDecoder(r.Body).Decode(into); err != nil {
		writeError(w, r, http.StatusBadRequest, "invalid_json", "Isi request bukan JSON yang valid.")
		return false
	}
	return true
}
