#!/usr/bin/env bash
# Slate installer — run as root from the directory containing the `slate` binary
# and the two .service files. Idempotent: safe to re-run for upgrades.
set -euo pipefail

cd "$(dirname "$0")"

echo "[*] installing nginx ..."
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq nginx

echo "[*] creating 'slate' system user/group ..."
id slate &>/dev/null || useradd --system --home-dir /var/lib/slate --shell /usr/sbin/nologin slate

echo "[*] creating directories ..."
install -d -o slate -g slate -m 0750 /var/lib/slate
install -d -o root  -g root  -m 0755 /opt/slate/bin

echo "[*] installing binary + systemd units ..."
install -o root -g root -m 0755 ./slate                 /opt/slate/bin/slate
install -o root -g root -m 0644 ./slate-agent.service   /etc/systemd/system/slate-agent.service
install -o root -g root -m 0644 ./slate-web.service     /etc/systemd/system/slate-web.service

echo "[*] validating nginx config ..."
nginx -t

echo "[*] starting services ..."
systemctl daemon-reload
systemctl enable --now slate-agent.service
systemctl restart slate-web.service
systemctl enable slate-web.service

echo "[*] status:"
systemctl --no-pager --lines=0 status slate-agent slate-web | sed -n '1,12p' || true
echo
echo "[*] agent socket perms (want: srw-rw---- root slate):"
ls -l /run/slate/agent.sock || true
echo
echo "[ok] installed. Create the first admin with:"
echo "    sudo -u slate /opt/slate/bin/slate admin create-user --email you@example.com --password 'secret'"
