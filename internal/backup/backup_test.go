package backup

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/repository"
)

type env struct {
	db, dir, identity, recipient string
	repo                         *repository.Repository
}

func setup(t *testing.T) env {
	t.Helper()
	root := t.TempDir()
	e := env{db: filepath.Join(root, "arcdn.db"), dir: filepath.Join(root, "backups")}
	var err error
	if e.identity, e.recipient, err = GenerateKey(); err != nil {
		t.Fatal(err)
	}
	if e.repo, err = repository.Open(t.Context(), e.db); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.repo.Close() })
	return e
}

func (e env) folder(t *testing.T, name string) {
	t.Helper()
	if _, err := e.repo.CreateFolder(t.Context(), name, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func (e env) create(t *testing.T, keep int, now time.Time) string {
	t.Helper()
	path, err := Create(t.Context(), e.db, e.dir, e.recipient, keep, now)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRestoreReturnsDataFromLiveDatabase(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	e.folder(t, "RAHASIA-LIBURAN") // masih di WAL, karena koneksi belum ditutup
	now := time.Now()
	if err := e.repo.CreateSession(ctx, "hash", "cred", now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	path := e.create(t, 3, now)
	e.folder(t, "setelah backup")

	raw, err := os.ReadFile(path)
	if err != nil || bytes.Contains(raw, []byte("RAHASIA")) || bytes.Contains(raw, []byte("SQLite")) {
		t.Fatalf("backup tidak terenkripsi, %v", err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("izin %v", info.Mode())
	}
	if entries, _ := os.ReadDir(e.dir); len(entries) != 1 {
		t.Errorf("file sementara tertinggal: %v", entries)
	}

	target := filepath.Join(t.TempDir(), "baru", "arcdn.db")
	key := "# komentar\n" + e.identity + "\n"
	if err := Restore(ctx, path, target, strings.NewReader(key)); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(filepath.Dir(target)); len(entries) != 1 {
		t.Errorf("isi folder data setelah restore: %v", entries)
	}
	repo, err := repository.Open(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	folders, err := repo.ListFolders(ctx)
	if err != nil || len(folders) != 1 || folders[0].Name != "RAHASIA-LIBURAN" {
		t.Errorf("folder: %v, %v", folders, err)
	}
	if ok, _ := repo.SessionActive(ctx, "hash", "cred", now); ok {
		t.Error("sesi lama hidup lagi")
	}
	if err := Restore(ctx, path, target, strings.NewReader(key)); err == nil || !strings.Contains(err.Error(), "sudah ada") {
		t.Errorf("database yang ada ditimpa: %v", err)
	}
}

func TestRestoreRejectsWrongKeyAndDamage(t *testing.T) {
	e := setup(t)
	e.folder(t, "x")
	path := e.create(t, 3, time.Now())
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	flipped := bytes.Clone(raw)
	flipped[len(flipped)-20] ^= 1
	for name, c := range map[string]struct {
		data []byte
		key  string
	}{
		"kunci lain":    {raw, other},
		"bukan kunci":   {raw, "AGE-SECRET-KEY-PQ-1RUSAK"},
		"kunci kosong":  {raw, ""},
		"terpotong":     {raw[:len(raw)-1], e.identity},
		"berubah":       {flipped, e.identity},
		"file kosong":   {nil, e.identity},
		"kunci publik":  {raw, e.recipient},
		"bukan backup":  {[]byte("halo"), e.identity},
		"ada tambahan ": {append(bytes.Clone(raw), 'x'), e.identity},
	} {
		dir := t.TempDir()
		src, target := filepath.Join(dir, "src"), filepath.Join(dir, "data", "arcdn.db")
		if err := os.WriteFile(src, c.data, 0o600); err != nil {
			t.Fatal(err)
		}
		err := Restore(t.Context(), src, target, strings.NewReader(c.key))
		if err == nil {
			t.Errorf("%s: diterima", name)
		} else if c.key != "" && strings.Contains(err.Error(), c.key) {
			t.Errorf("%s: kunci bocor di pesan error", name)
		}
		if left, _ := os.ReadDir(filepath.Dir(target)); len(left) != 0 {
			t.Errorf("%s: tersisa %v", name, left)
		}
	}
}

func TestCreateKeepsNewestVersions(t *testing.T) {
	e := setup(t)
	if err := os.MkdirAll(e.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(e.dir, "catatan.txt")
	stale := filepath.Join(e.dir, "partial-lama")
	if err := os.WriteFile(other, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	start := time.Now().Add(2 * time.Hour)
	var paths []string
	for i := range 4 {
		paths = append(paths, e.create(t, 2, start.AddDate(0, 0, i)))
	}
	for i, p := range paths {
		if _, err := os.Stat(p); (err == nil) != (i >= 2) {
			t.Errorf("backup %d: %v", i, err)
		}
	}
	if _, err := os.Stat(other); err != nil {
		t.Error("file lain ikut terhapus")
	}
	if _, err := os.Stat(stale); err == nil {
		t.Error("sisa backup terputus tidak dibersihkan")
	}
}

func TestCreateFailsWithoutDatabaseOrKey(t *testing.T) {
	e := setup(t)
	missing := filepath.Join(t.TempDir(), "tidak-ada.db")
	if _, err := Create(context.Background(), missing, e.dir, e.recipient, 1, time.Now()); err == nil {
		t.Error("database yang tidak ada berhasil dibackup")
	}
	if _, err := os.Stat(missing); err == nil {
		t.Error("database kosong terbuat")
	}
	if _, err := Create(context.Background(), e.db, e.dir, "", 1, time.Now()); err == nil {
		t.Error("backup tanpa enkripsi dibuat")
	}
}
