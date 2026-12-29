# Prompt phase berikutnya

Salinan asli dari prompt kit. Phase 0 sampai 6 sudah selesai. Kerjakan satu phase per sesi, lalu commit.

## Phase 6: Salinan kedua di S3 (selesai)

Rencana awalnya memakai Discord. Pemilik menggantinya dengan storage S3 (AWS S3, Cloudflare R2, Backblaze B2) pada 2026-12-29. Cara pakainya ada di [README](../README.md#salinan-kedua-di-s3).

---

## Phase 7 (opsional): Optimasi gambar

```
Baca CLAUDE.md, lalu kerjakan Phase 7.

TUJUAN
Gambar bisa diminta dalam ukuran dan format yang lebih ringan.

TASK
1. Bandingkan libvips lewat binding Go dengan pemanggilan binary vips terpisah. Jelaskan dampaknya ke CGO dan deploy, lalu tunggu pilihan saya.
2. Sediakan beberapa preset lebar dan format WebP. Jangan menerima ukuran bebas dari URL.
3. Simpan hasil di cache disk saja, karena bisa dibuat ulang dari file asli.
4. Pakai varian kecil untuk grid panel.
5. Hapus metadata lokasi dari varian, dan terapkan orientasi EXIF sebelum metadata dibuang.

ATURAN
- Batasi jumlah proses bersamaan dan dimensi piksel supaya VPS tidak kehabisan memori.
- File asli tidak pernah diubah. GIF animasi disajikan apa adanya.

SELESAI KALAU
- Grid panel terasa jauh lebih ringan, dan foto dari HP tampil dengan orientasi benar.
```
