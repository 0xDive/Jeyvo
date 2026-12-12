#!/usr/bin/env bash
# Package a native Linux Jeyvo executable as an AppImage. The AppImage remains
# portable and is deliberately separate from the systemd-user ZIP installer.
set -euo pipefail
cd "$(dirname "$0")/.."
[[ "$(uname -s)" == Linux ]] || { echo 'AppImage creation requires Linux' >&2; exit 1; }
arch="${1:-$(go env GOARCH)}"
edition="${2:-system}"
[[ "$arch" == amd64 || "$arch" == arm64 ]] || { echo 'Expected amd64 or arm64' >&2; exit 2; }
[[ "$edition" == system || "$edition" == bundled ]] || { echo 'Expected system or bundled' >&2; exit 2; }
case "$(uname -m)/$arch" in x86_64/amd64|aarch64/arm64) ;; *) echo 'Build AppImage on a native matching-architecture runner' >&2; exit 2;; esac
appimagetool="${APPIMAGETOOL:-}"
[[ -f "$appimagetool" && -x "$appimagetool" ]] || { echo 'Set APPIMAGETOOL to a verified executable' >&2; exit 2; }
runtime="${APPIMAGE_RUNTIME:-}"
[[ -s "$runtime" ]] || { echo 'Set APPIMAGE_RUNTIME to the SHA-256-verified runtime' >&2; exit 2; }
version="$(python3 scripts/version.py --release)"
binary="dist/bin/jeyvo-linux-$arch"
[[ -s "$binary" ]] || { echo "Missing $binary" >&2; exit 1; }
root="$(mktemp -d)"
trap 'rm -rf -- "$root"' EXIT
appdir="$root/Jeyvo.AppDir"
mkdir -p "$appdir/usr/bin" "$appdir/usr/share/applications" "$appdir/usr/share/icons/hicolor/256x256/apps"
install -m 0755 "$binary" "$appdir/usr/bin/jeyvo"
printf '%s\n' "$edition" > "$appdir/usr/bin/EDITION.txt"
if [[ "$edition" == bundled ]]; then
  vendor="dist/third-party/linux-$arch"
  for f in ffmpeg ffprobe THIRD_PARTY_FFMPEG_LICENSE.txt THIRD_PARTY_FFMPEG_SOURCE.txt; do
    [[ -s "$vendor/$f" ]] || { echo "Bundled AppImage missing $f" >&2; exit 1; }
    install -m "$(case "$f" in ffmpeg|ffprobe) echo 0755;; *) echo 0644;; esac)" "$vendor/$f" "$appdir/usr/bin/$f"
  done
fi
cat > "$appdir/AppRun" <<'RUN'
#!/bin/sh
set -eu
HERE="$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)"
export PATH="$HERE/usr/bin:$PATH"
exec "$HERE/usr/bin/jeyvo" "$@"
RUN
chmod 0755 "$appdir/AppRun"
cat > "$appdir/usr/share/applications/jeyvo.desktop" <<'DESKTOP'
[Desktop Entry]
Type=Application
Name=Jeyvo
Comment=Record and manage live streams
Exec=jeyvo
Icon=jeyvo
Terminal=false
Categories=AudioVideo;Network;
DESKTOP
cp internal/webui/static/tray.png "$appdir/usr/share/icons/hicolor/256x256/apps/jeyvo.png"
ln -s usr/share/applications/jeyvo.desktop "$appdir/jeyvo.desktop"
ln -s usr/share/icons/hicolor/256x256/apps/jeyvo.png "$appdir/jeyvo.png"
mkdir -p dist/releases
output="$PWD/dist/releases/Jeyvo-${version}-linux-${arch}-${edition}.AppImage"
rm -f -- "$output"
# APPIMAGE_EXTRACT_AND_RUN removes the FUSE requirement on GitHub Actions.
ARCH="$(case "$arch" in amd64) echo x86_64;; arm64) echo aarch64;; esac)" \
APPIMAGE_EXTRACT_AND_RUN=1 "$appimagetool" --runtime-file "$runtime" "$appdir" "$output"
chmod 0755 "$output"
[[ -s "$output" ]] || { echo 'AppImage tool returned no package' >&2; exit 1; }
echo "AppImage: $output"
