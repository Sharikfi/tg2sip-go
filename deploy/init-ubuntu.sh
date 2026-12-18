#!/usr/bin/env bash
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
if (( EUID != 0 && EUID != 1000 )); then
  echo 'Run as root or UID 1000. Check with id -u.' >&2
  exit 1
fi
valid_ip() {
  [[ $1 =~ ^([1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})$ ]] || return 1
  (( BASH_REMATCH[1] < 224 && BASH_REMATCH[1] != 127 && BASH_REMATCH[2] < 256 && BASH_REMATCH[3] < 256 && BASH_REMATCH[4] < 256 ))
}
if [[ $# == 3 && $1 == --direct ]]; then
  shift
  if (( EUID != 0 )) || ! valid_ip "$1" || ! valid_ip "$2" || [[ $1 == "$2" ]]; then
    echo 'Usage as root: bash deploy/init-ubuntu.sh --direct VPS_IPV4 HOME_WAN_IPV4' >&2
    exit 1
  fi
  ip -4 -o addr show scope global | grep -F " inet $1/" >/dev/null || { echo 'VPS address is not assigned' >&2; exit 1; }
elif [[ $# != 1 ]] || ! valid_ip "$1" || [[ ! $1 =~ ^(10\.|192\.168\.|172\.(1[6-9]|2[0-9]|3[01])\.) ]]; then
  echo 'Usage: bash deploy/init-ubuntu.sh PRIVATE_VPN_IPV4 or --direct VPS_IPV4 HOME_WAN_IPV4' >&2
  exit 1
fi
for dir in sessions sessions/speeddial config .local .local/pbx .local/pbx/managed; do
  if [[ -L $dir ]]; then echo "Refusing symlink $dir" >&2; exit 1; fi
done
for file in .env .local/bot.env .local/pbx/pjsip.conf config/config.yaml; do
  if [[ -L $file || -s $file || ( -e $file && ! -f $file ) ]]; then echo "Refusing to replace $file" >&2; exit 1; fi
done
if (( $# == 2 )); then
  guard=/usr/local/sbin/tg2sip-wan
  dropin=/etc/systemd/system/docker.service.d
  if [[ -e $guard || -e $dropin/tg2sip-wan.conf ]]; then
    echo 'Existing WAN guard found; check its configuration before reinstalling.' >&2
    exit 1
  fi
  install -d -m 755 "$dropin"
  install -m 700 /dev/null "$guard"
  {
    printf '#!/bin/bash\nset -eu\nserver=%s\nhome=%s\n' "$1" "$2"
    cat <<'RULE'
rule=(-d "$server/32" '!' -s "$home/32" -p udp -m multiport --dports 5060,10000:10011 -m comment --comment tg2sip-wan -j DROP)
ipt=(/usr/sbin/iptables -w 10 -t raw)
"${ipt[@]}" -C PREROUTING "${rule[@]}" 2>/dev/null || "${ipt[@]}" -I PREROUTING 1 "${rule[@]}"
"${ipt[@]}" -C PREROUTING "${rule[@]}"
RULE
  } >"$guard"
  "$guard"
  printf '[Service]\nExecStartPre=%s\n' "$guard" >"$dropin/tg2sip-wan.conf"
  systemctl daemon-reload
fi
mkdir -p sessions/speeddial config .local/pbx/managed
test -s .env.example || { echo 'Missing or empty .env.example' >&2; exit 1; }
gateway=$(openssl rand -hex 24)
http_token=$(openssl rand -hex 32)
phone=$(openssl rand -hex 16)
install -m 600 config.example.yaml config/config.yaml
install -m 600 /dev/null .env
{
  printf 'VPN_IP=%s\n' "$1"
  while IFS= read -r line || [[ -n $line ]]; do
    case "$line" in
      SIP_PASSWORD=*) line="SIP_PASSWORD=$gateway" ;;
      HTTP_TOKEN=*) line="HTTP_TOKEN=$http_token" ;;
      CONFIG_PATH=*) line='CONFIG_PATH=/app/config/config.yaml' ;;
      SESSION_DIR=*) line='SESSION_DIR=/app/sessions' ;;
    esac
    printf '%s\n' "$line"
  done <.env.example
} >.env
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
#include /run/asterisk/docker-net.conf
external_signaling_address=$1
external_signaling_port=5060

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
mailboxes=101@tgvm
voicemail_extension=8001
rtp_timeout=8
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
chmod 600 .local/bot.env .local/pbx/pjsip.conf
if (( EUID == 0 )); then
  chown 1000 sessions sessions/speeddial config config/config.yaml .local/pbx/managed .local/pbx/pjsip.conf .local/bot.env
fi
