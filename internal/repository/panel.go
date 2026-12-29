package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
)

// CreateSession menyimpan sesi baru sekaligus membuang yang sudah kedaluwarsa.
func (r *Repository) CreateSession(ctx context.Context, hash, credential string, now, expires time.Time) error {
	return r.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, now.UnixMilli()); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO sessions (hash, credential, expires_at) VALUES (?, ?, ?)`, hash, credential, expires.UnixMilli())
		return err
	})
}

func (r *Repository) SessionActive(ctx context.Context, hash, credential string, now time.Time) (bool, error) {
	var ok bool
	err := r.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM sessions WHERE hash = ? AND credential = ? AND expires_at > ?)`,
		hash, credential, now.UnixMilli()).Scan(&ok)
	return ok, err
}

func (r *Repository) DeleteSession(ctx context.Context, hash string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM sessions WHERE hash = ?`, hash)
	return err
}

func (r *Repository) ListFolders(ctx context.Context) ([]domain.Folder, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT d.id, d.name, COUNT(f.id)
		FROM folders d LEFT JOIN files f ON f.folder_id = d.id AND f.status = 'ready'
		GROUP BY d.id ORDER BY d.name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var folders []domain.Folder
	for rows.Next() {
		var f domain.Folder
		if err := rows.Scan(&f.ID, &f.Name, &f.Files); err != nil {
			return nil, err
		}
		folders = append(folders, f)
	}
	return folders, rows.Err()
}

func (r *Repository) FolderExists(ctx context.Context, id int64) (bool, error) {
	var ok bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM folders WHERE id = ?)`, id).Scan(&ok)
	return ok, err
}

func (r *Repository) CreateFolder(ctx context.Context, name string, now time.Time) (id int64, err error) {
	err = r.inTx(ctx, func(tx *sql.Tx) error {
		if err := folderNameFree(ctx, tx, name, 0); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO folders (name, created_at) VALUES (?, ?)`, name, now.UnixMilli())
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	return id, err
}

func (r *Repository) RenameFolder(ctx context.Context, id int64, name string) error {
	return r.inTx(ctx, func(tx *sql.Tx) error {
		if err := folderNameFree(ctx, tx, name, id); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE folders SET name = ? WHERE id = ?`, name, id)
		return requireRow(res, err, domain.ErrFolderNotFound)
	})
}

// folderNameFree menganggap nama yang hanya beda huruf besar kecil sebagai sama.
func folderNameFree(ctx context.Context, tx *sql.Tx, name string, except int64) error {
	var taken bool
	err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM folders WHERE name = ? COLLATE NOCASE AND id <> ?)`, name, except).Scan(&taken)
	if err == nil && taken {
		return domain.ErrFolderExists
	}
	return err
}

// DeleteFolder hanya menghapus foldernya. File di dalamnya menjadi tanpa folder.
func (r *Repository) DeleteFolder(ctx context.Context, id int64) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM folders WHERE id = ?`, id)
	return requireRow(res, err, domain.ErrFolderNotFound)
}

// MoveFiles memindahkan file ke folder, atau mengeluarkannya kalau folderID 0.
func (r *Repository) MoveFiles(ctx context.Context, publicIDs []string, folderID int64) (moved int64, err error) {
	ids, err := json.Marshal(publicIDs)
	if err != nil {
		return 0, err
	}
	err = r.inTx(ctx, func(tx *sql.Tx) error {
		if folderID != 0 {
			var exists bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM folders WHERE id = ?)`, folderID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return domain.ErrFolderNotFound
			}
		}
		res, err := tx.ExecContext(ctx, `
			UPDATE files SET folder_id = NULLIF(?, 0)
			WHERE status = 'ready' AND public_id IN (SELECT value FROM json_each(?))`, folderID, string(ids))
		if err != nil {
			return err
		}
		moved, err = res.RowsAffected()
		return err
	})
	return moved, err
}

// Stats menghitung file aktif dan part yang perlu ditinjau.
func (r *Repository) Stats(ctx context.Context) (s domain.Stats, err error) {
	err = r.db.QueryRowContext(ctx, `
		SELECT COUNT(*), COALESCE(SUM(size), 0), (SELECT COUNT(*) FROM storage_leftovers)
		FROM files WHERE status = 'ready'`).Scan(&s.Files, &s.Bytes, &s.Leftovers)
	return s, err
}

func requireRow(res sql.Result, err, missing error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return missing
	}
	return err
}
