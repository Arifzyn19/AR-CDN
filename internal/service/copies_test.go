package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/cache"
	"github.com/Arifzyn19/AR-CDN/internal/domain"
	"github.com/Arifzyn19/AR-CDN/internal/repository"
	"github.com/Arifzyn19/AR-CDN/internal/storage"
)

// secondDriver bisa dibuat menolak pembacaan, menggantung, atau putus di tengah.
type secondDriver struct {
	fakeDriver
	name    string
	openErr error
	hang    bool
	cut     bool
	opens   int
	serial  int
}

func (d *secondDriver) Name() string { return d.name }

func (d *secondDriver) Save(ctx context.Context, key string, r io.ReaderAt, size int64) ([]domain.Part, error) {
	d.serial++
	return d.fakeDriver.Save(ctx, key+strings.Repeat("x", d.serial), r, size)
}

func (d *secondDriver) Open(ctx context.Context, parts []domain.Part, offset, length int64) (io.ReadCloser, error) {
	d.opens++
	if d.hang {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if d.openErr != nil {
		return nil, d.openErr
	}
	body, err := d.fakeDriver.Open(ctx, parts, offset, length)
	if d.cut {
		return io.NopCloser(io.MultiReader(io.LimitReader(body, 3), brokenReader{})), err
	}
	return body, err
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, errors.New("putus di tengah") }

func setupCopies(t *testing.T) (*Files, *secondDriver, *secondDriver) {
	t.Helper()
	_, _, repo := setup(t)
	return newCopies(t, repo)
}

func newCopies(t *testing.T, repo *repository.Repository) (*Files, *secondDriver, *secondDriver) {
	t.Helper()
	one := &secondDriver{name: "satu", fakeDriver: fakeDriver{data: map[string]string{}}}
	two := &secondDriver{name: "dua", fakeDriver: fakeDriver{data: map[string]string{}}}
	log := slog.New(slog.DiscardHandler)
	files, err := NewFiles(repo, filepath.Join(t.TempDir(), "tmp"), 100, log, one, two)
	if err != nil {
		t.Fatal(err)
	}
	if err := files.EnableCopies("dua"); err != nil {
		t.Fatal(err)
	}
	emptyCache(t, files)
	return files, one, two
}

func emptyCache(t *testing.T, files *Files) {
	t.Helper()
	c, err := cache.Open(t.TempDir(), 1000, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	files.UseCache(c)
}

func uploadPNG(t *testing.T, files *Files, extra string) domain.File {
	t.Helper()
	f, _, err := files.Upload(t.Context(), "a.png", 0, strings.NewReader(png+extra))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func copyOne(t *testing.T, files *Files) {
	t.Helper()
	if worked, err := files.copyNext(t.Context()); !worked || err != nil {
		t.Fatalf("copyNext: %v, %v", worked, err)
	}
}

func state(t *testing.T, files *Files, id string) string {
	t.Helper()
	f, err := files.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return files.CopyState(f)
}

func readAll(files *Files, f domain.File) (string, error) {
	body, err := files.Content(context.Background(), f)
	if err != nil {
		return "", err
	}
	defer body.Close()
	b, err := io.ReadAll(body)
	return string(b), err
}

func TestSecondCopyServesWhenPrimaryFails(t *testing.T) {
	files, one, two := setupCopies(t)
	f := uploadPNG(t, files, "isi")
	if state(t, files, f.PublicID) != "waiting" || two.saves != 0 {
		t.Fatal("upload seharusnya hanya mengantrekan salinan")
	}
	copyOne(t, files)
	if state(t, files, f.PublicID) != "done" {
		t.Fatal("salinan tidak tercatat")
	}

	for name, breakPrimary := range map[string]func(){
		"mati":             func() { one.openErr = errors.New("mati") },
		"putus di tengah":  func() { one.cut = true },
		"isi rusak":        func() { one.data[f.PublicID+"x"] = png + "xxx" },
		"isi hilang total": func() { one.data = map[string]string{} },
	} {
		breakPrimary()
		files.failedAt = map[string]time.Time{}
		emptyCache(t, files)
		if got, err := readAll(files, f); err != nil || got != png+"isi" {
			t.Errorf("%s: %q, %v", name, got, err)
		}
		one.openErr, one.cut = nil, false
	}

	// Driver yang baru gagal tidak ditunggu lagi oleh pengunjung berikutnya.
	one.openErr = errors.New("mati")
	files.failedAt = map[string]time.Time{}
	for range 2 {
		one.opens = 0
		emptyCache(t, files)
		if _, err := readAll(files, f); err != nil {
			t.Fatal(err)
		}
	}
	if one.opens != 0 {
		t.Error("driver yang mati dicoba lebih dulu")
	}
	two.openErr = domain.ErrStorageUnavailable
	emptyCache(t, files)
	if _, err := readAll(files, f); !errors.Is(err, domain.ErrStorageUnavailable) {
		t.Errorf("keduanya mati: %v", err)
	}
}

func TestHangingPrimaryDoesNotBlock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		one, two := &secondDriver{name: "satu", hang: true}, &secondDriver{name: "dua"}
		files := &Files{failedAt: map[string]time.Time{}, log: slog.New(slog.DiscardHandler)}
		start := time.Now()
		_, err := files.openReplica(t.Context(), one, domain.Replica{Driver: "satu"}, 1, true)
		if !errors.Is(err, domain.ErrStorageUnavailable) || time.Since(start) != openTimeout || !files.failedRecently("satu") {
			t.Errorf("%v setelah %s", err, time.Since(start))
		}
		body, err := files.openReplica(t.Context(), two, domain.Replica{Driver: "dua", Parts: []domain.Part{{Metadata: []byte(`"x"`)}}}, 1, true)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * openTimeout) // batas buka tidak boleh memutus unduhan
		if files.failedRecently("dua") {
			t.Error("driver yang sudah terbuka dianggap gagal")
		}
		body.Close()
		time.Sleep(avoidFor)
		if files.failedRecently("satu") {
			t.Error("driver dihindari selamanya")
		}
	})
}

func TestFailedCopyIsRetriedLater(t *testing.T) {
	files, _, two := setupCopies(t)
	f := uploadPNG(t, files, "")
	two.saveErr = errors.New("bucket mati")
	copyOne(t, files)
	if state(t, files, f.PublicID) != "failing" {
		t.Error("kegagalan tidak terlihat")
	}
	if worked, _ := files.copyNext(t.Context()); worked {
		t.Error("dicoba lagi tanpa jeda")
	}
	if got, err := readAll(files, f); err != nil || got != png {
		t.Errorf("file ikut terganggu: %q, %v", got, err)
	}
	two.saveErr = nil
	if _, err := files.Copy(t.Context(), f.PublicID); err != nil {
		t.Fatal(err)
	}
	copyOne(t, files)
	if s, err := files.CopyStats(t.Context()); err != nil || s != (domain.CopyStats{Copied: 1}) {
		t.Errorf("%+v, %v", s, err)
	}
	if d := []time.Duration{copyDelay(0), copyDelay(3), copyDelay(1000)}; d[0] != time.Minute || d[1] != 8*time.Minute || d[2] != time.Hour {
		t.Errorf("jeda %v", d)
	}
}

func TestCopyAgainReplacesOldCopy(t *testing.T) {
	files, _, two := setupCopies(t)
	f := uploadPNG(t, files, "")
	copyOne(t, files)
	two.data[f.PublicID+"x"] = "rusak"
	if _, err := files.Copy(t.Context(), f.PublicID); err != nil {
		t.Fatal(err)
	}
	copyOne(t, files)
	if len(two.data) != 1 || two.data[f.PublicID+"xx"] != png {
		t.Errorf("isi storage kedua: %v", two.data)
	}
	if _, err := files.Verify(t.Context(), f.PublicID); err != nil {
		t.Error(err)
	}
}

func TestFileDeletedWhileCopying(t *testing.T) {
	files, _, two := setupCopies(t)
	f := uploadPNG(t, files, "")
	two.afterSave = func() {
		if _, err := files.Delete(context.Background(), f.PublicID); err != nil {
			t.Error(err)
		}
	}
	copyOne(t, files)
	if len(two.data) != 0 {
		t.Error("salinan yatim tertinggal")
	}
}

func TestBrokenSecondStorageDoesNotBlockDelete(t *testing.T) {
	files, one, two := setupCopies(t)
	f := uploadPNG(t, files, "")
	copyOne(t, files)
	two.deleteErr = domain.ErrStorageUnavailable
	if n, err := files.Delete(t.Context(), f.PublicID); err != nil || n != 1 || len(one.data) != 0 {
		t.Fatalf("sisa %d, %v", n, err)
	}
	two.deleteErr = nil
	if n, err := files.RetryLeftovers(t.Context()); n != 1 || err != nil || len(two.data) != 0 {
		t.Errorf("%d, %v", n, err)
	}
}

func TestOldFilesAreCopiedInBatches(t *testing.T) {
	_, _, repo := setup(t)
	files, _, _ := newCopies(t, repo)
	files.second = nil // fitur masih mati saat file diunggah
	for _, extra := range []string{"1", "2", "3"} {
		if f := uploadPNG(t, files, extra); files.CopyState(f) != "" {
			t.Error("keadaan salinan muncul saat fitur mati")
		}
	}
	if _, err := files.CopyMissing(t.Context(), 2); !errors.Is(err, domain.ErrCopiesDisabled) {
		t.Errorf("error = %v", err)
	}
	if err := files.EnableCopies("dua"); err != nil {
		t.Fatal(err)
	}
	if n, err := files.CopyMissing(t.Context(), 2); n != 2 || err != nil {
		t.Fatalf("%d, %v", n, err)
	}

	// RunCopies mengerjakan semuanya, dan berhenti saat diminta.
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); files.RunCopies(ctx) }()
	uploadPNG(t, files, "baru")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		s, err := files.CopyStats(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if s == (domain.CopyStats{Copied: 3, Missing: 1}) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%+v", s)
		}
	}
	cancel()
	<-done
}

func TestSecondStorageMustDiffer(t *testing.T) {
	files, _, _ := setupCopies(t)
	for _, name := range []string{"satu", "tidakada"} {
		if err := files.EnableCopies(name); err == nil {
			t.Errorf("%s diterima", name)
		}
	}
}

var _ storage.Driver = (*secondDriver)(nil)
