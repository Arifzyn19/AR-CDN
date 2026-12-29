package s3

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
)

const (
	maxAttempts = 4
	callTimeout = 30 * time.Second
	putTimeout  = 10 * time.Minute
	maxBackoff  = 30 * time.Second

	// Hash SHA-256 dari body kosong.
	emptyHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

// apiError adalah penolakan dari server. Pesan aslinya sengaja tidak dibawa,
// karena bisa memuat kunci akses.
type apiError struct {
	Method     string
	Status     int
	Code       string
	RetryAfter time.Duration
}

func (e *apiError) Error() string { return fmt.Sprintf("s3 %s: %d %s", e.Method, e.Status, e.Code) }

type client struct {
	http     *http.Client
	endpoint string
	region   string
	bucket   string
	creds    aws.Credentials
	signer   *v4.Signer
	backoff  time.Duration
}

func newClient(opts Options) *client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = time.Minute
	return &client{
		http: &http.Client{
			Transport: transport,
			// Tanda tangan hanya berlaku untuk alamat yang dituju.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		endpoint: opts.Endpoint,
		region:   opts.Region,
		bucket:   opts.Bucket,
		creds:    aws.Credentials{AccessKeyID: opts.AccessKey, SecretAccessKey: opts.SecretKey},
		signer:   v4.NewSigner(func(o *v4.SignerOptions) { o.DisableURIPathEscaping = true }),
		backoff:  time.Second,
	}
}

// send mengirim satu request bertanda tangan, dan mengembalikan respons 2xx yang
// body-nya masih terbuka.
func (c *client) send(ctx context.Context, method, key string, query url.Values, body io.Reader, size int64, hash string) (*http.Response, error) {
	target := c.endpoint + "/" + c.bucket + "/" + key
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, clean(method, err)
	}
	req.ContentLength = size
	if body != nil {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	// Hash isi ikut ditandatangani, jadi server menolak isi yang berubah di jalan.
	req.Header.Set("X-Amz-Content-Sha256", hash)
	if err := c.signer.SignHTTP(ctx, c.creds, req, hash, "s3", c.region, time.Now()); err != nil {
		return nil, clean(method, err)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, clean(method, err)
	}
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		return res, nil
	}
	defer res.Body.Close()
	return nil, readError(method, res)
}

var codeFormat = regexp.MustCompile(`^[A-Za-z0-9.]{1,64}$`)

func readError(method string, res *http.Response) error {
	var reply struct{ Code string }
	err := xml.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&reply)
	if err != nil || !codeFormat.MatchString(reply.Code) {
		reply.Code = http.StatusText(res.StatusCode)
	}
	seconds, _ := strconv.Atoi(res.Header.Get("Retry-After"))
	return &apiError{Method: method, Status: res.StatusCode, Code: reply.Code, RetryAfter: time.Duration(max(0, seconds)) * time.Second}
}

// clean membuang URL dari error HTTP client, supaya pesannya singkat.
func clean(method string, err error) error {
	if urlErr, ok := errors.AsType[*url.Error](err); ok {
		err = urlErr.Err
	}
	return fmt.Errorf("s3 %s: %w", method, err)
}

// retry menjalankan fn sampai berhasil, ditolak permanen, atau jatah percobaan
// habis.
func (c *client) retry(ctx context.Context, fn func() error) error {
	for attempt := 1; ; attempt++ {
		err := fn()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return fmt.Errorf("%w (%v)", ctx.Err(), err)
		}
		api, answered := errors.AsType[*apiError](err)
		if answered && !temporary(api) {
			return err
		}
		d := min(c.backoff<<(attempt-1), maxBackoff)
		d = d/2 + rand.N(d/2+1)
		if answered && api.RetryAfter > 0 {
			d = api.RetryAfter
		}
		if attempt == maxAttempts || !sleep(ctx, d) {
			return fmt.Errorf("%w: %w", domain.ErrStorageUnavailable, err)
		}
	}
}

func temporary(err *apiError) bool {
	switch err.Status {
	case http.StatusRequestTimeout, http.StatusTooManyRequests:
		return true
	case http.StatusNotImplemented:
		return false
	}
	return err.Status >= 500 || err.Code == "RequestTimeout"
}

// sleep langsung menyerah kalau batas waktu ctx habis sebelum d, atau kalau
// server meminta jeda yang terlalu lama untuk ditunggu.
func sleep(ctx context.Context, d time.Duration) bool {
	if deadline, ok := ctx.Deadline(); d > maxBackoff || (ok && time.Until(deadline) < d) {
		return false
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// put mengirim satu objek. version kosong kalau bucket tidak memakai versi.
func (c *client) put(ctx context.Context, key string, r io.Reader, size int64, hash string) (version string, err error) {
	ctx, cancel := context.WithTimeout(ctx, putTimeout)
	defer cancel()
	res, err := c.send(ctx, http.MethodPut, key, nil, r, size, hash)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	return res.Header.Get("X-Amz-Version-Id"), nil
}

func (c *client) get(ctx context.Context, key string) (io.ReadCloser, error) {
	ctx, cancel := context.WithCancel(ctx)
	res, err := c.send(ctx, http.MethodGet, key, nil, nil, 0, emptyHash)
	if err != nil {
		cancel()
		return nil, err
	}
	return &body{ReadCloser: res.Body, cancel: cancel}, nil
}

// delete menghapus satu objek. Objek yang sudah tidak ada bukan error.
func (c *client) delete(ctx context.Context, key, version string) error {
	return c.retry(ctx, func() error {
		ctx, cancel := context.WithTimeout(ctx, callTimeout)
		defer cancel()
		res, err := c.send(ctx, http.MethodDelete, key, versionQuery(version), nil, 0, emptyHash)
		if err == nil {
			return res.Body.Close()
		}
		if api, ok := errors.AsType[*apiError](err); ok && api.Status == http.StatusNotFound && api.Code != "NoSuchBucket" {
			return nil
		}
		return err
	})
}

// list hanya memastikan kredensial dan bucket benar. HeadBucket butuh izin
// tambahan di B2, dan jawabannya tidak menyebut sebab kegagalan.
func (c *client) list(ctx context.Context) error {
	return c.retry(ctx, func() error {
		ctx, cancel := context.WithTimeout(ctx, callTimeout)
		defer cancel()
		res, err := c.send(ctx, http.MethodGet, "", url.Values{"list-type": {"2"}, "max-keys": {"1"}}, nil, 0, emptyHash)
		if err != nil {
			return err
		}
		return res.Body.Close()
	})
}

func versionQuery(version string) url.Values {
	if version == "" {
		return nil
	}
	return url.Values{"versionId": {version}}
}

// body memutus koneksi yang diam terlalu lama. Waktu hanya dihitung selama Read,
// jadi pembaca yang lambat tidak kena imbasnya.
type body struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *body) Read(p []byte) (int, error) {
	timer := time.AfterFunc(callTimeout, b.cancel)
	defer timer.Stop()
	return b.ReadCloser.Read(p)
}

func (b *body) Close() error {
	b.cancel()
	return b.ReadCloser.Close()
}
