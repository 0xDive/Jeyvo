#!/usr/bin/env bash
# Universal, self-contained macOS menu-bar bundle (Intel + Apple Silicon).
set -euo pipefail
cd "$(dirname "$0")/.."
[[ "$(uname -s)" == Darwin ]] || { echo 'Requires a macOS build machine with Xcode Command Line Tools.' >&2; exit 1; }
for tool in swiftc lipo codesign xcrun; do command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }; done
VERSION="$(python3 scripts/version.py --release)"
[[ "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo 'Git release tag must be vMAJOR.MINOR.PATCH' >&2; exit 1; }
EDITION="${EDITION:-system}"
[[ "$EDITION" == system || "$EDITION" == bundled ]] || { echo 'EDITION must be system or bundled' >&2; exit 1; }
APP="$PWD/dist/Jeyvo.app"
RES="$APP/Contents/Resources"
MAC="$APP/Contents/MacOS"
for arch in amd64 arm64; do
  [[ -f "dist/bin/jeyvo-darwin-$arch" ]] || { echo "Missing Go engine for $arch" >&2; exit 1; }
  if [[ "$EDITION" == bundled ]]; then
    for file in ffmpeg ffprobe THIRD_PARTY_FFMPEG_LICENSE.txt THIRD_PARTY_FFMPEG_SOURCE.txt; do
      [[ -f "dist/third-party/darwin-$arch/$file" ]] || { echo "Incomplete FFmpeg $arch: $file" >&2; exit 1; }
    done
  fi
done
# Remove all old app payload to prevent accidentally shipping stale media helpers.
rm -rf "$APP"
mkdir -p "$MAC" "$RES"
sdk="$(xcrun --sdk macosx --show-sdk-path)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
swiftc -O -target x86_64-apple-macos13.0 -sdk "$sdk" packaging/macos/JeyvoMenu.swift -framework Cocoa -o "$tmp/Jeyvo-x86_64"
swiftc -O -target arm64-apple-macos13.0 -sdk "$sdk" packaging/macos/JeyvoMenu.swift -framework Cocoa -o "$tmp/Jeyvo-arm64"
lipo -create "$tmp/Jeyvo-x86_64" "$tmp/Jeyvo-arm64" -output "$MAC/Jeyvo"
chmod 0755 "$MAC/Jeyvo"
for arch in amd64 arm64; do
  install -m 0755 "dist/bin/jeyvo-darwin-$arch" "$RES/jeyvo-darwin-$arch"
  if [[ "$EDITION" == bundled ]]; then
    for tool in ffmpeg ffprobe; do
      install -m 0755 "dist/third-party/darwin-$arch/$tool" "$RES/$tool-darwin-$arch"
    done
    for name in THIRD_PARTY_FFMPEG_LICENSE.txt THIRD_PARTY_FFMPEG_SOURCE.txt; do
      install -m 0644 "dist/third-party/darwin-$arch/$name" "$RES/${name%.txt}-$arch.txt"
    done
  fi
done
cp internal/webui/static/tray.png "$RES/jeyvo-tray.png"
printf '%s\n' "$EDITION" > "$RES/EDITION.txt"
cat > "$APP/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>app.jeyvo.desktop</string>
<key>CFBundleName</key><string>Jeyvo</string>
<key>CFBundleDisplayName</key><string>Jeyvo</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleExecutable</key><string>Jeyvo</string>
<key>CFBundleShortVersionString</key><string>${VERSION}</string>
<key>CFBundleVersion</key><string>${VERSION}</string>
<key>LSUIElement</key><true/>
<key>NSHighResolutionCapable</key><true/>
<key>NSAppTransportSecurity</key><dict><key>NSAllowsLocalNetworking</key><true/></dict>
</dict></plist>
PLIST
identity="${JEYVO_SIGN_IDENTITY:--}"
# Sign individual executable helpers before signing the sealed app bundle.
for executable in "$RES"/jeyvo-darwin-* "$RES"/ffmpeg-darwin-* "$RES"/ffprobe-darwin-*; do
  [[ -f "$executable" ]] || continue
  codesign --force --sign "$identity" "$executable"
done
codesign --force --sign "$identity" "$APP"
codesign --verify --strict --verbose=1 "$APP"
[[ "$(lipo -archs "$MAC/Jeyvo")" == *x86_64* && "$(lipo -archs "$MAC/Jeyvo")" == *arm64* ]] || { echo 'Not a universal menu-bar executable' >&2; exit 1; }
printf 'Universal Jeyvo.app %s (%s) created: %s\n' "$VERSION" "$EDITION" "$APP"
