#!/usr/bin/env bash
# Install + configure Postfix (SMTP) and Dovecot (IMAP/auth) for virtual mailboxes
# managed by Slate. Run as root. Idempotent.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive

HN="$(hostname -f 2>/dev/null || hostname)"
echo "postfix postfix/main_mailer_type select Internet Site" | debconf-set-selections
echo "postfix postfix/mailname string $HN" | debconf-set-selections

echo "[*] installing postfix + dovecot + swaks ..."
apt-get update -qq
apt-get install -y -qq postfix dovecot-core dovecot-imapd dovecot-lmtpd swaks

# vmail system user owns all maildirs
getent group vmail >/dev/null || groupadd -g 5000 vmail
getent passwd vmail >/dev/null || useradd -u 5000 -g 5000 -d /var/vmail -s /usr/sbin/nologin -M vmail
install -d -o vmail -g vmail -m 0770 /var/vmail

# Slate-managed maps / passwd-file
install -o root -g root    -m 0644 /dev/null /etc/postfix/slate-vmailbox
install -o root -g root    -m 0644 /dev/null /etc/postfix/slate-vdomains
postmap /etc/postfix/slate-vmailbox
install -o root -g dovecot -m 0640 /dev/null /etc/dovecot/slate-users

# Postfix: virtual mailbox delivery
postconf -e "virtual_mailbox_domains = /etc/postfix/slate-vdomains"
postconf -e "virtual_mailbox_base = /var/vmail"
postconf -e "virtual_mailbox_maps = hash:/etc/postfix/slate-vmailbox"
postconf -e "virtual_minimum_uid = 5000"
postconf -e "virtual_uid_maps = static:5000"
postconf -e "virtual_gid_maps = static:5000"
postconf -e "virtual_transport = virtual"
postconf -e "smtpd_sasl_type = dovecot"
postconf -e "smtpd_sasl_path = private/auth"
postconf -e "smtpd_sasl_auth_enable = yes"

# Dovecot: virtual users from the passwd-file, maildir under /var/vmail
cat > /etc/dovecot/conf.d/99-slate.conf <<'DOV'
mail_location = maildir:/var/vmail/%d/%n/Maildir
protocols = imap lmtp
disable_plaintext_auth = no
auth_mechanisms = plain login
passdb {
  driver = passwd-file
  args = scheme=SHA512-CRYPT username_format=%u /etc/dovecot/slate-users
}
userdb {
  driver = static
  args = uid=5000 gid=5000 home=/var/vmail/%d/%n
}
service auth {
  unix_listener /var/spool/postfix/private/auth {
    mode = 0660
    user = postfix
    group = postfix
  }
}
DOV

systemctl restart postfix
systemctl restart dovecot
echo "[*] postfix: $(systemctl is-active postfix)   dovecot: $(systemctl is-active dovecot)"
echo "[ok] mail stack ready. Slate manages /etc/dovecot/slate-users and /etc/postfix/slate-vmailbox."
