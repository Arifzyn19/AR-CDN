package repository

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
)

func open(t *testing.T, path string) *Repository {
	t.Helper()
	r, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

func file(id, name, hash string) domain.File {
	return domain.File{PublicID: id, Name: name, MIME: "image/png", Size: 3, SHA256: hash,
		Status: domain.StatusReady, CreatedAt: time.UnixMilli(1000).UTC()}
}

func TestOpenUsesWALAndMigratesOnce(t *testing.T) {
	// Nama folder berisi karakter khusus URL.
	path := filepath.Join(t.TempDir(), "a b?c#d%20.db")
	r := open(t, path)
	var mode string
	var fk, version int
	if err := r.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal_mode = %q, %v", mode, err)
	}
	if err := r.db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("foreign_keys = %d, %v", fk, err)
	}
	if err := r.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 4 {
		t.Fatalf("user_version = %d, %v", version, err)
	}
	ctx := context.Background()
	if err := r.CreateFile(ctx, file("a", "a.png", "h"), domain.Replica{Driver: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := open(t, path).FileByPublicID(ctx, "a"); err != nil {
		t.Fatalf("data hilang setelah dibuka ulang: %v", err)
	}
}

func TestReplicasKeepPartOrderAndCascade(t *testing.T) {
	r := open(t, filepath.Join(t.TempDir(), "db"))
	ctx := context.Background()
	replica := domain.Replica{Driver: "x", Parts: []domain.Part{
		{Index: 1, Size: 1, SHA256: "p1", Metadata: []byte(`{"n":1}`)},
		{Index: 0, Size: 2, SHA256: "p0", Metadata: []byte(`{"n":0}`)},
	}}
	if err := r.CreateFile(ctx, file("a", "a.png", "h"), replica); err != nil {
		t.Fatal(err)
	}
	f, err := r.FileByPublicID(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.Replicas(ctx, f.ID)
	if err != nil || len(got) != 1 || len(got[0].Parts) != 2 ||
		got[0].Parts[0].SHA256 != "p0" || string(got[0].Parts[1].Metadata) != `{"n":1}` {
		t.Fatalf("replika = %+v, %v", got, err)
	}
	if err := r.DeleteFile(ctx, f.ID, nil); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := r.db.QueryRow(`SELECT (SELECT COUNT(*) FROM replicas) + (SELECT COUNT(*) FROM parts)`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("sisa baris = %d, %v", n, err)
	}
}

func TestMigrationKeepsPhase1Data(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	r := open(t, path)
	ctx := context.Background()
	if err := r.CreateFile(ctx, file("a", "a.png", "h"), domain.Replica{Driver: "local"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.db.Exec(`DROP TABLE storage_leftovers; DROP TABLE sessions; DROP TABLE copy_jobs; PRAGMA user_version = 1`); err != nil {
		t.Fatal(err)
	}
	r = open(t, path)
	if _, err := r.FileByPublicID(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ListLeftovers(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestDuplicateHashOnlyBlocksReadyFiles(t *testing.T) {
	r := open(t, filepath.Join(t.TempDir(), "db"))
	ctx := context.Background()
	if err := r.CreateFile(ctx, file("a", "a.png", "h"), domain.Replica{Driver: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := r.CreateFile(ctx, file("b", "b.png", "h"), domain.Replica{Driver: "x"}); !errors.Is(err, domain.ErrDuplicateHash) {
		t.Fatalf("error = %v", err)
	}
	f, _ := r.FileByPublicID(ctx, "a")
	if err := r.MarkDeleting(ctx, f.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.CreateFile(ctx, file("b", "b.png", "h"), domain.Replica{Driver: "x"}); err != nil {
		t.Fatal(err)
	}
}

func TestListSearchEscapesWildcards(t *testing.T) {
	r := open(t, filepath.Join(t.TempDir(), "db"))
	ctx := context.Background()
	for _, n := range []string{"Foto_1.png", "fotoX1.png", "100%.png"} {
		if err := r.CreateFile(ctx, file(n, n, n), domain.Replica{Driver: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	for search, want := range map[string]int{"": 3, "foto": 2, "foto_": 1, "%": 1, `\`: 0} {
		files, total, err := r.ListFiles(ctx, domain.FileQuery{Search: search, Limit: 10})
		if err != nil || total != want || len(files) != want {
			t.Errorf("cari %q: %d file, total %d, %v; harusnya %d", search, len(files), total, err, want)
		}
	}
}
