// Package domain berisi tipe dan error yang dipakai bersama antar lapisan.
package domain

import (
	"encoding/json"
	"errors"
	"slices"
	"time"
)

var (
	ErrNotFound        = errors.New("tidak ditemukan")
	ErrDuplicateHash   = errors.New("hash file sudah tercatat")
	ErrFileTooLarge    = errors.New("ukuran file melebihi batas")
	ErrEmptyFile       = errors.New("file kosong")
	ErrUnsupportedType = errors.New("tipe file tidak diizinkan")
	ErrUnauthorized    = errors.New("token tidak valid")
	ErrFolderNotFound  = errors.New("folder tidak ditemukan")
	ErrFolderExists    = errors.New("nama folder sudah dipakai")
	ErrInvalidName     = errors.New("nama tidak valid")
	// ErrStorageUnavailable berarti gangguan sementara. Operasi boleh diulang.
	ErrStorageUnavailable = errors.New("storage sedang tidak tersedia")
	ErrCopiesDisabled     = errors.New("salinan kedua tidak aktif, atur ARCDN_S3_ENABLED")
)

// FileStatus menentukan apakah file terlihat oleh pengguna.
type FileStatus string

const (
	StatusReady FileStatus = "ready"
	// StatusDeleting berarti penghapusan sudah dimulai tapi storage mungkin
	// belum bersih. File tidak lagi terlihat, dan DELETE bisa diulang.
	StatusDeleting FileStatus = "deleting"
)

type File struct {
	ID        int64
	PublicID  string
	Name      string
	MIME      string
	Size      int64
	SHA256    string
	FolderID  int64  // 0 kalau tidak berada di folder
	Folder    string // nama folder, hanya diisi saat dibaca
	Status    FileStatus
	CreatedAt time.Time

	// Hanya diisi saat dibaca.
	Drivers      []string // tempat replikanya berada
	CopyQueued   bool     // menunggu disalin ke storage kedua
	CopyAttempts int      // percobaan salin yang sudah gagal
}

func (f File) HasReplica(driver string) bool { return slices.Contains(f.Drivers, driver) }

// CopyStats merangkum salinan kedua dari semua file aktif.
type CopyStats struct {
	Copied, Waiting, Failing, Missing int
	LastError                         string
}

// Replica adalah satu salinan utuh sebuah file di satu driver.
type Replica struct {
	Driver string
	Parts  []Part
}

// Part adalah potongan berurutan dari sebuah replika. Metadata hanya dipahami
// oleh driver yang membuatnya.
type Part struct {
	Index    int
	Size     int64
	SHA256   string
	Metadata json.RawMessage
}

// Leftover adalah part yang tertinggal di storage dan perlu ditinjau.
type Leftover struct {
	ID        int64
	Driver    string
	Part      Part
	Reason    string
	CreatedAt time.Time
}

type Folder struct {
	ID    int64
	Name  string
	Files int
}

type Stats struct {
	Files     int
	Bytes     int64
	Leftovers int
}

// NoFolder dipakai di FileQuery untuk mencari file tanpa folder.
const NoFolder = -1

type FileQuery struct {
	Search string
	Kind   string // "image", "video", atau kosong untuk semua
	Folder int64  // ID folder, NoFolder, atau 0 untuk semua
	Limit  int
	Offset int
}

// Token adalah API token tanpa nilai aslinya, yang memang tidak disimpan.
type Token struct {
	ID        int64
	Name      string
	CreatedAt time.Time
	RevokedAt *time.Time
}
