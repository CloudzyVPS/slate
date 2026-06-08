#!/usr/bin/env bash
# Install BIND9 for authoritative DNS. Run as root. Idempotent.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
echo "[*] installing BIND9 ..."
apt-get update -qq
apt-get install -y -qq bind9 bind9utils dnsutils

install -d -o root -g bind -m 0775 /etc/bind/zones
SLATE=/etc/bind/named.conf.slate
[ -f "$SLATE" ] || install -o root -g bind -m 0644 /dev/null "$SLATE"

# Include the Slate-managed zone declarations (once).
grep -q "named.conf.slate" /etc/bind/named.conf.local || \
  echo 'include "/etc/bind/named.conf.slate";' >> /etc/bind/named.conf.local

systemctl enable --now named >/dev/null 2>&1 || systemctl enable --now bind9 >/dev/null 2>&1 || true
echo "[*] BIND status: $(systemctl is-active named 2>/dev/null || systemctl is-active bind9 2>/dev/null)"
echo "[ok] BIND ready. Zones live in /etc/bind/zones, declared in named.conf.slate."
