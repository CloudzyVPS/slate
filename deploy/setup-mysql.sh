#!/usr/bin/env bash
# Install MariaDB server. Run as root on the server. Idempotent.
# Root authenticates over the local unix socket, so Slate's agent (running as
# root) can manage databases with no stored password.
set -euo pipefail

export DEBIAN_FRONTEND=noninteractive
echo "[*] installing MariaDB server ..."
apt-get update -qq
apt-get install -y -qq mariadb-server

systemctl enable --now mariadb >/dev/null 2>&1 || systemctl enable --now mysql >/dev/null 2>&1 || true

echo "[*] MariaDB status: $(systemctl is-active mariadb 2>/dev/null || systemctl is-active mysql 2>/dev/null)"
echo -n "[*] root socket access: "; mysql -e "SELECT 'ok' AS check;" 2>/dev/null | tail -1
echo "[ok] MariaDB ready."
