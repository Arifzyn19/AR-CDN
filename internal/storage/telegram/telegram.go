// Package telegram menyimpan file sebagai dokumen di channel Telegram privat.
package telegram

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
	"github.com/Arifzyn19/AR-CDN/internal/storage"
)

const (
	// APIURL adalah alamat Bot API resmi.
	APIURL = "https://api.telegram.org"

	// Telegram menjamin path download berlaku minimal 1 jam.
	pathLifetime   = 30 * time.Minute
	maxCachedPaths = 10_000

	// Check dipanggil dari health check publik, jadi hasilnya disimpan sebentar
	// supaya tidak membanjiri Telegram.
	checkLifetime = 30 * time.Second

	cleanupTimeout = time.Minute
)

type Options struct {
	APIURL       string
	Token        string
	ChannelID    int64
	PartSize     int64
	SendInterval time.Duration
	Log          *slog.Logger
}

type Driver struct {
	client    *client
	botID     string
	channelID int64
	partSize  int64
	log       *slog.Logger

	pathMu sync.Mutex
	paths  map[string]cachedPath // kuncinya file_id

	checkMu  sync.Mutex
	checkAt  time.Time
	checkErr error
}

type cachedPath struct {
	path    string
	expires time.Time
}

// metadata disimpan per part. file_id hanya berlaku untuk bot yang membuatnya,
// jadi ID bot (bagian token yang tidak rahasia) ikut dicatat.
type metadata struct {
	BotID     string `json:"bot_id"`
	ChatID    int64  `json:"chat_id"`
	MessageID int64  `json:"message_id"`
	FileID    string `json:"file_id"`
}

func New(opts Options) (*Driver, error) {
	botID, _, ok := strings.Cut(opts.Token, ":")
	if !ok || botID == "" {
		return nil, errors.New("format token bot telegram salah")
	}
	if opts.PartSize <= 0 {
		return nil, errors.New("ukuran part telegram harus positif")
	}
	return &Driver{
		client:    newClient(opts.APIURL, opts.Token, opts.SendInterval),
		botID:     botID,
		channelID: opts.ChannelID,
		partSize:  opts.PartSize,
		log:       opts.Log,
		paths:     map[string]cachedPath{},
	}, nil
}

func (d *Driver) Name() string { return "telegram" }

func (d *Driver) Save(ctx context.Context, _ string, r io.ReaderAt, size int64) ([]domain.Part, error) {
	var parts []domain.Part
	for offset := int64(0); offset < size; offset += d.partSize {
		section := io.NewSectionReader(r, offset, min(d.partSize, size-offset))
		part, sent, err := d.sendPart(ctx, len(parts), section)
		if sent {
			parts = append(parts, part)
		}
		if err != nil {
			return nil, d.rollback(ctx, parts, fmt.Errorf("mengirim part %d: %w", part.Index, err))
		}
	}
	return parts, nil
}

// sendPart mengirim satu part. sent bernilai true kalau pesannya sudah ada di
// channel, termasuk saat hasilnya ternyata tidak bisa dipakai.
func (d *Driver) sendPart(ctx context.Context, index int, section *io.SectionReader) (part domain.Part, sent bool, err error) {
	part = domain.Part{Index: index, Size: section.Size()}
	sum := sha256.New()
	n, err := io.Copy(sum, section)
	if err != nil {
		return part, false, err
	}
	if n != part.Size {
		return part, false, fmt.Errorf("terbaca %d byte, seharusnya %d byte", n, part.Size)
	}
	part.SHA256 = hex.EncodeToString(sum.Sum(nil))

	msg, err := d.client.sendDocument(ctx, d.channelID, fmt.Sprintf("part-%d.bin", index), section, func(err error) {
		// Koneksi putus sebelum ada jawaban. Kalau pesannya ternyata terkirim, ID-nya
		// tidak pernah diketahui.
		d.log.WarnContext(ctx, "hasil kiriman ke Telegram tidak pasti, mungkin ada pesan yatim di channel",
			"part", index, "size", part.Size, "error", err)
	})
	if err != nil {
		return part, false, err
	}

	meta := metadata{BotID: d.botID, ChatID: d.channelID, MessageID: msg.MessageID}
	if msg.Document != nil {
		meta.FileID = msg.Document.FileID
	}
	if part.Metadata, err = json.Marshal(meta); err != nil {
		return part, false, err
	}
	switch {
	case meta.FileID == "":
		return part, true, errors.New("telegram tidak menyimpan kiriman sebagai dokumen")
	case msg.Document.FileSize != 0 && msg.Document.FileSize != part.Size:
		return part, true, fmt.Errorf("telegram mencatat %d byte, seharusnya %d byte", msg.Document.FileSize, part.Size)
	}
	return part, true, nil
}

// rollback menghapus part yang terlanjur terkirim. Pembersihan tetap jalan
// walaupun upload dibatalkan.
func (d *Driver) rollback(ctx context.Context, parts []domain.Part, cause error) error {
	if len(parts) == 0 {
		return cause
	}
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
// yang gagal karena gangguan sementara.
func (d *Driver) deleteParts(ctx context.Context, parts []domain.Part) (rejected, unfinished []domain.Part, err error) {
	var errs []error
	for _, part := range parts {
		var meta metadata
		err := json.Unmarshal(part.Metadata, &meta)
		if err == nil {
			err = d.client.deleteMessage(ctx, meta.ChatID, meta.MessageID)
		}
		if err == nil {
			d.forgetPath(meta.FileID)
			continue
		}
		errs = append(errs, fmt.Errorf("pesan %d: %w", meta.MessageID, err))
		if _, answered := errors.AsType[*apiError](err); answered && !errors.Is(err, domain.ErrStorageUnavailable) {
			rejected = append(rejected, part)
		} else {
			unfinished = append(unfinished, part)
		}
	}
	return rejected, unfinished, errors.Join(errs...)
}

// Check memastikan token valid dan bot bisa melihat channel.
func (d *Driver) Check(ctx context.Context) error {
	d.checkMu.Lock()
	defer d.checkMu.Unlock()
	if time.Since(d.checkAt) < checkLifetime {
		return d.checkErr
	}
	// Hasilnya dipakai bersama, jadi klien yang memutus koneksi tidak boleh
	// membuatnya gagal.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	d.checkErr = d.client.getChat(ctx, d.channelID)
	d.checkAt = time.Now()
	return d.checkErr
}

// Open langsung membuka part pertama supaya kegagalan ketahuan sebelum ada byte
// yang dikirim ke pengunjung. Part berikutnya dibuka saat dibutuhkan.
func (d *Driver) Open(ctx context.Context, parts []domain.Part, offset, length int64) (io.ReadCloser, error) {
	slices, err := storage.Select(parts, offset, length)
	if err != nil {
		return nil, err
	}
	first, err := d.openSlice(ctx, slices[0])
	if err != nil {
		return nil, err
	}
	return &rangeReader{ctx: ctx, driver: d, current: first, rest: slices[1:]}, nil
}

func (d *Driver) openSlice(ctx context.Context, s storage.Slice) (*sliceReader, error) {
	fail := func(err error) (*sliceReader, error) {
		return nil, fmt.Errorf("mengambil part %d: %w", s.Part.Index, err)
	}
	var meta metadata
	if err := json.Unmarshal(s.Part.Metadata, &meta); err != nil {
		return fail(err)
	}
	if meta.BotID != d.botID {
		return fail(fmt.Errorf("file dibuat oleh bot %s, sedangkan bot yang aktif %s", meta.BotID, d.botID))
	}

	var body io.ReadCloser
	refreshed := false
	err := d.client.retry(ctx, func() error {
		for {
			path, err := d.path(ctx, meta.FileID)
			if err != nil {
				return err
			}
			body, err = d.client.download(ctx, path)
			if err == nil || temporary(err) || refreshed {
				return err
			}
			// Path ditolak, kemungkinan kedaluwarsa. Minta yang baru satu kali.
			refreshed = true
			d.forgetPath(meta.FileID)
		}
	})
	if err != nil {
		return fail(err)
	}

	r := &sliceReader{body: body, hash: sha256.New(), slice: s, left: s.Offset + s.Length}
	if _, err := io.CopyN(io.Discard, r, s.Offset); err != nil {
		r.Close()
		return fail(err)
	}
	return r, nil
}

func (d *Driver) path(ctx context.Context, fileID string) (string, error) {
	d.pathMu.Lock()
	cached, ok := d.paths[fileID]
	d.pathMu.Unlock()
	if ok && time.Now().Before(cached.expires) {
		return cached.path, nil
	}
	path, err := d.client.getFile(ctx, fileID)
	if err != nil {
		return "", err
	}
	d.pathMu.Lock()
	defer d.pathMu.Unlock()
	if len(d.paths) >= maxCachedPaths {
		clear(d.paths)
	}
	d.paths[fileID] = cachedPath{path: path, expires: time.Now().Add(pathLifetime)}
	return path, nil
}

func (d *Driver) forgetPath(fileID string) {
	d.pathMu.Lock()
	defer d.pathMu.Unlock()
	delete(d.paths, fileID)
}

// sliceReader membaca satu part dari awal sampai akhir potongan yang diminta.
// Kalau terbaca sampai ujung part, hash-nya ikut dicocokkan.
type sliceReader struct {
	body  io.ReadCloser
	hash  hash.Hash
	slice storage.Slice
	left  int64
}

func (r *sliceReader) Read(p []byte) (int, error) {
	if r.left == 0 {
		return 0, io.EOF
	}
	n, err := r.body.Read(p[:min(int64(len(p)), r.left)])
	r.hash.Write(p[:n])
	r.left -= int64(n)
	if r.left > 0 {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return n, err
	}
	if r.slice.Offset+r.slice.Length == r.slice.Part.Size &&
		hex.EncodeToString(r.hash.Sum(nil)) != r.slice.Part.SHA256 {
		return n, fmt.Errorf("hash part %d tidak cocok", r.slice.Part.Index)
	}
	return n, nil
}

func (r *sliceReader) Close() error { return r.body.Close() }

type rangeReader struct {
	ctx     context.Context
	driver  *Driver
	current *sliceReader
	rest    []storage.Slice
	err     error
}

func (r *rangeReader) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	for {
		n, err := r.current.Read(p)
		if err != io.EOF {
			r.err = err
			return n, err
		}
		if len(r.rest) == 0 {
			r.err = io.EOF
			return n, io.EOF
		}
		next, err := r.driver.openSlice(r.ctx, r.rest[0])
		if err != nil {
			r.err = err
			return n, err
		}
		r.current.Close()
		r.current, r.rest = next, r.rest[1:]
	}
}

func (r *rangeReader) Close() error { return r.current.Close() }
