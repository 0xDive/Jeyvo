#!/usr/bin/env python3
"""Fetch pinned AppImage packaging dependencies, verifying GitHub asset SHA-256.

A published release must never use mutable `continuous` tools or fetch an
unverified AppImage runtime in the middle of packaging. Upgrade these pinned
upstream tags deliberately and test both architectures before changing them.
"""
import argparse
import hashlib
import json
import os
import pathlib
import sys
import urllib.request

PACKAGES = {
    'tool': ('AppImage', 'appimagetool', '1.9.1', 'appimagetool-{arch}.AppImage'),
    'runtime': ('AppImage', 'type2-runtime', '20251108', 'runtime-{arch}'),
}
LIMIT = 100 * 1024 * 1024


def verified_asset(release, arch, kind):
    owner, project, tag, template = PACKAGES[kind]
    expected = template.format(arch={'amd64': 'x86_64', 'arm64': 'aarch64'}[arch])
    if release.get('tag_name') != tag:
        raise ValueError(f'Wrong {project} release tag')
    matches = [a for a in release.get('assets', []) if a.get('name') == expected]
    if len(matches) != 1:
        raise ValueError(f'Expected exactly one {expected} in {project}/{tag}')
    asset = matches[0]
    digest = asset.get('digest', '')
    url = asset.get('browser_download_url', '')
    if (not isinstance(digest, str) or not digest.startswith('sha256:') or
            len(digest) != 71 or not all(c in '0123456789abcdef' for c in digest[7:])):
        raise ValueError(f'{project} did not publish a valid SHA-256 digest')
    expected_url = f'https://github.com/{owner}/{project}/releases/download/{tag}/{expected}'
    if url != expected_url:
        raise ValueError(f'Unexpected {project} asset URL')
    size = asset.get('size', 0)
    if not isinstance(size, int) or not 128 <= size <= LIMIT:
        raise ValueError(f'Invalid {project} asset size')
    return url, digest[7:], size


def download_checked(url, expected_hash, size, target):
    target.parent.mkdir(parents=True, exist_ok=True)
    temp = target.with_suffix('.download')
    try:
        digest = hashlib.sha256()
        req = urllib.request.Request(url, headers={'User-Agent': 'Jeyvo-release-builder'})
        with urllib.request.urlopen(req, timeout=90) as resp, temp.open('wb') as out:
            length = 0
            while block := resp.read(256 * 1024):
                length += len(block)
                if length > size:
                    raise ValueError('AppImage dependency exceeds declared size')
                digest.update(block)
                out.write(block)
        if length != size or digest.hexdigest() != expected_hash:
            raise ValueError('AppImage dependency SHA-256 / size mismatch')
        os.chmod(temp, 0o755)
        temp.replace(target)
    finally:
        temp.unlink(missing_ok=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--arch', choices=('amd64', 'arm64'), required=True)
    args = parser.parse_args()
    for kind, (owner, project, tag, _) in PACKAGES.items():
        api = f'https://api.github.com/repos/{owner}/{project}/releases/tags/{tag}'
        req = urllib.request.Request(api, headers={
            'Accept': 'application/vnd.github+json', 'User-Agent': 'Jeyvo-release-builder'})
        # Only the GitHub API metadata request needs the CI rate limit.
        # Never pass this header to redirects or binary downloads.
        if token := os.environ.get('GH_TOKEN'):
            req.add_unredirected_header('Authorization', 'Bearer ' + token)
        with urllib.request.urlopen(req, timeout=30) as response:
            release = json.load(response)
        url, expected_hash, size = verified_asset(release, args.arch, kind)
        target = pathlib.Path('dist/vendor') / (
            f'appimagetool-{args.arch}.AppImage' if kind == 'tool' else f'appimage-runtime-{args.arch}')
        download_checked(url, expected_hash, size, target)
        print(f'{target}: SHA-256 {expected_hash}')


if __name__ == '__main__':
    try:
        main()
    except (ValueError, OSError) as exc:
        sys.exit(f'Could not fetch pinned AppImage dependencies: {exc}')
