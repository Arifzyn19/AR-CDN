# AR CDN

CDN pribadi untuk gambar dan video kecil. Saat ini baru tersedia API untuk mengelola file dengan storage lokal. Aturan proyek ada di [CLAUDE.md](CLAUDE.md).

Versi lama (Node/Express, 2.1.0) ada di commit `cdd3f8c`.

## Menjalankan

Butuh Go 1.27 atau lebih baru.

```bash
cp .env.example .env
set -a; . ./.env; set +a

make build
./bin/arcdn token create -name laptop   # simpan token yang tampil
./bin/arcdn serve
```

Untuk pengembangan, `make dev` memuat `.env` dan menjalankan server langsung dari kode. `make test` menjalankan semua test.

Aplikasi hanya membaca environment, tidak membuka `.env` sendiri. Daftar pengaturannya ada di [.env.example](.env.example).

## API token

```bash
./bin/arcdn token create -name NAMA
./bin/arcdn token list
./bin/arcdn token revoke ID
```

Token hanya ditampilkan sekali. Database cuma menyimpan hash-nya. Pencabutan langsung berlaku tanpa restart.

## API

Semua endpoint kecuali `/healthz` butuh header `Authorization: Bearer TOKEN`.

| Metode | Alamat | Fungsi |
|---|---|---|
| POST | `/api/v1/files` | Upload satu file lewat field multipart `file` |
| GET | `/api/v1/files?q=&page=&per_page=` | Daftar file terbaru, dengan pencarian nama |
| GET | `/api/v1/files/{id}` | Detail file |
| DELETE | `/api/v1/files/{id}` | Hapus file |
| GET | `/healthz` | Cek database dan storage |

```bash
curl -H "Authorization: Bearer $TOKEN" -F file=@foto.jpg http://127.0.0.1:8080/api/v1/files
```

- File baru menghasilkan status 201. File dengan isi yang sama menghasilkan 200, `"duplicate": true`, dan data file yang lama.
- Tipe yang diterima: JPEG, PNG, WebP, GIF, AVIF, MP4, dan WebM. Tipe dibaca dari isi file, jadi mengganti ekstensi tidak berpengaruh. MOV dan HEIC ditolak.
- `per_page` maksimal 100, default 50.

Semua error memakai format yang sama:

```json
{"error": {"code": "file_not_found", "message": "File tidak ditemukan.", "request_id": "..."}}
```

`request_id` juga ada di header `X-Request-ID` dan di log.
