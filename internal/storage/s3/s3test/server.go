// Package s3test menyediakan server S3 tiruan untuk pengujian.
package s3test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
)

const (
	Region    = "auto"
	Bucket    = "cadangan"
	AccessKey = "KUNCIAKSESTEST"
	SecretKey = "rahasia+S3/test"
)

type version struct {
	id      string
	content []byte
	hidden  bool // penanda hapus
}

// Server memeriksa tanda tangan setiap request dengan menghitungnya ulang.
type Server struct {
	*httptest.Server
	mu        sync.Mutex
	objects   map[string][]version
	versioned bool
	nextID    int
	calls     map[string]int
	fail      func(method string, call int) int
}

func New() *Server {
	s := &Server{objects: map[string][]version{}, calls: map[string]int{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// UseVersions meniru bucket B2, yang menyimpan semua versi.
func (s *Server) UseVersions() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.versioned = true
}

// FailWhen membuat request gagal dengan status dari fn. 0 berarti normal, dan -1
// memutus koneksi setelah request diproses.
func (s *Server) FailWhen(fn func(method string, call int) int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail = fn
}

func (s *Server) Calls(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[method]
}

// Stored menghitung isi yang masih memakan tempat, termasuk versi tersembunyi.
func (s *Server) Stored() (n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, versions := range s.objects {
		n += len(versions)
	}
	return n
}

// Corrupt merusak byte terakhir semua objek.
func (s *Server) Corrupt() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, versions := range s.objects {
		for _, v := range versions {
			v.content[len(v.content)-1] ^= 1
		}
	}
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls[r.Method]++
	status := 0
	if s.fail != nil {
		status = s.fail(r.Method, s.calls[r.Method])
	}
	if status > 0 {
		reply(w, status, "Tiruan")
		return
	}
	if status < 0 {
		s.handle(httptest.NewRecorder(), r, body)
		panic(http.ErrAbortHandler)
	}
	s.handle(w, r, body)
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request, body []byte) {
	sum := sha256.Sum256(body)
	hash := hex.EncodeToString(sum[:])
	if r.Header.Get("X-Amz-Content-Sha256") != hash {
		reply(w, 400, "XAmzContentSHA256Mismatch")
		return
	}
	if !signed(r, hash) {
		reply(w, 403, "SignatureDoesNotMatch")
		return
	}
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if bucket != Bucket {
		reply(w, 404, "NoSuchBucket")
		return
	}
	wanted := r.URL.Query().Get("versionId")
	versions := s.objects[key]
	switch {
	case r.Method == http.MethodGet && key == "" && r.URL.Query().Get("list-type") == "2":
		io.WriteString(w, "<ListBucketResult></ListBucketResult>")
	case r.Method == http.MethodPut:
		v := version{content: body}
		if s.versioned {
			s.nextID++
			v.id = "v" + strconv.Itoa(s.nextID)
			w.Header().Set("X-Amz-Version-Id", v.id)
			s.objects[key] = append(versions, v)
		} else {
			s.objects[key] = []version{v}
		}
	case r.Method == http.MethodGet:
		if len(versions) == 0 || versions[len(versions)-1].hidden {
			reply(w, 404, "NoSuchKey")
			return
		}
		w.Write(versions[len(versions)-1].content)
	case r.Method == http.MethodDelete:
		switch {
		case wanted != "" && !s.versioned:
			reply(w, 501, "NotImplemented")
			return
		case wanted != "":
			var kept []version
			for _, v := range versions {
				if v.id != wanted {
					kept = append(kept, v)
				}
			}
			s.objects[key] = kept
		case s.versioned && len(versions) > 0:
			s.objects[key] = append(versions, version{hidden: true, content: []byte{0}})
		default:
			delete(s.objects, key)
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		reply(w, 405, "MethodNotAllowed")
	}
}

// signed menandatangani ulang request dengan header yang sama.
func signed(r *http.Request, hash string) bool {
	got := r.Header.Get("Authorization")
	at, err := time.Parse("20060102T150405Z", r.Header.Get("X-Amz-Date"))
	if err != nil {
		return false
	}
	again, err := http.NewRequest(r.Method, "http://"+r.Host+r.URL.RequestURI(), nil)
	if err != nil {
		return false
	}
	again.ContentLength = r.ContentLength
	for _, name := range []string{"Content-Type", "X-Amz-Content-Sha256"} {
		if v := r.Header.Get(name); v != "" {
			again.Header.Set(name, v)
		}
	}
	signer := v4.NewSigner(func(o *v4.SignerOptions) { o.DisableURIPathEscaping = true })
	err = signer.SignHTTP(r.Context(), aws.Credentials{AccessKeyID: AccessKey, SecretAccessKey: SecretKey}, again, hash, "s3", Region, at)
	return err == nil && got != "" && again.Header.Get("Authorization") == got
}

func reply(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	// Pesan asli AWS memuat kunci akses. Pesan ini tidak boleh ikut ke log.
	xml.NewEncoder(w).Encode(struct {
		XMLName xml.Name `xml:"Error"`
		Code    string
		Message string
	}{Code: code, Message: "AWSAccessKeyId " + AccessKey})
}
