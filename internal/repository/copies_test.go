package repository

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
)

func TestCopyQueue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	r := open(t, path)
	ctx := t.Context()
	now := time.UnixMilli(5000)
	part := func(sha string) []domain.Part { return []domain.Part{{Size: 3, SHA256: sha, Metadata: []byte(`{}`)}} }

	if err := r.CreateFile(ctx, file("a", "a", "ha"), domain.Replica{Driver: "satu", Parts: part("p")}, "dua"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"b", "c"} {
		if err := r.CreateFile(ctx, file(id, id, "h"+id), domain.Replica{Driver: "satu", Parts: part("p")}); err != nil {
			t.Fatal(err)
		}
	}
	stats := func(want domain.CopyStats) {
		t.Helper()
		if got, err := r.CopyStats(ctx, "dua"); err != nil || got != want {
			t.Errorf("%+v, %v, harusnya %+v", got, err, want)
		}
	}
	stats(domain.CopyStats{Waiting: 1, Missing: 2})
	if n, err := r.EnqueueMissing(ctx, "dua", 1, now); err != nil || n != 1 {
		t.Fatalf("antre %d, %v", n, err)
	}
	stats(domain.CopyStats{Waiting: 2, Missing: 1})

	// Antrean bertahan setelah database dibuka ulang.
	r = open(t, path)
	a, err := r.NextCopy(ctx, "dua", now)
	if err != nil || a.PublicID != "a" || !a.CopyQueued || len(a.Drivers) != 1 {
		t.Fatalf("%+v, %v", a, err)
	}
	if err := r.FailCopy(ctx, a.ID, "dua", "mati", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	stats(domain.CopyStats{Waiting: 1, Failing: 1, Missing: 1, LastError: "mati"})
	b, err := r.NextCopy(ctx, "dua", now)
	if err != nil || b.PublicID != "b" {
		t.Fatalf("%+v, %v", b, err)
	}
	if old, err := r.FinishCopy(ctx, b.ID, domain.Replica{Driver: "dua", Parts: part("lama")}, now); err != nil || old != nil {
		t.Fatalf("%v, %v", old, err)
	}
	if _, err := r.NextCopy(ctx, "dua", now); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("file gagal dicoba sebelum waktunya: %v", err)
	}
	if a, err := r.NextCopy(ctx, "dua", now.Add(time.Minute)); err != nil || a.PublicID != "a" || a.CopyAttempts != 1 {
		t.Errorf("%+v, %v", a, err)
	}

	// Menyalin ulang mengembalikan part lama untuk dihapus.
	if err := r.EnqueueCopy(ctx, b.ID, "dua", now); err != nil {
		t.Fatal(err)
	}
	old, err := r.FinishCopy(ctx, b.ID, domain.Replica{Driver: "dua", Parts: part("baru")}, now)
	if err != nil || len(old) != 1 || old[0].SHA256 != "lama" {
		t.Errorf("part lama %+v, %v", old, err)
	}
	if b, _ = r.FileByPublicID(ctx, "b"); len(b.Drivers) != 2 || b.CopyQueued {
		t.Errorf("%+v", b)
	}

	if err := r.MarkDeleting(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.FinishCopy(ctx, a.ID, domain.Replica{Driver: "dua", Parts: part("x")}, now); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("file terhapus tetap dicatat: %v", err)
	}
	if n, err := r.EnqueueAll(ctx, "dua", now); err != nil || n != 2 {
		t.Errorf("antre semua %d, %v", n, err)
	}
}
