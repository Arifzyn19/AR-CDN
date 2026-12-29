package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
)

const (
	maxAttempts     = 5
	callTimeout     = 30 * time.Second
	sendTimeout     = 5 * time.Minute
	maxResponseSize = 1 << 20
	maxBackoff      = 30 * time.Second
)

// apiError adalah penolakan dari server Telegram.
type apiError struct {
	Method      string
	Code        int
	Description string
	RetryAfter  time.Duration
}

func (e *apiError) Error() string {
	return fmt.Sprintf("telegram %s: %d %s", e.Method, e.Code, e.Description)
}

// client memanggil Bot API. Semua URL-nya memuat token, jadi setiap error yang
// keluar dari sini harus melewati clean.
type client struct {
	http    *http.Client
	baseURL string
	token   string
	backoff time.Duration
	queue   *queue
}

func newClient(baseURL, token string, interval time.Duration) *client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = time.Minute
	return &client{
		http: &http.Client{
			Transport: transport,
			// Mengikuti redirect akan mengirim URL bertoken lewat header Referer.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		backoff: time.Second,
		queue:   newQueue(interval),
	}
}

// cleanError menyimpan pesan yang sudah aman, tanpa memutus errors.Is.
type cleanError struct {
	msg string
	err error
}

func (e *cleanError) Error() string { return e.msg }
func (e *cleanError) Unwrap() error { return e.err }

// clean membuang URL dari error HTTP client, dan token kalau masih tersisa.
func (c *client) clean(action string, err error) error {
	for {
		urlErr, ok := errors.AsType[*url.Error](err)
		if !ok {
			break
		}
		err = urlErr.Err
	}
	msg := strings.ReplaceAll(err.Error(), c.token, "[rahasia]")
	return &cleanError{msg: "telegram " + action + ": " + msg, err: err}
}

// payload dibuat ulang untuk setiap percobaan.
type payload struct {
	body        io.Reader
	contentType string
	length      int64
}

// call memanggil satu method, dan mengulang kalau gangguannya sementara.
func (c *client) call(ctx context.Context, method string, params, result any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.retry(ctx, func() error {
		return c.once(ctx, method, callTimeout, payload{bytes.NewReader(body), "application/json", int64(len(body))}, result)
	})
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
		if !temporary(err) {
			return err
		}
		if attempt == maxAttempts || !sleep(ctx, c.delay(attempt, err)) {
			return fmt.Errorf("%w: %w", domain.ErrStorageUnavailable, err)
		}
	}
}

// temporary menganggap semua yang bukan jawaban tegas dari Telegram sebagai
// gangguan sementara. ErrStorageUnavailable berarti jatah percobaan di lapisan
// dalam sudah habis, jadi tidak diulang lagi di lapisan luar.
func temporary(err error) bool {
	if errors.Is(err, domain.ErrStorageUnavailable) {
		return false
	}
	api, ok := errors.AsType[*apiError](err)
	return !ok || api.Code == http.StatusTooManyRequests || api.Code >= 500
}

func (c *client) delay(attempt int, err error) time.Duration {
	if after := retryAfter(err); after > 0 {
		return after
	}
	d := min(c.backoff<<(attempt-1), maxBackoff)
	return d/2 + rand.N(d/2+1)
}

func retryAfter(err error) time.Duration {
	if api, ok := errors.AsType[*apiError](err); ok {
		return api.RetryAfter
	}
	return 0
}

// sleep langsung menyerah kalau batas waktu ctx habis sebelum d.
func sleep(ctx context.Context, d time.Duration) bool {
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < d {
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

func (c *client) once(ctx context.Context, method string, timeout time.Duration, p payload, result any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/bot"+c.token+"/"+method, p.body)
	if err != nil {
		return c.clean(method, err)
	}
	req.Header.Set("Content-Type", p.contentType)
	req.ContentLength = p.length
	res, err := c.http.Do(req)
	if err != nil {
		return c.clean(method, err)
	}
	defer res.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponseSize))
	if err != nil {
		return c.clean(method, err)
	}
	var reply struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	decodeErr := json.Unmarshal(raw, &reply)
	if res.StatusCode != http.StatusOK || (decodeErr == nil && !reply.OK) {
		return &apiError{
			Method:      method,
			Code:        res.StatusCode,
			Description: strings.ReplaceAll(reply.Description, c.token, "[rahasia]"),
			RetryAfter:  time.Duration(reply.Parameters.RetryAfter) * time.Second,
		}
	}
	if decodeErr == nil && result != nil {
		decodeErr = json.Unmarshal(reply.Result, result)
	}
	if decodeErr != nil {
		return c.clean(method, fmt.Errorf("respons tidak bisa dibaca: %w", decodeErr))
	}
	return nil
}

type message struct {
	MessageID int64 `json:"message_id"`
	Document  *struct {
		FileID   string `json:"file_id"`
		FileSize int64  `json:"file_size"`
	} `json:"document"`
}

// sendDocument mengirim satu part lewat antrean.
func (c *client) sendDocument(ctx context.Context, chatID int64, name string, part *io.SectionReader, onUncertain func(error)) (message, error) {
	var head bytes.Buffer
	form := multipart.NewWriter(&head)
	fields := [][2]string{
		{"chat_id", strconv.FormatInt(chatID, 10)},
		{"disable_content_type_detection", "true"},
		{"disable_notification", "true"},
	}
	for _, f := range fields {
		if err := form.WriteField(f[0], f[1]); err != nil {
			return message{}, err
		}
	}
	if _, err := form.CreateFormFile("document", name); err != nil {
		return message{}, err
	}
	tail := "\r\n--" + form.Boundary() + "--\r\n"

	var msg message
	err := c.retry(ctx, func() error {
		if err := c.queue.acquire(ctx); err != nil {
			return err
		}
		msg = message{}
		err := c.once(ctx, "sendDocument", sendTimeout, payload{
			body: io.MultiReader(bytes.NewReader(head.Bytes()),
				io.NewSectionReader(part, 0, part.Size()), strings.NewReader(tail)),
			contentType: form.FormDataContentType(),
			length:      int64(head.Len()) + part.Size() + int64(len(tail)),
		}, &msg)
		c.queue.release(retryAfter(err))
		if _, rejected := errors.AsType[*apiError](err); err != nil && !rejected {
			onUncertain(err)
		}
		return err
	})
	return msg, err
}

func (c *client) getFile(ctx context.Context, fileID string) (path string, err error) {
	var file struct {
		FilePath string `json:"file_path"`
	}
	if err := c.call(ctx, "getFile", map[string]string{"file_id": fileID}, &file); err != nil {
		return "", err
	}
	if file.FilePath == "" {
		return "", errors.New("telegram getFile: path download kosong")
	}
	return file.FilePath, nil
}

func (c *client) deleteMessage(ctx context.Context, chatID, messageID int64) error {
	err := c.call(ctx, "deleteMessage", map[string]int64{"chat_id": chatID, "message_id": messageID}, nil)
	if api, ok := errors.AsType[*apiError](err); ok && api.Code == http.StatusBadRequest &&
		strings.Contains(strings.ToLower(api.Description), "message to delete not found") {
		return nil
	}
	return err
}

func (c *client) getChat(ctx context.Context, chatID int64) error {
	return c.call(ctx, "getChat", map[string]int64{"chat_id": chatID}, nil)
}

// download membuka isi file dari path hasil getFile, tanpa mengulang.
func (c *client) download(ctx context.Context, path string) (io.ReadCloser, error) {
	const action = "download"
	ctx, cancel := context.WithCancel(ctx)
	target := c.baseURL + "/file/bot" + c.token + "/" + (&url.URL{Path: path}).EscapedPath()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		cancel()
		return nil, c.clean(action, err)
	}
	res, err := c.http.Do(req)
	if err != nil {
		cancel()
		return nil, c.clean(action, err)
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		cancel()
		return nil, &apiError{Method: action, Code: res.StatusCode, Description: http.StatusText(res.StatusCode)}
	}
	return &downloadBody{client: c, body: res.Body, cancel: cancel}, nil
}

// downloadBody memutus koneksi yang diam terlalu lama. Waktu hanya dihitung
// selama Read, jadi pembaca yang lambat tidak kena imbasnya.
type downloadBody struct {
	client *client
	body   io.ReadCloser
	cancel context.CancelFunc
}

func (b *downloadBody) Read(p []byte) (int, error) {
	timer := time.AfterFunc(callTimeout, b.cancel)
	n, err := b.body.Read(p)
	timer.Stop()
	if err != nil && err != io.EOF {
		err = b.client.clean("download", err)
	}
	return n, err
}

func (b *downloadBody) Close() error {
	b.cancel()
	return b.body.Close()
}
