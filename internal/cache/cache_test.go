package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"iter"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
)

func open(t *testing.T, dir string, max int64) *Cache {
	t.Helper()
	c, err := Open(dir, max, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func hashOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

type openFunc func(context.Context) (io.ReadCloser, error)

func from(opens ...openFunc) Sources {
	return func(ctx context.Context) iter.Seq2[io.ReadCloser, error] {
		return func(yield func(io.ReadCloser, error) bool) {
			for _, open := range opens {
				if !yield(open(ctx)) {
					return
				}
			}
		}
	}
}

func source(calls *atomic.Int32, content string) openFunc {
	return func(context.Context) (io.ReadCloser, error) {
		calls.Add(1)
		return io.NopCloser(strings.NewReader(content)), nil
	}
}

// get mengambil content dengan kunci key, dan melaporkan apakah storage dipanggil.
func get(t *testing.T, c *Cache, key, content string) (fetched bool) {
	t.Helper()
	var calls atomic.Int32
	f, err := c.Get(context.Background(), key, int64(len(content)), hashOf(content), from(source(&calls, content)))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if b, err := io.ReadAll(f); err != nil || string(b) != content {
		t.Fatalf("isi %q, %v", b, err)
	}
	return calls.Load() > 0
}

func names(t *testing.T, dir string) string {
	t.Helper()
	items, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, i := range items {
		out = append(out, i.Name())
	}
	return strings.Join(out, " ")
}

func TestLeastRecentlyUsedIsEvicted(t *testing.T) {
	dir := t.TempDir()
	c := open(t, dir, 30)
	for _, k := range []string{"a", "b", "c"} {
		get(t, c, k, strings.Repeat(k, 10))
	}
	if get(t, c, "a", strings.Repeat("a", 10)) {
		t.Error("akses kedua memanggil storage")
	}
	get(t, c, "d", strings.Repeat("d", 10)) // b paling lama tidak diakses
	if got := names(t, dir); got != "a c d" {
		t.Errorf("isi cache: %s", got)
	}
	get(t, c, "e", strings.Repeat("e", 40)) // lebih besar dari batas, tetap tersaji
	if got := names(t, dir); got != "e" {
		t.Errorf("isi cache: %s", got)
	}
}

func TestReopenKeepsOrderAndRemovesPartialFiles(t *testing.T) {
	dir := t.TempDir()
	c := open(t, dir, 100)
	now := time.Now()
	for i, k := range []string{"a", "b", "c"} {
		get(t, c, k, strings.Repeat(k, 10))
		at := now.Add(-time.Duration(i) * time.Hour) // c paling lama
		if err := os.Chtimes(filepath.Join(dir, k), at, at); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, tempPrefix+"1"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	c = open(t, dir, 20)
	if got := names(t, dir); got != "a b" {
		t.Errorf("isi cache: %s", got)
	}
	if get(t, c, "a", strings.Repeat("a", 10)) {
		t.Error("cache tidak dipakai lagi setelah restart")
	}
}

func TestBadContentIsNeverServedOrKept(t *testing.T) {
	dir := t.TempDir()
	c := open(t, dir, 100)
	broken := errors.New("putus")
	for name, src := range map[string]io.Reader{
		"hash beda":  strings.NewReader("hxlo"),
		"terpotong":  strings.NewReader("ha"),
		"kelebihan":  strings.NewReader("halohalo"),
		"error baca": io.MultiReader(strings.NewReader("ha"), errReader{broken}),
	} {
		_, err := c.Get(context.Background(), "a", 4, hashOf("halo"), from(func(context.Context) (io.ReadCloser, error) {
			return io.NopCloser(src), nil
		}))
		if err == nil {
			t.Errorf("%s: isi rusak tersaji", name)
		}
		if got := names(t, dir); got != "" {
			t.Errorf("%s: tersisa %s", name, got)
		}
	}
	if !get(t, c, "a", "halo") {
		t.Error("kegagalan tersimpan")
	}
	// File cache yang terpotong di disk diambil ulang.
	if err := os.Truncate(filepath.Join(dir, "a"), 2); err != nil {
		t.Fatal(err)
	}
	if !get(t, c, "a", "halo") {
		t.Error("cache terpotong tetap dipakai")
	}
	if c.size != 4 {
		t.Errorf("ukuran tercatat %d", c.size)
	}
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

func TestConcurrentRequestsFetchOnce(t *testing.T) {
	c := open(t, t.TempDir(), 100)
	var calls atomic.Int32
	release := make(chan struct{})
	slow := func(ctx context.Context) (io.ReadCloser, error) {
		<-release
		return source(&calls, "halo")(ctx)
	}
	// Peminta pertama pergi. Pengambilan harus tetap selesai untuk yang lain.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Get(ctx, "a", 4, hashOf("halo"), from(slow)); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			f, err := c.Get(context.Background(), "a", 4, hashOf("halo"), from(slow))
			if err != nil {
				t.Error(err)
				return
			}
			f.Close()
		})
	}
	close(release)
	wg.Wait()
	if n := calls.Load(); n != 1 {
		t.Errorf("storage dipanggil %d kali", n)
	}
}

func TestRemove(t *testing.T) {
	dir := t.TempDir()
	c := open(t, dir, 100)
	get(t, c, "a", "halo")
	c.Remove("a")
	c.Remove("tidakada")
	_, err := c.Get(context.Background(), "a", 4, hashOf("halo"), from(func(context.Context) (io.ReadCloser, error) {
		c.Remove("a") // dihapus selagi diambil
		return io.NopCloser(strings.NewReader("halo")), nil
	}))
	if !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("error = %v", err)
	}
	if got := names(t, dir); got != "" || c.size != 0 {
		t.Errorf("tersisa %q, ukuran %d", got, c.size)
	}
}

func TestInvalidKeys(t *testing.T) {
	c := open(t, t.TempDir(), 100)
	for _, key := range []string{"", ".", "..", "../a", "a/b", ".tmp-1", "A", "a\n"} {
		if _, err := c.Get(context.Background(), key, 4, "", nil); err == nil {
			t.Errorf("kunci %q diterima", key)
		}
	}
}

func TestNextSourceIsUsedWhenOneFails(t *testing.T) {
	dir := t.TempDir()
	c := open(t, dir, 100)
	var unused atomic.Int32
	mati := func(context.Context) (io.ReadCloser, error) { return nil, errors.New("mati") }
	putus := func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(io.MultiReader(strings.NewReader("ha"), errReader{errors.New("putus")})), nil
	}
	var calls atomic.Int32
	f, err := c.Get(context.Background(), "a", 4, hashOf("halo"),
		from(mati, putus, source(&calls, "rusak"), source(&calls, "halo"), source(&unused, "halo")))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if b, _ := io.ReadAll(f); string(b) != "halo" || unused.Load() != 0 || names(t, dir) != "a" {
		t.Errorf("isi %q, sumber terakhir dipanggil %d kali, folder %q", b, unused.Load(), names(t, dir))
	}
	_, err = c.Get(context.Background(), "b", 4, hashOf("halo"), from(mati, putus))
	if err == nil || !strings.Contains(err.Error(), "mati") || !strings.Contains(err.Error(), "putus") {
		t.Errorf("error = %v", err)
	}
}
