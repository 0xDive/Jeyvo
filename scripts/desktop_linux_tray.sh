#!/usr/bin/env bash
# The tray is UI only; systemd manages recorder process.
set -euo pipefail
command -v yad >/dev/null || { echo 'Install yad (sudo apt install yad)' >&2; exit 1; }
systemctl --user start jeyvo.service
ICON="${XDG_DATA_HOME:-$HOME/.local/share}/icons/jeyvo.png"
URL='http://127.0.0.1:8765'
exec yad --notification --image="$ICON" --text='Jeyvo' \
  --command="xdg-open $URL" \
  --menu="Открыть панель!xdg-open $URL|Остановить сервер!systemctl --user stop jeyvo.service"
