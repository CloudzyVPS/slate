#!/usr/bin/env bash
# Install PHP-FPM (multiple versions) + common extensions for WordPress/Laravel.
# Run as root on the server. Idempotent.
set -euo pipefail

export DEBIAN_FRONTEND=noninteractive

echo "[*] adding ondrej/php PPA (for multiple PHP versions) ..."
apt-get update -qq
apt-get install -y -qq software-properties-common ca-certificates lsb-release
add-apt-repository -y ppa:ondrej/php >/dev/null 2>&1
apt-get update -qq

VERSIONS="8.1 8.2 8.3"
EXraw="fpm mysql cli curl gd mbstring xml zip intl bcmath"

for v in $VERSIONS; do
  echo "[*] installing PHP $v + extensions ..."
  pkgs=""
  for e in $EXraw; do pkgs="$pkgs php${v}-${e}"; done
  apt-get install -y -qq $pkgs
done

# Default CLI to the newest installed.
update-alternatives --set php /usr/bin/php8.3 >/dev/null 2>&1 || true

echo "[*] installed PHP-FPM versions:"
for v in $VERSIONS; do
  systemctl enable --now "php${v}-fpm" >/dev/null 2>&1 || true
  printf "    php%s-fpm: %s\n" "$v" "$(systemctl is-active php${v}-fpm 2>/dev/null)"
done
echo "[ok] PHP ready. Slate writes a per-site FPM pool on site create / version change."
