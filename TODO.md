# TODO

Phase 0 sampai 5 selesai di branch `claude/wonderful-pasteur-f7qbbg`. Aplikasi belum dipasang di VPS.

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

- [ ] Pasang alat, clone repo, `make build`
- [ ] README langkah 1: tiga record DNS, semuanya DNS only dulu
- [ ] README langkah 3: user, konfigurasi, unit systemd
- [ ] README langkah 4: `deploy.sh`, lalu `systemctl enable arcdn`
- [ ] README langkah 5: sertifikat, Nginx, proxy Cloudflare untuk `img`
- [ ] README langkah 6: `/healthz` menjawab 200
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
- [ ] Gabungkan branch ini ke `main`? `main` masih berisi aplikasi Node lama
- [ ] Tag versi lama: `git tag -a v2.1.0 cdd3f8c -m "AR CDN 2.1.0" && git push origin v2.1.0`

## Phase berikutnya

Prompt aslinya ada di [docs/phase-berikutnya.md](docs/phase-berikutnya.md). Mulai setelah pemasangan dan backup beres.

- [ ] Phase 6: cadangan Discord. Laporkan dulu hasil pemeriksaan ketentuan Discord sebelum menulis kode
- [ ] Phase 7 (opsional): optimasi gambar. Tunggu pilihan pemilik soal libvips sebelum menulis kode
