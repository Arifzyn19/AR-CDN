// Package cache menyimpan salinan file di disk dengan batas ukuran total.
package cache

import (
	"cmp"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
)

const (
	tempPrefix = ".tmp-"
	// Batas satu pengambilan dari storage. Tidak terikat ke request mana pun,
	// karena hasilnya dipakai bersama.
	fetchTimeout = 5 * time.Minute
	// Waktu akses dicatat ke mtime paling sering sekali per jeda ini.
	touchInterval = time.Minute
	maxAttempts   = 3
)

// Kunci menjadi nama file, jadi bentuknya dibatasi ketat.
var validKey = regexp.MustCompile(`^[a-z0-9]{1,64}$`)

// Sources menghasilkan isi file dari setiap tempat penyimpanannya, sesuai urutan
// yang sebaiknya dicoba. Sumber berikutnya hanya diminta kalau yang sebelumnya
// gagal atau isinya rusak.
type Sources func(ctx context.Context) iter.Seq2[io.ReadCloser, error]

type Cache struct {
	dir     string
	maxSize int64
	log     *slog.Logger

	mu      sync.Mutex
	size    int64
	recent  *list.List // berisi *entry, yang terbaru diakses di depan
	entries map[string]*list.Element
	fetches map[string]*fetch
}

type entry struct {
	key     string
	size    int64
	touched time.Time
}

// fetch adalah satu pengambilan yang ditunggu bersama.
type fetch struct {
	done    chan struct{}
	err     error // boleh dibaca setelah done ditutup
	removed bool  // dijaga Cache.mu
}

// Open menyiapkan cache di dir. Isi lama dipakai lagi, dan sisa penulisan yang
// terputus dihapus. Hanya boleh ada satu Cache untuk satu folder.
func Open(dir string, maxSize int64, log *slog.Logger) (*Cache, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("membuat folder cache: %w", err)
	}
	items, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("membaca folder cache: %w", err)
	}
	c := &Cache{dir: dir, maxSize: maxSize, log: log, recent: list.New(),
		entries: map[string]*list.Element{}, fetches: map[string]*fetch{}}

	var found []*entry
	for _, item := range items {
		if strings.HasPrefix(item.Name(), tempPrefix) {
			if err := os.Remove(filepath.Join(dir, item.Name())); err != nil {
				return nil, fmt.Errorf("menghapus sisa cache: %w", err)
			}
			continue
		}
		info, err := item.Info()
		if err != nil {
			return nil, fmt.Errorf("membaca isi cache: %w", err)
		}
		if info.Mode().IsRegular() && validKey.MatchString(item.Name()) {
			found = append(found, &entry{key: item.Name(), size: info.Size(), touched: info.ModTime()})
		}
	}
	slices.SortFunc(found, func(a, b *entry) int {
		return cmp.Or(b.touched.Compare(a.touched), cmp.Compare(a.key, b.key))
	})
	for _, e := range found {
		c.entries[e.key] = c.recent.PushBack(e)
		c.size += e.size
	}
	c.evict()
	return c, nil
}

// Get mengembalikan isi file dari cache. Kalau belum ada, isinya diambil dari
// sources dan hash-nya dicocokkan lebih dulu. Permintaan bersamaan untuk kunci
// yang sama hanya mengambil sekali.
func (c *Cache) Get(ctx context.Context, key string, size int64, sha256 string, sources Sources) (*os.File, error) {
	if !validKey.MatchString(key) {
		return nil, fmt.Errorf("kunci cache tidak valid: %q", key)
	}
	// Perulangan hanya terjadi kalau file langsung terbuang sebelum sempat dibuka.
	for range maxAttempts {
		f, pending := c.lookup(key, size, sha256, sources)
		if f != nil {
			return f, nil
		}
		select {
		case <-pending.done:
			if pending.err != nil {
				return nil, pending.err
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, errors.New("file terus terbuang dari cache, batas ukuran cache terlalu kecil")
}

// lookup membuka file dari cache, atau mengembalikan pengambilan yang sedang
// berjalan. Keduanya diputuskan dalam satu kunci supaya tidak ada pengambilan
// ganda.
func (c *Cache) lookup(key string, size int64, sha256 string, sources Sources) (*os.File, *fetch) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.entries[key]; ok {
		if f := c.openEntry(el.Value.(*entry), size); f != nil {
			c.recent.MoveToFront(el)
			return f, nil
		}
		c.drop(el)
	}
	if pending, ok := c.fetches[key]; ok {
		return nil, pending
	}
	pending := &fetch{done: make(chan struct{})}
	c.fetches[key] = pending
	go c.run(pending, key, size, sha256, sources)
	return nil, pending
}

func (c *Cache) openEntry(e *entry, size int64) *os.File {
	f, err := os.Open(c.path(e.key))
	if err != nil {
		return nil
	}
	if info, err := f.Stat(); err != nil || info.Size() != size {
		f.Close()
		return nil
	}
	if now := time.Now(); now.Sub(e.touched) >= touchInterval {
		// Urutan akses dibaca lagi dari mtime setelah restart. Kegagalan di sini
		// hanya membuat urutannya kurang tepat.
		_ = os.Chtimes(c.path(e.key), now, now)
		e.touched = now
	}
	return f
}

func (c *Cache) run(pending *fetch, key string, size int64, sha256 string, sources Sources) {
	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()
	temp, err := c.download(ctx, size, sha256, sources)

	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil && pending.removed {
		err = domain.ErrNotFound
	}
	if err == nil {
		err = os.Rename(temp, c.path(key))
	}
	if err == nil {
		c.entries[key] = c.recent.PushFront(&entry{key: key, size: size, touched: time.Now()})
		c.size += size
		c.evict()
	} else if temp != "" {
		c.remove(temp)
	}
	delete(c.fetches, key)
	pending.err = err
	close(pending.done)
}

// download mencoba setiap sumber sampai ada yang isinya benar.
func (c *Cache) download(ctx context.Context, size int64, wantHash string, sources Sources) (string, error) {
	var errs []error
	for src, err := range sources(ctx) {
		if err == nil {
			var temp string
			if temp, err = c.store(src, size, wantHash); err == nil {
				if len(errs) > 0 {
					c.log.Warn("isi file diambil dari salinan lain", "error", errors.Join(errs...))
				}
				return temp, nil
			}
		}
		errs = append(errs, err)
	}
	if len(errs) == 0 {
		return "", errors.New("file tidak punya sumber")
	}
	return "", errors.Join(errs...)
}

// store menulis src ke file sementara dan memeriksanya. Kalau gagal, tidak ada
// file yang tertinggal.
func (c *Cache) store(src io.ReadCloser, size int64, wantHash string) (_ string, err error) {
	defer src.Close()

	tmp, err := os.CreateTemp(c.dir, tempPrefix+"*")
	if err != nil {
		return "", fmt.Errorf("membuat file cache: %w", err)
	}
	defer func() {
		if err != nil {
			tmp.Close()
			c.remove(tmp.Name())
		}
	}()

	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, hash), src)
	if err != nil {
		return "", fmt.Errorf("mengisi cache: %w", err)
	}
	if got := hex.EncodeToString(hash.Sum(nil)); n != size || got != wantHash {
		return "", fmt.Errorf("isi dari storage tidak cocok: %d byte dengan hash %s, seharusnya %d byte dengan hash %s",
			n, got, size, wantHash)
	}
	// Tanpa sync, mati listrik bisa meninggalkan file berukuran benar tapi kosong.
	if err := tmp.Sync(); err != nil {
		return "", fmt.Errorf("menyinkronkan cache: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("menutup file cache: %w", err)
	}
	return tmp.Name(), nil
}

// Usage mengembalikan pemakaian dan batas dalam byte, serta jumlah file.
func (c *Cache) Usage() (used, limit int64, files int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.size, c.maxSize, c.recent.Len()
}

// Remove membuang satu file dari cache, termasuk yang sedang diambil.
func (c *Cache) Remove(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.entries[key]; ok {
		c.drop(el)
	}
	if pending, ok := c.fetches[key]; ok {
		pending.removed = true
	}
}

// evict membuang file yang paling lama tidak diakses sampai muat. File terbaru
// selalu dipertahankan karena sebentar lagi dibuka. File yang sedang dibaca
// pengunjung aman dihapus, karena isinya tetap ada sampai ditutup.
func (c *Cache) evict() {
	for c.size > c.maxSize && c.recent.Len() > 1 {
		c.drop(c.recent.Back())
	}
}

func (c *Cache) drop(el *list.Element) {
	e := c.recent.Remove(el).(*entry)
	delete(c.entries, e.key)
	c.size -= e.size
	c.remove(c.path(e.key))
}

func (c *Cache) remove(path string) {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		c.log.Error("file cache gagal dihapus", "error", err)
	}
}

func (c *Cache) path(key string) string { return filepath.Join(c.dir, key) }
