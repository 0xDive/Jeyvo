#!/usr/bin/env bash
# Remove only the installed app, never user settings or recordings.
set -euo pipefail
destination="${JEYVO_APPS_DIR:-$HOME/Applications}"
[[ ! -L "$destination/Jeyvo.app" ]] || { echo 'Refusing symlink removal' >&2; exit 1; }
rm -rf -- "$destination/Jeyvo.app"
echo 'Jeyvo.app removed; user data retained.'
