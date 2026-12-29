package service

import (
	"context"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
)

const maxLabelRunes = 60

func (s *Files) Folders(ctx context.Context) ([]domain.Folder, error) {
	return s.repo.ListFolders(ctx)
}

func (s *Files) CreateFolder(ctx context.Context, name string) (domain.Folder, error) {
	name, err := cleanLabel(name)
	if err != nil {
		return domain.Folder{}, err
	}
	id, err := s.repo.CreateFolder(ctx, name, time.Now())
	return domain.Folder{ID: id, Name: name}, err
}

func (s *Files) RenameFolder(ctx context.Context, id int64, name string) error {
	name, err := cleanLabel(name)
	if err != nil {
		return err
	}
	return s.repo.RenameFolder(ctx, id, name)
}

func (s *Files) DeleteFolder(ctx context.Context, id int64) error {
	return s.repo.DeleteFolder(ctx, id)
}

// Move memindahkan file ke folder. folderID 0 berarti tanpa folder.
func (s *Files) Move(ctx context.Context, publicIDs []string, folderID int64) (moved int64, err error) {
	return s.repo.MoveFiles(ctx, publicIDs, folderID)
}

// StorageStatus adalah hasil pemeriksaan satu driver.
type StorageStatus struct {
	Driver  string
	Primary bool
	Err     error
}

type Status struct {
	Stats               domain.Stats
	Storage             []StorageStatus
	CacheUsed, CacheMax int64
	CacheFiles          int
}

// Status memeriksa semua driver yang aktif dan menghitung pemakaian.
func (s *Files) Status(ctx context.Context) (Status, error) {
	stats, err := s.repo.Stats(ctx)
	if err != nil {
		return Status{}, err
	}
	out := Status{Stats: stats, Storage: []StorageStatus{{s.primary.Name(), true, s.primary.Check(ctx)}}}
	for name, d := range s.drivers {
		if name != s.primary.Name() {
			out.Storage = append(out.Storage, StorageStatus{name, false, d.Check(ctx)})
		}
	}
	if s.cache != nil {
		out.CacheUsed, out.CacheMax, out.CacheFiles = s.cache.Usage()
	}
	return out, nil
}

// cleanLabel merapikan nama yang diketik pemilik, untuk folder dan token.
func cleanLabel(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > maxLabelRunes ||
		strings.ContainsFunc(name, func(r rune) bool { return unicode.In(r, unicode.Cc, unicode.Cf) }) {
		return "", domain.ErrInvalidName
	}
	return name, nil
}
