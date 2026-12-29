package local

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
)

func newDriver(t *testing.T) (*Driver, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "storage")
	d, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d, dir
}

func countFiles(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	err := filepath.WalkDir(dir, func(_ string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			n++
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRoundTrip(t *testing.T) {
	d, dir := newDriver(t)
	ctx := context.Background()
	parts, err := d.Save(ctx, "abcdef", strings.NewReader("halo"), 4)
	if err != nil {
		t.Fatal(err)
	}
	rc, err := d.Open(ctx, parts, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(rc)
	rc.Close()
	if err != nil || string(got) != "al" {
		t.Fatalf("isi %q, error %v", got, err)
	}
	if err := d.Check(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 { // penghapusan kedua tidak boleh error
		if err := d.Delete(ctx, parts); err != nil {
			t.Fatal(err)
		}
	}
	if n := countFiles(t, dir); n != 0 {
		t.Fatalf("masih ada %d file", n)
	}
}

func TestSaveCleansUpOnFailure(t *testing.T) {
	d, dir := newDriver(t)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := d.Save(cancelled, "abcdef", strings.NewReader("halo"), 4); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
	if _, err := d.Save(context.Background(), "abcdef", strings.NewReader("halo"), 5); err == nil {
		t.Fatal("ukuran yang berbeda seharusnya ditolak")
	}
	if n := countFiles(t, dir); n != 0 {
		t.Fatalf("masih ada %d file", n)
	}
}

func TestMetadataCannotEscapeRoot(t *testing.T) {
	d, dir := newDriver(t)
	outside := filepath.Join(filepath.Dir(dir), "rahasia")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	parts := []domain.Part{{Size: 1, Metadata: []byte(`{"path":"../rahasia"}`)}}
	if _, err := d.Open(context.Background(), parts, 0, 1); err == nil {
		t.Error("Open keluar dari folder storage")
	}
	if err := d.Delete(context.Background(), parts); err == nil {
		t.Error("Delete keluar dari folder storage")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Error("file di luar storage ikut terhapus")
	}
}
