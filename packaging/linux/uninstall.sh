#!/usr/bin/env bash
# Uninstall the per-user service, preserving all persistent Jeyvo data.
set -euo pipefail
app_root="$HOME/.local/share/jeyvo"
unit="$HOME/.config/systemd/user/jeyvo.service"
[[ ! -L "$app_root" && ! -L "$app_root/app" && ! -L "$unit" ]] || { echo 'Unsafe symlink; refusing uninstall.' >&2; exit 1; }
if command -v systemctl >/dev/null; then
  systemctl --user stop jeyvo.service >/dev/null 2>&1 || true
  systemctl --user disable jeyvo.service >/dev/null 2>&1 || true
fi
rm -rf -- "$app_root/app"
rm -f -- "$unit"
if command -v systemctl >/dev/null; then systemctl --user daemon-reload || true; fi
echo 'Jeyvo application removed; recordings, configuration and credentials remain untouched.'
