# AR CDN

CDN pribadi untuk gambar dan video kecil. File disimpan di disk lokal atau channel Telegram privat, dan disajikan lewat domain sendiri dengan cache di disk. File dikelola lewat panel web atau API. Aturan proyek ada di [CLAUDE.md](CLAUDE.md).

Versi lama (Node/Express, 2.1.0) ada di commit `cdd3f8c`.

## Menjalankan

Butuh Go 1.27 dan Node.js 22.12, atau yang lebih baru. Node hanya dipakai saat build. Hasilnya satu binary yang sudah memuat panel.

```bash
cp .env.example .env
make build
./bin/arcdn password    # salin hasilnya ke .env

set -a; . ./.env; set +a
./bin/arcdn serve
```

Panel terbuka di alamat `ARCDN_ADDR`, secara default http://127.0.0.1:8080.

Untuk pengembangan, `make dev` memuat `.env` dan menjalankan server langsung dari kode. `make test` menjalankan semua test. Untuk mengubah panel, jalankan juga `npm run dev` di folder `web`, lalu buka alamat yang tampil.

Aplikasi hanya membaca environment, tidak membuka `.env` sendiri. Daftar pengaturannya ada di [.env.example](.env.example).

## Panel

Panel hanya bisa dipakai lewat HTTPS atau localhost, karena cookie login ditandai `Secure`. Membukanya dari HP lewat alamat LAN seperti `http://192.168.1.5:8080` tidak akan bisa login.

- Sesi berlaku 30 hari. Mengganti `ARCDN_PANEL_PASSWORD_HASH` lalu me-restart server mengeluarkan semua perangkat.
- Setelah 5 percobaan login yang gagal, alamat IP itu ditahan sampai 15 menit. Restart server mengosongkan hitungannya.
- File diunggah ke folder yang sedang dibuka. File dengan isi yang sudah ada tidak disimpan ulang dan tetap di folder asalnya.
- Menghapus folder tidak menghapus file di dalamnya.

## API token

Token bisa dibuat dan dicabut dari halaman Pengaturan di panel, atau lewat perintah:

```bash
./bin/arcdn token create -name NAMA
./bin/arcdn token list
./bin/arcdn token revoke ID
```

Token hanya ditampilkan sekali. Database cuma menyimpan hash-nya. Pencabutan langsung berlaku tanpa restart.

## Penyajian file

Akses pertama mengambil file dari storage, mencocokkan hash, lalu menyimpannya di cache. Akses berikutnya dibaca dari cache dan tetap jalan walaupun storage mati. Untuk video besar, akses pertama perlu menunggu seluruh file selesai diambil.

Video mendukung `Range`, jadi bisa di-seek. Browser dan CDN boleh menyimpan file selama satu tahun, karena isi sebuah URL tidak pernah berubah.

> **Menghapus file tidak menariknya dari cache orang lain.** Server langsung berhenti menyajikannya, tapi salinan di browser pengunjung dan di Cloudflare bisa bertahan sampai satu tahun. Untuk Cloudflare, lakukan purge pada URL-nya.

## Penyimpanan di Telegram

1. Buat bot lewat @BotFather.
2. Buat channel privat, lalu jadikan bot sebagai admin dengan izin memposting dan menghapus pesan.
3. Isi di `.env`:

   ```bash
   ARCDN_STORAGE_DRIVER=telegram
   ARCDN_TELEGRAM_BOT_TOKEN=...
   ARCDN_TELEGRAM_CHANNEL_ID=-100...
   ```

4. Jalankan ulang server. `/healthz` menghasilkan 200 kalau token valid dan bot bisa melihat channel. Izin memposting baru terbukti saat upload pertama.

> **Jangan mengganti bot.** `file_id` hanya berlaku untuk bot yang membuatnya. Kalau bot diganti atau dihapus, semua file lama tidak bisa diambil lagi, meskipun pesannya masih ada di channel. Membuat token baru untuk bot yang sama tidak masalah.

Jangan menghapus pesan di channel secara manual, karena isi file ada di sana. Database juga harus dijaga: tanpa `file_id` di dalamnya, file tidak bisa disusun kembali.

File yang sudah tersimpan di disk lokal tetap di sana saat driver diganti, dan tetap bisa diakses.

### Memeriksa isi file

```bash
./bin/arcdn verify ID [ID...]
```

Perintah ini mengunduh file dari storage dan mencocokkan hash-nya.

### Sisa file yang gagal dihapus

Telegram bisa menolak penghapusan, misalnya untuk pesan yang lebih tua dari 48 jam. File tetap hilang dari CDN, tapi pesannya dicatat untuk ditinjau dan respons hapus berisi `"needs_review"`.

```bash
./bin/arcdn review list       # daftar sisa beserta message_id
./bin/arcdn review retry      # coba hapus lagi
./bin/arcdn review done ID    # tandai beres setelah dihapus manual
```

Kalau koneksi putus tepat saat mengirim, ada kemungkinan pesan terkirim tanpa diketahui ID-nya. Kejadian ini hanya muncul di log sebagai "mungkin ada pesan yatim di channel".

## API

Semua endpoint di bawah kecuali `/f/` dan `/healthz` butuh header `Authorization: Bearer TOKEN`. API token tidak bisa dipakai untuk membuat token lain atau membuka pengaturan panel.

| Metode | Alamat | Fungsi |
|---|---|---|
| POST | `/api/v1/files` | Upload satu file lewat field multipart `file`. Folder dipilih dengan `?folder_id=` |
| GET | `/api/v1/files?q=&page=&per_page=` | Daftar file terbaru, dengan pencarian nama. Filter: `type=image` atau `video`, `folder=ID` atau `none` |
| PATCH | `/api/v1/files` | Pindahkan file: `{"ids": [...], "folder_id": ID atau null}` |
| GET | `/api/v1/files/{id}` | Detail file |
| DELETE | `/api/v1/files/{id}` | Hapus file |
| GET, POST | `/api/v1/folders` | Daftar folder, atau buat folder: `{"name": "..."}` |
| PATCH, DELETE | `/api/v1/folders/{id}` | Ganti nama atau hapus folder |
| GET, HEAD | `/f/{id}.{ekstensi}` | Isi file, tanpa token |
| GET | `/healthz` | Cek database dan storage |

```bash
curl -H "Authorization: Bearer $TOKEN" -F file=@foto.jpg http://127.0.0.1:8080/api/v1/files
```

- File baru menghasilkan status 201. File dengan isi yang sama menghasilkan 200, `"duplicate": true`, dan data file yang lama.
- Tipe yang diterima: JPEG, PNG, WebP, GIF, AVIF, MP4, dan WebM. Tipe dibaca dari isi file, jadi mengganti ekstensi tidak berpengaruh. MOV dan HEIC ditolak.
- Setiap file punya `url` publik yang disusun dari `ARCDN_IMAGE_BASE_URL` atau `ARCDN_VIDEO_BASE_URL`.
- `per_page` maksimal 100, default 50.
- Hapus menghasilkan 204, atau 200 dengan `{"needs_review": N}` kalau ada N part yang tertinggal di storage.
- Status 503 dengan kode `storage_unavailable` berarti gangguan sementara. Request boleh diulang.

Semua error memakai format yang sama:

```json
{"error": {"code": "file_not_found", "message": "File tidak ditemukan.", "request_id": "..."}}
```

`request_id` juga ada di header `X-Request-ID` dan di log.
