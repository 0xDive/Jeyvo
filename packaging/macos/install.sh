#!/usr/bin/env bash
# Install or update the release app without touching ~/Library/Application Support/Jeyvo.
set -euo pipefail
cd "$(dirname "$0")"
[[ "$(uname -s)" == Darwin ]] || { echo 'macOS required' >&2; exit 1; }
[[ ! -L Jeyvo.app && -d Jeyvo.app && -x Jeyvo.app/Contents/MacOS/Jeyvo ]] || { echo 'Missing Jeyvo.app' >&2; exit 1; }
command -v codesign >/dev/null || { echo 'codesign required' >&2; exit 1; }
codesign --verify --strict Jeyvo.app
[[ "$(/usr/libexec/PlistBuddy -c 'Print CFBundleIdentifier' Jeyvo.app/Contents/Info.plist)" == 'app.jeyvo.desktop' ]] || {
  echo 'Unexpected macOS application bundle identifier' >&2; exit 1;
}
destination="${JEYVO_APPS_DIR:-$HOME/Applications}"
mkdir -p "$destination"
[[ ! -L "$destination/Jeyvo.app" ]] || { echo 'Unsafe symlink destination' >&2; exit 1; }
app="$destination/Jeyvo.app"
new="$destination/.Jeyvo.new.$$"
old="$destination/.Jeyvo.old.$$"
trap 'rm -rf -- "$new"' EXIT
# ditto preserves bundle metadata and signatures that cp -R may lose.
ditto Jeyvo.app "$new"
codesign --verify --strict "$new"
if [[ -d "$app" ]]; then mv "$app" "$old"; fi
if mv "$new" "$app" && codesign --verify --strict "$app"; then
  rm -rf -- "$old"
  echo "Installed: $app"
  echo 'Existing recordings and settings preserved.'
else
  rm -rf -- "$app"
  if [[ -d "$old" ]]; then mv "$old" "$app"; fi
  echo 'Update failed, previous app restored.' >&2
  exit 1
fi
