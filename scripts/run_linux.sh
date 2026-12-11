#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) echo "Unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac
bin="dist/bin/jeyvo-linux-${arch}"
[[ -x "$bin" ]] || { echo "Missing $bin. Run scripts/build_all.sh first." >&2; exit 1; }
exec "./$bin" "$@"
