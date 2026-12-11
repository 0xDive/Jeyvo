#!/usr/bin/env python3
"""Validate Jeyvo's release packages without generating extra release assets.

Each release contains exactly two editions of ten platform packages. Their SHA-256 digests
are calculated for the GitHub Release description, never written as separate
SHA256SUMS, SBOM or manifest attachments. Platform ZIPs retain their existing
embedded checksums so their contents can be checked before publication.
"""

import argparse
import hashlib
import re
import stat
import subprocess
import sys
import zipfile
from pathlib import Path, PurePosixPath

sys.path.insert(0, str(Path(__file__).resolve().parent))
from version import release_version

VERSION_PATTERN = re.compile(r"[0-9]+\.[0-9]+\.[0-9]+\Z")
REPOSITORY_PATTERN = re.compile(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+\Z")
SHA256_PATTERN = re.compile(r"([a-f0-9]{64})  ([^\n\r]+)\Z")
EMBEDDED_CHECKSUMS = "SHA256SUMS"
NOTES_CHECKSUM_BLOCK = re.compile(
    r"(?ms)^<details>\r?\n<summary>SHA-256 checksums</summary>\r?\n\r?\n"
    r"```text\r?\n(.*?)\r?\n```\r?\n\r?\n</details>$"
)


def expected(version):
    prefix = f"Jeyvo-{version}-"
    return {
        prefix + suffix.format(edition=edition)
        for edition in ("system", "bundled")
        for suffix in (
            "linux-amd64-{edition}.zip",
            "linux-arm64-{edition}.zip",
            "linux-amd64-{edition}.AppImage",
            "linux-arm64-{edition}.AppImage",
            "windows-amd64-{edition}.zip",
            "windows-amd64-{edition}-Setup.exe",
            "darwin-amd64-{edition}.zip",
            "darwin-arm64-{edition}.zip",
            "macos-universal-{edition}.zip",
            "macos-universal-{edition}-Setup.pkg",
        )
    }


def sha256_file(path):
    hasher = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            hasher.update(chunk)
    return hasher.hexdigest()


def sha256_member(archive, name):
    hasher = hashlib.sha256()
    with archive.open(name) as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            hasher.update(chunk)
    return hasher.hexdigest()


def verify_zip(path: Path):
    edition = "bundled" if path.stem.endswith("-bundled") else "system"
    if edition == "system" and not path.stem.endswith("-system"):
        raise ValueError(f"Unrecognized edition for {path.name}")
    is_macos_app = "macos-universal" in path.name
    is_windows = "windows-amd64" in path.name
    is_macos_binary = "darwin-" in path.name
    suffix = ".exe" if is_windows else ""
    with zipfile.ZipFile(path, "r") as archive:
        bad = archive.testzip()
        if bad is not None:
            raise ValueError(f"Damaged member {bad} in {path.name}")
        names = archive.namelist()
        if not names or len(names) != len(set(names)):
            raise ValueError(f"Duplicate or empty ZIP entries in {path.name}")
        for name in names:
            parts = PurePosixPath(name).parts
            if (name.startswith("/") or ".." in parts or "\\" in name
                    or any(not part or part == "." for part in parts)):
                raise ValueError(f"Unsafe ZIP path {name} in {path.name}")
            item = archive.getinfo(name)
            if item.create_system == 3 and stat.S_ISLNK(item.external_attr >> 16):
                raise ValueError(f"Unexpected symbolic link {name} in {path.name}")
        if is_macos_app:
            for member in ("Jeyvo.app/Contents/Info.plist", "Jeyvo.app/Contents/MacOS/Jeyvo",
                           "Jeyvo.app/Contents/Resources/EDITION.txt", "install.sh", "uninstall.sh"):
                if member not in names:
                    raise ValueError(f"Missing macOS bundle or installer item {member}")
            if archive.read("Jeyvo.app/Contents/Resources/EDITION.txt").decode().strip() != edition:
                raise ValueError(f"Incorrect macOS edition marker in {path.name}")
            resources = "Jeyvo.app/Contents/Resources/"
            bundled_items = {resources + f"{tool}-darwin-{arch}"
                             for tool in ("ffmpeg", "ffprobe") for arch in ("amd64", "arm64")}
            bundled_items |= {resources + f"THIRD_PARTY_FFMPEG_{kind}-{arch}.txt"
                              for kind in ("LICENSE", "SOURCE") for arch in ("amd64", "arm64")}
        else:
            if EMBEDDED_CHECKSUMS not in names:
                raise ValueError(f"Missing embedded checksums in {path.name}")
            manifest = archive.read(EMBEDDED_CHECKSUMS).decode("ascii").splitlines()
            items = set(names) - {EMBEDDED_CHECKSUMS}
            verified = set()
            for line in manifest:
                match = SHA256_PATTERN.fullmatch(line)
                if match is None:
                    raise ValueError(f"Malformed embedded checksum in {path.name}")
                digest, name = match.groups()
                if name not in items or name in verified:
                    raise ValueError(f"Missing or duplicate checksum target {name}")
                if sha256_member(archive, name) != digest:
                    raise ValueError(f"Checksum mismatch: {path.name}:{name}")
                verified.add(name)
            if items != verified:
                raise ValueError(f"Incomplete checksums in {path.name}: {items - verified}")
            bundled_items = {"ffmpeg" + suffix, "ffprobe" + suffix,
                             "THIRD_PARTY_FFMPEG_LICENSE.txt", "THIRD_PARTY_FFMPEG_SOURCE.txt"}
        if edition == "bundled":
            if not bundled_items <= set(names):
                raise ValueError(f"Bundled edition missing FFmpeg/FFprobe or license: {path.name}: {sorted(bundled_items - set(names))}")
        elif bundled_items & set(names):
            raise ValueError(f"System edition unexpectedly contains bundled FFmpeg: {path.name}")
        if not is_macos_app and not is_macos_binary and not is_windows:
            if "install.sh" not in names or "jeyvo" not in names:
                raise ValueError(f"Incomplete Linux release: {path.name}")


def git_head(root):
    result = subprocess.run(["git", "-C", str(root), "rev-parse", "HEAD"],
                            capture_output=True, text=True, check=True)
    sha = result.stdout.strip()
    if re.fullmatch(r"[0-9a-f]{40}", sha) is None:
        raise ValueError("Expected a full Git commit SHA")
    return sha


def verify(root: Path, tag: str, directory: Path, repository: str = None):
    """Return the exact name, size and SHA-256 for each validated release asset."""
    version = release_version(root)
    if not VERSION_PATTERN.fullmatch(version) or tag != f"v{version}":
        raise ValueError(f"Release tag {tag!r} must match the checked-out Git tag v{version}")
    if repository is not None and not REPOSITORY_PATTERN.fullmatch(repository):
        raise ValueError("Invalid GitHub repository slug")
    directory = directory.resolve(strict=True)
    if not directory.is_dir():
        raise ValueError("Release asset directory is not a directory")
    present = {f.name for f in directory.iterdir()}
    required = expected(version)
    if present != required:
        raise ValueError(f"Incomplete or unexpected release artifacts: missing={sorted(required-present)}, extra={sorted(present-required)}")
    result = []
    for name in sorted(required):
        path = directory / name
        if path.is_symlink() or not path.is_file() or path.stat().st_size < 64:
            raise ValueError(f"Invalid release artifact: {name}")
        if name.endswith(".zip"):
            verify_zip(path)
        elif name.endswith(".AppImage"):
            with path.open("rb") as stream:
                header = stream.read(12)
                if header[:4] != b"\x7fELF" or header[8:11] != b"AI\x02":
                    raise ValueError(f"Invalid AppImage magic: {name}")
        elif name.endswith(".pkg"):
            with path.open("rb") as stream:
                if stream.read(4) != b"xar!":
                    raise ValueError(f"Invalid macOS installer header: {name}")
        else:
            with path.open("rb") as stream:
                if stream.read(2) != b"MZ":
                    raise ValueError(f"Expected PE executable for Windows installer: {name}")
        result.append({"name": name, "size": path.stat().st_size, "sha256": sha256_file(path)})
    return result


def verify_notes_hashes(notes_file: Path, assets, *, source_commit: str = None):
    """Recheck generated release notes immediately before upload.

    This prevents stale descriptions if a package is replaced after notes were
    generated. No checksum or manifest file needs to be attached to the release.
    """
    notes = notes_file.read_text(encoding="utf-8")
    matches = NOTES_CHECKSUM_BLOCK.findall(notes)
    if len(matches) != 1:
        raise ValueError("Release notes must contain exactly one SHA-256 checksum block")
    actual = matches[0].splitlines()
    wanted = [f"{item['sha256']}  {item['name']}" for item in assets]
    if actual != wanted:
        raise ValueError("Release notes SHA-256 does not match release packages")
    if source_commit is not None and f"[`{source_commit}`]" not in notes:
        raise ValueError("Release notes source commit does not match the checked-out tag")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--tag", required=True)
    parser.add_argument("--directory", required=True, type=Path)
    parser.add_argument("--repository", help="GitHub owner/repository for validation")
    parser.add_argument("--notes-file", type=Path, help="Verify that release notes describe exactly these packages")
    args = parser.parse_args()
    root = Path(__file__).resolve().parents[1]
    try:
        assets = verify(root, args.tag, args.directory, args.repository)
        if args.notes_file is not None:
            verify_notes_hashes(args.notes_file, assets, source_commit=git_head(root))
        print(f"Release verified: {len(assets)} packages, SHA-256 checked")
    except (ValueError, OSError, subprocess.CalledProcessError, zipfile.BadZipFile, UnicodeError) as exc:
        parser.exit(2, f"Release verification failed: {exc}\n")


if __name__ == "__main__":
    main()
