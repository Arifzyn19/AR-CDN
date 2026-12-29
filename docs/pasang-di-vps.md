# Memasang lewat Claude Code di VPS

Panduan ini menggantikan langkah 2 di [Instalasi di VPS](../README.md#instalasi-di-vps), karena binary dibangun langsung di VPS. Langkah lainnya sama.

Claude Code membutuhkan RAM minimal 4 GB. Kalau VPS lebih kecil, bangun binary di komputer sendiri dan ikuti README tanpa Claude Code.

## 1. Alat

Masuk ke VPS dengan user biasa yang punya `sudo`, bukan root.

```bash
sudo apt update && sudo apt install -y git make curl tmux

# Node.js LTS, hanya dipakai saat build
curl -fsSL https://deb.nodesource.com/setup_lts.x -o /tmp/nodesource.sh
sudo -E bash /tmp/nodesource.sh
sudo apt install -y nodejs

# Go. Untuk VPS ARM, ganti amd64 dengan arm64. Versi terbaru: https://go.dev/dl/
curl -fsSLo /tmp/go.tar.gz https://go.dev/dl/go1.27.5.linux-amd64.tar.gz
sudo rm -rf /usr/local/go && sudo tar -C /usr/local -xzf /tmp/go.tar.gz
echo 'export PATH=$PATH:/usr/local/go/bin' >> ~/.profile && . ~/.profile

# Claude Code
curl -fsSL https://claude.ai/install.sh | bash

node -v && go version    # Node minimal 22.12, Go minimal 1.27
```

## 2. Kode dan binary

```bash
git clone -b claude/wonderful-pasteur-f7qbbg https://github.com/Arifzyn19/AR-CDN.git
cd AR-CDN
make build
mkdir -p ~/arcdn-release && cp -r bin/arcdn deploy .env.example ~/arcdn-release/
```

Ulangi blok ini, dengan `git pull` sebagai pengganti `git clone`, setiap kali ada versi baru.

## 3. Buka Claude Code

```bash
tmux new -s cdn      # sesi tetap hidup kalau SSH terputus. Masuk lagi: tmux attach -t cdn
claude
```

Saat diminta login, tekan `c` untuk menyalin alamatnya dan buka di browser HP atau laptop. Kalau browser menampilkan kode, tempel kode itu di terminal.

Lalu kirim:

```text
Baca CLAUDE.md, TODO.md, dan docs/pasang-di-vps.md. Bantu saya memasang aplikasi ini di VPS ini, mulai dari tugas pertama yang belum dicentang di TODO.md. Kerjakan satu langkah, tunjukkan perintahnya, dan tunggu persetujuan saya sebelum menjalankannya.
```

## 4. Rahasia jangan lewat Claude Code

Semua yang diketik atau tampil di Claude Code ikut terkirim ke layanan Claude, termasuk hasil perintah yang diawali `!`. Jalankan yang berikut sendiri, di jendela SSH lain:

| Perintah | Yang bersifat rahasia |
|---|---|
| `~/arcdn-release/arcdn password` | Password panel |
| `~/arcdn-release/arcdn backup key` | Kunci rahasia backup |
| `sudo nano /etc/arcdn/arcdn.env` | Token bot, hash password, dan kunci S3 |
| `sudo rclone config --config /etc/arcdn/rclone.conf` | Kredensial tujuan backup |
| `sudo arcdn token create -name NAMA` | API token |
| `sudo arcdn restore FILE` | Kunci rahasia backup |

Kalau `backup key` dijalankan di VPS, pindahkan kunci rahasianya ke password manager, lalu bersihkan layar dengan `clear`. Jangan menyimpannya sebagai file di VPS.

Jangan minta Claude Code membaca `/etc/arcdn`. Untuk memeriksa konfigurasi, `sudo arcdn config` cukup: perintah itu menyebut env yang salah tanpa menampilkan nilainya.
