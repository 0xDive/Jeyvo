#!/usr/bin/env bash
# GUI Installer package for the exact already-built universal .app edition.
set -euo pipefail
cd "$(dirname "$0")/.."
[[ "$(uname -s)" == Darwin ]] || { echo 'Requires macOS' >&2; exit 1; }
command -v pkgbuild >/dev/null || { echo 'pkgbuild unavailable' >&2; exit 1; }
version="$(python3 scripts/version.py --release)"
edition="${EDITION:-system}"
[[ "$edition" == system || "$edition" == bundled ]] || exit 2
app="$PWD/dist/Jeyvo.app"
[[ -d "$app" && "$(cat "$app/Contents/Resources/EDITION.txt")" == "$edition" ]] || { echo 'Incorrect .app edition' >&2; exit 2; }
codesign --verify --strict "$app"
root="$(mktemp -d)"
trap 'rm -rf -- "$root"' EXIT
mkdir -p "$root/payload/Applications" "$root/scripts"
ditto "$app" "$root/payload/Applications/Jeyvo.app"
# pkgbuild does not remove obsolete payload members on edition changes.
# The preinstall hook moves the entire old bundle out of the way; if package
# installation fails, macOS Installer reports failure (backup is left for recovery).
cat > "$root/scripts/preinstall" <<'SCRIPT'
#!/bin/bash
set -euo pipefail
app='/Applications/Jeyvo.app'
old='/Applications/.Jeyvo.previous-update.app'
[[ ! -L "$app" && ! -L "$old" ]] || exit 1
# Never delete a recovery backup from an interrupted previous installation.
[[ ! -e "$old" ]] || { echo 'Recover the previous Jeyvo bundle first' >&2; exit 1; }
if [[ -d "$app" ]]; then mv "$app" "$old"; fi
SCRIPT
cat > "$root/scripts/postinstall" <<'SCRIPT'
#!/bin/bash
set -euo pipefail
app='/Applications/Jeyvo.app'
old='/Applications/.Jeyvo.previous-update.app'
if /usr/bin/codesign --verify --strict "$app"; then
  rm -rf -- "$old"
else
  rm -rf -- "$app"
  if [[ -d "$old" ]]; then mv "$old" "$app"; fi
  exit 1
fi
SCRIPT
chmod 0755 "$root/scripts/"*
mkdir -p dist/releases
out="$PWD/dist/releases/Jeyvo-${version}-macos-universal-${edition}-Setup.pkg"
rm -f "$out"
pkgbuild --root "$root/payload" --install-location / \
  --identifier app.jeyvo.desktop.pkg --version "$version" \
  --scripts "$root/scripts" "$out"
pkgutil --check-signature "$out" || true
pkgutil --expand "$out" "$root/expanded"
[[ -f "$root/expanded/PackageInfo" ]] || { echo 'Invalid .pkg output' >&2; exit 1; }
echo "macOS installer: $out"
