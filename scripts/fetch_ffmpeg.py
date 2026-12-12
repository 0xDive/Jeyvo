#!/usr/bin/env python3
"""Retrieve verified FFmpeg and FFprobe executables for a bundled Jeyvo release.

Downloads are performed only on release runners, never by the application. Third-party
archives are checked against the producer's published checksum, with a versioned URL
for Unix builds. Native target architecture and safe ZIP members are checked before
staging; no downloaded executable is run during extraction.
"""

import argparse
from concurrent.futures import ThreadPoolExecutor
import hashlib
import io
import re
import stat
import sys
import urllib.error
import urllib.request
import zipfile
from pathlib import Path, PurePosixPath

from package_release import require_arch

ROOT = Path(__file__).resolve().parents[1]
VERSION = "9.0.2"
BASE = "https://ffmpeg.martin-riedl.de/download"
# Published release build IDs on https://ffmpeg.martin-riedl.de/ . Do not use
# `redirect/latest` (which changes beneath a release workflow).
UNIX_BUILDS = {
    "linux/amd64": ("linux", "amd64", "1789931100_9.0.2"),
    "linux/arm64": ("linux", "arm64", "1789931697_9.0.2"),
    "darwin/amd64": ("macos", "amd64", "1789931006_9.0.2"),
    "darwin/arm64": ("macos", "arm64", "1789931890_9.0.2"),
}
WINDOWS_NAME = "ffmpeg-master-latest-win64-gpl.zip"
WINDOWS_URL = "https://github.com/BtbN/FFmpeg-Builds/releases/download/latest/"
SOURCE_UNIX = f"https://ffmpeg.org/releases/ffmpeg-{VERSION}.tar.xz"
SOURCE_WINDOWS = "https://github.com/BtbN/FFmpeg-Builds"
MAX_DOWNLOAD = 260 * 1024 * 1024
MAX_BINARY = 230 * 1024 * 1024
HEADERS = {"User-Agent": "Jeyvo-release-FFmpeg-fetch/1"}


def download(url, max_bytes=MAX_DOWNLOAD):
    if not url.startswith("https://"):
        raise ValueError("Only HTTPS FFmpeg downloads are allowed")
    request = urllib.request.Request(url, headers=HEADERS)
    with urllib.request.urlopen(request, timeout=180) as response:
        if not response.url.startswith("https://"):
            raise ValueError("FFmpeg download redirected to a non-HTTPS URL")
        data = response.read(max_bytes + 1)
    if len(data) > max_bytes:
        raise ValueError("FFmpeg download exceeds the permitted size")
    if not data:
        raise ValueError("FFmpeg download is empty")
    return data


def sidecar_sha256(blob):
    values = re.findall(rb"\b[a-fA-F0-9]{64}\b", blob)
    if len(values) != 1:
        raise ValueError("Expected exactly one SHA-256 in vendor checksum sidecar")
    return values[0].decode("ascii").lower()


def list_sha256(blob, filename):
    matches = []
    for line in blob.decode("utf-8").splitlines():
        match = re.fullmatch(r"([a-fA-F0-9]{64})\s+\*?([^\s]+)", line.strip())
        if match and Path(match.group(2)).name == filename:
            matches.append(match.group(1).lower())
    if len(matches) != 1:
        raise ValueError(f"Missing or repeated vendor checksum for {filename}")
    return matches[0]


def verified_archive(url, expected):
    data = download(url)
    actual = hashlib.sha256(data).hexdigest()
    if actual != expected:
        raise ValueError(f"Vendor SHA-256 mismatch for {url}: {actual} != {expected}")
    return data


def binary_from_zip(blob, filename):
    with zipfile.ZipFile(io.BytesIO(blob)) as archive:
        matches = []
        for item in archive.infolist():
            name = PurePosixPath(item.filename)
            if (item.filename.startswith("/") or ".." in name.parts
                    or "\\" in item.filename):
                raise ValueError("Unsafe entry in FFmpeg provider archive")
            if item.create_system == 3 and stat.S_ISLNK(item.external_attr >> 16):
                raise ValueError("Symlink in FFmpeg provider archive")
            if not item.is_dir() and name.name == filename:
                if item.file_size < 4096 or item.file_size > MAX_BINARY:
                    raise ValueError("Unexpected FFmpeg binary size")
                matches.append(item)
        if len(matches) != 1:
            raise ValueError(f"Expected exactly one {filename} in FFmpeg ZIP")
        with archive.open(matches[0]) as stream:
            data = stream.read(MAX_BINARY + 1)
        if len(data) > MAX_BINARY:
            raise ValueError("Extracted FFmpeg binary exceeds the permitted size")
        return data


def license_notice(target, binary_urls, checksum_lines, source_url):
    notice = [
        "FFmpeg / FFprobe: third-party command-line executables", "",
        f"Binary release: FFmpeg {VERSION} (Unix) or BtbN FFmpeg GPL static (Windows)",
        f"Target: {target}",
        "The applicable license depends on the build configuration and codecs.",
        "Inspect the bundled executables with `ffmpeg -L` and `ffmpeg -buildconf`.",
        "FFmpeg project: https://ffmpeg.org/", "Corresponding FFmpeg source and build instructions:",
        source_url,
        "https://ffmpeg.org/download.html", "",
        "Binary provenance and upstream archive SHA-256:",
    ]
    notice += [f"{digest}  {url}" for url, digest in zip(binary_urls, checksum_lines)]
    notice += ["", "Included below: GPL-2.0, GPL-3.0 and LGPL-2.1 standard license texts.",
               "Some separately bundled codec libraries have their own license notices.", ""]
    parts = ["\n".join(notice)]
    for filename in ("GPL-2.0.txt", "GPL-3.0.txt", "LGPL-2.1.txt"):
        parts.extend(("\n" + "=" * 70 + "\n" + filename + "\n", (ROOT / "packaging/ffmpeg" / filename).read_text()))
    return "\n".join(parts).encode("utf-8")


def fetch(target, output):
    import shutil
    import tempfile
    output = Path(output)
    # Discard stale downloads even if a subsequent request or checksum fails.
    if output.exists():
        shutil.rmtree(output)
    output.parent.mkdir(parents=True, exist_ok=True)
    if target in UNIX_BUILDS:
        os_name, arch, release_id = UNIX_BUILDS[target]
        paths = [f"{BASE}/{os_name}/{arch}/{release_id}/{tool}.zip" for tool in ("ffmpeg", "ffprobe")]

        def fetch_tool(tool, url):
            sha = sidecar_sha256(download(url + ".sha256", max_bytes=4096))
            return sha, binary_from_zip(verified_archive(url, sha), tool)

        with ThreadPoolExecutor(max_workers=2) as pool:
            digests, contents = zip(*pool.map(fetch_tool, ("ffmpeg", "ffprobe"), paths))
        source_url = SOURCE_UNIX
        extension = ""
    elif target == "windows/amd64":
        checksum_bytes = download(WINDOWS_URL + "checksums.sha256", max_bytes=256 * 1024)
        checksum = list_sha256(checksum_bytes, WINDOWS_NAME)
        url = WINDOWS_URL + WINDOWS_NAME
        blob = verified_archive(url, checksum)
        paths = [url]
        digests = [checksum]
        contents = [binary_from_zip(blob, name) for name in ("ffmpeg.exe", "ffprobe.exe")]
        source_url = SOURCE_WINDOWS
        extension = ".exe"
    else:
        raise ValueError(f"Unsupported bundled target: {target}")

    # Write to a temporary staging directory first: never leave a partial set.
    # For failed validation, callers must not be able to package stale binaries.
    with tempfile.TemporaryDirectory(dir=output.parent) as tmp:
        tmpdir = Path(tmp)
        for name, contents_blob in zip(("ffmpeg", "ffprobe"), contents):
            dest = tmpdir / (name + extension)
            dest.write_bytes(contents_blob)
            dest.chmod(0o755)
            require_arch(dest, target)
        (tmpdir / "THIRD_PARTY_FFMPEG_LICENSE.txt").write_bytes(
            license_notice(target, paths, digests, source_url))
        (tmpdir / "THIRD_PARTY_FFMPEG_SOURCE.txt").write_text(
            "FFmpeg and FFprobe redistributed as independent programs.\n"
            + f"Build source: {source_url}\n"
            + f"Provider: {'https://ffmpeg.martin-riedl.de/' if target in UNIX_BUILDS else 'https://github.com/BtbN/FFmpeg-Builds'}\n"
        )
        tmpdir.rename(output)
    return source_url


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--target", required=True, choices=sorted([*UNIX_BUILDS, "windows/amd64"]))
    parser.add_argument("--output", type=Path, help="Output directory (default: dist/vendor/<target>)")
    parser.add_argument("--print-source-url", action="store_true", help="Print corresponding source URL without downloads")
    args = parser.parse_args()
    if args.print_source_url:
        print(SOURCE_UNIX if args.target in UNIX_BUILDS else SOURCE_WINDOWS)
        return
    destination = args.output or (ROOT / "dist/vendor" / args.target.replace("/", "-"))
    try:
        source = fetch(args.target, destination)
    except (ValueError, OSError, urllib.error.URLError, zipfile.BadZipFile) as exc:
        parser.exit(2, f"FFmpeg download failed (no bundle produced): {exc}\n")
    print(f"Verified bundled FFmpeg: {args.target} -> {destination}\nSource URL: {source}")


if __name__ == "__main__":
    main()
