#!/usr/bin/env bash
# Install/update Jeyvo as a per-user LaunchAgent on macOS.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
case "$(uname -m)" in
  x86_64) arch=amd64 ;;
  arm64) arch=arm64 ;;
  *) echo 'Unsupported CPU' >&2; exit 1 ;;
esac
BIN="$ROOT/dist/bin/jeyvo-darwin-${arch}"
[[ -x "$BIN" ]] || { echo "Missing executable: $BIN" >&2; exit 1; }
DEST="$HOME/Library/Application Support/Jeyvo/bin"
mkdir -p "$DEST" "$HOME/Library/LaunchAgents"
install -m 0755 "$BIN" "$DEST/.jeyvo-server.new"
mv -f "$DEST/.jeyvo-server.new" "$DEST/jeyvo-server"
PLIST="$HOME/Library/LaunchAgents/app.jeyvo.server.plist"
xml() { sed -e 's/\&/\&amp;/g' -e 's/</\&lt;/g' -e 's/>/\&gt;/g' -e 's/"/\&quot;/g'; }
BIN_XML="$(printf '%s' "$DEST/jeyvo-server" | xml)"
cat > "$PLIST" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>app.jeyvo.server</string>
<key>ProgramArguments</key><array><string>$BIN_XML</string></array>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><true/>
</dict></plist>
PLIST
launchctl bootout "gui/$(id -u)" "$PLIST" 2>/dev/null || true
launchctl bootstrap "gui/$(id -u)" "$PLIST"
printf 'Jeyvo LaunchAgent installed: %s\n' "$PLIST"
