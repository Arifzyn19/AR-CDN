// Package storage mendefinisikan kontrak penyimpanan isi file.
package storage

import (
	"context"
	"io"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
)

// Driver menyimpan isi file di satu tempat. Pembagian part dan metadata part
// sepenuhnya urusan driver.
type Driver interface {
	// Name adalah nama tetap yang dicatat di database pada setiap replika.
	Name() string
	// Save menyimpan tepat size byte dari r. Kalau gagal, driver membersihkan
	// sendiri part yang sudah tersimpan.
	Save(ctx context.Context, key string, r io.Reader, size int64) ([]domain.Part, error)
	// Open membaca seluruh part secara berurutan.
	Open(ctx context.Context, parts []domain.Part) (io.ReadCloser, error)
	// Delete menghapus semua part. Part yang sudah tidak ada bukan error.
	Delete(ctx context.Context, parts []domain.Part) error
	// Check memastikan storage siap dipakai.
	Check(ctx context.Context) error
}
