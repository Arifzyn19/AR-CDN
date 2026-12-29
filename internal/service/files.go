// Package service berisi aturan bisnis, tanpa tahu soal HTTP, SQL, atau jenis
// driver storage yang dipakai.
package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
	"github.com/Arifzyn19/AR-CDN/internal/media"
	"github.com/Arifzyn19/AR-CDN/internal/repository"
	"github.com/Arifzyn19/AR-CDN/internal/storage"
)

const (
	tempPattern    = "upload-*"
	cleanupTimeout = 30 * time.Second
	maxNameBytes   = 255
)

type Files struct {
	repo    *repository.Repository
	primary storage.Driver
	drivers map[string]storage.Driver
	tempDir string
	maxSize int64
	log     *slog.Logger
}

// NewFiles menyimpan file baru ke primary. Driver lain hanya dipakai untuk
// replika lama yang tercatat di sana.
func NewFiles(repo *repository.Repository, tempDir string, maxSize int64, log *slog.Logger, primary storage.Driver, others ...storage.Driver) (*Files, error) {
	if err := os.MkdirAll(tempDir, 0o700); err != nil {
		return nil, fmt.Errorf("membuat folder sementara: %w", err)
	}
	drivers := map[string]storage.Driver{primary.Name(): primary}
	for _, d := range others {
		drivers[d.Name()] = d
	}
	return &Files{repo: repo, primary: primary, drivers: drivers, tempDir: tempDir, maxSize: maxSize, log: log}, nil
}

// CleanTemp menghapus sisa upload dari proses yang mati mendadak. Panggil hanya
// sebelum server menerima request.
func (s *Files) CleanTemp() error {
	leftovers, err := filepath.Glob(filepath.Join(s.tempDir, tempPattern))
	if err != nil {
		return err
	}
	var errs []error
	for _, name := range leftovers {
		errs = append(errs, os.Remove(name))
	}
	return errors.Join(errs...)
}

// Upload menyimpan isi r. created bernilai false kalau file dengan isi yang sama
// sudah ada; yang dikembalikan adalah file lama itu.
func (s *Files) Upload(ctx context.Context, name string, r io.Reader) (_ domain.File, created bool, err error) {
	tmp, err := os.CreateTemp(s.tempDir, tempPattern)
	if err != nil {
		return domain.File{}, false, fmt.Errorf("membuat file sementara: %w", err)
	}
	defer func() {
		tmp.Close()
		if rmErr := os.Remove(tmp.Name()); rmErr != nil {
			s.log.ErrorContext(ctx, "file sementara gagal dihapus", "error", rmErr)
		}
	}()

	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(tmp, hash), io.LimitReader(r, s.maxSize+1))
	if err != nil {
		return domain.File{}, false, fmt.Errorf("menerima file: %w", err)
	}
	if size > s.maxSize {
		return domain.File{}, false, domain.ErrFileTooLarge
	}
	if size == 0 {
		return domain.File{}, false, domain.ErrEmptyFile
	}

	head := make([]byte, min(size, media.SniffLen))
	if _, err := tmp.ReadAt(head, 0); err != nil {
		return domain.File{}, false, fmt.Errorf("membaca file sementara: %w", err)
	}
	mime, ok := media.Detect(head)
	if !ok {
		return domain.File{}, false, domain.ErrUnsupportedType
	}

	file := domain.File{
		PublicID:  strings.ToLower(rand.Text()),
		Name:      cleanName(name),
		MIME:      mime,
		Size:      size,
		SHA256:    hex.EncodeToString(hash.Sum(nil)),
		Status:    domain.StatusReady,
		CreatedAt: time.Now().UTC().Truncate(time.Millisecond),
	}

	existing, err := s.repo.ReadyFileByHash(ctx, file.SHA256)
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return domain.File{}, false, fmt.Errorf("mencari file yang sama: %w", err)
	}

	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return domain.File{}, false, fmt.Errorf("membaca ulang file sementara: %w", err)
	}
	parts, err := s.primary.Save(ctx, file.PublicID, tmp, size)
	if err != nil {
		return domain.File{}, false, fmt.Errorf("menyimpan ke storage: %w", err)
	}

	// Isi file sudah tersimpan. Pencatatan tidak boleh berhenti di tengah hanya
	// karena klien memutus koneksi.
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()

	err = s.repo.CreateFile(bg, file, domain.Replica{Driver: s.primary.Name(), Parts: parts})
	if err == nil {
		return file, true, nil
	}
	if delErr := s.primary.Delete(bg, parts); delErr != nil {
		s.log.ErrorContext(ctx, "isi file yatim gagal dihapus dari storage",
			"driver", s.primary.Name(), "key", file.PublicID, "error", delErr)
	}
	if errors.Is(err, domain.ErrDuplicateHash) {
		// Upload lain dengan isi yang sama selesai lebih dulu.
		existing, err := s.repo.ReadyFileByHash(bg, file.SHA256)
		return existing, false, err
	}
	return domain.File{}, false, fmt.Errorf("mencatat file: %w", err)
}

func (s *Files) Get(ctx context.Context, publicID string) (domain.File, error) {
	file, err := s.repo.FileByPublicID(ctx, publicID)
	if err == nil && file.Status != domain.StatusReady {
		return domain.File{}, domain.ErrNotFound
	}
	return file, err
}

func (s *Files) List(ctx context.Context, q domain.FileQuery) ([]domain.File, int, error) {
	return s.repo.ListFiles(ctx, q)
}

// Delete menghapus isi file dari semua replika, lalu catatannya. Kalau storage
// gagal, file tetap tersembunyi dan Delete bisa dipanggil lagi.
func (s *Files) Delete(ctx context.Context, publicID string) error {
	file, err := s.repo.FileByPublicID(ctx, publicID)
	if err != nil {
		return err
	}
	replicas, err := s.repo.Replicas(ctx, file.ID)
	if err != nil {
		return fmt.Errorf("membaca replika: %w", err)
	}
	if err := s.repo.MarkDeleting(ctx, file.ID); err != nil {
		return fmt.Errorf("menandai penghapusan: %w", err)
	}
	for _, replica := range replicas {
		driver, ok := s.drivers[replica.Driver]
		if !ok {
			return fmt.Errorf("driver %q tidak aktif", replica.Driver)
		}
		if err := driver.Delete(ctx, replica.Parts); err != nil {
			return fmt.Errorf("menghapus dari storage: %w", err)
		}
	}
	return s.repo.DeleteFile(ctx, file.ID)
}

// Check memastikan database dan storage siap.
func (s *Files) Check(ctx context.Context) error {
	if err := s.repo.Ping(ctx); err != nil {
		return fmt.Errorf("database: %w", err)
	}
	if err := s.primary.Check(ctx); err != nil {
		return fmt.Errorf("storage: %w", err)
	}
	return nil
}

// cleanName membuang path, karakter kontrol, dan byte yang bukan UTF-8. Nama
// hanya dipakai untuk tampilan, tidak pernah sebagai path.
func cleanName(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if unicode.In(r, unicode.Cc, unicode.Cf) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(name, ""))
	name = strings.TrimSpace(name)
	if len(name) > maxNameBytes {
		name = strings.ToValidUTF8(name[:maxNameBytes], "")
	}
	if name == "" {
		return "file"
	}
	return name
}
