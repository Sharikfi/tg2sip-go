#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
version=${TG2SIP_VERSION:-v1.0.0}
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 1
case ${1:-} in
  gateway) asset=gateway-linux-amd64.tar.gz ;;
  bot) asset=adminbot-linux-amd64 ;;
  *) echo 'Usage: bash deploy/download.sh gateway|bot' >&2; exit 1 ;;
esac
base=https://github.com/Sharikfi/tg2sip-go/releases/download/$version
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
for file in SHA256SUMS "$asset"; do
  curl -fsSL --proto '=https' --connect-timeout 15 --retry 4 "$base/$file" -o "$tmp/$file"
done
(
  cd "$tmp"
  awk -v name="$asset" '$2 == name {print $1 "  " name}' SHA256SUMS | sha256sum --strict -c -
)
if [[ $1 == gateway ]]; then
  docker load -i "$tmp/$asset"
  docker image inspect "ghcr.io/sharikfi/tg2sip-go:$version" --format '{{.Id}}'
else
  mkdir -p .local
  install -m 755 "$tmp/$asset" .local/adminbot.new
  mv .local/adminbot.new .local/adminbot
fi
