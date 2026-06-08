#!/usr/bin/env bash
# Expose the Slate panel on https://<ip>:8443 via an nginx reverse proxy with a
# self-signed cert. The Go panel stays bound to 127.0.0.1 — nginx is the only
# thing facing the network. Swap in a real domain + Let's Encrypt in M2.
#
# Usage: ./expose-tls.sh [public-ip]
set -euo pipefail

IP="${1:-$(hostname -I | awk '{print $1}')}"
PORT=8443
TLS=/etc/nginx/slate-tls

echo "[*] generating self-signed cert for $IP ..."
install -d -m 0750 "$TLS"
if [ ! -f "$TLS/cert.pem" ]; then
  openssl req -x509 -newkey rsa:2048 -nodes \
    -keyout "$TLS/key.pem" -out "$TLS/cert.pem" -days 825 \
    -subj "/CN=$IP" -addext "subjectAltName=IP:$IP" >/dev/null 2>&1
  chmod 600 "$TLS/key.pem"
fi

echo "[*] writing nginx reverse-proxy vhost on :$PORT ..."
cat > /etc/nginx/sites-available/slate-panel.conf <<NGINX
server {
    listen $PORT ssl;
    listen [::]:$PORT ssl;
    server_name _;

    ssl_certificate     $TLS/cert.pem;
    ssl_certificate_key $TLS/key.pem;
    ssl_protocols TLSv1.2 TLSv1.3;

    # Don't let the control panel get indexed.
    add_header X-Robots-Tag "noindex, nofollow" always;

    location / {
        proxy_pass http://127.0.0.1:8123;
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
    }
}
NGINX
ln -sf /etc/nginx/sites-available/slate-panel.conf /etc/nginx/sites-enabled/slate-panel.conf

echo "[*] testing + reloading nginx ..."
nginx -t
systemctl reload nginx

if ufw status 2>/dev/null | grep -q "Status: active"; then
  echo "[*] opening firewall for $PORT ..."
  ufw allow $PORT/tcp >/dev/null
fi

echo "[ok] panel now at: https://$IP:$PORT  (self-signed -> expect a one-time browser warning)"
