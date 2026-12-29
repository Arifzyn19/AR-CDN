package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
	"github.com/Arifzyn19/AR-CDN/internal/repository"
	"github.com/Arifzyn19/AR-CDN/internal/storage"
)

const png = "\x89PNG\r\n\x1a\n"

// fakeDriver menyimpan isi di memori dan bisa dibuat gagal.
type fakeDriver struct {
	mu        sync.Mutex
	data      map[string]string
	saves     int
	saveErr   error
	deleteErr error
	afterSave func()
}

func (d *fakeDriver) Name() string                { return "fake" }
func (d *fakeDriver) Check(context.Context) error { return nil }

func (d *fakeDriver) Save(_ context.Context, key string, r io.ReaderAt, size int64) ([]domain.Part, error) {
	if d.saveErr != nil {
		return nil, d.saveErr
	}
	b, err := io.ReadAll(io.NewSectionReader(r, 0, size))
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.data[key] = string(b)
	d.saves++
	d.mu.Unlock()
	if d.afterSave != nil {
		d.afterSave()
	}
	return []domain.Part{{Size: size, SHA256: "x", Metadata: []byte(`"` + key + `"`)}}, nil
}

func (d *fakeDriver) Open(_ context.Context, parts []domain.Part, offset, length int64) (io.ReadCloser, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	content := d.data[strings.Trim(string(parts[0].Metadata), `"`)]
	return io.NopCloser(io.NewSectionReader(strings.NewReader(content), offset, length)), nil
}

func (d *fakeDriver) Delete(_ context.Context, parts []domain.Part) error {
	if d.deleteErr != nil {
		return d.deleteErr
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, p := range parts {
		delete(d.data, strings.Trim(string(p.Metadata), `"`))
	}
	return nil
}

func setup(t *testing.T) (*Files, *fakeDriver, *repository.Repository) {
	t.Helper()
	dir := t.TempDir()
	repo, err := repository.Open(context.Background(), filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	d := &fakeDriver{data: map[string]string{}}
	files, err := NewFiles(repo, filepath.Join(dir, "tmp"), 100, slog.New(slog.DiscardHandler), d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		repo.Close()
		entries, err := os.ReadDir(files.tempDir)
		if err != nil || len(entries) != 0 {
			t.Errorf("file sementara tersisa: %v, %v", entries, err)
		}
	})
	return files, d, repo
}

func TestUploadLimits(t *testing.T) {
	files, d, _ := setup(t)
	tests := []struct {
		name, body string
		want       error
	}{
		{"tepat di batas", png + strings.Repeat("x", 100-len(png)), nil},
		{"lewat satu byte", png + strings.Repeat("x", 101-len(png)), domain.ErrFileTooLarge},
		{"kosong", "", domain.ErrEmptyFile},
		{"html", "<html></html>", domain.ErrUnsupportedType},
	}
	for _, tt := range tests {
		if _, _, err := files.Upload(context.Background(), "a.png", 0, strings.NewReader(tt.body)); !errors.Is(err, tt.want) {
			t.Errorf("%s: error = %v", tt.name, err)
		}
	}
	if d.saves != 1 {
		t.Errorf("storage dipanggil %d kali", d.saves)
	}
}

func TestUploadStorageFailureLeavesNothing(t *testing.T) {
	files, d, _ := setup(t)
	d.saveErr = errors.New("storage mati")
	if _, _, err := files.Upload(context.Background(), "a", 0, strings.NewReader(png)); !errors.Is(err, d.saveErr) {
		t.Fatalf("error = %v", err)
	}
	if _, total, _ := files.List(context.Background(), domain.FileQuery{Limit: 1}); total != 0 {
		t.Fatal("file gagal tetap tercatat")
	}
}

func TestUploadDatabaseFailureRemovesStoredContent(t *testing.T) {
	files, d, repo := setup(t)
	d.afterSave = func() { repo.Close() }
	if _, _, err := files.Upload(context.Background(), "a", 0, strings.NewReader(png)); err == nil {
		t.Fatal("seharusnya gagal")
	}
	if len(d.data) != 0 {
		t.Fatal("isi file yatim tertinggal di storage")
	}
}

func TestUploadIsRecordedWhenClientLeavesAfterSave(t *testing.T) {
	files, d, _ := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	d.afterSave = cancel
	if _, created, err := files.Upload(ctx, "a", 0, strings.NewReader(png)); err != nil || !created {
		t.Fatalf("created %v, error %v", created, err)
	}
}

func TestConcurrentIdenticalUploads(t *testing.T) {
	files, d, _ := setup(t)
	const n = 10
	ids := make([]string, n)
	created := make([]bool, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			f, c, err := files.Upload(context.Background(), "a", 0, strings.NewReader(png))
			if err != nil {
				t.Error(err)
			}
			ids[i], created[i] = f.PublicID, c
		})
	}
	wg.Wait()
	count := 0
	for i := range n {
		if ids[i] != ids[0] {
			t.Errorf("ID berbeda: %s dan %s", ids[i], ids[0])
		}
		if created[i] {
			count++
		}
	}
	if count != 1 || len(d.data) != 1 {
		t.Errorf("dibuat %d kali, tersimpan %d salinan", count, len(d.data))
	}
}

func TestDeleteCanBeRetriedAfterStorageFailure(t *testing.T) {
	files, d, _ := setup(t)
	ctx := context.Background()
	old, _, err := files.Upload(ctx, "a", 0, strings.NewReader(png))
	if err != nil {
		t.Fatal(err)
	}
	d.deleteErr = errors.New("storage mati")
	if _, err := files.Delete(ctx, old.PublicID); !errors.Is(err, d.deleteErr) {
		t.Fatalf("error = %v", err)
	}
	if _, err := files.Get(ctx, old.PublicID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("file masih terlihat: %v", err)
	}
	fresh, created, err := files.Upload(ctx, "a", 0, strings.NewReader(png))
	if err != nil || !created || fresh.PublicID == old.PublicID {
		t.Fatalf("upload ulang: created %v, error %v", created, err)
	}
	d.deleteErr = nil
	if _, err := files.Delete(ctx, old.PublicID); err != nil {
		t.Fatal(err)
	}
	if len(d.data) != 1 {
		t.Fatalf("tersimpan %d salinan", len(d.data))
	}
	if _, err := files.Get(ctx, fresh.PublicID); err != nil {
		t.Fatal(err)
	}
}

func TestCleanTemp(t *testing.T) {
	files, _, _ := setup(t)
	if err := os.WriteFile(filepath.Join(files.tempDir, "upload-123"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := files.CleanTemp(); err != nil {
		t.Fatal(err)
	}
	// setup memeriksa folder sementara sudah kosong.
}

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		"foto.png":                  "foto.png",
		"../../etc/passwd":          "passwd",
		`C:\foto\a.png`:             "a.png",
		"a\r\nb\u202egnp.png":       "abgnp.png",
		"\xff":                      "file",
		"":                          "file",
		strings.Repeat("é", 200):    strings.Repeat("é", 127),
		"  liburan di bandung.jpg ": "liburan di bandung.jpg",
	} {
		if got := cleanName(in); got != want {
			t.Errorf("cleanName(%q) = %q, harusnya %q", in, got, want)
		}
	}
}

func TestTokens(t *testing.T) {
	_, _, repo := setup(t)
	ctx := context.Background()
	tokens := NewTokens(repo)
	id, secret, err := tokens.Create(ctx, "laptop")
	if err != nil {
		t.Fatal(err)
	}
	if active, _ := repo.TokenActive(ctx, secret); active {
		t.Fatal("token tersimpan tanpa di-hash")
	}
	if err := tokens.Verify(ctx, secret); err != nil {
		t.Fatal(err)
	}
	if err := tokens.Verify(ctx, secret+"x"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("token salah: %v", err)
	}
	if err := tokens.Revoke(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := tokens.Verify(ctx, secret); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("token dicabut: %v", err)
	}
	if err := tokens.Revoke(ctx, id); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cabut dua kali: %v", err)
	}
	if _, _, err := tokens.Create(ctx, " "); err == nil {
		t.Fatal("nama kosong diterima")
	}
}

func TestPermanentDeleteFailureIsKeptForReview(t *testing.T) {
	files, d, _ := setup(t)
	ctx := context.Background()
	f, _, err := files.Upload(ctx, "a", 0, strings.NewReader(png))
	if err != nil {
		t.Fatal(err)
	}
	part := domain.Part{Size: int64(len(png)), SHA256: "x", Metadata: []byte(`"` + f.PublicID + `"`)}
	d.deleteErr = &storage.LeftoverError{Parts: []domain.Part{part}, Err: errors.New("ditolak")}

	n, err := files.Delete(ctx, f.PublicID)
	if err != nil || n != 1 {
		t.Fatalf("needsReview %d, error %v", n, err)
	}
	if _, err := files.Get(ctx, f.PublicID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("file masih ada: %v", err)
	}
	list, err := files.ListLeftovers(ctx)
	if err != nil || len(list) != 1 || !strings.Contains(list[0].Reason, "ditolak") || list[0].Driver != "fake" {
		t.Fatalf("catatan %+v, %v", list, err)
	}
	if n, err := files.RetryLeftovers(ctx); n != 0 || err == nil {
		t.Fatalf("retry gagal harus dilaporkan: %d, %v", n, err)
	}
	d.deleteErr = nil
	if n, err := files.RetryLeftovers(ctx); n != 1 || err != nil {
		t.Fatalf("retry: %d, %v", n, err)
	}
	if list, _ := files.ListLeftovers(ctx); len(list) != 0 || len(d.data) != 0 {
		t.Fatalf("masih tersisa: %+v", list)
	}
}

func TestFailedRollbackIsKeptForReview(t *testing.T) {
	files, d, _ := setup(t)
	ctx := context.Background()
	d.saveErr = &storage.LeftoverError{Parts: []domain.Part{{Size: 1, SHA256: "x", Metadata: []byte(`{}`)}}, Err: errors.New("putus")}
	if _, _, err := files.Upload(ctx, "a", 0, strings.NewReader(png)); err == nil {
		t.Fatal("seharusnya gagal")
	}
	list, _ := files.ListLeftovers(ctx)
	if len(list) != 1 {
		t.Fatalf("catatan %+v", list)
	}
	if err := files.ResolveLeftover(ctx, list[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := files.ResolveLeftover(ctx, list[0].ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("error = %v", err)
	}
}

func TestVerifyDetectsCorruption(t *testing.T) {
	files, d, _ := setup(t)
	ctx := context.Background()
	f, _, err := files.Upload(ctx, "a", 0, strings.NewReader(png))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := files.Verify(ctx, f.PublicID); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{png[:7] + "x", png[:7]} {
		d.data[f.PublicID] = bad
		if _, err := files.Verify(ctx, f.PublicID); err == nil {
			t.Errorf("isi %q lolos", bad)
		}
	}
}
