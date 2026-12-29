package s3

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
	"github.com/Arifzyn19/AR-CDN/internal/storage"
	"github.com/Arifzyn19/AR-CDN/internal/storage/s3/s3test"
)

const content = "0123456789abcdefghijklmno" // 25 byte, 3 part

func setup(t *testing.T) (*Driver, *s3test.Server) {
	t.Helper()
	srv := s3test.New()
	t.Cleanup(srv.Close)
	return driver(t, srv, s3test.Bucket, s3test.SecretKey), srv
}

func driver(t *testing.T, srv *s3test.Server, bucket, secret string) *Driver {
	t.Helper()
	d, err := New(Options{Endpoint: srv.URL, Region: s3test.Region, Bucket: bucket, AccessKey: s3test.AccessKey,
		SecretKey: secret, PartSize: 10, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	d.client.backoff = time.Millisecond
	return d
}

func save(t *testing.T, d *Driver) []domain.Part {
	t.Helper()
	parts, err := d.Save(t.Context(), "abc", strings.NewReader(content), int64(len(content)))
	if err != nil {
		t.Fatal(err)
	}
	return parts
}

func read(d *Driver, parts []domain.Part, offset, length int64) (string, error) {
	r, err := d.Open(context.Background(), parts, offset, length)
	if err != nil {
		return "", err
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	return string(b), err
}

func TestSaveOpenDelete(t *testing.T) {
	d, srv := setup(t)
	parts := save(t, d)
	if len(parts) != 3 || parts[2].Size != 5 || srv.Stored() != 3 {
		t.Fatalf("%d part, %d objek", len(parts), srv.Stored())
	}
	for _, r := range [][2]int64{{0, 25}, {0, 10}, {9, 2}, {24, 1}, {5, 17}} {
		if got, err := read(d, parts, r[0], r[1]); err != nil || got != content[r[0]:r[0]+r[1]] {
			t.Errorf("rentang %v: %q, %v", r, got, err)
		}
	}
	again := save(t, d) // salinan kedua tidak menimpa yang pertama
	if err := d.Delete(t.Context(), parts); err != nil {
		t.Fatal(err)
	}
	if err := d.Delete(t.Context(), parts); err != nil {
		t.Errorf("menghapus dua kali: %v", err)
	}
	if got, err := read(d, again, 0, 25); err != nil || got != content {
		t.Errorf("salinan kedua: %q, %v", got, err)
	}
	if _, err := read(d, parts, 0, 25); err == nil {
		t.Error("salinan terhapus masih terbaca")
	}
	if err := d.Check(t.Context()); err != nil {
		t.Error(err)
	}
}

func TestVersionedBucketKeepsNothingAfterDelete(t *testing.T) {
	d, srv := setup(t)
	srv.UseVersions()
	if err := d.Delete(t.Context(), save(t, d)); err != nil {
		t.Fatal(err)
	}
	if n := srv.Stored(); n != 0 {
		t.Errorf("%d versi masih memakan tempat", n)
	}
}

func TestVersionParameterIsOptional(t *testing.T) {
	d, srv := setup(t)
	parts := save(t, d)
	for i := range parts {
		parts[i].Metadata = bytes.Replace(parts[i].Metadata, []byte(`"key"`), []byte(`"version":"x","key"`), 1)
	}
	if err := d.Delete(t.Context(), parts); err != nil || srv.Stored() != 0 {
		t.Errorf("%d objek tersisa, %v", srv.Stored(), err)
	}
}

func TestTemporaryFailuresAreRetried(t *testing.T) {
	d, srv := setup(t)
	srv.FailWhen(func(_ string, call int) int {
		switch call {
		case 1:
			return 503
		case 2:
			return 429
		case 3:
			return -1 // terkirim, tapi jawabannya hilang
		}
		return 0
	})
	parts := save(t, d)
	if srv.Stored() != 3 {
		t.Errorf("%d objek", srv.Stored())
	}
	if got, err := read(d, parts, 0, 25); err != nil || got != content {
		t.Errorf("%q, %v", got, err)
	}
	if err := d.Delete(t.Context(), parts); err != nil || srv.Stored() != 0 {
		t.Errorf("%d objek tersisa, %v", srv.Stored(), err)
	}
}

func TestFailedSaveLeavesNothing(t *testing.T) {
	d, srv := setup(t)
	for name, status := range map[string]int{"mati": 500, "ditolak": 403, "jawaban hilang": -1} {
		srv.FailWhen(nil)
		first := srv.Calls("PUT") + 1
		srv.FailWhen(func(method string, call int) int {
			if method == "PUT" && call > first {
				return status
			}
			return 0
		})
		_, err := d.Save(t.Context(), "abc", strings.NewReader(content), 25)
		if err == nil || srv.Stored() != 0 {
			t.Errorf("%s: %d objek tersisa, %v", name, srv.Stored(), err)
		}
		if unavailable := errors.Is(err, domain.ErrStorageUnavailable); unavailable != (status != 403) {
			t.Errorf("%s: gangguan sementara = %v", name, unavailable)
		}
	}

	// Pembersihan juga gagal, jadi part pertama harus dilaporkan.
	first := srv.Calls("PUT") + 1
	srv.FailWhen(func(method string, call int) int {
		if method == "DELETE" || (method == "PUT" && call > first) {
			return 403
		}
		return 0
	})
	_, err := d.Save(t.Context(), "abc", strings.NewReader(content), 25)
	if left, ok := errors.AsType[*storage.LeftoverError](err); !ok || len(left.Parts) != 1 {
		t.Errorf("error = %v", err)
	}
}

func TestDeleteReportsRejectedParts(t *testing.T) {
	d, srv := setup(t)
	parts := save(t, d)
	srv.FailWhen(func(string, int) int { return 403 })
	if left, ok := errors.AsType[*storage.LeftoverError](d.Delete(t.Context(), parts)); !ok || len(left.Parts) != 3 {
		t.Error("penolakan permanen tidak dilaporkan")
	}
	srv.FailWhen(func(string, int) int { return 503 })
	err := d.Delete(t.Context(), parts)
	if _, ok := errors.AsType[*storage.LeftoverError](err); ok || !errors.Is(err, domain.ErrStorageUnavailable) {
		t.Errorf("error = %v", err)
	}
}

func TestCorruptContentIsDetected(t *testing.T) {
	d, srv := setup(t)
	parts := save(t, d)
	srv.Corrupt()
	if _, err := read(d, parts, 0, 25); err == nil {
		t.Error("isi rusak lolos")
	}
}

func TestWrongConfigurationIsReportedWithoutSecrets(t *testing.T) {
	d, srv := setup(t)
	parts := save(t, d)
	for name, other := range map[string]*Driver{
		"kunci salah":  driver(t, srv, s3test.Bucket, "rahasia-salah"),
		"bucket salah": driver(t, srv, "lain", s3test.SecretKey),
	} {
		check := other.Check(t.Context())
		_, open := read(other, parts, 0, 25)
		del := other.Delete(t.Context(), parts)
		for _, err := range []error{check, open, del} {
			if err == nil {
				t.Errorf("%s: tidak ada error", name)
			} else if s := err.Error(); strings.Contains(s, "rahasia") || strings.Contains(s, s3test.AccessKey) {
				t.Errorf("%s: kredensial bocor: %s", name, s)
			}
		}
	}
	if srv.Stored() != 3 {
		t.Error("objek terhapus oleh konfigurasi yang salah")
	}
}
