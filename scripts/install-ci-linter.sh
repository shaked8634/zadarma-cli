#!/bin/sh
set -eu
tool=$1
output=$2
case "$(uname -s):$(uname -m)" in
  Linux:x86_64) arch=amd64 ;;
  Linux:aarch64) arch=arm64 ;;
  *) echo 'Unsupported platform; install the pinned tool manually.' >&2; exit 1 ;;
esac
case "$tool" in
  golangci-lint)
    version=2.10.1
    repo=golangci/golangci-lint
    bundle=golangci-lint-$version-linux-$arch
    checksums=golangci-lint-$version-checksums.txt
    member=$bundle/golangci-lint
    ;;
  gosec)
    version=2.30.0
    repo=securego/gosec
    bundle=gosec_${version}_linux_${arch}
    checksums=gosec_${version}_checksums.txt
    member=gosec
    ;;
  *) exit 2 ;;
esac
if [ -x "$output" ]; then
  case "$tool" in
    golangci-lint) installed=$($output version) ;;
    gosec) installed=$($output -version) ;;
  esac
  if printf '%s\n' "$installed" | grep -Fq "$version"; then exit 0; fi
fi
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
archive=$bundle.tar.gz
base=https://github.com/$repo/releases/download/v$version
(
  cd "$work"
  curl -fsSLO --max-time 120 "$base/$archive"
  curl -fsSLO --max-time 120 "$base/$checksums"
  awk -v archive="$archive" '$2 == archive { print }' "$checksums" > selected.sha256
  sha256sum -c selected.sha256
  tar -xzf "$archive" "$member"
)
mkdir -p "$(dirname "$output")"
install -m 755 "$work/$member" "$output"
