// Package s3 menyimpan file di layanan yang memakai protokol S3, misalnya AWS S3,
// Cloudflare R2, dan Backblaze B2.
package s3

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
	"github.com/Arifzyn19/AR-CDN/internal/storage"
)

const (
	// DefaultPartSize membuat file biasa tetap menjadi satu objek. Batas satu
	// kiriman di S3 jauh di atas ini.
	DefaultPartSize = 100 << 20

	checkLifetime  = 30 * time.Second
	cleanupTimeout = 10 * time.Second
)

type Options struct {
	Endpoint  string // tanpa garis miring di akhir
	Region    string
	Bucket    string
	AccessKey string
	SecretKey string
	PartSize  int64
	Log       *slog.Logger
}

type Driver struct {
	client   *client
	partSize int64
	log      *slog.Logger

	checkMu  sync.Mutex
	checkAt  time.Time
	checkErr error
}

// metadata mencatat tempat asal objek, supaya salinan lama tidak dicari atau
// dihapus di bucket yang salah setelah konfigurasi diganti.
type metadata struct {
	Endpoint string `json:"endpoint"`
	Bucket   string `json:"bucket"`
	Key      string `json:"key"`
	// Di bucket berversi seperti B2, menghapus tanpa versi hanya menyembunyikan
	// objek, dan isinya tetap ditagih.
	Version string `json:"version,omitempty"`
}

func New(opts Options) (*Driver, error) {
	if opts.PartSize <= 0 {
		return nil, errors.New("ukuran part s3 harus positif")
	}
	return &Driver{client: newClient(opts), partSize: opts.PartSize, log: opts.Log}, nil
}

func (d *Driver) Name() string { return "s3" }

// Save memakai nama objek acak di setiap panggilan, jadi menyimpan ulang file
// yang sama tidak pernah menimpa salinan sebelumnya.
func (d *Driver) Save(ctx context.Context, key string, r io.ReaderAt, size int64) ([]domain.Part, error) {
	prefix := "files/" + key + "-" + strings.ToLower(rand.Text()) + "/"
	var parts []domain.Part
	for offset := int64(0); offset < size; offset += d.partSize {
		part, err := d.savePart(ctx, prefix, len(parts), io.NewSectionReader(r, offset, min(d.partSize, size-offset)))
		if err != nil {
			return nil, d.rollback(ctx, parts, fmt.Errorf("mengirim part %d: %w", part.Index, err))
		}
		parts = append(parts, part)
	}
	return parts, nil
}

func (d *Driver) savePart(ctx context.Context, prefix string, index int, section *io.SectionReader) (domain.Part, error) {
	part := domain.Part{Index: index, Size: section.Size()}
	sum := sha256.New()
	n, err := io.Copy(sum, section)
	if err != nil {
		return part, err
	}
	if n != part.Size {
		return part, fmt.Errorf("terbaca %d byte, seharusnya %d byte", n, part.Size)
	}
	part.SHA256 = hex.EncodeToString(sum.Sum(nil))

	meta := metadata{Endpoint: d.client.endpoint, Bucket: d.client.bucket, Key: fmt.Sprintf("%spart-%d.bin", prefix, index)}
	uncertain := false
	err = d.client.retry(ctx, func() error {
		var err error
		meta.Version, err = d.client.put(ctx, meta.Key, io.NewSectionReader(section, 0, part.Size), part.Size, part.SHA256)
		if _, answered := errors.AsType[*apiError](err); err != nil && !answered {
			uncertain = true
		}
		return err
	})
	if err != nil {
		if uncertain {
			d.removeUncertain(ctx, meta.Key, err)
		}
		return part, err
	}
	part.Metadata, err = json.Marshal(meta)
	return part, err
}

// removeUncertain menangani koneksi yang putus sebelum ada jawaban. Objeknya
// mungkin sudah tersimpan, jadi dicoba dihapus satu kali.
func (d *Driver) removeUncertain(ctx context.Context, key string, cause error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	if err := d.client.delete(ctx, key, ""); err != nil {
		d.log.WarnContext(ctx, "hasil kiriman ke S3 tidak pasti, mungkin ada objek yatim di bucket", "key", key, "error", cause)
	}
}

// rollback menghapus part yang terlanjur tersimpan, walaupun ctx sudah dibatalkan.
func (d *Driver) rollback(ctx context.Context, parts []domain.Part, cause error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	rejected, unfinished, err := d.deleteParts(ctx, parts)
	if err == nil {
		return cause
	}
	return &storage.LeftoverError{
		Parts: append(rejected, unfinished...),
		Err:   fmt.Errorf("%w; pembersihan gagal: %v", cause, err),
	}
}

func (d *Driver) Delete(ctx context.Context, parts []domain.Part) error {
	rejected, unfinished, err := d.deleteParts(ctx, parts)
	if len(unfinished) == 0 && len(rejected) > 0 {
		return &storage.LeftoverError{Parts: rejected, Err: err}
	}
	return err
}

// deleteParts mencoba semua part, lalu memisahkan yang ditolak permanen dari
// yang gagal karena gangguan sementara atau konfigurasi.
func (d *Driver) deleteParts(ctx context.Context, parts []domain.Part) (rejected, unfinished []domain.Part, err error) {
	var errs []error
	for _, part := range parts {
		meta, err := d.locate(part)
		if err == nil {
			err = d.client.delete(ctx, meta.Key, meta.Version)
			// Layanan tanpa dukungan versi bisa menolak parameternya.
			if api, ok := errors.AsType[*apiError](err); ok && meta.Version != "" &&
				(api.Status == http.StatusBadRequest || api.Status == http.StatusNotImplemented) {
				err = d.client.delete(ctx, meta.Key, "")
			}
		}
		if err == nil {
			continue
		}
		errs = append(errs, fmt.Errorf("part %d: %w", part.Index, err))
		if _, answered := errors.AsType[*apiError](err); answered && !errors.Is(err, domain.ErrStorageUnavailable) {
			rejected = append(rejected, part)
		} else {
			unfinished = append(unfinished, part)
		}
	}
	return rejected, unfinished, errors.Join(errs...)
}

func (d *Driver) locate(part domain.Part) (meta metadata, err error) {
	if err := json.Unmarshal(part.Metadata, &meta); err != nil {
		return meta, fmt.Errorf("membaca metadata: %w", err)
	}
	if meta.Endpoint != d.client.endpoint || meta.Bucket != d.client.bucket {
		return meta, fmt.Errorf("salinan ada di bucket %q di %s, sedangkan yang aktif %q di %s",
			meta.Bucket, meta.Endpoint, d.client.bucket, d.client.endpoint)
	}
	return meta, nil
}

func (d *Driver) Open(ctx context.Context, parts []domain.Part, offset, length int64) (io.ReadCloser, error) {
	slices, err := storage.Select(parts, offset, length)
	if err != nil {
		return nil, err
	}
	return storage.OpenSlices(slices, func(s storage.Slice) (body io.ReadCloser, err error) {
		meta, err := d.locate(s.Part)
		if err != nil {
			return nil, err
		}
		err = d.client.retry(ctx, func() error {
			// Tanpa versi: nama objek tidak pernah dipakai ulang, dan membaca versi
			// tertentu butuh izin tambahan di AWS.
			body, err = d.client.get(ctx, meta.Key)
			return err
		})
		if err != nil {
			return nil, err
		}
		return body, nil
	})
}

// Check memastikan kredensial dan bucket bisa dipakai. Hasilnya disimpan
// sebentar supaya halaman status tidak membanjiri server.
func (d *Driver) Check(ctx context.Context) error {
	d.checkMu.Lock()
	defer d.checkMu.Unlock()
	if time.Since(d.checkAt) < checkLifetime {
		return d.checkErr
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	d.checkErr = d.client.list(ctx)
	d.checkAt = time.Now()
	return d.checkErr
}
