// Package media menentukan tipe file dari isinya.
package media

import (
	"bytes"
	"encoding/binary"
	"slices"
)

// SniffLen adalah jumlah byte awal yang cukup untuk Detect.
const SniffLen = 4096

// Brand utama ISO BMFF yang diterima sebagai MP4. QuickTime (qt), audio (M4A),
// dan HEIC sengaja tidak ada di sini.
var mp4Brands = []string{
	"isom", "iso2", "iso3", "iso4", "iso5", "iso6", "iso7", "iso8", "iso9",
	"mp41", "mp42", "avc1", "dash", "MSNV", "M4V ", "M4VH", "M4VP",
}

var extensions = map[string]string{
	"image/jpeg": "jpg",
	"image/png":  "png",
	"image/gif":  "gif",
	"image/webp": "webp",
	"image/avif": "avif",
	"video/mp4":  "mp4",
	"video/webm": "webm",
}

// Extension mengembalikan ekstensi URL, tanpa titik, untuk MIME hasil Detect.
func Extension(mime string) string { return extensions[mime] }

// Detect mengembalikan MIME kalau head adalah awal dari tipe yang diizinkan.
func Detect(head []byte) (mime string, ok bool) {
	switch {
	case bytes.HasPrefix(head, []byte("\xff\xd8\xff")):
		return "image/jpeg", true
	case bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png", true
	case bytes.HasPrefix(head, []byte("GIF87a")), bytes.HasPrefix(head, []byte("GIF89a")):
		return "image/gif", true
	case len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP":
		return "image/webp", true
	case len(head) >= 16 && string(head[4:8]) == "ftyp":
		return detectISO(head)
	case isWebM(head):
		return "video/webm", true
	}
	return "", false
}

// detectISO membaca box ftyp: ukuran, "ftyp", brand utama, versi minor, lalu
// daftar brand yang kompatibel.
func detectISO(head []byte) (string, bool) {
	size := int64(binary.BigEndian.Uint32(head))
	if size < 16 || size%4 != 0 {
		return "", false
	}
	box := head[:min(size, int64(len(head)))]
	major := string(box[8:12])

	isAVIF := func(brand string) bool { return brand == "avif" || brand == "avis" }
	if isAVIF(major) {
		return "image/avif", true
	}
	if major == "mif1" || major == "msf1" || major == "miaf" {
		for i := 16; i+4 <= len(box); i += 4 {
			if isAVIF(string(box[i : i+4])) {
				return "image/avif", true
			}
		}
		return "", false
	}
	if slices.Contains(mp4Brands, major) {
		return "video/mp4", true
	}
	return "", false
}

// isWebM membaca header EBML dan memastikan DocType-nya "webm", karena
// Matroska (MKV) memakai header yang sama.
func isWebM(head []byte) bool {
	rest, ok := bytes.CutPrefix(head, []byte{0x1a, 0x45, 0xdf, 0xa3})
	if !ok {
		return false
	}
	size, n := ebmlNumber(rest, false)
	if n == 0 {
		return false
	}
	rest = rest[n:]
	rest = rest[:min(size, uint64(len(rest)))]

	for len(rest) > 0 {
		id, n := ebmlNumber(rest, true)
		if n == 0 {
			return false
		}
		rest = rest[n:]
		size, n := ebmlNumber(rest, false)
		if n == 0 || size > uint64(len(rest)-n) {
			return false
		}
		data := rest[n : n+int(size)]
		if id == 0x4282 { // DocType
			return string(bytes.TrimRight(data, "\x00")) == "webm"
		}
		rest = rest[n+int(size):]
	}
	return false
}

// ebmlNumber membaca bilangan berpanjang variabel. Bit penanda panjang tetap
// disertakan untuk ID, dan dibuang untuk ukuran. n bernilai 0 kalau tidak valid.
func ebmlNumber(b []byte, keepMarker bool) (value uint64, n int) {
	if len(b) == 0 || b[0] == 0 {
		return 0, 0
	}
	n = 1
	for mask := byte(0x80); b[0]&mask == 0; mask >>= 1 {
		n++
	}
	if len(b) < n {
		return 0, 0
	}
	first := b[0]
	if !keepMarker {
		first &= byte(0xff >> n)
	}
	value = uint64(first)
	for _, c := range b[1:n] {
		value = value<<8 | uint64(c)
	}
	return value, n
}
