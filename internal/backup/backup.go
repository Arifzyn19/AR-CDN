// Package backup membuat dan memulihkan salinan terenkripsi dari database.
//
// Isi backup hanya metadata. Isi file tetap berada di storage.
package backup

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"filippo.io/age"

	"github.com/Arifzyn19/AR-CDN/internal/repository"
)

const (
	prefix     = "arcdn-"
	suffix     = ".db.gz.age"
	timeFormat = "20060102T150405Z"
	partial    = "partial-"
)

// GenerateKey membuat pasangan kunci baru. identity adalah kunci rahasianya.
func GenerateKey() (identity, recipient string, err error) {
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		return "", "", err
	}
	return key.String(), key.Recipient().String(), nil
}

func ValidRecipient(recipient string) bool {
	_, err := age.ParseHybridRecipient(recipient)
	return err == nil
}

// Create menyimpan backup baru di dir, lalu menyisakan keep versi terakhir.
// Aman dijalankan saat server aktif.
func Create(ctx context.Context, dbPath, dir, recipient string, keep int, now time.Time) (path string, err error) {
	to, err := age.ParseHybridRecipient(recipient)
	if err != nil {
		return "", errors.New("kunci publik backup kosong atau formatnya salah")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// Sisa backup yang terputus, misalnya karena listrik mati.
	leftovers, err := filepath.Glob(filepath.Join(dir, partial+"*"))
	if err != nil {
		return "", err
	}
	for _, l := range leftovers {
		if info, err := os.Stat(l); err == nil && now.Sub(info.ModTime()) > time.Hour {
			_ = os.RemoveAll(l)
		}
	}

	work, err := os.MkdirTemp(dir, partial)
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)
	snapshot := filepath.Join(work, "db")
	if err := repository.Snapshot(ctx, dbPath, snapshot); err != nil {
		return "", fmt.Errorf("menyalin database: %w", err)
	}
	sealed := filepath.Join(work, "sealed")
	if err := seal(snapshot, sealed, to); err != nil {
		return "", fmt.Errorf("mengenkripsi backup: %w", err)
	}
	path = filepath.Join(dir, prefix+now.UTC().Format(timeFormat)+suffix)
	if err := os.Rename(sealed, path); err != nil {
		return "", err
	}
	if err := syncDir(dir); err != nil {
		return "", err
	}
	return path, prune(dir, keep)
}

func seal(src, dst string, to age.Recipient) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()

	encrypted, err := age.Encrypt(out, to)
	if err != nil {
		return err
	}
	compressed := gzip.NewWriter(encrypted)
	if _, err := io.Copy(compressed, in); err != nil {
		return err
	}
	// Penutupan ini yang menulis bagian terakhir, jadi urutannya penting.
	if err := errors.Join(compressed.Close(), encrypted.Close()); err != nil {
		return err
	}
	return out.Sync()
}

// prune mengandalkan nama yang urut waktu.
func prune(dir string, keep int) error {
	list, err := filepath.Glob(filepath.Join(dir, prefix+"*"+suffix))
	if err != nil {
		return err
	}
	slices.Sort(list)
	for _, old := range list[:max(0, len(list)-keep)] {
		if err := os.Remove(old); err != nil {
			return fmt.Errorf("menghapus backup lama: %w", err)
		}
	}
	return nil
}

// Restore memulihkan database dari src ke dbPath. key berisi kunci rahasia.
// Database yang sudah ada tidak pernah ditimpa.
func Restore(ctx context.Context, src, dbPath string, key io.Reader) error {
	// Pesan dari age tidak diteruskan, karena bisa memuat potongan kunci.
	identities, err := age.ParseIdentities(key)
	if err != nil {
		return errors.New("kunci backup tidak bisa dibaca")
	}
	for _, f := range []string{dbPath, dbPath + "-wal"} {
		if _, err := os.Lstat(f); err == nil {
			return fmt.Errorf("%s sudah ada, pindahkan dulu", f)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	dir := filepath.Dir(dbPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	work, err := os.MkdirTemp(dir, "restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	restored := filepath.Join(work, "db")
	if err := unseal(in, restored, identities); err != nil {
		return err
	}
	if err := repository.PrepareRestored(ctx, restored); err != nil {
		return fmt.Errorf("memeriksa database: %w", err)
	}
	if err := os.Rename(restored, dbPath); err != nil {
		return err
	}
	return syncDir(dir)
}

func unseal(in io.Reader, dst string, identities []age.Identity) (err error) {
	broken := func(err error) error { return fmt.Errorf("file backup rusak atau tidak utuh: %w", err) }

	decrypted, err := age.Decrypt(in, identities...)
	var mismatch *age.NoIdentityMatchError
	if errors.As(err, &mismatch) {
		return errors.New("kunci ini bukan pasangan dari backup tersebut")
	}
	if err != nil {
		return broken(err)
	}
	plain, err := gzip.NewReader(decrypted)
	if err != nil {
		return broken(err)
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	if _, err := io.Copy(out, plain); err != nil {
		return broken(err)
	}
	return out.Sync()
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
