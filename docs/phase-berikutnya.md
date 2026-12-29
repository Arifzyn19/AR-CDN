# Prompt phase berikutnya

Salinan asli dari prompt kit. Phase 0 sampai 5 sudah selesai. Kerjakan satu phase per sesi, lalu commit.

## Phase 6: Cadangan Discord

```
Baca CLAUDE.md, lalu kerjakan Phase 6.

TUJUAN
Discord menjadi salinan kedua. Telegram tetap storage utama.

SETUP
- Tambahkan token bot, ID channel, ukuran part, dan saklar aktif ke .env.example
- Periksa dokumentasi resmi untuk batas upload bot yang berlaku. Mulai dari ukuran part 9 MB, dan naikkan hanya kalau terbukti diizinkan
- Baca ketentuan developer Discord soal pemakaian penyimpanan, lalu laporkan ke saya kalau ada yang bertentangan sebelum menulis kode

TASK
1. Buat driver Discord yang memenuhi interface storage, dengan ukuran part sendiri.
2. Simpan ID channel, pesan, dan attachment. Jangan menyimpan URL sebagai data permanen karena kedaluwarsa.
3. Ambil pesan lagi untuk mendapatkan URL terbaru saat URL lama tidak berlaku.
4. Buat worker latar belakang yang menyalin file baru ke Discord. Upload pengguna tidak menunggu proses ini.
5. Simpan antrean di database supaya lanjut setelah restart.
6. Saat Telegram gagal dan cache kosong, ambil dari Discord.
7. Tampilkan status replika tiap file di panel, dengan tombol salin ulang.
8. Buat perintah CLI untuk mencadangkan file lama secara bertahap.

ATURAN
- Ikuti header rate limit dari Discord.
- Kegagalan Discord tidak boleh menggagalkan upload atau penyajian file.
- Fitur ini mati secara default.

SELESAI KALAU
- File tetap bisa dibuka saat driver Telegram disimulasikan mati dan cache dikosongkan.
```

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
