package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
)

// OpenSlice membuka satu part dari byte pertamanya.
type OpenSlice func(Slice) (io.ReadCloser, error)

// OpenSlices menyambung beberapa potongan menjadi satu pembaca. Part pertama
// langsung dibuka supaya kegagalan ketahuan sebelum ada byte yang dikirim ke
// pengunjung. Part berikutnya dibuka saat dibutuhkan.
func OpenSlices(slices []Slice, open OpenSlice) (io.ReadCloser, error) {
	first, err := openPart(slices[0], open)
	if err != nil {
		return nil, err
	}
	return &rangeReader{open: open, current: first, rest: slices[1:]}, nil
}

func openPart(s Slice, open OpenSlice) (*sliceReader, error) {
	body, err := open(s)
	if err == nil {
		r := &sliceReader{body: body, hash: sha256.New(), slice: s, left: s.Offset + s.Length}
		if _, err = io.CopyN(io.Discard, r, s.Offset); err == nil {
			return r, nil
		}
		r.Close()
	}
	return nil, fmt.Errorf("mengambil part %d: %w", s.Part.Index, err)
}

// sliceReader membaca satu part dari awal sampai akhir potongan yang diminta.
// Kalau terbaca sampai ujung part, hash-nya ikut dicocokkan.
type sliceReader struct {
	body  io.ReadCloser
	hash  hash.Hash
	slice Slice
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
	open    OpenSlice
	current *sliceReader
	rest    []Slice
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
		next, err := openPart(r.rest[0], r.open)
		if err != nil {
			r.err = err
			return n, err
		}
		r.current.Close()
		r.current, r.rest = next, r.rest[1:]
	}
}

func (r *rangeReader) Close() error { return r.current.Close() }
