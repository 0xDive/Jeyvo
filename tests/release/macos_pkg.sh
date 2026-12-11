#!/usr/bin/env bash
# Intended for an isolated GitHub macOS runner, never for a developer machine.
set -euo pipefail
[[ "$(uname -s)" == Darwin && "${CI:-}" == true ]] || { echo 'Only on disposable macOS CI hosts' >&2; exit 2; }
cd "$(dirname "$0")/../.."
version="$(python3 scripts/version.py --release)"
app='/Applications/Jeyvo.app'
[[ ! -e "$app" ]] || { echo 'Pre-existing Jeyvo installation; refusing destructive test' >&2; exit 1; }
state="$(mktemp -d)"
trap 'sudo rm -rf -- "$app" /Applications/.Jeyvo.previous-update.app; rm -rf -- "$state"' EXIT
mkdir -p "$state/Jeyvo_Recordings"
printf 'test recording\n' > "$state/Jeyvo_Recordings/protected.ts"
for edition in bundled system; do
  pkg="dist/releases/Jeyvo-${version}-macos-universal-${edition}-Setup.pkg"
  [[ -f "$pkg" ]] || exit 1
  sudo installer -pkg "$pkg" -target /
  [[ "$(cat "$app/Contents/Resources/EDITION.txt")" == "$edition" ]] || exit 1
  codesign --verify --strict "$app"
  "$app/Contents/Resources/jeyvo-darwin-$(uname -m | sed 's/x86_64/amd64/')" --version | grep "$version"
  if [[ "$edition" == bundled ]]; then
    [[ -f "$app/Contents/Resources/ffprobe-darwin-arm64" ]] || exit 1
  else
    [[ ! -e "$app/Contents/Resources/ffprobe-darwin-arm64" ]] || exit 1
  fi
done
[[ "$(cat "$state/Jeyvo_Recordings/protected.ts")" == 'test recording' ]] || exit 1
