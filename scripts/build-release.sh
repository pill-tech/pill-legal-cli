#!/usr/bin/env bash
# Build the five static release archives and SHA256SUMS.txt.
# Usage: scripts/build-release.sh <version-without-v> <out-dir>
set -euo pipefail
export LC_ALL=C
VERSION="${1:?version}"
OUT="${2:?out dir}"
case "$VERSION" in v*) echo "pass the version without the leading v" >&2; exit 2;; esac
SRC_VERSION="$(sed -n 's/^var version = "\(.*\)"$/\1/p' cmd/pill-legal/main.go)"
if [ "$SRC_VERSION" != "$VERSION" ]; then
  echo "version mismatch: source=$SRC_VERSION requested=$VERSION" >&2
  exit 1
fi
rm -rf "$OUT"
mkdir -p "$OUT"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
export CGO_ENABLED=0
# name GOOS GOARCH
TARGETS="darwin-arm64:darwin:arm64 darwin-x86_64:darwin:amd64 linux-x86_64:linux:amd64 linux-arm64:linux:arm64 windows-x86_64:windows:amd64"
for t in $TARGETS; do
  IFS=: read -r name goos goarch <<<"$t"
  stage="$WORK/$name/pill-legal"
  mkdir -p "$stage"
  bin="pill-legal"
  [ "$goos" = windows ] && bin="pill-legal.exe"
  GOOS="$goos" GOARCH="$goarch" go build -trimpath -buildvcs=false \
    -ldflags="-s -w -buildid= -X main.version=${VERSION}" -o "$stage/$bin" ./cmd/pill-legal
  cp LICENSE README.md SECURITY.md "$stage/"
  archive="pill-legal-v${VERSION}-${name}"
  if [ "$goos" = windows ]; then
    (cd "$WORK/$name" && TZ=UTC find pill-legal -exec touch -t 202001010000 {} + && zip -X -q -r "$OLDPWD/$OUT/$archive.zip" pill-legal)
  else
    tar -C "$WORK/$name" --sort=name --owner=0 --group=0 --numeric-owner --mtime='2020-01-01 00:00:00Z' \
      -czf "$OUT/$archive.tar.gz" pill-legal
  fi
done
(cd "$OUT" && sha256sum pill-legal-v"${VERSION}"-* > SHA256SUMS.txt)
cat "$OUT/SHA256SUMS.txt"
