#!/usr/bin/env bash
# Memasang binary baru, dan kembali ke yang lama kalau health check gagal.
# Dijalankan di VPS: sudo ./deploy.sh BINARY
set -euo pipefail

dir=${ARCDN_DIR:-/opt/arcdn}
health_seconds=${ARCDN_HEALTH_SECONDS:-60}
cli=$(dirname "$(readlink -f "$0")")/arcdn-cli

say() { echo "deploy: $*" >&2; }
die() { say "$*"; exit 1; }

[ $# -eq 1 ] && [ -f "$1" ] || die "pemakaian: sudo $0 BINARY"
[ "$(id -u)" = 0 ] || die "harus dijalankan sebagai root"

mkdir -p "$dir"
exec 9>"$dir/.deploy.lock"
flock -n 9 || die "deploy lain masih berjalan"

# Semua yang bisa gagal tanpa mengganggu server dikerjakan lebih dulu.
install -m 755 "$1" "$dir/arcdn.new"
settings=$(ARCDN_BIN="$dir/arcdn.new" sh "$cli" config) || die "binary atau konfigurasi tidak valid, server tidak disentuh"
data=$(sed -n 's/^ARCDN_DATA_DIR=//p' <<<"$settings")
addr=$(sed -n 's/^ARCDN_ADDR=//p' <<<"$settings")
[ -n "$data" ] && [ -n "$addr" ] || die "konfigurasi tidak terbaca"
host=${addr%:*}
case $host in '' | 0.0.0.0 | '[::]') host=127.0.0.1 ;; esac
url=http://$host:${addr##*:}/healthz

healthy() {
	local deadline=$((SECONDS + health_seconds))
	while [ $SECONDS -lt $deadline ]; do
		if curl -fsS -o /dev/null --max-time 15 "$url" 2>/dev/null; then
			return 0
		fi
		sleep 1
	done
	return 1
}

# Versi baru bisa mengubah skema database, dan versi lama menolak skema yang lebih
# baru. Hanya dalam kasus itu salinan database dari sebelum deploy dipakai, supaya
# upload yang masuk selama deploy tidak ikut hilang.
rollback() {
	set +e
	say "kembali ke versi sebelumnya"
	journalctl -u arcdn -n 20 --no-pager -o cat >&2
	systemctl stop arcdn
	install -m 755 "$dir/arcdn.previous" "$dir/arcdn.new" && mv -f "$dir/arcdn.new" "$dir/arcdn"
	if ! ARCDN_BIN="$dir/arcdn" sh "$cli" token list >/dev/null 2>&1; then
		say "skema database sudah berubah, database dari sebelum deploy dipakai"
		rm -f "$data"/arcdn.db "$data"/arcdn.db-wal "$data"/arcdn.db-shm
		cp -a "$dir"/db-before/. "$data"/
	fi
	systemctl start arcdn
	if healthy; then
		rm -rf "$dir/db-before"
		say "versi sebelumnya berjalan lagi"
	else
		say "versi sebelumnya juga tidak sehat, periksa: journalctl -u arcdn"
		say "salinan database sebelum deploy ada di $dir/db-before"
	fi
}

swapping=
finish() {
	status=$?
	trap - EXIT
	trap '' INT TERM HUP
	if [ -n "$swapping" ]; then
		rollback
		[ "$status" -ne 0 ] || status=1
	fi
	exit "$status"
}
trap finish EXIT
trap 'exit 130' INT TERM HUP

if [ ! -e "$dir/arcdn" ]; then
	mv "$dir/arcdn.new" "$dir/arcdn"
	systemctl restart arcdn
	healthy || die "server terpasang tapi belum sehat, periksa: journalctl -u arcdn"
	say "terpasang dan sehat"
	exit 0
fi

install -m 755 "$dir/arcdn" "$dir/arcdn.previous"
rm -rf "$dir/db-before"
mkdir -m 700 "$dir/db-before"

# Disalin saat server mati, supaya ketiga file database cocok satu sama lain.
swapping=yes
systemctl stop arcdn
for f in "$data"/arcdn.db "$data"/arcdn.db-wal "$data"/arcdn.db-shm; do
	[ ! -e "$f" ] || cp -a "$f" "$dir/db-before/"
done
mv -f "$dir/arcdn.new" "$dir/arcdn"
systemctl start arcdn
healthy || die "health check gagal selama $health_seconds detik"

swapping=
rm -rf "$dir/db-before"
say "versi baru berjalan dan sehat"
