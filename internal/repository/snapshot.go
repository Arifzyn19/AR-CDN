package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
)

// Snapshot menulis salinan database yang konsisten ke dst, walaupun database
// sedang dipakai. Migrasi tidak dijalankan. dst harus belum ada.
func Snapshot(ctx context.Context, src, dst string) error {
	// mode=rw membuat database yang tidak ada menjadi error, bukan dibuat baru.
	db, err := openDB(src, url.Values{"mode": {"rw"}})
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, dst); err != nil {
		return err
	}
	copied, err := openDB(dst, url.Values{"mode": {"ro"}})
	if err != nil {
		return err
	}
	defer copied.Close()
	return checkIntegrity(ctx, copied)
}

// PrepareRestored memeriksa database hasil restore dan memigrasikannya. Semua
// sesi dihapus, supaya sesi yang sudah keluar setelah backup tidak hidup lagi.
func PrepareRestored(ctx context.Context, path string) (err error) {
	r, err := Open(ctx, path)
	if err != nil {
		return err
	}
	// Penutupan memindahkan isi WAL ke file utama, jadi kegagalannya penting.
	defer func() { err = errors.Join(err, r.Close()) }()
	if err := checkIntegrity(ctx, r.db); err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `DELETE FROM sessions`)
	return err
}

func checkIntegrity(ctx context.Context, db *sql.DB) error {
	var result string
	if err := db.QueryRowContext(ctx, `PRAGMA integrity_check(1)`).Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("database rusak: %s", result)
	}
	return nil
}
