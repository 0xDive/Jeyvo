#!/usr/bin/env bash
# Archive a macOS .app preserving code-signature metadata, plus install tools.
set -euo pipefail
cd "$(dirname "$0")/.."
[[ "$(uname -s)" == Darwin ]] || { echo 'Run on macOS.' >&2; exit 1; }
VERSION="$(python3 scripts/version.py --release)"
EDITION="${EDITION:-system}"
APP="$PWD/dist/Jeyvo.app"
[[ -d "$APP" ]] || { echo 'Build Jeyvo.app first' >&2; exit 1; }
[[ "$(cat "$APP/Contents/Resources/EDITION.txt")" == "$EDITION" ]] || {
  echo 'Requested FFmpeg edition does not match the built .app. Rebuild it first.' >&2; exit 1;
}
[[ "$(/usr/libexec/PlistBuddy -c 'Print CFBundleShortVersionString' "$APP/Contents/Info.plist")" == "$VERSION" ]] || {
  echo 'App version does not match the Git release tag; rebuild Jeyvo.app.' >&2; exit 1;
}
codesign --verify --strict "$APP"
mkdir -p dist/releases
output="$PWD/dist/releases/Jeyvo-${VERSION}-macos-universal-${EDITION}.zip"
rm -f "$output"
(cd dist && ditto -ck --sequesterRsrc --keepParent Jeyvo.app "$output")
python3 - "$output" <<'PY'
import pathlib, sys, zipfile
root=pathlib.Path.cwd()
with zipfile.ZipFile(sys.argv[1],'a') as z:
    for filename in ('install.sh','uninstall.sh'):
        content=(root/'packaging/macos'/filename).read_bytes()
        info=zipfile.ZipInfo(filename)
        info.create_system=3
        info.external_attr=(0o100755 << 16)
        z.writestr(info, content, compress_type=zipfile.ZIP_DEFLATED)
    z.writestr('INSTALL.txt','Unzip on macOS, then run bash install.sh or copy Jeyvo.app into ~/Applications.\nTo uninstall, run bash uninstall.sh.\nData and recordings remain under their existing user-managed paths.\n')
with zipfile.ZipFile(sys.argv[1]) as z:
    assert "Jeyvo.app/Contents/MacOS/Jeyvo" in z.namelist()
    assert z.testzip() is None
PY
printf 'macOS universal release: %s\n' "$output"
