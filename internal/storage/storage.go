// Package storage mendefinisikan kontrak penyimpanan isi file.
package storage

import (
	"context"
	"fmt"
	"io"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
)

// Driver menyimpan isi file di satu tempat. Pembagian part dan metadata part
// sepenuhnya urusan driver.
type Driver interface {
	// Name adalah nama tetap yang dicatat di database pada setiap replika.
	Name() string
	// Save menyimpan size byte pertama dari r. Kalau gagal, driver membersihkan
	// sendiri part yang sudah tersimpan. Part yang gagal dibersihkan dilaporkan
	// lewat *LeftoverError.
	Save(ctx context.Context, key string, r io.ReaderAt, size int64) ([]domain.Part, error)
	// Open membaca length byte mulai dari offset, dan hanya mengambil part yang
	// diperlukan.
	Open(ctx context.Context, parts []domain.Part, offset, length int64) (io.ReadCloser, error)
	// Delete menghapus semua part. Part yang sudah tidak ada bukan error. Kalau
	// ada part yang ditolak secara permanen, hasilnya *LeftoverError. Error lain
	// berarti Delete bisa diulang.
	Delete(ctx context.Context, parts []domain.Part) error
	// Check memastikan storage siap dipakai.
	Check(ctx context.Context) error
}

// LeftoverError membawa part yang masih tertinggal di storage dan perlu ditinjau.
type LeftoverError struct {
	Parts []domain.Part
	Err   error
}

func (e *LeftoverError) Error() string {
	return fmt.Sprintf("%v (%d part tertinggal di storage)", e.Err, len(e.Parts))
}

func (e *LeftoverError) Unwrap() error { return e.Err }

// Slice adalah potongan yang dibaca dari satu part.
type Slice struct {
	Part   domain.Part
	Offset int64 // relatif terhadap awal part
	Length int64
}

// Select menghitung part mana saja yang memuat rentang byte yang diminta. parts
// harus berurutan.
func Select(parts []domain.Part, offset, length int64) ([]Slice, error) {
	var total int64
	for i, p := range parts {
		if p.Index != i {
			return nil, fmt.Errorf("part %d hilang atau tidak berurutan", i)
		}
		total += p.Size
	}
	if offset < 0 || length <= 0 || offset > total || length > total-offset {
		return nil, fmt.Errorf("rentang %d+%d di luar ukuran %d byte", offset, length, total)
	}

	var slices []Slice
	for _, p := range parts {
		if length == 0 {
			break
		}
		if offset >= p.Size {
			offset -= p.Size
			continue
		}
		n := min(length, p.Size-offset)
		slices = append(slices, Slice{Part: p, Offset: offset, Length: n})
		offset = 0
		length -= n
	}
	return slices, nil
}
