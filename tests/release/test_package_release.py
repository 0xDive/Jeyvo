"""Packaging validation; imports scripts package without external modules."""
import importlib.util
import subprocess
import struct
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parents[2] / 'scripts/package_release.py'
spec = importlib.util.spec_from_file_location('package_release', SCRIPT)
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)


class ArchitectureTests(unittest.TestCase):
    def test_elf_arch(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'ffmpeg'
            for arch, machine in (('amd64',62), ('arm64',183)):
                data = bytearray(64)
                data[:6] = b'\x7fELF\x02\x01'
                struct.pack_into('<H', data, 18, machine)
                path.write_bytes(data)
                mod.require_arch(path, 'linux/'+arch)
                with self.assertRaises(ValueError): mod.require_arch(path, 'linux/'+('arm64' if arch=='amd64' else 'amd64'))

    def test_pe_arch(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'ffmpeg.exe'
            data = bytearray(256)
            data[:2] = b'MZ'
            struct.pack_into('<I', data, 60, 128)
            data[128:132] = b'PE\x00\x00'
            struct.pack_into('<H', data, 132, 0x8664)
            path.write_bytes(data)
            mod.require_arch(path, 'windows/amd64')
            with self.assertRaises(ValueError): mod.require_arch(path, 'windows/arm64')

    def test_macho_arch(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'ffmpeg'
            data = bytearray(64)
            data[:4] = b'\xcf\xfa\xed\xfe'
            struct.pack_into('<I', data, 4, 0x0100000c)
            path.write_bytes(data)
            mod.require_arch(path, 'darwin/arm64')
            with self.assertRaises(ValueError): mod.require_arch(path, 'darwin/amd64')

    def test_fake_binaries_are_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'ffmpeg'
            path.write_bytes(b'#!/bin/sh\necho fake\n')
            with self.assertRaises(ValueError): mod.require_arch(path, 'linux/amd64')


class ReleaseEditionTests(unittest.TestCase):
    """A source checkout cannot accidentally ship an old executable or an
    incomplete third-party bundle. These checks use inert ELF fixtures."""

    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        # Package tests run against a real Git tag, never a synthetic VERSION file.
        subprocess.run(['git', 'init', '-q', str(self.root)], check=True)
        subprocess.run(['git', '-C', str(self.root), 'config', 'user.name', 'Release Tests'], check=True)
        subprocess.run(['git', '-C', str(self.root), 'config', 'user.email', 'release-tests@example.invalid'], check=True)
        (self.root / '.gitignore').write_text('dist/\npackaging/\nvendor/\nwindows-tools/\nCOPYING\n')
        subprocess.run(['git', '-C', str(self.root), 'add', '.gitignore'], check=True)
        subprocess.run(['git', '-C', str(self.root), 'commit', '-qm', 'Fixture'], check=True)
        subprocess.run(['git', '-C', str(self.root), 'tag', 'v1.2.3'], check=True)
        (self.root / 'dist/bin').mkdir(parents=True)
        self.original_root = mod.ROOT
        mod.ROOT = self.root
        self.addCleanup(setattr, mod, 'ROOT', self.original_root)
        self.binary(self.root / 'dist/bin/jeyvo-linux-amd64')
        packaging = self.root / 'packaging/linux'
        packaging.mkdir(parents=True)
        for name in mod.LINUX_PACKAGING:
            (packaging / name).write_bytes((SCRIPT.parent.parent / 'packaging/linux' / name).read_bytes())

    def binary(self, path: Path, machine=62):
        path.parent.mkdir(parents=True, exist_ok=True)
        header = bytearray(64)
        header[:6] = b'\x7fELF\x02\x01'
        struct.pack_into('<H', header, 18, machine)
        path.write_bytes(header)

    def bundle(self):
        directory = self.root / 'vendor'
        self.binary(directory / 'ffmpeg')
        self.binary(directory / 'ffprobe')
        license_file = self.root / 'COPYING'
        license_file.write_text('FFmpeg licensing notice for the test release. ' * 2)
        return directory, license_file, 'https://example.org/ffmpeg-source'

    def test_system_archive_contains_no_third_party_binaries(self):
        archive = mod.release('linux/amd64', 'system')
        with __import__('zipfile').ZipFile(archive) as zipped:
            self.assertEqual(set(zipped.namelist()), {'jeyvo','INSTALL_FFMPEG.txt','EDITION.txt','SHA256SUMS',*mod.LINUX_PACKAGING})
            self.assertIsNone(zipped.testzip())
            self.assertTrue(zipped.getinfo('jeyvo').external_attr >> 16 & 0o111)

    def test_bundled_archive_contains_verified_pair_and_notices(self):
        directory, license_file, url = self.bundle()
        archive = mod.release('linux/amd64','bundled',directory,license_file,url)
        with __import__('zipfile').ZipFile(archive) as zipped:
            self.assertEqual(set(zipped.namelist()), {'jeyvo','ffmpeg','ffprobe',
                'THIRD_PARTY_FFMPEG_LICENSE.txt','THIRD_PARTY_FFMPEG_SOURCE.txt','EDITION.txt','SHA256SUMS',*mod.LINUX_PACKAGING})
            self.assertIsNone(zipped.testzip())
        stage = self.root/'dist/third-party/linux-amd64'
        self.assertTrue((stage/'ffprobe').is_file())
        self.assertTrue((stage/'THIRD_PARTY_FFMPEG_SOURCE.txt').is_file())
        mod.release('linux/amd64','system')
        self.assertFalse(stage.exists(), 'a system installer must not retain bundled helpers')

    def test_windows_bundled_archive_keeps_one_app_and_two_video_helpers(self):
        import zipfile
        import hashlib

        def pe_binary(path):
            path.parent.mkdir(parents=True, exist_ok=True)
            header = bytearray(256)
            header[:2] = b'MZ'
            struct.pack_into('<I', header, 60, 128)
            header[128:132] = b'PE\x00\x00'
            struct.pack_into('<H', header, 132, 0x8664)
            path.write_bytes(header)

        pe_binary(self.root / 'dist/bin/Jeyvo.exe')
        ffmpeg_dir = self.root / 'windows-tools'
        pe_binary(ffmpeg_dir / 'ffmpeg.exe')
        pe_binary(ffmpeg_dir / 'ffprobe.exe')
        license_file = self.root / 'COPYING'
        license_file.write_text('Test-only licence notice for the inert binary fixture. ' * 2)
        archive = mod.release('windows/amd64', 'bundled', ffmpeg_dir, license_file, 'https://example.org/source')
        names = {'Jeyvo.exe', 'ffmpeg.exe', 'ffprobe.exe', 'THIRD_PARTY_FFMPEG_LICENSE.txt',
                 'THIRD_PARTY_FFMPEG_SOURCE.txt', 'EDITION.txt', 'SHA256SUMS'}
        with zipfile.ZipFile(archive) as zipped:
            self.assertEqual(set(zipped.namelist()), names)
            self.assertIsNone(zipped.testzip())
            sums = dict(line.split('  ', 1) for line in zipped.read('SHA256SUMS').decode().splitlines())
            for digest, name in sums.items():
                self.assertEqual(digest, hashlib.sha256(zipped.read(name)).hexdigest(), name)
        self.assertTrue((self.root / 'dist/third-party/windows-amd64/ffprobe.exe').is_file())
        mod.release('windows/amd64', 'system')
        self.assertFalse((self.root / 'dist/third-party/windows-amd64').exists())

    def test_bundled_requires_complete_pair_matching_architecture(self):
        directory, license_file, url = self.bundle()
        (directory/'ffprobe').unlink()
        with self.assertRaises(ValueError):
            mod.release('linux/amd64','bundled',directory,license_file,url)
        # Invalid replacement of a prior bundle must also clear its stage.
        (self.root/'dist/third-party/linux-amd64').mkdir(parents=True)
        (self.root/'dist/third-party/linux-amd64/ffmpeg').write_text('stale')
        with self.assertRaises(ValueError):
            mod.release('linux/amd64','bundled',directory,license_file,url)
        self.assertFalse((self.root/'dist/third-party/linux-amd64').exists())
        self.binary(directory/'ffprobe',machine=183)
        with self.assertRaises(ValueError):
            mod.release('linux/amd64','bundled',directory,license_file,url)
        self.binary(directory/'ffprobe')
        with self.assertRaises(ValueError):
            mod.release('linux/amd64','bundled',directory,license_file,'http://insecure.test/')


if __name__ == '__main__':
    unittest.main()
