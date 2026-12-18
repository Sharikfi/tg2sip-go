#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
case $(uname -s)/$(uname -m) in
  Linux/x86_64) arch=amd64 ;;
  Linux/aarch64|Linux/arm64) arch=arm64 ;;
  *) echo 'Supported platforms: Linux amd64 and arm64' >&2; exit 1 ;;
esac
version=${TG2SIP_VERSION:-}
if [[ -z $version && -f .env ]]; then
  version=$(awk -F= '$1 == "TG2SIP_VERSION" {v=$2} END {print v}' .env)
fi
version=${version:-v1.0.1}
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo 'Expected TG2SIP_VERSION=vX.Y.Z' >&2; exit 1; }
case ${1:-} in
  gateway) exec docker pull "ghcr.io/sharikfi/tg2sip-go:$version" ;;
  bot) binary=adminbot ;;
  binary) binary=tg2sip ;;
  *) echo 'Usage: bash deploy/download.sh gateway|bot|binary' >&2; exit 1 ;;
esac
asset=$binary-linux-$arch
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
mkdir -p .local
install -m 755 "$tmp/$asset" ".local/$binary.new"
mv ".local/$binary.new" ".local/$binary"
