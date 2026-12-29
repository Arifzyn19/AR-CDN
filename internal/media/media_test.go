package media

import "testing"

func TestDetect(t *testing.T) {
	ebml := func(docType string) string {
		return "\x1a\x45\xdf\xa3\x8b\x42\x86\x81\x01\x42\x82\x84" + docType
	}
	tests := []struct{ name, head, want string }{
		{"jpeg", "\xff\xd8\xff\xe0", "image/jpeg"},
		{"png", "\x89PNG\r\n\x1a\n", "image/png"},
		{"gif", "GIF89a", "image/gif"},
		{"webp", "RIFF\x00\x00\x00\x00WEBPVP8 ", "image/webp"},
		{"avif", "\x00\x00\x00\x14ftypavif\x00\x00\x00\x00mif1", "image/avif"},
		{"avif brand kompatibel", "\x00\x00\x00\x18ftypmif1\x00\x00\x00\x00miafavif", "image/avif"},
		{"mp4", "\x00\x00\x00\x14ftypisom\x00\x00\x02\x00mp41", "video/mp4"},
		{"webm", ebml("webm"), "video/webm"},

		{"kosong", "", ""},
		{"html", "<!DOCTYPE html><script>alert(1)</script>", ""},
		{"svg", `<svg xmlns="http://www.w3.org/2000/svg"/>`, ""},
		{"wav", "RIFF\x00\x00\x00\x00WAVEfmt ", ""},
		{"heic", "\x00\x00\x00\x18ftypheic\x00\x00\x00\x00mif1heic", ""},
		{"heif tanpa avif", "\x00\x00\x00\x14ftypmif1\x00\x00\x00\x00heic", ""},
		{"brand avif di luar box ftyp", "\x00\x00\x00\x14ftypmif1\x00\x00\x00\x00heicavif", ""},
		{"quicktime", "\x00\x00\x00\x14ftypqt  \x00\x00\x00\x00qt  ", ""},
		{"m4a", "\x00\x00\x00\x14ftypM4A \x00\x00\x00\x00isom", ""},
		{"mkv", "\x1a\x45\xdf\xa3\x8f\x42\x86\x81\x01\x42\x82\x88matroska", ""},
		{"ebml terpotong", "\x1a\x45\xdf\xa3\x8b\x42\x82\x84we", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := Detect([]byte(tt.head))
			if ok && Extension(got) == "" {
				t.Errorf("%s tidak punya ekstensi", got)
			}
			if got != tt.want || ok != (tt.want != "") {
				t.Fatalf("Detect = %q, %v; harusnya %q", got, ok, tt.want)
			}
		})
	}
}

func FuzzDetect(f *testing.F) {
	f.Add([]byte("\x1a\x45\xdf\xa3\x01\xff\xff\xff\xff\xff\xff\xff\x42\x82\x84webm"))
	f.Add([]byte("\x00\x00\x00\x14ftypmif1\x00\x00\x00\x00heic"))
	f.Fuzz(func(_ *testing.T, b []byte) { Detect(b) }) // tidak boleh panic
}
