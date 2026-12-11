#!/bin/sh
# Called from a detached session only after Jeyvo verified the official release.
# Receives a *verified* staged asset and hash; never touches the recordings.
set -eu
source=$1
target=$2
expected=$3
parent=$4
case "$target" in /*) ;; *) exit 2;; esac
[ -f "$source" ] && [ -f "$target" ] && [ ! -L "$target" ] || exit 2
[ -w "$(dirname "$target")" ] || exit 2
# Wait until the running AppImage releases its executable and the local port.
i=0
while kill -0 "$parent" 2>/dev/null; do
  i=$((i+1))
  [ "$i" -lt 120 ] || exit 3
  sleep 1
done
actual=$(sha256sum "$source" | cut -d ' ' -f 1)
[ "$actual" = "$expected" ] || exit 4
tmp="$target.jeyvo-update.$$"
backup="$target.jeyvo-previous"
trap 'rm -f -- "$tmp"' EXIT
[ ! -L "$backup" ] || exit 5
cp -- "$source" "$tmp"
chmod 0755 "$tmp"
[ "$(sha256sum "$tmp" | cut -d ' ' -f 1)" = "$expected" ] || exit 6
# Retain one previous executable for a manual rollback.
rm -f -- "$backup"
mv -- "$target" "$backup"
if ! mv -- "$tmp" "$target"; then
  mv -- "$backup" "$target" || true
  exit 7
fi
nohup "$target" >/dev/null 2>&1 </dev/null &
