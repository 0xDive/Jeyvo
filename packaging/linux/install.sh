#!/usr/bin/env bash
# Install/update the Jeyvo per-user service from an extracted release archive.
# Persistent data and recordings are never located in the replaced app directory.
set -euo pipefail
cd "$(dirname "$0")"
[[ -f jeyvo && -f jeyvo.service && -f SHA256SUMS ]] || { echo 'Incomplete Jeyvo release archive.' >&2; exit 1; }
command -v sha256sum >/dev/null || { echo 'sha256sum is required.' >&2; exit 1; }
command -v systemctl >/dev/null || { echo 'systemctl is required.' >&2; exit 1; }
sha256sum --check --strict SHA256SUMS
app_root="$HOME/.local/share/jeyvo"
app="$app_root/app"
units="$HOME/.config/systemd/user"
unit="$units/jeyvo.service"
[[ ! -L "$app_root" && ! -L "$app" && ! -L "$units" && ! -L "$unit" ]] || { echo 'Unsafe symlink in service or installation path.' >&2; exit 1; }
mkdir -p "$app_root" "$units"
new="$(mktemp -d "$app_root/.new.XXXXXXXX")"
backup="$app_root/.previous-$$"
unitbackup="$units/.jeyvo.service.previous-$$"
old_exists=false
unit_exists=false
swapped=false
cleanup() { rm -rf -- "$new"; }
trap cleanup EXIT
install -m 0755 jeyvo "$new/jeyvo"
if [[ -f EDITION.txt ]]; then install -m 0644 EDITION.txt "$new/EDITION.txt"; fi
for f in ffmpeg ffprobe; do
  if [[ -f "$f" ]]; then install -m 0755 "$f" "$new/$f"; fi
done
for f in THIRD_PARTY_FFMPEG_LICENSE.txt THIRD_PARTY_FFMPEG_SOURCE.txt; do
  if [[ -f "$f" ]]; then install -m 0644 "$f" "$new/$f"; fi
done
# Single consistent swap of complete program directory and service unit.
if [[ -d "$app" ]]; then old_exists=true; fi
if [[ -f "$unit" ]]; then unit_exists=true; cp -p "$unit" "$unitbackup"; fi
systemctl --user stop jeyvo.service >/dev/null 2>&1 || true
if $old_exists; then mv -- "$app" "$backup"; fi
mv -- "$new" "$app"
swapped=true
if install -m 0644 jeyvo.service "$unit" && systemctl --user daemon-reload && systemctl --user enable jeyvo.service && systemctl --user restart jeyvo.service; then
  rm -rf -- "$backup"
  rm -f -- "$unitbackup"
  echo "Jeyvo installed: $app"
  echo 'Recordings and settings were not modified.'
else
  echo 'Service update failed; restoring the previous installation.' >&2
  if $swapped; then rm -rf -- "$app"; fi
  if $old_exists; then mv -- "$backup" "$app"; fi
  if $unit_exists; then mv -- "$unitbackup" "$unit"; else rm -f -- "$unit"; fi
  systemctl --user daemon-reload || true
  if $old_exists; then systemctl --user restart jeyvo.service || true; fi
  exit 1
fi
