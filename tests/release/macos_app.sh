#!/usr/bin/env bash
# Native macOS release test: build -> ZIP -> install -> update -> rejected update -> uninstall.
set -euo pipefail
cd "$(dirname "$0")/../.."
[[ "$(uname -s)" == Darwin ]] || { echo 'Run on a native macOS runner.' >&2; exit 1; }
edition="${1:-system}"
[[ "$edition" == system || "$edition" == bundled ]] || { echo 'Invalid edition' >&2; exit 2; }
version="$(python3 scripts/version.py --release)"
IFS=. read -r major minor patch <<< "$version"
update_version="${major}.${minor}.$((patch + 1))"
app="dist/Jeyvo.app"
release_zip="dist/releases/Jeyvo-${version}-macos-universal-${edition}.zip"
[[ -d "$app" && -f "$release_zip" ]] || { echo 'Missing signed app or release ZIP' >&2; exit 1; }
[[ "$(/usr/libexec/PlistBuddy -c 'Print CFBundleIdentifier' "$app/Contents/Info.plist")" == 'app.jeyvo.desktop' ]]
archs="$(lipo -archs "$app/Contents/MacOS/Jeyvo")"
[[ "$archs" == *x86_64* && "$archs" == *arm64* ]]
codesign --verify --strict "$app"
[[ "$(cat "$app/Contents/Resources/EDITION.txt")" == "$edition" ]]
if [[ "$edition" == bundled ]]; then
  for arch in amd64 arm64; do
    for tool in ffmpeg ffprobe; do
      [[ -x "$app/Contents/Resources/$tool-darwin-$arch" ]] || exit 1
    done
  done
fi

tmp="$(mktemp -d)"
trap 'rm -rf -- "$tmp"' EXIT
mkdir -p "$tmp/release" "$tmp/Applications" "$tmp/Home/Library/Application Support/Jeyvo" "$tmp/Home/Jeyvo_Recordings"
ditto -x -k "$release_zip" "$tmp/release"
[[ -x "$tmp/release/install.sh" && -x "$tmp/release/uninstall.sh" ]]
codesign --verify --strict "$tmp/release/Jeyvo.app"
if [[ "$edition" == bundled ]]; then
  arch="$(uname -m)"
  [[ "$arch" == arm64 ]] && arch=arm64 || arch=amd64
  "$tmp/release/Jeyvo.app/Contents/Resources/ffmpeg-darwin-$arch" -version >/dev/null
  "$tmp/release/Jeyvo.app/Contents/Resources/ffprobe-darwin-$arch" -version >/dev/null
fi
settings="$tmp/Home/Library/Application Support/Jeyvo/settings.json"
recording="$tmp/Home/Jeyvo_Recordings/record.ts"
printf '{"preserve":true}\n' > "$settings"
printf 'MPEG-TS original recording' > "$recording"
export HOME="$tmp/Home"
export JEYVO_APPS_DIR="$tmp/Applications"
installed="$JEYVO_APPS_DIR/Jeyvo.app"
assert_data() {
  [[ "$(cat "$settings")" == '{"preserve":true}' ]]
  [[ "$(cat "$recording")" == 'MPEG-TS original recording' ]]
}

bash "$tmp/release/install.sh"
[[ -x "$installed/Contents/MacOS/Jeyvo" ]]
codesign --verify --strict "$installed"
[[ "$(/usr/libexec/PlistBuddy -c 'Print CFBundleVersion' "$installed/Contents/Info.plist")" == "$version" ]]
assert_data

# Build a legitimate, differently versioned update and re-sign only the staging copy.
/usr/libexec/PlistBuddy -c "Set :CFBundleVersion ${update_version}" "$tmp/release/Jeyvo.app/Contents/Info.plist"
/usr/libexec/PlistBuddy -c "Set :CFBundleShortVersionString ${update_version}" "$tmp/release/Jeyvo.app/Contents/Info.plist"
codesign --force --sign - "$tmp/release/Jeyvo.app"
codesign --verify --strict "$tmp/release/Jeyvo.app"
bash "$tmp/release/install.sh"
[[ "$(/usr/libexec/PlistBuddy -c 'Print CFBundleVersion' "$installed/Contents/Info.plist")" == "$update_version" ]]
assert_data

# Tampering with the next update must fail WITHOUT replacing the installed app.
printf '\nTAMPERED\n' >> "$tmp/release/Jeyvo.app/Contents/MacOS/Jeyvo"
if bash "$tmp/release/install.sh"; then
  echo 'UNSAFE: installer accepted a broken signature' >&2; exit 1
fi
[[ "$(/usr/libexec/PlistBuddy -c 'Print CFBundleVersion' "$installed/Contents/Info.plist")" == "$update_version" ]]
codesign --verify --strict "$installed"
assert_data

bash "$tmp/release/uninstall.sh"
[[ ! -e "$installed" ]]
assert_data

# Never follow a symlink in the app installation destination.
ln -s "$tmp/Home/Jeyvo_Recordings" "$installed"
if bash "$tmp/release/uninstall.sh"; then
  echo 'UNSAFE: symlink uninstall was allowed' >&2; exit 1
fi
[[ -f "$recording" ]]
[[ -L "$installed" ]]

echo "PASS: native universal $edition app, release ZIP, real update, invalid signature, uninstall, data safety"
