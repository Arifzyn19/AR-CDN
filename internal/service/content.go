package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"slices"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/cache"
	"github.com/Arifzyn19/AR-CDN/internal/domain"
	"github.com/Arifzyn19/AR-CDN/internal/storage"
)

const (
	// Batas menunggu satu replika mulai menjawab, kalau masih ada replika lain.
	openTimeout = 15 * time.Second
	// Driver yang baru gagal ditaruh di urutan belakang selama ini, supaya setiap
	// pengunjung tidak ikut menunggunya.
	avoidFor = time.Minute
)

// UseCache memasang cache untuk Content. Panggil sebelum server menerima request.
func (s *Files) UseCache(c *cache.Cache) { s.cache = c }

// Content membuka isi file untuk disajikan. Storage hanya dihubungi kalau
// isinya belum ada di cache.
func (s *Files) Content(ctx context.Context, file domain.File) (io.ReadSeekCloser, error) {
	if s.cache == nil {
		return nil, errors.New("cache belum dipasang")
	}
	f, err := s.cache.Get(ctx, file.PublicID, file.Size, file.SHA256, func(ctx context.Context) iter.Seq2[io.ReadCloser, error] {
		return s.sources(ctx, file, "")
	})
	if err != nil {
		return nil, err // jangan kembalikan *os.File nil sebagai interface
	}
	return f, nil
}

// sources membuka replika satu per satu, mulai dari yang paling mungkin
// berhasil. Replika di driver last selalu dicoba paling akhir.
func (s *Files) sources(ctx context.Context, file domain.File, last string) iter.Seq2[io.ReadCloser, error] {
	return func(yield func(io.ReadCloser, error) bool) {
		replicas, err := s.repo.Replicas(ctx, file.ID)
		if err != nil {
			yield(nil, fmt.Errorf("membaca replika: %w", err))
			return
		}
		if len(replicas) == 0 {
			yield(nil, errors.New("file tidak punya replika"))
			return
		}
		rank := func(r domain.Replica) int {
			switch {
			case r.Driver == last:
				return 2
			case s.failedRecently(r.Driver):
				return 1
			}
			return 0
		}
		slices.SortStableFunc(replicas, func(a, b domain.Replica) int { return rank(a) - rank(b) })

		for i, replica := range replicas {
			driver, err := s.driver(replica.Driver)
			var body io.ReadCloser
			if err == nil {
				body, err = s.openReplica(ctx, driver, replica, file.Size, i < len(replicas)-1)
			}
			if err != nil {
				err = fmt.Errorf("replika %s: %w", replica.Driver, err)
			}
			if !yield(body, err) {
				return
			}
		}
	}
}

// openReplica membuka satu replika. limited membatasi waktu tunggunya, tanpa
// membatasi lama unduhan setelah terbuka.
func (s *Files) openReplica(ctx context.Context, driver storage.Driver, replica domain.Replica, size int64, limited bool) (io.ReadCloser, error) {
	opening, cancel := context.WithCancel(ctx)
	timedOut := func() bool { return false }
	if limited {
		timer := time.AfterFunc(openTimeout, cancel)
		timedOut = func() bool { return !timer.Stop() }
	}
	body, err := driver.Open(opening, replica.Parts, 0, size)
	if timedOut() && ctx.Err() == nil {
		if err == nil {
			body.Close()
		}
		err = fmt.Errorf("%w: tidak menjawab dalam %s", domain.ErrStorageUnavailable, openTimeout)
	}
	if err != nil {
		cancel()
		if ctx.Err() == nil {
			s.markFailed(replica.Driver)
		}
		return nil, err
	}
	return &replicaBody{ReadCloser: body, cancel: cancel, failed: func() {
		if ctx.Err() == nil {
			s.markFailed(replica.Driver)
		}
	}}, nil
}

type replicaBody struct {
	io.ReadCloser
	cancel context.CancelFunc
	failed func()
}

func (b *replicaBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF {
		b.failed()
	}
	return n, err
}

func (b *replicaBody) Close() error {
	defer b.cancel()
	return b.ReadCloser.Close()
}

func (s *Files) markFailed(driver string) {
	s.failedMu.Lock()
	defer s.failedMu.Unlock()
	s.failedAt[driver] = time.Now()
}

func (s *Files) failedRecently(driver string) bool {
	s.failedMu.Lock()
	defer s.failedMu.Unlock()
	at, ok := s.failedAt[driver]
	return ok && time.Since(at) < avoidFor
}
