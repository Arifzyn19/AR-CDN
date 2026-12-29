// Package local menyimpan file di disk. Satu file selalu menjadi satu part.
package local

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
	"github.com/Arifzyn19/AR-CDN/internal/storage"
)

// Driver memakai os.Root, jadi path dari metadata tidak bisa keluar dari folder
// storage.
type Driver struct {
	root *os.Root
}

type metadata struct {
	Path string `json:"path"`
}

func New(dir string) (*Driver, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("membuat folder storage: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("membuka folder storage: %w", err)
	}
	return &Driver{root: root}, nil
}

func (d *Driver) Close() error { return d.root.Close() }

func (d *Driver) Name() string { return "local" }

func (d *Driver) Save(ctx context.Context, key string, r io.ReaderAt, size int64) (_ []domain.Part, err error) {
	if len(key) < 3 {
		return nil, errors.New("key storage terlalu pendek")
	}
	name := path.Join(key[:2], key)
	if err := d.root.MkdirAll(key[:2], 0o700); err != nil {
		return nil, fmt.Errorf("membuat subfolder storage: %w", err)
	}
	meta, err := json.Marshal(metadata{Path: name})
	if err != nil {
		return nil, err
	}

	f, err := d.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("membuat file storage: %w", err)
	}
	defer func() {
		if err != nil {
			f.Close()
			err = errors.Join(err, d.root.Remove(name))
		}
	}()

	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, hash), contextReader{ctx, io.NewSectionReader(r, 0, size)})
	if err != nil {
		return nil, fmt.Errorf("menulis file storage: %w", err)
	}
	if n != size {
		return nil, fmt.Errorf("ukuran tersimpan %d byte, seharusnya %d byte", n, size)
	}
	if err := f.Sync(); err != nil {
		return nil, fmt.Errorf("menyinkronkan file storage: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("menutup file storage: %w", err)
	}
	return []domain.Part{{
		Size:     size,
		SHA256:   hex.EncodeToString(hash.Sum(nil)),
		Metadata: meta,
	}}, nil
}

func (d *Driver) Open(_ context.Context, parts []domain.Part, offset, length int64) (io.ReadCloser, error) {
	slices, err := storage.Select(parts, offset, length)
	if err != nil {
		return nil, err
	}
	if len(slices) != 1 {
		return nil, fmt.Errorf("storage lokal butuh tepat 1 part, ada %d", len(slices))
	}
	name, err := partPath(slices[0].Part)
	if err != nil {
		return nil, err
	}
	f, err := d.root.Open(name)
	if err != nil {
		return nil, fmt.Errorf("membuka file storage: %w", err)
	}
	return struct {
		io.Reader
		io.Closer
	}{io.NewSectionReader(f, offset, length), f}, nil
}

func (d *Driver) Delete(_ context.Context, parts []domain.Part) error {
	var errs []error
	for _, part := range parts {
		name, err := partPath(part)
		if err == nil {
			err = d.root.Remove(name)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("menghapus part %d: %w", part.Index, err))
		}
	}
	return errors.Join(errs...)
}

// Check menulis lalu menghapus file kecil, supaya disk penuh atau read-only
// ikut terdeteksi.
func (d *Driver) Check(context.Context) error {
	name := ".check-" + rand.Text()
	writeErr := d.root.WriteFile(name, []byte("ok"), 0o600)
	removeErr := d.root.Remove(name)
	if writeErr != nil {
		return fmt.Errorf("storage tidak bisa ditulis: %w", writeErr)
	}
	return removeErr
}

func partPath(part domain.Part) (string, error) {
	var meta metadata
	if err := json.Unmarshal(part.Metadata, &meta); err != nil {
		return "", fmt.Errorf("membaca metadata part %d: %w", part.Index, err)
	}
	if meta.Path == "" {
		return "", fmt.Errorf("metadata part %d tidak punya path", part.Index)
	}
	return meta.Path, nil
}

// contextReader menghentikan penyalinan saat context dibatalkan.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
