"""Inert release assets for testing both FFmpeg editions without downloading binaries."""
import hashlib
import zipfile


def write_asset(path):
    name = path.name
    edition = "bundled" if "-bundled" in name else "system"
    if name.endswith('Setup.pkg'):
        path.write_bytes(b'xar!' + bytes(256))
        return
    if name.endswith('.AppImage'):
        path.write_bytes(b'\x7fELF' + bytes(4) + b'AI\x02' + bytes(256))
        return
    if name.endswith('Setup.exe'):
        path.write_bytes(b'MZ' + bytes(256))
        return
    if 'macos-universal' in name:
        with zipfile.ZipFile(path, 'w') as archive:
            for member in ('Jeyvo.app/Contents/Info.plist', 'Jeyvo.app/Contents/MacOS/Jeyvo',
                           'install.sh', 'uninstall.sh'):
                archive.writestr(member, b'fixture-data')
            archive.writestr('Jeyvo.app/Contents/Resources/EDITION.txt', edition + '\n')
            if edition == 'bundled':
                for arch in ('amd64', 'arm64'):
                    for tool in ('ffmpeg', 'ffprobe'):
                        archive.writestr(f'Jeyvo.app/Contents/Resources/{tool}-darwin-{arch}', b'binary-fixture')
                    for item in ('LICENSE', 'SOURCE'):
                        archive.writestr(f'Jeyvo.app/Contents/Resources/THIRD_PARTY_FFMPEG_{item}-{arch}.txt', b'license-fixture')
        return
    contents = {'Jeyvo.exe' if 'windows-amd64' in name else 'jeyvo': b'Go fixture', 'EDITION.txt': (edition + '\n').encode()}
    if 'linux-' in name:
        contents['install.sh'] = b'install fixture'
    if edition == 'bundled':
        suffix = '.exe' if 'windows-amd64' in name else ''
        contents.update({'ffmpeg' + suffix: b'FFmpeg fixture',
                         'ffprobe' + suffix: b'FFprobe fixture',
                         'THIRD_PARTY_FFMPEG_LICENSE.txt': b'license fixture',
                         'THIRD_PARTY_FFMPEG_SOURCE.txt': b'source fixture'})
    with zipfile.ZipFile(path, 'w') as archive:
        for member, payload in contents.items():
            archive.writestr(member, payload)
        archive.writestr('SHA256SUMS', ''.join(
            f'{hashlib.sha256(payload).hexdigest()}  {member}\n'
            for member, payload in sorted(contents.items())))
