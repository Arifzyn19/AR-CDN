package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
)

const (
	copyTimeout = 20 * time.Minute
	// Antrean diperiksa berkala karena bisa diisi oleh perintah CLI.
	copyInterval   = 30 * time.Second
	copyFirstDelay = time.Minute
	copyMaxDelay   = time.Hour
)

// EnableCopies membuat setiap file baru ikut disalin ke driver. Panggil sebelum
// server menerima request, lalu jalankan RunCopies.
func (s *Files) EnableCopies(driver string) error {
	d, err := s.driver(driver)
	if err != nil {
		return err
	}
	if driver == s.primary.Name() {
		return errors.New("salinan kedua harus memakai driver yang berbeda dari storage utama")
	}
	s.second = d
	return nil
}

// CopyState menjelaskan salinan kedua sebuah file: "done", "waiting", "failing",
// "missing", atau kosong kalau fitur ini mati.
func (s *Files) CopyState(f domain.File) string {
	switch {
	case s.second == nil:
		return ""
	case f.CopyAttempts > 0:
		return "failing"
	case f.CopyQueued:
		return "waiting"
	case f.HasReplica(s.second.Name()):
		return "done"
	}
	return "missing"
}

// Copy mengantrekan penyalinan ulang satu file.
func (s *Files) Copy(ctx context.Context, publicID string) (domain.File, error) {
	if s.second == nil {
		return domain.File{}, domain.ErrCopiesDisabled
	}
	file, err := s.Get(ctx, publicID)
	if err != nil {
		return domain.File{}, err
	}
	if err := s.repo.EnqueueCopy(ctx, file.ID, s.second.Name(), time.Now()); err != nil {
		return domain.File{}, fmt.Errorf("mengantrekan salinan: %w", err)
	}
	s.wakeCopies()
	return s.Get(ctx, publicID)
}

// CopyMissing mengantrekan file lama yang belum punya salinan kedua. Server yang
// sedang berjalan akan mengerjakannya.
func (s *Files) CopyMissing(ctx context.Context, limit int) (int64, error) {
	if s.second == nil {
		return 0, domain.ErrCopiesDisabled
	}
	return s.repo.EnqueueMissing(ctx, s.second.Name(), limit, time.Now())
}

// CopyAll mengantrekan semua file, misalnya setelah pindah bucket.
func (s *Files) CopyAll(ctx context.Context) (int64, error) {
	if s.second == nil {
		return 0, domain.ErrCopiesDisabled
	}
	return s.repo.EnqueueAll(ctx, s.second.Name(), time.Now())
}

func (s *Files) CopyStats(ctx context.Context) (domain.CopyStats, error) {
	if s.second == nil {
		return domain.CopyStats{}, domain.ErrCopiesDisabled
	}
	return s.repo.CopyStats(ctx, s.second.Name())
}

func (s *Files) wakeCopies() {
	select {
	case s.wake <- struct{}{}:
	default: // sudah ada panggilan yang menunggu
	}
}

// RunCopies mengerjakan antrean satu per satu sampai ctx selesai.
func (s *Files) RunCopies(ctx context.Context) {
	if s.second == nil {
		return
	}
	ticker := time.NewTicker(copyInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		worked, err := s.copyNext(ctx)
		if err != nil && ctx.Err() == nil {
			s.log.ErrorContext(ctx, "antrean salinan gagal diproses", "error", err)
		}
		if worked && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		case <-s.wake:
		}
	}
}

// copyNext menyalin satu file. Kegagalan storage dicatat di antrean, sedangkan
// err hanya berisi masalah database.
func (s *Files) copyNext(ctx context.Context) (worked bool, err error) {
	name := s.second.Name()
	file, err := s.repo.NextCopy(ctx, name, time.Now())
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	err = s.copyFile(ctx, file)
	if ctx.Err() != nil {
		return false, ctx.Err() // server berhenti, antreannya dilanjutkan nanti
	}
	switch {
	case err == nil:
		s.log.InfoContext(ctx, "file disalin", "id", file.PublicID, "driver", name)
		return true, nil
	case errors.Is(err, domain.ErrNotFound):
		return true, nil // file dihapus selama disalin
	}
	delay := copyDelay(file.CopyAttempts)
	s.log.WarnContext(ctx, "file gagal disalin, akan dicoba lagi",
		"id", file.PublicID, "driver", name, "retry_in", delay.String(), "error", err)
	return true, s.repo.FailCopy(ctx, file.ID, name, err.Error(), time.Now().Add(delay))
}

func copyDelay(attempts int) time.Duration {
	return min(copyFirstDelay<<min(attempts, 10), copyMaxDelay)
}

func (s *Files) copyFile(ctx context.Context, file domain.File) error {
	ctx, cancel := context.WithTimeout(ctx, copyTimeout)
	defer cancel()
	tmp, err := os.CreateTemp(s.tempDir, tempPattern)
	if err != nil {
		return fmt.Errorf("membuat file sementara: %w", err)
	}
	defer s.discardTemp(ctx, tmp)
	if err := s.fetch(ctx, file, tmp); err != nil {
		return err
	}

	parts, err := s.second.Save(ctx, file.PublicID, tmp, file.Size)
	if err != nil {
		if left := leftovers(s.second.Name(), nil, err); len(left) > 0 {
			s.recordLeftovers(ctx, left)
		}
		return fmt.Errorf("menyimpan salinan: %w", err)
	}

	// Isinya sudah tersimpan, jadi pencatatan tidak boleh berhenti di tengah.
	bg, cancelBg := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancelBg()
	unused, err := s.repo.FinishCopy(bg, file.ID, domain.Replica{Driver: s.second.Name(), Parts: parts}, time.Now())
	if err != nil {
		unused = parts
	}
	if len(unused) > 0 {
		if delErr := s.second.Delete(bg, unused); delErr != nil {
			s.recordLeftovers(ctx, leftovers(s.second.Name(), unused, delErr))
		}
	}
	if err != nil {
		return fmt.Errorf("mencatat salinan: %w", err)
	}
	return nil
}

// fetch mengisi tmp dari replika pertama yang isinya benar. Salinan yang akan
// diganti hanya dipakai kalau tidak ada pilihan lain.
func (s *Files) fetch(ctx context.Context, file domain.File, tmp *os.File) error {
	var errs []error
	for body, err := range s.sources(ctx, file, s.second.Name()) {
		if err == nil {
			err = refill(tmp, body, file)
			body.Close()
			if err == nil {
				return nil
			}
		}
		errs = append(errs, err)
	}
	return fmt.Errorf("mengambil isi file: %w", errors.Join(errs...))
}

func refill(tmp *os.File, body io.Reader, file domain.File) error {
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := tmp.Truncate(0); err != nil {
		return err
	}
	return checkContent(io.TeeReader(body, tmp), file)
}

// checkContent membaca r sampai habis dan mencocokkannya dengan catatan file.
func checkContent(r io.Reader, file domain.File) error {
	hash := sha256.New()
	size, err := io.Copy(hash, r)
	if err != nil {
		return err
	}
	if got := hex.EncodeToString(hash.Sum(nil)); size != file.Size || got != file.SHA256 {
		return fmt.Errorf("isi tidak cocok: %d byte dengan hash %s, seharusnya %d byte dengan hash %s",
			size, got, file.Size, file.SHA256)
	}
	return nil
}
