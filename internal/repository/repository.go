// Package repository menyimpan metadata di SQLite.
package repository

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
)

//go:embed migrations/*.sql
var migrations embed.FS

type Repository struct {
	db *sql.DB
}

// Open membuka database di path dan menjalankan migrasi yang belum diterapkan.
func Open(ctx context.Context, path string) (*Repository, error) {
	db, err := openDB(path, url.Values{
		"_foreign_keys": {"on"},
		"_journal_mode": {"WAL"},
		"_txlock":       {"immediate"},
	})
	if err != nil {
		return nil, err
	}
	r := &Repository{db: db}
	if err := r.migrate(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrasi database: %w", err)
	}
	return r, nil
}

func openDB(path string, options url.Values) (*sql.DB, error) {
	options.Set("_busy_timeout", "5000")
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: options.Encode()}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, fmt.Errorf("membuka database: %w", err)
	}
	return db, nil
}

func (r *Repository) Close() error { return r.db.Close() }

func (r *Repository) Ping(ctx context.Context) error {
	var one int
	return r.db.QueryRowContext(ctx, `SELECT 1 FROM sqlite_schema LIMIT 1`).Scan(&one)
}

// migrate menjalankan file migrasi sesuai urutan nama. Nomor migrasi terakhir
// dicatat di PRAGMA user_version.
func (r *Repository) migrate(ctx context.Context) error {
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	return r.inTx(ctx, func(tx *sql.Tx) error {
		var version int
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
			return err
		}
		if version > len(names) {
			return fmt.Errorf("versi database %d lebih baru dari aplikasi (%d)", version, len(names))
		}
		for i := version; i < len(names); i++ {
			script, err := migrations.ReadFile(names[i])
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, string(script)); err != nil {
				return fmt.Errorf("%s: %w", names[i], err)
			}
		}
		_, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, len(names)))
		return err
	})
}

func (r *Repository) inTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

const selectFile = `
	SELECT f.id, f.public_id, f.name, f.mime, f.size, f.sha256,
	       COALESCE(d.id, 0), COALESCE(d.name, ''), f.status, f.created_at,
	       COALESCE((SELECT group_concat(driver, ',' ORDER BY id) FROM replicas WHERE file_id = f.id), ''),
	       (SELECT MAX(attempts) FROM copy_jobs WHERE file_id = f.id)
	FROM files f LEFT JOIN folders d ON d.id = f.folder_id `

func scanFile(row interface{ Scan(...any) error }) (domain.File, error) {
	var f domain.File
	var created int64
	var drivers string
	var attempts sql.NullInt64
	err := row.Scan(&f.ID, &f.PublicID, &f.Name, &f.MIME, &f.Size, &f.SHA256, &f.FolderID, &f.Folder, &f.Status, &created,
		&drivers, &attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return f, domain.ErrNotFound
	}
	f.CreatedAt = time.UnixMilli(created).UTC()
	if drivers != "" {
		f.Drivers = strings.Split(drivers, ",")
	}
	f.CopyQueued, f.CopyAttempts = attempts.Valid, int(attempts.Int64)
	return f, err
}

// CreateFile mencatat file beserta satu replikanya sekaligus, dan mengantrekan
// salinannya ke setiap driver di copyTo. Hasilnya domain.ErrDuplicateHash kalau
// file aktif dengan hash yang sama sudah ada.
func (r *Repository) CreateFile(ctx context.Context, f domain.File, replica domain.Replica, copyTo ...string) error {
	return r.inTx(ctx, func(tx *sql.Tx) error {
		// Transaksi selalu immediate, jadi tidak ada penulis lain di antara
		// pemeriksaan ini dan INSERT.
		var exists bool
		err := tx.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM files WHERE sha256 = ? AND status = 'ready')`, f.SHA256).Scan(&exists)
		if err != nil {
			return err
		}
		if exists {
			return domain.ErrDuplicateHash
		}
		created := f.CreatedAt.UnixMilli()
		res, err := tx.ExecContext(ctx,
			`INSERT INTO files (public_id, name, mime, size, sha256, folder_id, status, created_at)
			 VALUES (?, ?, ?, ?, ?, (SELECT id FROM folders WHERE id = ?), ?, ?)`,
			f.PublicID, f.Name, f.MIME, f.Size, f.SHA256, f.FolderID, string(f.Status), created)
		if err != nil {
			return err
		}
		fileID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if err := addReplica(ctx, tx, fileID, replica, f.CreatedAt); err != nil {
			return err
		}
		for _, driver := range copyTo {
			_, err := tx.ExecContext(ctx,
				`INSERT INTO copy_jobs (file_id, driver, next_at) VALUES (?, ?, ?)`, fileID, driver, created)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func addReplica(ctx context.Context, tx *sql.Tx, fileID int64, replica domain.Replica, now time.Time) error {
	res, err := tx.ExecContext(ctx,
		`INSERT INTO replicas (file_id, driver, created_at) VALUES (?, ?, ?)`, fileID, replica.Driver, now.UnixMilli())
	if err != nil {
		return err
	}
	replicaID, err := res.LastInsertId()
	if err != nil {
		return err
	}
	for _, p := range replica.Parts {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO parts (replica_id, part_index, size, sha256, metadata) VALUES (?, ?, ?, ?, ?)`,
			replicaID, p.Index, p.Size, p.SHA256, string(p.Metadata))
		if err != nil {
			return err
		}
	}
	return nil
}

// FileByPublicID mengembalikan file dengan status apa pun.
func (r *Repository) FileByPublicID(ctx context.Context, publicID string) (domain.File, error) {
	return scanFile(r.db.QueryRowContext(ctx, selectFile+`WHERE f.public_id = ?`, publicID))
}

// ReadyFileByHash mencari file aktif dengan isi yang sama.
func (r *Repository) ReadyFileByHash(ctx context.Context, sha256 string) (domain.File, error) {
	return scanFile(r.db.QueryRowContext(ctx, selectFile+`WHERE f.sha256 = ? AND f.status = 'ready'`, sha256))
}

// ListFiles mengembalikan file aktif dari yang terbaru, beserta jumlah total
// yang cocok dengan pencarian.
func (r *Repository) ListFiles(ctx context.Context, q domain.FileQuery) ([]domain.File, int, error) {
	folder := q.Folder
	if folder == domain.NoFolder {
		folder = 0
	}
	pattern := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q.Search) + "%"
	where := `WHERE f.status = 'ready' AND f.name LIKE ? ESCAPE '\' AND f.mime LIKE ? `
	args := []any{pattern, q.Kind + "%"}
	if q.Folder != 0 {
		where += `AND COALESCE(f.folder_id, 0) = ? `
		args = append(args, folder)
	}

	var total int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM files f `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.db.QueryContext(ctx,
		selectFile+where+`ORDER BY f.id DESC LIMIT ? OFFSET ?`, append(args, q.Limit, q.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var files []domain.File
	for rows.Next() {
		f, err := scanFile(rows)
		if err != nil {
			return nil, 0, err
		}
		files = append(files, f)
	}
	return files, total, rows.Err()
}

// Replicas mengembalikan semua replika sebuah file, dengan part yang berurutan.
func (r *Repository) Replicas(ctx context.Context, fileID int64) ([]domain.Replica, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT r.driver, p.part_index, p.size, p.sha256, p.metadata
		FROM replicas r JOIN parts p ON p.replica_id = r.id
		WHERE r.file_id = ? ORDER BY r.id, p.part_index`, fileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var replicas []domain.Replica
	for rows.Next() {
		var driver, meta string
		var p domain.Part
		if err := rows.Scan(&driver, &p.Index, &p.Size, &p.SHA256, &meta); err != nil {
			return nil, err
		}
		p.Metadata = []byte(meta)
		if n := len(replicas); n == 0 || replicas[n-1].Driver != driver {
			replicas = append(replicas, domain.Replica{Driver: driver})
		}
		last := &replicas[len(replicas)-1]
		last.Parts = append(last.Parts, p)
	}
	return replicas, rows.Err()
}

func (r *Repository) MarkDeleting(ctx context.Context, fileID int64) error {
	_, err := r.db.ExecContext(ctx, `UPDATE files SET status = 'deleting' WHERE id = ?`, fileID)
	return err
}

// DeleteFile menghapus catatan file beserta replika dan part-nya, sekaligus
// mencatat part yang tertinggal di storage.
func (r *Repository) DeleteFile(ctx context.Context, fileID int64, leftovers []domain.Leftover) error {
	return r.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM files WHERE id = ?`, fileID)
		if err != nil {
			return err
		}
		// Kalau penghapusan lain selesai lebih dulu, sisanya sudah tercatat.
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
		return addLeftovers(ctx, tx, leftovers)
	})
}

func (r *Repository) AddLeftovers(ctx context.Context, leftovers []domain.Leftover) error {
	return r.inTx(ctx, func(tx *sql.Tx) error { return addLeftovers(ctx, tx, leftovers) })
}

func addLeftovers(ctx context.Context, tx *sql.Tx, leftovers []domain.Leftover) error {
	for _, l := range leftovers {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO storage_leftovers (driver, size, sha256, metadata, reason, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			l.Driver, l.Part.Size, l.Part.SHA256, string(l.Part.Metadata), l.Reason, l.CreatedAt.UnixMilli())
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *Repository) ListLeftovers(ctx context.Context) ([]domain.Leftover, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT id, driver, size, sha256, metadata, reason, created_at FROM storage_leftovers ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []domain.Leftover
	for rows.Next() {
		var l domain.Leftover
		var meta string
		var created int64
		if err := rows.Scan(&l.ID, &l.Driver, &l.Part.Size, &l.Part.SHA256, &meta, &l.Reason, &created); err != nil {
			return nil, err
		}
		l.Part.Metadata = []byte(meta)
		l.CreatedAt = time.UnixMilli(created).UTC()
		list = append(list, l)
	}
	return list, rows.Err()
}

// RemoveLeftover menghapus catatan yang sudah beres.
func (r *Repository) RemoveLeftover(ctx context.Context, id int64) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM storage_leftovers WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return domain.ErrNotFound
	}
	return err
}

func (r *Repository) CreateToken(ctx context.Context, name, hash string, now time.Time) (int64, error) {
	res, err := r.db.ExecContext(ctx,
		`INSERT INTO api_tokens (name, hash, created_at) VALUES (?, ?, ?)`, name, hash, now.UnixMilli())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// TokenActive melaporkan apakah hash milik token yang belum dicabut.
func (r *Repository) TokenActive(ctx context.Context, hash string) (bool, error) {
	var ok bool
	err := r.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM api_tokens WHERE hash = ? AND revoked_at IS NULL)`, hash).Scan(&ok)
	return ok, err
}

func (r *Repository) ListTokens(ctx context.Context) ([]domain.Token, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, name, created_at, revoked_at FROM api_tokens ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tokens []domain.Token
	for rows.Next() {
		var t domain.Token
		var created int64
		var revoked sql.NullInt64
		if err := rows.Scan(&t.ID, &t.Name, &created, &revoked); err != nil {
			return nil, err
		}
		t.CreatedAt = time.UnixMilli(created).UTC()
		if revoked.Valid {
			at := time.UnixMilli(revoked.Int64).UTC()
			t.RevokedAt = &at
		}
		tokens = append(tokens, t)
	}
	return tokens, rows.Err()
}

// RevokeToken mencabut token aktif. Hasilnya domain.ErrNotFound kalau token
// tidak ada atau sudah dicabut.
func (r *Repository) RevokeToken(ctx context.Context, id int64, now time.Time) error {
	res, err := r.db.ExecContext(ctx,
		`UPDATE api_tokens SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, now.UnixMilli(), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return domain.ErrNotFound
	}
	return err
}
