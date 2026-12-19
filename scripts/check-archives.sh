#!/usr/bin/env bash
# Verify archive names, layout and checksums produced by build-release.sh.
# Usage: scripts/check-archives.sh <version-without-v> <out-dir>
set -euo pipefail
export LC_ALL=C
VERSION="${1:?version}"
OUT="${2:?out dir}"
cd "$OUT"
sha256sum -c SHA256SUMS.txt
expected="pill-legal-v${VERSION}-darwin-arm64.tar.gz pill-legal-v${VERSION}-darwin-x86_64.tar.gz pill-legal-v${VERSION}-linux-arm64.tar.gz pill-legal-v${VERSION}-linux-x86_64.tar.gz pill-legal-v${VERSION}-windows-x86_64.zip"
[ "$(ls pill-legal-v* | sort | tr '\n' ' ')" = "$(echo $expected | tr ' ' '\n' | sort | tr '\n' ' ')" ] || { echo "unexpected archive set" >&2; ls >&2; exit 1; }
[ "$(wc -l < SHA256SUMS.txt)" -eq 5 ] || { echo "SHA256SUMS.txt must list 5 archives" >&2; exit 1; }
for f in pill-legal-v*.tar.gz; do
  list="$(tar -tzf "$f" | sort | tr '\n' ' ')"
  [ "$list" = "pill-legal/ pill-legal/LICENSE pill-legal/README.md pill-legal/SECURITY.md pill-legal/pill-legal " ] || { echo "bad layout in $f: $list" >&2; exit 1; }
done
zl="$(unzip -Z1 pill-legal-v${VERSION}-windows-x86_64.zip | sort | tr '\n' ' ')"
[ "$zl" = "pill-legal/ pill-legal/LICENSE pill-legal/README.md pill-legal/SECURITY.md pill-legal/pill-legal.exe " ] || { echo "bad zip layout: $zl" >&2; exit 1; }
# Static, correct-architecture binaries.
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
for f in pill-legal-v*.tar.gz; do
  mkdir -p "$tmp/$f" && tar -C "$tmp/$f" -xzf "$f"
  file "$tmp/$f/pill-legal/pill-legal" | sed "s#$tmp/##"
done
unzip -q -d "$tmp/win" pill-legal-v${VERSION}-windows-x86_64.zip
file "$tmp/win/pill-legal/pill-legal.exe" | sed "s#$tmp/##"
file "$tmp/pill-legal-v${VERSION}-linux-x86_64.tar.gz/pill-legal/pill-legal" | grep -q 'statically linked' || { echo "linux-x86_64 binary is not static" >&2; exit 1; }
file "$tmp/pill-legal-v${VERSION}-linux-arm64.tar.gz/pill-legal/pill-legal" | grep -q 'statically linked' || { echo "linux-arm64 binary is not static" >&2; exit 1; }
"$tmp/pill-legal-v${VERSION}-linux-x86_64.tar.gz/pill-legal/pill-legal" --version | grep -qx "$VERSION" || { echo "linux-x86_64 --version mismatch" >&2; exit 1; }
echo "archives OK"
