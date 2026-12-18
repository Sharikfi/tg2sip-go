#!/bin/bash
set -euo pipefail

# Linux exposes IPv4 routes in little-endian hex on amd64 and arm64.
ipv4() {
  printf '%d.%d.%d.%d' "0x${1:6:2}" "0x${1:4:2}" "0x${1:2:2}" "0x${1:0:2}"
}

conf=/run/asterisk/docker-net.conf
while read -r iface dest gateway flags ref use metric mask rest; do
  [[ $iface != lo && $gateway == 00000000 && $mask != 00000000 ]] || continue
  printf 'local_net=%s/%s\n' "$(ipv4 "$dest")" "$(ipv4 "$mask")"
done </proc/net/route >"$conf"
test -s "$conf"
exec /usr/sbin/asterisk "$@"
