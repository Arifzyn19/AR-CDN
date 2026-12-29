package telegram

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
	"github.com/Arifzyn19/AR-CDN/internal/storage"
	"github.com/Arifzyn19/AR-CDN/internal/storage/telegram/telegramtest"
)

type failure = telegramtest.Failure

type lockedBuffer struct {
	mu sync.Mutex
	bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(p)
}

const partSize = 10

func newDriver(t *testing.T, url string, interval time.Duration) (*Driver, *lockedBuffer) {
	t.Helper()
	log := &lockedBuffer{}
	d, err := New(Options{APIURL: url, Token: telegramtest.Token, ChannelID: telegramtest.ChannelID,
		PartSize: partSize, SendInterval: interval, Log: slog.New(slog.NewJSONHandler(log, nil))})
	if err != nil {
		t.Fatal(err)
	}
	d.client.backoff = time.Millisecond
	return d, log
}

func setup(t *testing.T) (*Driver, *telegramtest.Server, *lockedBuffer) {
	t.Helper()
	srv := telegramtest.New()
	d, log := newDriver(t, srv.URL, time.Nanosecond)
	t.Cleanup(func() {
		srv.Close()
		if p := srv.Problems(); len(p) > 0 {
			t.Errorf("kiriman melanggar aturan: %v", p)
		}
		noToken(t, log.String())
	})
	return d, srv, log
}

func noToken(t *testing.T, s string) {
	t.Helper()
	if strings.Contains(s, "RAHASIA") {
		t.Errorf("token bocor: %s", s)
	}
}

func noTokenInChain(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	noToken(t, err.Error())
	switch e := err.(type) {
	case interface{ Unwrap() error }:
		noTokenInChain(t, e.Unwrap())
	case interface{ Unwrap() []error }:
		for _, inner := range e.Unwrap() {
			noTokenInChain(t, inner)
		}
	}
}

func content(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(rand.Uint32())
	}
	return b
}

func save(t *testing.T, d *Driver, data []byte) []domain.Part {
	t.Helper()
	parts, err := d.Save(context.Background(), "kunci", bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return parts
}

func read(d *Driver, parts []domain.Part, offset, length int64) ([]byte, error) {
	r, err := d.Open(context.Background(), parts, offset, length)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}

func TestSplitAndReadBack(t *testing.T) {
	d, srv, _ := setup(t)
	for _, size := range []int{1, 9, 10, 11, 20, 25} {
		data := content(size)
		parts := save(t, d, data)
		if want := (size + partSize - 1) / partSize; len(parts) != want {
			t.Errorf("%d byte menjadi %d part, harusnya %d", size, len(parts), want)
		}
		got, err := read(d, parts, 0, int64(size))
		if err != nil || !bytes.Equal(got, data) {
			t.Errorf("%d byte: isi berbeda, %v", size, err)
		}
		if err := d.Delete(context.Background(), parts); err != nil {
			t.Error(err)
		}
		if err := d.Delete(context.Background(), parts); err != nil {
			t.Errorf("hapus kedua: %v", err)
		}
	}
	if n := srv.Messages(); n != 0 {
		t.Errorf("masih ada %d pesan", n)
	}
}

func TestRangeOnlyFetchesNeededParts(t *testing.T) {
	d, srv, _ := setup(t)
	data := content(35)
	parts := save(t, d, data)
	for _, tt := range []struct {
		offset, length int64
		downloads      int
	}{{12, 5, 1}, {8, 4, 2}, {10, 10, 1}, {5, 30, 4}, {34, 1, 1}} {
		before := srv.Calls("download")
		got, err := read(d, parts, tt.offset, tt.length)
		if err != nil || !bytes.Equal(got, data[tt.offset:tt.offset+tt.length]) {
			t.Errorf("rentang %d+%d: isi salah, %v", tt.offset, tt.length, err)
		}
		if n := srv.Calls("download") - before; n != tt.downloads {
			t.Errorf("rentang %d+%d: %d unduhan, harusnya %d", tt.offset, tt.length, n, tt.downloads)
		}
	}
	if n := srv.Calls("getFile"); n != len(parts) {
		t.Errorf("getFile dipanggil %d kali, path tidak di-cache", n)
	}
}

func TestExpiredPathIsRefreshedOnce(t *testing.T) {
	d, srv, _ := setup(t)
	data := content(5)
	parts := save(t, d, data)
	if _, err := read(d, parts, 0, 5); err != nil {
		t.Fatal(err)
	}
	srv.ExpirePaths()
	if got, err := read(d, parts, 0, 5); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("setelah kedaluwarsa: %v", err)
	}
	if n := srv.Calls("getFile"); n != 2 {
		t.Errorf("getFile dipanggil %d kali", n)
	}

	before := srv.Calls("download")
	srv.FailWhen(func(m string, _ int) *failure {
		if m == "download" {
			return &failure{Code: 404}
		}
		return nil
	})
	if _, err := read(d, parts, 0, 5); err == nil {
		t.Error("path yang selalu ditolak seharusnya gagal")
	}
	if n := srv.Calls("download") - before; n != 2 {
		t.Errorf("diunduh %d kali, harusnya 2", n)
	}
}

func TestRateLimitWaitsForRetryAfter(t *testing.T) {
	d, srv, _ := setup(t)
	srv.FailWhen(func(m string, call int) *failure {
		if m == "sendDocument" && call == 1 {
			return &failure{Code: 429, Description: "Too Many Requests: retry after 1", RetryAfter: 1}
		}
		return nil
	})
	// Kiriman lain ikut menunggu, karena batasnya berlaku untuk seluruh channel.
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() { save(t, d, content(5)) })
	}
	wg.Wait()
	at := srv.SentAt()
	if len(at) != 3 || at[1].Sub(at[0]) < 990*time.Millisecond {
		t.Fatalf("waktu kirim: %v", at)
	}
}

func TestRateLimitLongerThanDeadlineFailsFast(t *testing.T) {
	d, srv, _ := setup(t)
	srv.FailWhen(func(string, int) *failure { return &failure{Code: 429, RetryAfter: 3600} })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	for range 2 { // yang kedua berhenti di antrean
		if _, err := d.Save(ctx, "k", strings.NewReader("abc"), 3); !errors.Is(err, domain.ErrStorageUnavailable) {
			t.Fatalf("error = %v", err)
		}
	}
	if time.Since(start) > 5*time.Second || srv.Calls("sendDocument") != 1 {
		t.Errorf("tidak langsung menyerah: %s, %d kiriman", time.Since(start), srv.Calls("sendDocument"))
	}
}

func TestSendInterval(t *testing.T) {
	srv := telegramtest.New()
	defer srv.Close()
	d, _ := newDriver(t, srv.URL, 50*time.Millisecond)
	save(t, d, content(30))
	at := srv.SentAt()
	for i := 1; i < len(at); i++ {
		if gap := at[i].Sub(at[i-1]); gap < 45*time.Millisecond {
			t.Errorf("jeda kiriman %d hanya %s", i, gap)
		}
	}
}

func TestTemporaryErrorsAreRetried(t *testing.T) {
	d, srv, log := setup(t)
	srv.FailWhen(func(_ string, call int) *failure {
		switch call {
		case 1:
			return &failure{Code: 502}
		case 2:
			return &failure{} // koneksi putus
		}
		return nil
	})
	data := content(5)
	parts := save(t, d, data)
	if got, err := read(d, parts, 0, 5); err != nil || !bytes.Equal(got, data) {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "pesan yatim") {
		t.Error("kiriman yang hasilnya tidak pasti tidak dicatat")
	}
}

func TestRetriesAreBounded(t *testing.T) {
	d, srv, _ := setup(t)
	parts := save(t, d, content(5))
	srv.FailWhen(func(string, int) *failure { return &failure{Code: 500} })
	if _, err := read(d, parts, 0, 5); !errors.Is(err, domain.ErrStorageUnavailable) {
		t.Errorf("error = %v", err)
	}
	if n := srv.Calls("getFile"); n != maxAttempts {
		t.Errorf("getFile dipanggil %d kali", n)
	}
	// Penolakan tegas tidak diulang.
	srv.FailWhen(func(string, int) *failure { return &failure{Code: 403, Description: "Forbidden"} })
	before := srv.Calls("sendDocument")
	if _, err := d.Save(context.Background(), "k", strings.NewReader("a"), 1); err == nil || errors.Is(err, domain.ErrStorageUnavailable) {
		t.Errorf("error = %v", err)
	}
	if n := srv.Calls("sendDocument") - before; n != 1 {
		t.Errorf("dikirim %d kali", n)
	}
}

func TestFailureMidUploadRemovesSentParts(t *testing.T) {
	d, srv, _ := setup(t)
	srv.FailWhen(func(m string, call int) *failure {
		if m == "sendDocument" && call == 3 {
			return &failure{Code: 400, Description: "Bad Request"}
		}
		return nil
	})
	_, err := d.Save(context.Background(), "k", bytes.NewReader(content(30)), 30)
	if err == nil {
		t.Fatal("seharusnya gagal")
	}
	if _, left := errors.AsType[*storage.LeftoverError](err); left {
		t.Errorf("tidak ada yang tertinggal, tapi dilaporkan: %v", err)
	}
	if srv.Calls("deleteMessage") != 2 || srv.Messages() != 0 {
		t.Errorf("%d penghapusan, %d pesan tersisa", srv.Calls("deleteMessage"), srv.Messages())
	}
}

func TestCancelledUploadStillCleansUp(t *testing.T) {
	d, srv, _ := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	srv.FailWhen(func(m string, call int) *failure {
		if m == "sendDocument" && call == 2 {
			cancel()
			return &failure{Code: 500}
		}
		return nil
	})
	if _, err := d.Save(ctx, "k", bytes.NewReader(content(20)), 20); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v", err)
	}
	if srv.Messages() != 0 {
		t.Errorf("%d pesan tersisa", srv.Messages())
	}
}

func TestFailedCleanupReportsLeftovers(t *testing.T) {
	d, srv, _ := setup(t)
	srv.FailWhen(func(m string, call int) *failure {
		switch {
		case m == "sendDocument" && call == 3:
			return &failure{Code: 400}
		case m == "deleteMessage" && call == 1:
			return &failure{Code: 400, Description: "Bad Request: message can't be deleted"}
		case m == "deleteMessage":
			return &failure{Code: 500}
		}
		return nil
	})
	_, err := d.Save(context.Background(), "k", bytes.NewReader(content(30)), 30)
	left, ok := errors.AsType[*storage.LeftoverError](err)
	if !ok || len(left.Parts) != 2 {
		t.Fatalf("error = %v", err)
	}
}

func TestDeleteSeparatesPermanentFromTemporary(t *testing.T) {
	d, srv, _ := setup(t)
	parts := save(t, d, content(20))
	srv.FailWhen(func(m string, _ int) *failure { return &failure{Code: 429} })
	err := d.Delete(context.Background(), parts)
	if _, left := errors.AsType[*storage.LeftoverError](err); left || !errors.Is(err, domain.ErrStorageUnavailable) {
		t.Errorf("gangguan sementara: %v", err)
	}
	first := true
	srv.FailWhen(func(string, int) *failure {
		if first {
			first = false
			return &failure{Code: 400, Description: "Bad Request: message can't be deleted"}
		}
		return nil
	})
	err = d.Delete(context.Background(), parts)
	left, ok := errors.AsType[*storage.LeftoverError](err)
	if !ok || len(left.Parts) != 1 || left.Parts[0].Index != 0 {
		t.Errorf("penolakan permanen: %v", err)
	}
	if srv.Messages() != 1 {
		t.Errorf("%d pesan tersisa, harusnya 1", srv.Messages())
	}
}

func TestCorruptPartIsDetected(t *testing.T) {
	d, srv, _ := setup(t)
	parts := save(t, d, content(5))
	srv.Corrupt()
	if _, err := read(d, parts, 0, 5); err == nil || !strings.Contains(err.Error(), "hash") {
		t.Errorf("error = %v", err)
	}
}

func TestFileFromAnotherBot(t *testing.T) {
	d, _, _ := setup(t)
	parts := save(t, d, content(5))
	d.botID = "999"
	if _, err := read(d, parts, 0, 5); err == nil || !strings.Contains(err.Error(), "bot 123456") {
		t.Errorf("error = %v", err)
	}
}

func TestCheckIsCached(t *testing.T) {
	d, srv, _ := setup(t)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel() // klien yang pergi tidak boleh merusak hasil bersama
	for range 3 {
		if err := d.Check(cancelled); err != nil {
			t.Fatal(err)
		}
	}
	if n := srv.Calls("getChat"); n != 1 {
		t.Errorf("getChat dipanggil %d kali", n)
	}
}

func TestTokenNeverLeaks(t *testing.T) {
	meta := []byte(`{"bot_id":"123456","chat_id":-1,"message_id":1,"file_id":"f"}`)
	parts := []domain.Part{{Size: 1, Metadata: meta}}

	var otherHost []string
	evil := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		otherHost = append(otherHost, r.Header.Get("Referer")+r.URL.String())
	}))
	defer evil.Close()

	servers := map[string]http.HandlerFunc{
		"putus": func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"redirect": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, evil.URL, http.StatusFound)
		},
		"menggemakan URL": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(400)
			io.WriteString(w, `{"ok":false,"description":"salah: `+r.URL.Path+`"}`)
		},
		"bukan JSON": func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "<html>") },
		"unduhan terpotong": func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/file/") {
				w.Header().Set("Content-Length", "10")
				panic(http.ErrAbortHandler)
			}
			io.WriteString(w, `{"ok":true,"result":{"file_path":"a b/%zz"}}`)
		},
	}
	check := func(t *testing.T, url string) {
		d, log := newDriver(t, url, time.Nanosecond)
		ctx := context.Background()
		_, saveErr := d.Save(ctx, "k", strings.NewReader("a"), 1)
		_, openErr := read(d, parts, 0, 1)
		for name, err := range map[string]error{"Save": saveErr, "Open": openErr, "Delete": d.Delete(ctx, parts)} {
			if err == nil {
				if name != "Delete" {
					t.Errorf("%s seharusnya gagal", name)
				}
				continue
			}
			// Periksa juga setiap error di dalamnya, karena bisa saja ikut dicetak.
			noTokenInChain(t, err)
		}
		noTokenInChain(t, d.Check(ctx))
		noToken(t, log.String())
	}
	for name, h := range servers {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(h)
			defer srv.Close()
			check(t, srv.URL)
		})
	}
	t.Run("server mati", func(t *testing.T) { check(t, "http://127.0.0.1:1") })
	t.Run("host tidak valid", func(t *testing.T) { check(t, "http://\x7f") })
	if len(otherHost) > 0 {
		t.Errorf("redirect diikuti: %v", otherHost)
	}
}
