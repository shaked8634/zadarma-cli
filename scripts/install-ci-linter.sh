#!/bin/sh
set -eu
output=$1
version=2.10.1
case "$(uname -s):$(uname -m)" in
  Linux:x86_64) platform=linux-amd64 ;;
  Linux:aarch64) platform=linux-arm64 ;;
  *) echo 'Unsupported platform; install golangci-lint v2.10.1 and set GOLANGCI_LINT.' >&2; exit 1 ;;
esac
if [ -x "$output" ] && "$output" version | grep -Eq 'version 2\.10\.1( |$)'; then
  exit 0
fi
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
bundle=golangci-lint-$version-$platform
archive=$bundle.tar.gz
checksums=golangci-lint-$version-checksums.txt
base=https://github.com/golangci/golangci-lint/releases/download/v$version
(
  cd "$work"
  curl -fsSLO "$base/$archive"
  curl -fsSLO "$base/$checksums"
  grep -F " $archive" "$checksums" > selected.sha256
  sha256sum -c selected.sha256
  tar -xzf "$archive" "$bundle/golangci-lint"
)
mkdir -p "$(dirname "$output")"
install -m 755 "$work/$bundle/golangci-lint" "$output"
