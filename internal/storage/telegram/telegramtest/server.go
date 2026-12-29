// Package telegramtest menyediakan server Bot API tiruan untuk test.
package telegramtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	Token     = "123456:TOKEN-RAHASIA_untuk-test"
	ChannelID = -1001234567890

	maxDownload = 20_000_000
)

// Failure adalah jawaban gagal. Code 0 berarti koneksi diputus tanpa jawaban.
type Failure struct {
	Code        int
	Description string
	RetryAfter  int
}

type Server struct {
	*httptest.Server

	mu       sync.Mutex
	nextID   int64
	messages map[int64]string  // message_id ke file_id
	files    map[string][]byte // file_id ke isi
	paths    map[string]string // path download ke file_id
	calls    map[string]int
	sentAt   []time.Time
	problems []string
	fail     func(method string, call int) *Failure
}

func New() *Server {
	s := &Server{messages: map[int64]string{}, files: map[string][]byte{}, paths: map[string]string{}, calls: map[string]int{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// FailWhen dipanggil sebelum setiap permintaan, dengan nomor panggilan mulai 1.
// Method untuk unduhan adalah "download".
func (s *Server) FailWhen(fn func(method string, call int) *Failure) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail = fn
}

func (s *Server) Calls(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[method]
}

// Messages adalah jumlah pesan yang masih ada di channel.
func (s *Server) Messages() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.messages)
}

func (s *Server) SentAt() []time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Time(nil), s.sentAt...)
}

// Problems berisi permintaan yang melanggar aturan pengiriman part.
func (s *Server) Problems() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.problems...)
}

// ExpirePaths membuat semua path download lama tidak berlaku.
func (s *Server) ExpirePaths() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.paths)
}

// Corrupt mengubah byte terakhir semua file.
func (s *Server) Corrupt() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, b := range s.files {
		b = bytes.Clone(b) // isi lama mungkin masih dikirim
		b[len(b)-1] ^= 0xff
		s.files[id] = b
	}
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	path, isFile := strings.CutPrefix(r.URL.Path, "/file")
	rest, ok := strings.CutPrefix(path, "/bot"+Token+"/")
	if !ok {
		reply(w, http.StatusUnauthorized, map[string]any{"ok": false, "error_code": 401, "description": "Unauthorized"})
		return
	}
	method := rest
	if isFile {
		method = "download"
	}

	s.mu.Lock()
	s.calls[method]++
	if method == "sendDocument" {
		s.sentAt = append(s.sentAt, time.Now())
	}
	var failure *Failure
	if s.fail != nil {
		failure = s.fail(method, s.calls[method])
	}
	s.mu.Unlock()

	if failure != nil {
		if failure.Code == 0 {
			panic(http.ErrAbortHandler)
		}
		body := map[string]any{"ok": false, "error_code": failure.Code, "description": failure.Description}
		if failure.RetryAfter > 0 {
			body["parameters"] = map[string]int{"retry_after": failure.RetryAfter}
		}
		reply(w, failure.Code, body)
		return
	}

	switch method {
	case "download":
		s.download(w, rest)
	case "sendDocument":
		s.sendDocument(w, r)
	default:
		s.call(w, r, method)
	}
}

func (s *Server) download(w http.ResponseWriter, path string) {
	s.mu.Lock()
	content, ok := s.files[s.paths[path]]
	s.mu.Unlock()
	if !ok {
		reply(w, http.StatusNotFound, map[string]any{"ok": false, "error_code": 404, "description": "Not Found"})
		return
	}
	_, _ = w.Write(content)
}

func (s *Server) sendDocument(w http.ResponseWriter, r *http.Request) {
	form, err := r.MultipartReader()
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	fields := map[string]string{}
	var name string
	var content []byte
	for {
		part, err := form.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			badRequest(w, err.Error())
			return
		}
		data, err := io.ReadAll(part)
		if err != nil {
			badRequest(w, err.Error())
			return
		}
		if part.FormName() == "document" {
			name, content = part.FileName(), data
		} else {
			fields[part.FormName()] = string(data)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if !strings.HasSuffix(name, ".bin") || fields["disable_content_type_detection"] != "true" || r.ContentLength <= 0 {
		s.problems = append(s.problems, fmt.Sprintf("nama %q, field %v, panjang %d", name, fields, r.ContentLength))
	}
	if fields["chat_id"] != strconv.Itoa(ChannelID) {
		badRequest(w, "Bad Request: chat not found")
		return
	}
	s.nextID++
	fileID := fmt.Sprintf("file-%d", s.nextID)
	s.messages[s.nextID] = fileID
	s.files[fileID] = content
	reply(w, http.StatusOK, map[string]any{"ok": true, "result": map[string]any{
		"message_id": s.nextID,
		"document":   map[string]any{"file_id": fileID, "file_size": len(content)},
	}})
}

func (s *Server) call(w http.ResponseWriter, r *http.Request, method string) {
	var params struct {
		ChatID    int64  `json:"chat_id"`
		MessageID int64  `json:"message_id"`
		FileID    string `json:"file_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&params); err != nil {
		badRequest(w, err.Error())
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch method {
	case "getChat":
		reply(w, http.StatusOK, map[string]any{"ok": true, "result": map[string]any{"id": params.ChatID, "type": "channel"}})
	case "getFile":
		content, ok := s.files[params.FileID]
		if !ok {
			badRequest(w, "Bad Request: wrong file_id or the file is temporarily unavailable")
			return
		}
		if len(content) > maxDownload {
			badRequest(w, "Bad Request: file is too big")
			return
		}
		path := fmt.Sprintf("documents/%s_%d.bin", params.FileID, s.calls["getFile"])
		s.paths[path] = params.FileID
		reply(w, http.StatusOK, map[string]any{"ok": true, "result": map[string]any{"file_id": params.FileID, "file_path": path}})
	case "deleteMessage":
		if _, ok := s.messages[params.MessageID]; !ok {
			badRequest(w, "Bad Request: message to delete not found")
			return
		}
		delete(s.messages, params.MessageID)
		reply(w, http.StatusOK, map[string]any{"ok": true, "result": true})
	default:
		reply(w, http.StatusNotFound, map[string]any{"ok": false, "error_code": 404, "description": "Not Found"})
	}
}

func badRequest(w http.ResponseWriter, description string) {
	reply(w, http.StatusBadRequest, map[string]any{"ok": false, "error_code": 400, "description": description})
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
