#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
"$ROOT/scripts/install_systemd_user.sh"
ICON_DIR="${XDG_DATA_HOME:-$HOME/.local/share}/icons"
mkdir -p "$ICON_DIR" "$HOME/.local/bin" "$HOME/.config/autostart"
install -m 0644 "$ROOT/internal/webui/static/tray.png" "$ICON_DIR/jeyvo.png"
install -m 0755 "$ROOT/scripts/desktop_linux_tray.sh" "$HOME/.local/bin/jeyvo-tray"
cat > "$HOME/.config/autostart/jeyvo-tray.desktop" <<ENTRY
[Desktop Entry]
Type=Application
Name=Jeyvo
Comment=Запись стримов
Exec="$HOME/.local/bin/jeyvo-tray"
Icon=$ICON_DIR/jeyvo.png
Terminal=false
Categories=AudioVideo;Utility;
X-GNOME-Autostart-enabled=true
ENTRY
printf 'Installed Jeyvo. For optional tray: sudo apt install yad\n'
