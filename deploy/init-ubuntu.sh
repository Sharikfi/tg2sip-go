#!/usr/bin/env bash
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
if [[ $(id -u) != 1000 || $# != 1 || ! $1 =~ ^(10\.|192\.168\.|172\.(1[6-9]|2[0-9]|3[01])\.)[0-9.]+$ ]]; then
  echo 'Run as UID 1000: bash deploy/init-ubuntu.sh PRIVATE_VPN_IPV4' >&2
  exit 1
fi
for file in .env .local/bot.env .local/pbx/pjsip.conf config/config.yaml; do
  if [[ -e $file ]]; then echo "Refusing to replace $file" >&2; exit 1; fi
done
mkdir -p sessions config .local/pbx/managed
cp config.example.yaml config/config.yaml
gateway=$(openssl rand -hex 24)
phone=$(openssl rand -hex 16)
cat >.env <<EOF
VPN_IP=$1
TG_API_ID=
TG_API_HASH=
SIP_USERNAME=tg2sip
SIP_PASSWORD=$gateway
EOF
cat >.local/bot.env <<EOF
BOT_TOKEN=
BOT_ADMIN_ID=
SIP_HOST=$1
EOF
cat >.local/pbx/pjsip.conf <<EOF
[udp]
type=transport
protocol=udp
bind=0.0.0.0:5060

[base](!)
type=endpoint
disallow=all
allow=alaw,ulaw
direct_media=no
rtp_symmetric=yes
force_rport=yes
rewrite_contact=yes

[tg2sip](base)
context=local
auth=gateway-auth
aors=tg2sip

[gateway-auth]
type=auth
auth_type=userpass
username=tg2sip
password=$gateway

[tg2sip]
type=aor
max_contacts=1
remove_existing=yes

[101](base)
context=atcom
media_address=$1
auth=phone-auth
aors=101

[phone-auth]
type=auth
auth_type=userpass
username=101
password=$phone

[101]
type=aor
max_contacts=1
remove_existing=yes

#tryinclude managed/*.conf
EOF
