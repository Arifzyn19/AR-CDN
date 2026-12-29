# AR CDN

CDN pribadi untuk gambar dan video kecil. File disimpan di disk lokal atau channel Telegram privat, dan disajikan lewat domain sendiri dengan cache di disk. File dikelola lewat panel web atau API. Aturan proyek ada di [CLAUDE.md](CLAUDE.md).

- Mencoba di komputer sendiri: [Menjalankan](#menjalankan)
- Memasang lewat Claude Code di VPS: [docs/pasang-di-vps.md](docs/pasang-di-vps.md). Daftar tugas: [TODO.md](TODO.md)
- Memasang di server: [Instalasi di VPS](#instalasi-di-vps), [Update](#update), [Backup](#backup), [Pemulihan](#pemulihan)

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

## Instalasi di VPS

Contoh ini memakai Ubuntu 24.04 dan tiga subdomain. Ganti `cdn.example.com`, `img.example.com`, `vid.example.com`, dan `USER@VPS` dengan milikmu.

### 1. DNS

Buat tiga record A ke IP VPS di Cloudflare. **Semuanya DNS only dulu** sampai langkah 5 selesai.

| Subdomain | Isi | Proxy akhir |
|---|---|---|
| `cdn` | Panel dan API | DNS only |
| `img` | Gambar | Proxied |
| `vid` | Video | DNS only |

Video tetap DNS only karena Cloudflare membatasi penyajian video dari origin di luar layanannya. IP VPS jadi terlihat dari subdomain itu. Jangan menambah record AAAA kalau VPS tidak punya IPv6.

### 2. Kirim rilis ke VPS

Di komputer sendiri. Untuk VPS ARM, ganti `amd64` dengan `arm64`.

```bash
GOOS=linux GOARCH=amd64 make build
ssh USER@VPS mkdir -p arcdn-release
scp -r bin/arcdn deploy .env.example USER@VPS:arcdn-release/
```

Langkah berikutnya dijalankan di VPS, dari folder `arcdn-release`.

### 3. Siapkan sistem dan konfigurasi

```bash
sudo apt install nginx certbot rclone curl
sudo useradd --system --home-dir /var/lib/arcdn --shell /usr/sbin/nologin arcdn
sudo install -d -m 700 /etc/arcdn
sudo install -m 600 .env.example /etc/arcdn/arcdn.env
sudo install -m 755 deploy/arcdn-cli /usr/local/bin/arcdn
sudo install -m 644 deploy/systemd/* /etc/systemd/system/
sudo systemctl daemon-reload

./arcdn password        # hasilnya untuk ARCDN_PANEL_PASSWORD_HASH
sudo nano /etc/arcdn/arcdn.env
```

Yang harus diubah di `/etc/arcdn/arcdn.env`:

| Env | Nilai |
|---|---|
| `ARCDN_DATA_DIR` | `/var/lib/arcdn` |
| `ARCDN_PANEL_PASSWORD_HASH` | Hasil `./arcdn password`, lengkap dengan kutip tunggalnya |
| `ARCDN_IMAGE_BASE_URL` | `https://img.example.com` |
| `ARCDN_VIDEO_BASE_URL` | `https://vid.example.com` |
| `ARCDN_TRUSTED_PROXIES` | `127.0.0.1`. Tanpa ini semua pengunjung terlihat sebagai satu IP dan ikut tertahan saat ada yang salah password |
| `ARCDN_STORAGE_DRIVER` dan `ARCDN_TELEGRAM_*` | Lihat [Penyimpanan di Telegram](#penyimpanan-di-telegram) |

Penjelasan env lain ada di [.env.example](.env.example). Kalau `ARCDN_MAX_FILE_SIZE_MB` diubah, ubah juga `client_max_body_size` di konfigurasi Nginx menjadi 1 MB lebih besar. Kalau `ARCDN_SHUTDOWN_TIMEOUT` dinaikkan, naikkan juga `TimeoutStopSec` di `arcdn.service`.

### 4. Pasang aplikasi

```bash
sudo ./deploy/deploy.sh ./arcdn
sudo systemctl enable arcdn     # hidup lagi setelah reboot
```

### 5. Sertifikat dan Nginx

Sertifikat diambil lewat situs bawaan Nginx, jadi urutannya jangan ditukar.

```bash
sudo certbot certonly --webroot -w /var/www/html --cert-name arcdn \
  -d cdn.example.com -d img.example.com -d vid.example.com \
  --deploy-hook "systemctl reload nginx"

sudo install -m 644 deploy/nginx/arcdn-proxy.conf deploy/nginx/arcdn-cloudflare.conf /etc/nginx/snippets/
sed 's/cdn\.example\.com/cdn.DOMAINMU/; s/img\.example\.com/img.DOMAINMU/; s/vid\.example\.com/vid.DOMAINMU/' \
  deploy/nginx/arcdn.conf | sudo tee /etc/nginx/sites-available/arcdn >/dev/null
sudo rm /etc/nginx/sites-enabled/default
sudo ln -s /etc/nginx/sites-available/arcdn /etc/nginx/sites-enabled/
sudo nginx -t && sudo systemctl reload nginx
```

Setelah `https://img.example.com/` menjawab 404 dari Nginx, nyalakan proxy untuk `img` di Cloudflare dan pastikan mode SSL/TLS adalah **Full (strict)**.

Subdomain gambar dan video hanya melayani `/f/`. Panel, API, dan `/healthz` menjawab 404 di sana. Firewall cukup membuka port 22, 80, dan 443, karena aplikasi hanya mendengarkan di `127.0.0.1`.

### 6. Periksa

```bash
systemctl status arcdn
curl -i https://cdn.example.com/healthz
sudo reboot     # setelah menyala, buka panel lagi
```

Perintah di server memakai `sudo arcdn ...`, misalnya `sudo arcdn token list`. Log dibaca dengan `journalctl -u arcdn`.

Setelah itu siapkan [Backup](#backup). Tanpa backup, kehilangan VPS berarti kehilangan semua file, karena isi channel Telegram tidak bisa disusun kembali tanpa database.

## Update

```bash
# di komputer sendiri
git pull && GOOS=linux GOARCH=amd64 make build
scp -r bin/arcdn deploy .env.example USER@VPS:arcdn-release/

# di VPS
cd arcdn-release && sudo ./deploy/deploy.sh ./arcdn
```

Skrip memeriksa binary dan konfigurasi sebelum menyentuh server, lalu mengganti binary dan menunggu `/healthz` sampai 60 detik. Kalau gagal, versi sebelumnya dipasang lagi. Kalau versi baru sudah mengubah skema database, database dari sebelum deploy ikut dikembalikan, dan file yang diunggah selama percobaan itu hilang dari daftar.

`/healthz` juga memeriksa Telegram, jadi deploy saat Telegram bermasalah akan dibatalkan. Coba lagi setelah normal.

Skrip deploy hanya mengganti binary. Kalau isi `deploy/systemd` atau `deploy/nginx` berubah, pasang ulang seperti di langkah 3 dan 5.

## Backup

Setiap malam database disalin dengan `VACUUM INTO`, yang aman saat server aktif, lalu dikompres, dienkripsi dengan [age](https://age-encryption.org), dan dikirim ke luar VPS lewat rclone. Server menyimpan 14 versi terakhir. Tujuan di luar menyimpan 90 hari.

> **Yang dibackup hanya metadata.** Isi file ada di Telegram. Kalau memakai driver `local`, isi file ada di `/var/lib/arcdn/storage` dan **tidak** ikut dibackup.

### Menyiapkan

1. Buat kunci di komputer sendiri. Kalau komputermu bukan Linux, jalankan `make build` tanpa `GOOS` dulu:

   ```bash
   ./bin/arcdn backup key
   ```

   > **Kunci rahasia tidak boleh hanya ada di VPS.** Simpan baris `AGE-SECRET-KEY-PQ-...` di password manager, ditambah satu salinan di tempat lain. VPS tidak membutuhkannya. Kalau kunci ini hilang, semua backup tidak bisa dibuka oleh siapa pun.

2. Salin baris `ARCDN_BACKUP_RECIPIENT=...` ke `/etc/arcdn/arcdn.env`. Barisnya memang panjang.
3. Simpan juga salinan `/etc/arcdn/arcdn.env` di password manager. Token bot tidak ikut dibackup, dan `file_id` lama hanya bisa dipakai oleh bot yang sama.
4. Atur tujuan di luar VPS, misalnya Cloudflare R2, Backblaze B2, atau Google Drive:

   ```bash
   sudo rclone config --config /etc/arcdn/rclone.conf
   ```

   Pakai kredensial yang hanya bisa mengakses bucket itu. Untuk R2 dengan token satu bucket, tambahkan `no_check_bucket = true` di konfigurasinya.
5. Isi `ARCDN_BACKUP_REMOTE` di `/etc/arcdn/arcdn.env`, misalnya `r2:nama-bucket/arcdn`.
6. Coba sekali, lalu aktifkan jadwalnya:

   ```bash
   sudo systemctl start arcdn-backup && journalctl -u arcdn-backup -n 20
   sudo systemctl enable --now arcdn-backup.timer
   ```

Pastikan filenya benar-benar muncul di tujuan. Setelah itu sesekali jalankan `systemctl --failed`. Kalau `arcdn-backup.service` ada di sana, backup terakhir gagal, dan belum ada notifikasi otomatis untuk itu.

### Uji restore

Lakukan sekali setelah menyiapkan backup, lalu ulangi beberapa bulan sekali. Uji ini memakai folder baru dan tidak menyentuh server.

1. Di komputer sendiri, unduh satu file backup **dari tujuan di luar VPS**.
2. Siapkan `.env` berisi token bot dan ID channel yang sama dengan server, dengan `ARCDN_DATA_DIR=./uji-restore` yang belum ada.
3. Pulihkan dan periksa satu file lama. ID-nya adalah bagian URL setelah `/f/`, tanpa ekstensi.

   ```bash
   set -a; . ./.env; set +a
   ./bin/arcdn restore arcdn-TANGGAL.db.gz.age     # tempel kunci rahasia, Enter, lalu Ctrl-D
   ./bin/arcdn verify ID
   ```

   Hasil `OK` berarti file berhasil diunduh dari Telegram dan isinya cocok.
4. Hapus folder `uji-restore`.

> Jangan menghapus file lewat panel selama uji ini. Bot dan channel-nya sama dengan server, jadi file aslinya ikut terhapus.

## Pemulihan

### VPS hilang

1. Siapkan VPS baru sampai langkah 3 di [Instalasi di VPS](#instalasi-di-vps), dengan `arcdn.env` dari password manager. Arahkan DNS ke IP baru.
2. Unduh backup terbaru ke VPS, lalu pulihkan **sebelum** aplikasi dijalankan:

   ```bash
   sudo install -d -o arcdn -g arcdn -m 700 /var/lib/arcdn
   sudo install -o arcdn -m 600 arcdn-TANGGAL.db.gz.age /var/lib/arcdn/restore.age
   sudo install -D -m 755 arcdn-release/arcdn /opt/arcdn/arcdn
   sudo arcdn restore /var/lib/arcdn/restore.age     # tempel kunci rahasia, Enter, lalu Ctrl-D
   sudo rm /var/lib/arcdn/restore.age
   ```

3. Lanjutkan dari langkah 4.

### Database rusak

```bash
sudo systemctl stop arcdn
sudo mkdir /root/arcdn-rusak && sudo sh -c 'mv /var/lib/arcdn/arcdn.db* /root/arcdn-rusak/'
sudo ls /var/lib/arcdn/backups
sudo arcdn restore /var/lib/arcdn/backups/arcdn-TANGGAL.db.gz.age     # tempel kunci rahasia, Enter, lalu Ctrl-D
sudo systemctl start arcdn
```

`restore` menolak menimpa database yang sudah ada.

### Setelah restore

- File yang diunggah setelah backup dibuat tidak ada di daftar. Pesannya masih ada di channel, jadi unggah ulang kalau perlu.
- File yang dihapus setelah backup dibuat muncul lagi di daftar, tapi tidak bisa dibuka. Hapus lagi.
- API token yang dicabut setelah backup dibuat **aktif lagi**. Periksa `sudo arcdn token list`.
- Semua perangkat harus login ulang.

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

## Salinan kedua di S3

Setiap file baru bisa disalin ke AWS S3, Cloudflare R2, atau Backblaze B2. Telegram tetap storage utama. Penyalinan berjalan di latar belakang, jadi upload tidak menunggunya, dan gangguan di S3 tidak mengganggu upload atau penyajian file. Kalau Telegram gagal dan file tidak ada di cache, isinya diambil dari salinan ini.

> Salinan ini tidak menggantikan [Backup](#backup). Tanpa database, isi bucket tidak bisa dihubungkan lagi dengan URL-nya.

1. Buat bucket **privat**, lalu kunci akses yang hanya berlaku untuk bucket itu, dengan izin baca, tulis, hapus, dan melihat daftar objek. Di R2 pilih izin **Object Read & Write**. Di B2 jangan memakai master key, karena tidak didukung.
2. Isi `ARCDN_S3_*` di `/etc/arcdn/arcdn.env`. Contohnya ada di [.env.example](.env.example).
3. Periksa dan jalankan ulang:

   ```bash
   sudo arcdn config && sudo systemctl restart arcdn
   ```

4. Halaman Pengaturan di panel menampilkan status S3. Keadaan salinan tiap file ada di jendela detailnya, beserta tombol **Salin ulang**.
5. Antrekan file lama sedikit demi sedikit. Server yang sedang berjalan akan menyalinnya:

   ```bash
   sudo arcdn copy add -limit 100
   sudo arcdn copy status
   ```

File yang gagal disalin dicoba lagi otomatis, dengan jeda 1 menit sampai 1 jam. `sudo arcdn verify ID` memeriksa isi di Telegram dan di S3 sekaligus.

Menghapus file juga menghapus salinannya. Kalau S3 sedang terganggu, file tetap terhapus dari CDN dan sisanya bisa dibersihkan dengan `sudo arcdn review retry`.

**Pindah layanan atau bucket:** ganti env, jalankan ulang server, lalu `sudo arcdn copy add -all`. Objek di bucket lama tidak ikut dihapus dan akan muncul di `arcdn review list`. Hapus sendiri bucket lamanya, lalu tandai dengan `arcdn review done ID`.

## Memeriksa isi file

```bash
./bin/arcdn verify ID [ID...]
```

Perintah ini mengunduh file dari storage dan mencocokkan hash-nya.

## Sisa file yang gagal dihapus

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
| POST | `/api/v1/files/{id}/copy` | Membuat ulang salinan kedua di latar belakang |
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
