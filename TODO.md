# TODO

Phase 0 sampai 5 selesai dan sudah digabung ke `main`. Aplikasi terpasang di VPS sejak 2026-12-29, dengan satu domain untuk panel, gambar, dan video.

## Catatan untuk Claude

- Ikuti [CLAUDE.md](CLAUDE.md). Balas dalam bahasa Indonesia.
- **Jangan menjalankan perintah yang mengubah VPS tanpa persetujuan pemilik.** Tunjukkan dulu perintahnya.
- Jangan membaca `/etc/arcdn`, dan jangan meminta token, password, atau kunci di chat. Daftar perintah yang dijalankan sendiri oleh pemilik ada di [docs/pasang-di-vps.md](docs/pasang-di-vps.md#4-rahasia-jangan-lewat-claude-code).
- Kerjakan hanya phase yang diminta. Centang tugas di sini setelah hasilnya diperiksa.

## Siapkan dulu

- [ ] Bot Telegram dari @BotFather
- [ ] Channel privat, dengan bot sebagai admin yang boleh memposting dan menghapus pesan
- [ ] ID channel (diawali `-100`)
- [ ] Domain dengan DNS di Cloudflare
- [ ] Password manager untuk kunci backup dan salinan `arcdn.env`

## Pasang di VPS

Langkah lengkap: [docs/pasang-di-vps.md](docs/pasang-di-vps.md), lalu [README](README.md#instalasi-di-vps).

- [x] Pasang alat, clone repo, `make build`
- [x] README langkah 1: DNS. Dipakai satu record A `cdn` (DNS only), bukan tiga subdomain
- [x] README langkah 3: user, konfigurasi, unit systemd
- [x] README langkah 4: `deploy.sh`, lalu `systemctl enable arcdn`
- [x] README langkah 5: sertifikat dan Nginx untuk satu domain. Tanpa proxy Cloudflare
- [x] README langkah 6: `/healthz` menjawab 200
- [ ] Reboot VPS, panel terbuka lagi

## Uji dengan layanan asli

Sampai sekarang baru diuji dengan Telegram tiruan dan emulasi HP.

- [ ] Upload gambar kecil, lalu video di atas 19 MB (terbagi menjadi beberapa pesan di channel)
- [ ] Hapus file lewat panel, pesannya hilang dari channel
- [ ] Upload 10 file sekaligus dari HP asli, salin semua URL
- [ ] Putar dan geser video dari HP asli
- [ ] URL gambar yang dibuka dua kali menampilkan header `cf-cache-status: HIT`

## Backup

Langkah lengkap: [README](README.md#backup).

- [ ] Kunci rahasia tersimpan di luar VPS
- [ ] Salinan `arcdn.env` tersimpan di luar VPS
- [ ] Backup pertama sampai di tujuan luar, lalu timer diaktifkan
- [ ] Uji restore berhasil

## Keputusan pemilik

- [ ] Terima MOV dan HEIC dari iPhone? Sekarang ditolak sesuai CLAUDE.md
- [x] Gabungkan branch phase 0 sampai 5 ke `main`
- [ ] Tag versi lama: `git tag -a v2.1.0 cdd3f8c -m "AR CDN 2.1.0" && git push origin v2.1.0`

## Phase berikutnya

Prompt aslinya ada di [docs/phase-berikutnya.md](docs/phase-berikutnya.md). Mulai Phase 7 setelah pemasangan dan backup beres.

- [x] Phase 6: salinan kedua di S3, R2, atau B2. Menggantikan rencana Discord, karena ketentuan Discord tidak menjamin penyimpanan file
- [ ] Phase 6: pasang di VPS, buat bucket dan kuncinya, lalu uji dengan layanan asli
- [ ] Phase 7 (opsional): optimasi gambar. Tunggu pilihan pemilik soal libvips sebelum menulis kode
