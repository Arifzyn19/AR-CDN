package service

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/Arifzyn19/AR-CDN/internal/cache"
	"github.com/Arifzyn19/AR-CDN/internal/domain"
)

// UseCache memasang cache untuk Content. Panggil sebelum server menerima request.
func (s *Files) UseCache(c *cache.Cache) { s.cache = c }

// Content membuka isi file untuk disajikan. Storage hanya dihubungi kalau
// isinya belum ada di cache.
func (s *Files) Content(ctx context.Context, file domain.File) (io.ReadSeekCloser, error) {
	if s.cache == nil {
		return nil, errors.New("cache belum dipasang")
	}
	f, err := s.cache.Get(ctx, file.PublicID, file.Size, file.SHA256, func(ctx context.Context) (io.ReadCloser, error) {
		return s.openStored(ctx, file)
	})
	if err != nil {
		return nil, err // jangan kembalikan *os.File nil sebagai interface
	}
	return f, nil
}

// openStored memakai replika pertama yang bisa dibuka.
func (s *Files) openStored(ctx context.Context, file domain.File) (io.ReadCloser, error) {
	replicas, err := s.repo.Replicas(ctx, file.ID)
	if err != nil {
		return nil, fmt.Errorf("membaca replika: %w", err)
	}
	if len(replicas) == 0 {
		return nil, errors.New("file tidak punya replika")
	}
	var errs []error
	for _, replica := range replicas {
		driver, err := s.driver(replica.Driver)
		if err == nil {
			var body io.ReadCloser
			if body, err = driver.Open(ctx, replica.Parts, 0, file.Size); err == nil {
				return body, nil
			}
		}
		errs = append(errs, fmt.Errorf("replika %s: %w", replica.Driver, err))
	}
	return nil, errors.Join(errs...)
}
