#!/usr/bin/env bash
# Exercise native installers on branches/PRs without publishing release tags.
# The temporary tag exists only in this isolated CI checkout and is never pushed.
set -euo pipefail
cd "$(dirname "$0")/.."
if command -v python3 >/dev/null 2>&1; then
  python=python3
else
  python=python
fi
if git tag --points-at HEAD | grep -Eq '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'; then
  # A real tag already exists: verify it rather than introducing a second tag.
  "$python" scripts/version.py --release
  exit 0
fi
for patch in {0..99}; do
  tag="v0.0.$patch"
  if git show-ref --verify --quiet "refs/tags/$tag"; then
    continue
  fi
  git tag "$tag"
  "$python" scripts/version.py --release
  exit 0
done
echo 'No unused CI-only version tags in v0.0.0...v0.0.99' >&2
exit 1
