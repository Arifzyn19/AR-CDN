package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
)

// EnqueueCopy meminta file disalin ke driver sekarang, termasuk kalau salinannya
// sudah ada.
func (r *Repository) EnqueueCopy(ctx context.Context, fileID int64, driver string, now time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO copy_jobs (file_id, driver, next_at) VALUES (?, ?, ?)
		ON CONFLICT DO UPDATE SET attempts = 0, last_error = '', next_at = excluded.next_at`,
		fileID, driver, now.UnixMilli())
	return err
}

// EnqueueMissing mengantrekan file aktif tertua yang belum punya salinan di
// driver, paling banyak limit file.
func (r *Repository) EnqueueMissing(ctx context.Context, driver string, limit int, now time.Time) (int64, error) {
	res, err := r.db.ExecContext(ctx, `
		INSERT INTO copy_jobs (file_id, driver, next_at)
		SELECT f.id, ?1, ?2 FROM files f
		WHERE f.status = 'ready'
		  AND NOT EXISTS (SELECT 1 FROM replicas WHERE file_id = f.id AND driver = ?1)
		  AND NOT EXISTS (SELECT 1 FROM copy_jobs WHERE file_id = f.id AND driver = ?1)
		ORDER BY f.id LIMIT ?3`, driver, now.UnixMilli(), limit)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// EnqueueAll mengantrekan semua file aktif, termasuk yang sudah punya salinan.
func (r *Repository) EnqueueAll(ctx context.Context, driver string, now time.Time) (int64, error) {
	res, err := r.db.ExecContext(ctx, `
		INSERT INTO copy_jobs (file_id, driver, next_at)
		SELECT id, ?, ? FROM files WHERE status = 'ready'
		ON CONFLICT DO UPDATE SET attempts = 0, last_error = '', next_at = excluded.next_at`, driver, now.UnixMilli())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// NextCopy mengembalikan file yang sudah waktunya disalin, atau
// domain.ErrNotFound kalau tidak ada.
func (r *Repository) NextCopy(ctx context.Context, driver string, now time.Time) (domain.File, error) {
	return scanFile(r.db.QueryRowContext(ctx, selectFile+`
		JOIN copy_jobs j ON j.file_id = f.id
		WHERE j.driver = ? AND j.next_at <= ? AND f.status = 'ready'
		ORDER BY j.next_at, f.id LIMIT 1`, driver, now.UnixMilli()))
}

func (r *Repository) FailCopy(ctx context.Context, fileID int64, driver, reason string, next time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE copy_jobs SET attempts = attempts + 1, last_error = ?, next_at = ?
		WHERE file_id = ? AND driver = ?`, reason, next.UnixMilli(), fileID, driver)
	return err
}

// FinishCopy mencatat salinan baru dan menyelesaikan antreannya. Part dari
// salinan sebelumnya di driver yang sama dikembalikan supaya bisa dihapus.
// Hasilnya domain.ErrNotFound kalau file terhapus selama disalin.
func (r *Repository) FinishCopy(ctx context.Context, fileID int64, replica domain.Replica, now time.Time) (old []domain.Part, err error) {
	replicas, err := r.Replicas(ctx, fileID)
	if err != nil {
		return nil, err
	}
	for _, existing := range replicas {
		if existing.Driver == replica.Driver {
			old = existing.Parts
		}
	}
	err = r.inTx(ctx, func(tx *sql.Tx) error {
		var ready bool
		if err := tx.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM files WHERE id = ? AND status = 'ready')`, fileID).Scan(&ready); err != nil {
			return err
		}
		if !ready {
			return domain.ErrNotFound
		}
		for _, table := range []string{"replicas", "copy_jobs"} {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE file_id = ? AND driver = ?`, fileID, replica.Driver); err != nil {
				return err
			}
		}
		return addReplica(ctx, tx, fileID, replica, now)
	})
	if err != nil {
		return nil, err
	}
	return old, nil
}

// CopyStats menghitung salinan dan antrean di driver.
func (r *Repository) CopyStats(ctx context.Context, driver string) (s domain.CopyStats, err error) {
	err = r.db.QueryRowContext(ctx, `
		SELECT COUNT(r.id),
		       COUNT(CASE WHEN j.attempts = 0 THEN 1 END),
		       COUNT(CASE WHEN j.attempts > 0 THEN 1 END),
		       COUNT(CASE WHEN r.id IS NULL AND j.file_id IS NULL THEN 1 END)
		FROM files f
		LEFT JOIN replicas r ON r.file_id = f.id AND r.driver = ?1
		LEFT JOIN copy_jobs j ON j.file_id = f.id AND j.driver = ?1
		WHERE f.status = 'ready'`, driver).Scan(&s.Copied, &s.Waiting, &s.Failing, &s.Missing)
	if err != nil {
		return s, err
	}
	err = r.db.QueryRowContext(ctx, `
		SELECT last_error FROM copy_jobs WHERE driver = ? AND attempts > 0
		ORDER BY next_at DESC LIMIT 1`, driver).Scan(&s.LastError)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return s, err
}
