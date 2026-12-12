#!/usr/bin/env bash
# Build one self-contained Jeyvo executable for a supported target.
set -euo pipefail
cd "$(dirname "$0")/.."
command -v go >/dev/null || { echo 'Go 1.22+ is required.' >&2; exit 1; }
if command -v python3 >/dev/null 2>&1; then
  python=python3
elif command -v python >/dev/null 2>&1; then
  python=python
else
  echo 'Python 3 is required to determine the Jeyvo version.' >&2
  exit 1
fi
VERSION="$("$python" scripts/version.py --build)"
os="${1:-windows}"
arch="${2:-amd64}"
case "$os/$arch" in
  windows/amd64|linux/amd64|linux/arm64|darwin/amd64|darwin/arm64) ;;
  *) echo "Unsupported target: $os/$arch" >&2; exit 2 ;;
esac

mkdir -p dist/bin
# dist/bin is generated output. Keep only the five supported product names,
# including when upgrading a directory created by an earlier build script.
for file in dist/bin/*; do
  [[ -f "$file" ]] || continue
  case "${file##*/}" in
    Jeyvo.exe|jeyvo-linux-amd64|jeyvo-linux-arm64|jeyvo-darwin-amd64|jeyvo-darwin-arm64) ;;
    *) printf 'Removing obsolete build artifact: %s\n' "$file"; rm -f -- "$file" ;;
  esac
done
output="dist/bin/jeyvo-${os}-${arch}"
ldflags="-s -w -X main.version=${VERSION}"
if [[ "$os" == windows ]]; then
  output="dist/bin/Jeyvo.exe"
  ldflags="-s -w -H windowsgui -X main.version=${VERSION}"
fi

printf 'Building Jeyvo %s -> %s\n' "$os/$arch" "$output"
CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -buildvcs=false \
  -ldflags="$ldflags" -o "$output" ./cmd/jeyvo
if [[ "$os" != windows ]]; then chmod +x "$output"; fi
printf 'Ready: %s\n' "$output"
