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
	"sync"
	"time"
	"unicode"

	"github.com/Arifzyn19/AR-CDN/internal/cache"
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
	cache   *cache.Cache
	tempDir string
	maxSize int64
	log     *slog.Logger

	second storage.Driver // nil kalau salinan kedua mati
	wake   chan struct{}  // membangunkan RunCopies

	failedMu sync.Mutex
	failedAt map[string]time.Time // kegagalan terakhir per driver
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
	return &Files{repo: repo, primary: primary, drivers: drivers, tempDir: tempDir, maxSize: maxSize, log: log,
		wake: make(chan struct{}, 1), failedAt: map[string]time.Time{}}, nil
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
// sudah ada; yang dikembalikan adalah file lama itu, di folder asalnya. folderID 0
// berarti tanpa folder.
func (s *Files) Upload(ctx context.Context, name string, folderID int64, r io.Reader) (_ domain.File, created bool, err error) {
	if folderID != 0 {
		ok, err := s.repo.FolderExists(ctx, folderID)
		if err != nil {
			return domain.File{}, false, fmt.Errorf("mencari folder: %w", err)
		}
		if !ok {
			return domain.File{}, false, domain.ErrFolderNotFound
		}
	}
	tmp, err := os.CreateTemp(s.tempDir, tempPattern)
	if err != nil {
		return domain.File{}, false, fmt.Errorf("membuat file sementara: %w", err)
	}
	defer s.discardTemp(ctx, tmp)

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
		FolderID:  folderID,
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

	parts, err := s.primary.Save(ctx, file.PublicID, tmp, size)
	if err != nil {
		if left := leftovers(s.primary.Name(), nil, err); len(left) > 0 {
			s.recordLeftovers(ctx, left)
		}
		return domain.File{}, false, fmt.Errorf("menyimpan ke storage: %w", err)
	}

	// Isi file sudah tersimpan. Pencatatan tidak boleh berhenti di tengah hanya
	// karena klien memutus koneksi.
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()

	var copyTo []string
	if s.second != nil {
		copyTo = append(copyTo, s.second.Name())
	}
	err = s.repo.CreateFile(bg, file, domain.Replica{Driver: s.primary.Name(), Parts: parts}, copyTo...)
	if err == nil {
		s.wakeCopies()
		// Dibaca ulang supaya nama foldernya ikut terisi.
		file, err := s.repo.FileByPublicID(bg, file.PublicID)
		return file, true, err
	}
	if delErr := s.primary.Delete(bg, parts); delErr != nil {
		s.recordLeftovers(ctx, leftovers(s.primary.Name(), parts, delErr))
	}
	if errors.Is(err, domain.ErrDuplicateHash) {
		// Upload lain dengan isi yang sama selesai lebih dulu.
		existing, err := s.repo.ReadyFileByHash(bg, file.SHA256)
		return existing, false, err
	}
	return domain.File{}, false, fmt.Errorf("mencatat file: %w", err)
}

func (s *Files) discardTemp(ctx context.Context, tmp *os.File) {
	tmp.Close()
	if err := os.Remove(tmp.Name()); err != nil {
		s.log.ErrorContext(ctx, "file sementara gagal dihapus", "error", err)
	}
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
// terganggu sementara, file tetap tersembunyi dan Delete bisa dipanggil lagi.
// Part yang ditolak permanen oleh storage dicatat untuk ditinjau, dan jumlahnya
// dikembalikan. Salinan kedua tidak pernah menggagalkan penghapusan: apa pun
// masalahnya, sisanya dicatat.
func (s *Files) Delete(ctx context.Context, publicID string) (needsReview int, err error) {
	file, err := s.repo.FileByPublicID(ctx, publicID)
	if err != nil {
		return 0, err
	}
	if err := s.repo.MarkDeleting(ctx, file.ID); err != nil {
		return 0, fmt.Errorf("menandai penghapusan: %w", err)
	}
	// Dibaca setelah ditandai, karena sesudah itu tidak ada salinan baru yang bisa
	// tercatat.
	replicas, err := s.repo.Replicas(ctx, file.ID)
	if err != nil {
		return 0, fmt.Errorf("membaca replika: %w", err)
	}
	if s.cache != nil {
		s.cache.Remove(file.PublicID)
	}
	var left []domain.Leftover
	for i, replica := range replicas {
		driver, err := s.driver(replica.Driver)
		if err == nil {
			err = driver.Delete(ctx, replica.Parts)
		}
		_, permanent := errors.AsType[*storage.LeftoverError](err)
		if err != nil && (permanent || i > 0) {
			left = append(left, leftovers(replica.Driver, replica.Parts, err)...)
		} else if err != nil {
			return 0, fmt.Errorf("menghapus dari storage: %w", err)
		}
	}
	if err := s.repo.DeleteFile(ctx, file.ID, left); err != nil {
		return 0, fmt.Errorf("menghapus catatan file: %w", err)
	}
	if len(left) > 0 {
		s.log.WarnContext(ctx, "sebagian isi file tidak bisa dihapus dari storage, perlu ditinjau",
			"id", publicID, "parts", len(left), "reason", left[0].Reason)
	}
	return len(left), nil
}

// Verify membaca ulang isi file dari setiap replika dan mencocokkan hash-nya.
func (s *Files) Verify(ctx context.Context, publicID string) (domain.File, error) {
	file, err := s.Get(ctx, publicID)
	if err != nil {
		return file, err
	}
	replicas, err := s.repo.Replicas(ctx, file.ID)
	if err != nil {
		return file, fmt.Errorf("membaca replika: %w", err)
	}
	if len(replicas) == 0 {
		return file, errors.New("file tidak punya replika")
	}
	for _, replica := range replicas {
		if err := s.verifyReplica(ctx, file, replica); err != nil {
			return file, fmt.Errorf("replika %s: %w", replica.Driver, err)
		}
	}
	return file, nil
}

func (s *Files) verifyReplica(ctx context.Context, file domain.File, replica domain.Replica) error {
	driver, err := s.driver(replica.Driver)
	if err != nil {
		return err
	}
	body, err := driver.Open(ctx, replica.Parts, 0, file.Size)
	if err != nil {
		return err
	}
	defer body.Close()
	return checkContent(body, file)
}

func (s *Files) driver(name string) (storage.Driver, error) {
	if d, ok := s.drivers[name]; ok {
		return d, nil
	}
	return nil, fmt.Errorf("driver %q tidak aktif, periksa konfigurasi", name)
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

// ListLeftovers mengembalikan part di storage yang perlu ditinjau.
func (s *Files) ListLeftovers(ctx context.Context) ([]domain.Leftover, error) {
	return s.repo.ListLeftovers(ctx)
}

// RetryLeftovers mencoba menghapus lagi semua part yang tertinggal. Catatannya
// hanya hilang kalau penghapusan berhasil.
func (s *Files) RetryLeftovers(ctx context.Context) (cleared int, err error) {
	list, err := s.repo.ListLeftovers(ctx)
	if err != nil {
		return 0, err
	}
	var errs []error
	for _, l := range list {
		driver, err := s.driver(l.Driver)
		if err == nil {
			err = driver.Delete(ctx, []domain.Part{l.Part})
		}
		if err == nil {
			err = s.repo.RemoveLeftover(ctx, l.ID)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("ID %d: %w", l.ID, err))
			continue
		}
		cleared++
	}
	return cleared, errors.Join(errs...)
}

// ResolveLeftover menghapus catatan yang sudah dibereskan secara manual.
func (s *Files) ResolveLeftover(ctx context.Context, id int64) error {
	return s.repo.RemoveLeftover(ctx, id)
}

// leftovers mengambil part yang tertinggal dari err. fallback dipakai kalau
// driver tidak merincinya.
func leftovers(driver string, fallback []domain.Part, err error) []domain.Leftover {
	parts := fallback
	if left, ok := errors.AsType[*storage.LeftoverError](err); ok {
		parts = left.Parts
	}
	list := make([]domain.Leftover, len(parts))
	for i, p := range parts {
		list[i] = domain.Leftover{Driver: driver, Part: p, Reason: err.Error(), CreatedAt: time.Now()}
	}
	return list
}

// recordLeftovers mencatat part yang tertinggal. Kalau database juga gagal, log
// adalah satu-satunya jejak, jadi metadata ikut ditulis di sana.
func (s *Files) recordLeftovers(ctx context.Context, list []domain.Leftover) {
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	err := s.repo.AddLeftovers(bg, list)
	for _, l := range list {
		s.log.ErrorContext(ctx, "part tertinggal di storage, perlu ditinjau",
			"driver", l.Driver, "metadata", string(l.Part.Metadata), "reason", l.Reason, "recorded", err == nil)
	}
	if err != nil {
		s.log.ErrorContext(ctx, "part yang tertinggal gagal dicatat", "error", err)
	}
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
