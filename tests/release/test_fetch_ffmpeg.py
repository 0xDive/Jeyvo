"""Vendor FFmpeg downloads: mock HTTPS, but exercise real ZIPs, SHA and arch checks."""
import hashlib
import io
import struct
import sys
import tempfile
import unittest
import zipfile
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / 'scripts'))
import fetch_ffmpeg as vendor


def binary(target):
    if target.startswith('windows'):
        data = bytearray(8192)
        data[:2] = b'MZ'
        struct.pack_into('<I', data, 60, 128)
        data[128:132] = b'PE\0\0'
        struct.pack_into('<H', data, 132, 0x8664)
    elif target.startswith('darwin'):
        data = bytearray(8192)
        data[:4] = b'\xcf\xfa\xed\xfe'
        struct.pack_into('<I', data, 4, {'amd64': 0x01000007, 'arm64': 0x0100000c}[target.split('/')[1]])
    else:
        data = bytearray(8192)
        data[:6] = b'\x7fELF\x02\x01'
        struct.pack_into('<H', data, 18, {'amd64': 62, 'arm64': 183}[target.split('/')[1]])
    return bytes(data)


def zipped(*members):
    out = io.BytesIO()
    with zipfile.ZipFile(out, 'w', compression=zipfile.ZIP_DEFLATED) as archive:
        for name, content in members:
            archive.writestr(name, content)
    return out.getvalue()


class VendorDownloadTests(unittest.TestCase):
    def test_versioned_unix_archives_verified_and_staged_for_both_macos_arches(self):
        for target in ('linux/amd64', 'linux/arm64', 'darwin/amd64', 'darwin/arm64'):
            with self.subTest(target=target), tempfile.TemporaryDirectory() as tmp:
                archives = {tool: zipped((f'upstream/bin/{tool}', binary(target)))
                            for tool in ('ffmpeg', 'ffprobe')}
                def download(url, max_bytes=vendor.MAX_DOWNLOAD):
                    tool = 'ffprobe' if 'ffprobe.zip' in url else 'ffmpeg'
                    blob = archives[tool]
                    return (hashlib.sha256(blob).hexdigest() + '  ' + tool + '.zip\n').encode() if url.endswith('.sha256') else blob
                with patch.object(vendor, 'download', side_effect=download):
                    source = vendor.fetch(target, Path(tmp) / 'out')
                self.assertIn(vendor.VERSION, source)
                for name in ('ffmpeg', 'ffprobe', 'THIRD_PARTY_FFMPEG_LICENSE.txt', 'THIRD_PARTY_FFMPEG_SOURCE.txt'):
                    self.assertTrue((Path(tmp) / 'out' / name).is_file(), name)
                self.assertIn('GPL-3.0', (Path(tmp) / 'out' / 'THIRD_PARTY_FFMPEG_LICENSE.txt').read_text())

    def test_windows_release_checks_both_binaries_and_checksum(self):
        payload = binary('windows/amd64')
        blob = zipped(('vendor/bin/ffmpeg.exe', payload), ('vendor/bin/ffprobe.exe', payload))
        def download(url, max_bytes=vendor.MAX_DOWNLOAD):
            if url.endswith('checksums.sha256'):
                return (hashlib.sha256(blob).hexdigest() + '  ' + vendor.WINDOWS_NAME + '\n').encode()
            return blob
        with tempfile.TemporaryDirectory() as tmp, patch.object(vendor, 'download', side_effect=download):
            vendor.fetch('windows/amd64', Path(tmp) / 'out')
            self.assertTrue((Path(tmp) / 'out/ffmpeg.exe').is_file())
            self.assertTrue((Path(tmp) / 'out/ffprobe.exe').is_file())

    def test_changed_archive_is_rejected_and_stale_download_is_removed(self):
        target = 'linux/amd64'
        blob = zipped(('ffmpeg', binary(target)))
        def download(url, max_bytes=vendor.MAX_DOWNLOAD):
            return (b'0' * 64) if url.endswith('.sha256') else blob
        with tempfile.TemporaryDirectory() as tmp, patch.object(vendor, 'download', side_effect=download):
            output = Path(tmp) / 'out'
            output.mkdir()
            (output / 'ffmpeg').write_text('stale')
            with self.assertRaisesRegex(ValueError, 'SHA-256 mismatch'):
                vendor.fetch(target, output)
            self.assertFalse(output.exists())

    def test_zip_path_traversal_and_duplicate_executable_are_rejected(self):
        for blob in (zipped(('../ffmpeg', b'x' * 8192)),
                     zipped(('ffmpeg', b'x' * 8192), ('nested/ffmpeg', b'x' * 8192))):
            with self.assertRaisesRegex(ValueError, 'Unsafe|exactly one'):
                vendor.binary_from_zip(blob, 'ffmpeg')

    def test_bad_architecture_blocks_bundle(self):
        wrong = binary('linux/arm64')
        archives = {tool: zipped((tool, wrong)) for tool in ('ffmpeg', 'ffprobe')}
        def download(url, max_bytes=vendor.MAX_DOWNLOAD):
            tool = 'ffprobe' if 'ffprobe.zip' in url else 'ffmpeg'
            blob = archives[tool]
            return hashlib.sha256(blob).hexdigest().encode() if url.endswith('.sha256') else blob
        with tempfile.TemporaryDirectory() as tmp, patch.object(vendor, 'download', side_effect=download):
            output = Path(tmp) / 'out'
            with self.assertRaisesRegex(ValueError, 'architecture'):
                vendor.fetch('linux/amd64', output)
            self.assertFalse(output.exists())

    def test_invalid_digest_or_insecure_url_is_rejected(self):
        with self.assertRaises(ValueError):
            vendor.sidecar_sha256(b'non-checksum')
        with self.assertRaises(ValueError):
            vendor.list_sha256(b'a' * 64 + b'  other.zip\n', vendor.WINDOWS_NAME)
        with self.assertRaisesRegex(ValueError, 'HTTPS'):
            vendor.download('http://not-allowed.invalid/')


if __name__ == '__main__':
    unittest.main()
