#!/usr/bin/env bash
# Reproducible release output: exactly one executable per supported target.
set -euo pipefail
cd "$(dirname "$0")/.."
# A new build invalidates previously staged third-party helpers and release ZIPs.
# Never reuse FFmpeg binaries from a previous release accidentally.
rm -rf dist/bin dist/third-party dist/releases
for target in linux/amd64 linux/arm64 windows/amd64 darwin/amd64 darwin/arm64; do
  ./scripts/build_target.sh "${target%/*}" "${target#*/}"
done
(
  cd dist/bin
  if command -v sha256sum >/dev/null; then sha256sum *; else shasum -a 256 *; fi
) > dist/SHA256SUMS
printf '\nFive Jeyvo platform builds in dist/bin/. Hashes: dist/SHA256SUMS\n'
