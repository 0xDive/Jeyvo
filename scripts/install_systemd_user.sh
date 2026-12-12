#!/usr/bin/env bash
# Source-checkout helper: package the native build and use the same installer as GitHub releases.
set -euo pipefail
cd "$(dirname "$0")/.."
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) echo 'Unsupported architecture' >&2; exit 1 ;;
esac
python3 scripts/package_release.py --target "linux/${arch}" --edition system
archive="$PWD/dist/releases/Jeyvo-$(python3 scripts/version.py --release)-linux-${arch}-system.zip"
folder="$(mktemp -d)"
trap 'rm -rf "$folder"' EXIT
python3 - "$archive" "$folder" <<'PY'
import sys, zipfile
with zipfile.ZipFile(sys.argv[1]) as z:
    z.extractall(sys.argv[2])
PY
bash "$folder/install.sh"
