#!/usr/bin/env bash
# Install certbot for Let's Encrypt. Run as root. Idempotent.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
echo "[*] installing certbot ..."
apt-get update -qq
apt-get install -y -qq certbot
echo "[ok] $(certbot --version 2>&1). Slate issues per-site certs via the webroot method,"
echo "     with auto-renewal handled by the system certbot.timer."
