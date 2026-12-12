#!/usr/bin/env python3
"""Generate readable GitHub Release notes from verified artifacts and real commits.

Prefer GitHub's labelled-PR changelog (configured in .github/release.yml).
If there are no merged PRs, summarize commits since the previous version tag.
Never invent highlights, version numbers, SHA-256 digests or download URLs.
"""

import argparse
import re
import subprocess
import sys
from pathlib import Path

from verify_release import git_head, verify
from version import TAG, release_version

REPOSITORY = re.compile(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+\Z")
CONVENTIONAL = re.compile(r"^(feat|fix|perf|refactor|docs|build|ci|test|chore)(?:\([^)]+\))?(!)?:\s*(.+)$", re.I)
BUCKETS = (
    ("Features", ("feat",)),
    ("Fixes", ("fix",)),
    ("Performance", ("perf",)),
    ("Other changes", ("refactor", "docs", "build", "ci", "test", "chore", "other")),
)


def git(root, *args):
    process = subprocess.run(["git", "-C", str(root), *args], check=True,
                             capture_output=True, text=True, encoding="utf-8")
    return process.stdout.strip()


def semver(tag):
    return tuple(int(x) for x in tag[1:].split("."))


def previous_tag(root, current):
    tags = git(root, "tag", "--merged", "HEAD").splitlines()
    earlier = [tag for tag in tags if TAG.fullmatch(tag) and semver(tag) < semver(current)]
    return max(earlier, key=semver) if earlier else None


def commit_changelog(root, current, repository):
    previous = previous_tag(root, current)
    rev_range = f"{previous}..HEAD" if previous else "HEAD"
    raw = git(root, "log", "--no-merges", "--format=%H%x09%s", rev_range)
    commits = []
    for line in raw.splitlines():
        parts = line.split("\t", 1)
        if len(parts) != 2 or not re.fullmatch(r"[0-9a-f]{40}", parts[0]):
            continue
        sha, subject = parts
        match = CONVENTIONAL.match(subject)
        kind = match.group(1).lower() if match else "other"
        title = match.group(3).strip() if match else subject.strip()
        if not title:
            continue
        # Prevent commit subjects from breaking Markdown links or injecting UI.
        title = re.sub(r"[\[\]<>\r\n]", "", title).replace("|", "-")
        commits.append((kind, title, sha))
    if not commits:
        return "No user-facing changes were detected in the Git commit history.\n", previous
    limit = 80
    parts = []
    for heading, kinds in BUCKETS:
        selected = [(title, sha) for kind, title, sha in commits[:limit] if kind in kinds]
        if selected:
            parts.append(f"### {heading}\n")
            parts.extend(f"- {title} ([`{sha[:10]}`](https://github.com/{repository}/commit/{sha}))" for title, sha in selected)
            parts.append("")
    if len(commits) > limit:
        parts.append(f"Showing the latest {limit} of {len(commits)} commits. See the full comparison below.\n")
    return "\n".join(parts).strip() + "\n", previous


def github_changelog(file):
    if file is None or not file.exists():
        return None
    body = file.read_text(encoding="utf-8").strip()
    # GitHub's generate-notes API may return only a Full Changelog link if
    # changes were pushed directly rather than merged as pull requests.
    if not re.search(r"(?m)^\s*[-*]\s+\S", body):
        return None
    # A single canonical comparison link is written below, so remove the
    # extra one usually included by GitHub's default generated notes.
    body = re.sub(r"(?m)^\*\*Full Changelog\*\*:.*$", "", body).strip()
    # Always provide a single stable section title even if GitHub changes it.
    body = re.sub(r"(?im)^##\s+What's Changed\s*$", "", body).strip()
    return "## What's Changed\n\n" + body + "\n"


def present_assets(assets, tag, repository):
    by_name = {item["name"]: item for item in assets}
    base = f"https://github.com/{repository}/releases/download/{tag}/"

    def link(suffix, label):
        matches = [name for name in by_name if name.endswith(suffix)]
        if len(matches) != 1:
            raise ValueError(f"Expected one download for {suffix}")
        return f"[{label}]({base}{matches[0]})"

    rows = [
        ("Windows (x64)",
         link("windows-amd64-bundled-Setup.exe", "Installer + FFmpeg (.exe)") + " · "
         + link("windows-amd64-bundled.zip", "Portable + FFmpeg (.zip)"),
         link("windows-amd64-system-Setup.exe", "Installer (.exe)") + " · "
         + link("windows-amd64-system.zip", "Portable (.zip)")),
        ("macOS (Apple Silicon / Intel)",
         link("macos-universal-bundled-Setup.pkg", "Installer + FFmpeg (.pkg)") + " · "
         + link("macos-universal-bundled.zip", "Universal .app (.zip)"),
         link("macos-universal-system-Setup.pkg", "Installer (.pkg)") + " · "
         + link("macos-universal-system.zip", "Universal .app (.zip)")),
        ("Linux (x64)",
         link("linux-amd64-bundled.AppImage", "AppImage + FFmpeg") + " · "
         + link("linux-amd64-bundled.zip", "Systemd ZIP"),
         link("linux-amd64-system.AppImage", "AppImage") + " · "
         + link("linux-amd64-system.zip", "Systemd ZIP")),
        ("Linux (ARM64)",
         link("linux-arm64-bundled.AppImage", "AppImage + FFmpeg") + " · "
         + link("linux-arm64-bundled.zip", "Systemd ZIP"),
         link("linux-arm64-system.AppImage", "AppImage") + " · "
         + link("linux-arm64-system.zip", "Systemd ZIP")),
    ]
    table = ["| Platform | With FFmpeg (`bundled`) | Without FFmpeg (`system`) |",
             "| --- | --- | --- |"]
    table.extend(f"| {os_label} | {bundle} | {system} |" for os_label, bundle, system in rows)
    additional = [
        "<details>", "<summary>Additional macOS command-line packages</summary>", "",
        "| Architecture | With FFmpeg | Without FFmpeg |",
        "| --- | --- | --- |",
        "| Intel (x64) | " + link("darwin-amd64-bundled.zip", "Bundled")
          + " | " + link("darwin-amd64-system.zip", "System") + " |",
        "| Apple Silicon (ARM64) | " + link("darwin-arm64-bundled.zip", "Bundled")
          + " | " + link("darwin-arm64-system.zip", "System") + " |",
        "", "</details>",
    ]
    return "\n".join(table + [""] + additional)


def create_notes(root, tag, repository, directory, github_notes=None, workflow_run=None):
    if not REPOSITORY.fullmatch(repository):
        raise ValueError("Invalid GitHub repository slug")
    version = release_version(root)
    if tag != f"v{version}":
        raise ValueError("Git tag and source version do not match")
    assets = verify(root, tag, directory, repository)
    table = present_assets(assets, tag, repository)
    previous = previous_tag(root, tag)
    changes = github_changelog(github_notes)
    if changes is None:
        changes, previous = commit_changelog(root, tag, repository)
        changes = "## What's Changed\n\n" + changes
    comparison = (f"https://github.com/{repository}/compare/{previous}...{tag}"
                  if previous else f"https://github.com/{repository}/commits/{tag}")
    sha = git_head(root)
    checksum_lines = "\n".join(f"{item['sha256']}  {item['name']}" for item in assets)
    highlights = root / "docs" / "releases" / f"{tag}.md"
    notes = [
        "## Download Jeyvo", "", table, "",
        *([highlights.read_text(encoding="utf-8").strip(), ""] if highlights.is_file() else []),
        f"**Source:** [`{sha}`](https://github.com/{repository}/commit/{sha})  ",
        f"**Version:** `{version}` · **FFmpeg:** two editions per platform  ",
        "**Bundled** includes FFmpeg and FFprobe. **System** uses your own installation for "
        "transcoding and media analysis. Original stream recording works without FFmpeg.  ",
        "The Windows installer and macOS PKG are unsigned. The macOS app has an ad-hoc signature and is not notarized.",
        "Windows SmartScreen and macOS Gatekeeper may show warnings.", "",
        changes.strip(), "",
        f"[Full changelog]({comparison})", "",
        "## SHA-256", "",
        "Choose either edition for your platform. `bundled` includes FFmpeg and FFprobe; "
        "`system` requires external FFmpeg for media processing. Compare the downloaded "
        "file with its exact checksum below.", "",
        "<details>", "<summary>SHA-256 checksums</summary>", "",
        "```text", checksum_lines, "```", "", "</details>", "",
        "Check with `sha256sum <file>` on Linux, `shasum -a 256 <file>` on macOS, "
        "or `Get-FileHash <file> -Algorithm SHA256` in Windows PowerShell.", "",
        f"[Installation and updates](https://github.com/{repository}/blob/{tag}/docs/installation.md)",
    ]
    if workflow_run is not None:
        if not re.fullmatch(r"[1-9][0-9]*", workflow_run):
            raise ValueError("Invalid workflow run ID")
        notes.append(f"[Build #{workflow_run}](https://github.com/{repository}/actions/runs/{workflow_run})")
    return "\n".join(notes).rstrip() + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--tag", required=True)
    parser.add_argument("--repository", required=True)
    parser.add_argument("--directory", type=Path, required=True)
    parser.add_argument("--github-notes-file", type=Path)
    parser.add_argument("--workflow-run")
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    try:
        output = create_notes(Path(__file__).resolve().parents[1], args.tag, args.repository,
                              args.directory, args.github_notes_file, args.workflow_run)
        args.output.parent.mkdir(parents=True, exist_ok=True)
        args.output.write_text(output, encoding="utf-8")
        print(f"Release notes ready: {args.output}")
    except (ValueError, OSError, subprocess.CalledProcessError) as exc:
        parser.exit(2, f"Release note generation failed: {exc}\n")


if __name__ == "__main__":
    main()
