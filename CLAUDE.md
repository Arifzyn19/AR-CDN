# Aturan Proyek: CDN Pribadi

## Konteks

CDN pribadi untuk satu pemilik. Isinya gambar dan video kecil. File asli disimpan di channel Telegram privat, dan bisa disalin ke storage S3 kedua (AWS S3, Cloudflare R2, atau Backblaze B2). Pengunjung hanya mengakses domain milik sendiri dan tidak pernah melihat URL Telegram atau S3.

## Stack

- Backend: Go versi stabil terbaru, router Chi
- Database: SQLite mode WAL, memakai driver pure Go supaya hasil build tetap satu binary tanpa CGO
- Panel: React, Vite, TypeScript, Tailwind, ikon Lucide React, hasil build ditanam ke binary Go
- Deploy: satu binary di VPS lewat systemd, Nginx di depan, DNS Cloudflare

## Arsitektur

- Pisahkan lapisan HTTP, service, repository, dan storage.
- Storage adalah interface dengan operasi simpan, ambil, hapus, dan cek kesehatan. Service tidak boleh tahu driver mana yang dipakai.
- Satu file punya satu atau lebih replika. Satu replika berada di satu driver dan terdiri dari satu atau lebih part berurutan. Ukuran part ditentukan per driver.
- Metadata khusus driver, misalnya `file_id` dan `message_id`, disimpan per part.

## Batas

- Ukuran maksimal per file default 50 MB, bisa diatur lewat env.
- Ukuran part Telegram default 19 MB, karena Bot API publik hanya mengizinkan download sampai 20 MB.

## Aturan keamanan

- Token bot, kunci S3, dan hash password hanya dari env. API token hanya disimpan sebagai hash di database dan ditampilkan sekali saat dibuat.
- Token bot, kunci S3, API token, dan password jangan pernah masuk ke log, respons, pesan error, atau git. Satu-satunya pengecualian: API token baru ditampilkan sekali saat dibuat.
- URL download Telegram memuat token bot. Perlakukan sebagai rahasia, termasuk saat membungkus error dari HTTP client.
- Tipe file ditentukan dari isi file, bukan ekstensi atau header kiriman klien.
- Tipe yang diizinkan: JPEG, PNG, WebP, GIF, AVIF, MP4, WebM. SVG dan HTML ditolak karena bisa memuat script.

## Aturan kerja

- Cek dokumentasi resmi terbaru sebelum memakai library atau API eksternal. Jangan mengandalkan ingatan untuk limit dan parameter.
- Stream data. Jangan memuat file utuh ke memori.
- Kerjakan hanya phase yang diminta.
- Setiap phase punya test, dan semua test harus lolos sebelum dinyatakan selesai.
- Test tidak boleh memanggil Telegram atau S3 asli. Pakai server tiruan.
