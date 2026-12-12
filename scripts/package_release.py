#!/usr/bin/env python3
"""Make a reproducible, architecture-checked Jeyvo release archive.

FFmpeg binaries and third-party license are BYO to avoid distributing unknown
third-party artifacts from a source checkout. No network access is used.
"""

import argparse
import hashlib
import os
import shutil
import stat
import struct
import sys
import zipfile
from pathlib import Path
from urllib.parse import urlparse

sys.path.insert(0, str(Path(__file__).resolve().parent))
from version import release_version

ROOT = Path(__file__).resolve().parent.parent
LINUX_PACKAGING = ("install.sh", "uninstall.sh", "jeyvo.service")

TARGETS = {
    "windows/amd64": ("Jeyvo.exe", "Jeyvo.exe", ".exe"),
    "linux/amd64": ("jeyvo-linux-amd64", "jeyvo", ""),
    "linux/arm64": ("jeyvo-linux-arm64", "jeyvo", ""),
    "darwin/amd64": ("jeyvo-darwin-amd64", "jeyvo", ""),
    "darwin/arm64": ("jeyvo-darwin-arm64", "jeyvo", ""),
}


def architecture(path: Path):
    """Read container headers, never execute supplied third-party files."""
    with path.open("rb") as binary:
        data = binary.read(4096)
    if data[:4] == b"\x7fELF" and len(data) >= 20 and data[4] == 2 and data[5] == 1:
        machine = struct.unpack_from("<H", data, 18)[0]
        return ("linux", {62: "amd64", 183: "arm64"}.get(machine))
    if data[:2] == b"MZ" and len(data) >= 64:
        offset = struct.unpack_from("<I", data, 60)[0]
        if offset + 6 <= len(data) and data[offset:offset+4] == b"PE\x00\x00":
            machine = struct.unpack_from("<H", data, offset+4)[0]
            return ("windows", {0x8664: "amd64", 0xaa64: "arm64"}.get(machine))
    if len(data) >= 8 and data[:4] in (b"\xcf\xfa\xed\xfe", b"\xfe\xed\xfa\xcf"):
        fmt = "<" if data[:4] == b"\xcf\xfa\xed\xfe" else ">"
        cpu = struct.unpack_from(fmt+"I", data, 4)[0]
        return ("darwin", {0x01000007: "amd64", 0x0100000c: "arm64"}.get(cpu))
    return None


def require_arch(path: Path, target: str):
    if not path.is_file() or path.is_symlink():
        raise ValueError(f"Missing or unsafe executable: {path}")
    actual = architecture(path)
    wanted = tuple(target.split("/"))
    if actual != wanted:
        raise ValueError(f"Wrong binary architecture: {path}: got {actual!r}, expected {wanted!r}")


def release(target: str, edition: str, ffmpeg_dir=None, license_file=None, source_url=None):
    program, published_name, suffix = TARGETS[target]
    built = ROOT / "dist" / "bin" / program
    stage = ROOT / "dist" / "third-party" / target.replace("/", "-")
    # An invalid/incomplete packaging attempt must never leave an old FFmpeg
    # pair available to native installers of this target.
    if stage.exists():
        shutil.rmtree(stage)
    require_arch(built, target)
    version = release_version(ROOT)
    files = {published_name: built}
    extra = {"EDITION.txt": (edition + "\n").encode("ascii")}

    if edition == "bundled":
        if not ffmpeg_dir or not license_file or not source_url:
            raise ValueError("bundled edition requires --ffmpeg-dir, --ffmpeg-license and --ffmpeg-source-url")
        parsed = urlparse(source_url)
        if parsed.scheme != "https" or not parsed.netloc:
            raise ValueError("--ffmpeg-source-url must be an HTTPS URL to the corresponding source code")
        license_file = Path(license_file)
        if not license_file.is_file() or license_file.stat().st_size < 40:
            raise ValueError("FFmpeg license file is missing or empty")
        for tool in ("ffmpeg", "ffprobe"):
            src = Path(ffmpeg_dir) / (tool+suffix)
            require_arch(src, target)
            files[tool+suffix] = src
        extra["THIRD_PARTY_FFMPEG_LICENSE.txt"] = license_file.read_bytes()
        extra["THIRD_PARTY_FFMPEG_SOURCE.txt"] = ("FFmpeg binaries supplied by the release publisher.\nCorresponding source: " + source_url + "\nSee the accompanying license and FFmpeg build configuration.\n").encode("utf-8")
        # Stage only verified binaries for native OS installer/bundle creation.
        stage.mkdir(parents=True, exist_ok=True)
        for tool in ("ffmpeg"+suffix, "ffprobe"+suffix):
            shutil.copy2(files[tool], stage / tool)
        for name, data in extra.items():
            (stage / name).write_bytes(data)
    else:
        if ffmpeg_dir or license_file or source_url:
            raise ValueError("FFmpeg files may be supplied only with --edition bundled")
        extra["INSTALL_FFMPEG.txt"] = ("FFmpeg and FFprobe are optional dependencies for encoding, previews and deep verification.\n"
            "Install both from your operating system's packages or from https://ffmpeg.org/download.html.\n"
            "Jeyvo discovers executables in PATH or from JEYVO_FFMPEG / JEYVO_FFPROBE.\n"
            "Capture of original streams does not require FFmpeg.\n").encode("utf-8")

    if target.startswith("linux/"):
        for name in LINUX_PACKAGING:
            extra[name] = (ROOT / "packaging" / "linux" / name).read_bytes()

    checksums = [f"{hashlib.sha256(path.read_bytes()).hexdigest()}  {name}" for name,path in sorted(files.items())]
    checksums += [f"{hashlib.sha256(data).hexdigest()}  {name}" for name,data in sorted(extra.items())]
    extra["SHA256SUMS"] = ("\n".join(checksums) + "\n").encode("ascii")

    out = ROOT / "dist" / "releases" / f"Jeyvo-{version}-{target.replace('/', '-')}-{edition}.zip"
    out.parent.mkdir(parents=True, exist_ok=True)
    with zipfile.ZipFile(out, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=9) as archive:
        for name in sorted(files.keys() | extra.keys()):
            info = zipfile.ZipInfo(name, date_time=(2020, 1, 1, 0, 0, 0))
            info.compress_type = zipfile.ZIP_DEFLATED
            info.create_system = 3  # preserve executable permissions on Unix
            permissions = 0o755 if ((name in files and suffix == "") or name in ("install.sh", "uninstall.sh")) else 0o644
            info.external_attr = (stat.S_IFREG | permissions) << 16
            data = files[name].read_bytes() if name in files else extra[name]
            archive.writestr(info, data, compress_type=zipfile.ZIP_DEFLATED, compresslevel=9)
    # Verify archive CRC and exactly the intended payload. Keep no unnecessary
    # documentation or arbitrary files from the vendor's FFmpeg folder.
    with zipfile.ZipFile(out) as archive:
        bad = archive.testzip()
        if bad: raise ValueError(f"Corrupted release ZIP member: {bad}")
        if set(archive.namelist()) != set(files) | set(extra): raise ValueError("Unexpected ZIP contents")
    return out


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--target", required=True, choices=TARGETS)
    parser.add_argument("--edition", required=True, choices=("system", "bundled"), help="system = external FFmpeg, bundled = FFmpeg binaries next to Jeyvo")
    parser.add_argument("--ffmpeg-dir", type=Path)
    parser.add_argument("--ffmpeg-license", type=Path)
    parser.add_argument("--ffmpeg-source-url")
    args = parser.parse_args()
    try:
        path = release(args.target, args.edition, args.ffmpeg_dir, args.ffmpeg_license, args.ffmpeg_source_url)
    except (ValueError, OSError) as exc:
        parser.exit(2, f"Release packaging failed: {exc}\n")
    print(f"Release ready: {path}")


if __name__ == "__main__":
    main()
