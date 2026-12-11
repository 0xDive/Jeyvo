#!/usr/bin/env python3
"""Derive Jeyvo's version from Git tags; never use a committed version file.

Production releases require a clean checkout exactly at one vMAJOR.MINOR.PATCH
Git tag. Ordinary builds also work in untagged checkouts and source ZIPs.
"""

import argparse
import re
import subprocess
import sys
from pathlib import Path
from typing import List, Optional

ROOT = Path(__file__).resolve().parents[1]
TAG = re.compile(r"v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\Z")


class VersionError(ValueError):
    """Version provenance cannot satisfy the requested build mode."""


def git(root: Path, *args: str) -> Optional[str]:
    try:
        process = subprocess.run(
            ["git", "-C", str(root), *args], capture_output=True,
            text=True, encoding="utf-8", timeout=15, check=False,
        )
    except (OSError, subprocess.TimeoutExpired):
        return None
    return process.stdout.strip() if process.returncode == 0 else None


def is_checkout(root: Path) -> bool:
    # Avoid reading an unrelated parent repository when building a source ZIP.
    top = git(root, "rev-parse", "--show-toplevel")
    return top is not None and Path(top).resolve() == root.resolve()


def head_tags(root: Path) -> List[str]:
    return sorted(
        (tag for tag in (git(root, "tag", "--points-at", "HEAD") or "").splitlines()
         if TAG.fullmatch(tag)),
        key=lambda tag: tuple(int(item) for item in tag[1:].split(".")),
    )


def clean_checkout(root: Path) -> bool:
    # Generated artifacts are ignored by .gitignore. Reject any other untracked
    # files too: new Go/Swift/JS source could otherwise enter a release.
    status = git(root, "status", "--porcelain", "--untracked-files=normal")
    return status == ""


def release_version(root: Path = ROOT) -> str:
    if not is_checkout(root):
        raise VersionError("Release requires a Git checkout; source ZIPs can only produce development builds")
    tags = head_tags(root)
    if len(tags) != 1:
        raise VersionError("Release requires exactly one vMAJOR.MINOR.PATCH tag pointing at HEAD")
    if not clean_checkout(root):
        raise VersionError("Release requires a clean Git checkout (modified or untracked non-ignored files)")
    return tags[0][1:]


def build_version(root: Path = ROOT) -> str:
    if not is_checkout(root):
        return "0.0.0-dev"
    tags = head_tags(root)
    if len(tags) == 1 and clean_checkout(root):
        return tags[0][1:]
    sha = git(root, "rev-parse", "--short=12", "HEAD")
    version = "0.0.0-dev" + ("+g" + sha if sha else "")
    if not clean_checkout(root):
        version += (".dirty" if sha else "+dirty")
    return version


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--release", action="store_true", help="Require an exact clean SemVer tag; used for installers and published artifacts")
    mode.add_argument("--build", action="store_true", help="Allow untagged and no-Git development builds (default)")
    args = parser.parse_args()
    try:
        print(release_version() if args.release else build_version())
    except VersionError as exc:
        print(f"Version error: {exc}", file=sys.stderr)
        return 2
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
