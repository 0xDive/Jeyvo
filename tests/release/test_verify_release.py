"""Release publication gate: exact packages and hashes only in the release body."""
import hashlib
import importlib.util
import stat
import subprocess
import tempfile
import unittest
import zipfile
from pathlib import Path
import sys
sys.path.insert(0, str(Path(__file__).resolve().parent))
from release_fixtures import write_asset

SCRIPT = Path(__file__).resolve().parents[2] / "scripts" / "verify_release.py"
spec = importlib.util.spec_from_file_location("verify_release", SCRIPT)
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class ReleaseVerifierTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        subprocess.run(['git', 'init', '-q', str(self.root)], check=True)
        subprocess.run(['git', '-C', str(self.root), 'config', 'user.name', 'Release Tests'], check=True)
        subprocess.run(['git', '-C', str(self.root), 'config', 'user.email', 'release-tests@example.invalid'], check=True)
        (self.root / '.gitignore').write_text('artifacts/\nrelease-notes.md\n')
        subprocess.run(['git', '-C', str(self.root), 'add', '.gitignore'], check=True)
        subprocess.run(['git', '-C', str(self.root), 'commit', '-qm', 'Fixture'], check=True)
        subprocess.run(['git', '-C', str(self.root), 'tag', 'v4.64.6'], check=True)
        self.directory = self.root / 'artifacts'
        self.directory.mkdir()
        self.names = module.expected('4.64.6')
        for name in self.names:
            write_asset(self.directory / name)

    def test_complete_release_verifies_without_creating_extra_files(self):
        assets = module.verify(self.root, 'v4.64.6', self.directory, '0xDive/jeyvo')
        self.assertEqual(len(assets), 20)
        self.assertEqual(module.verify(self.root, 'v4.64.6', self.directory, '0xDive/jeyvo'), assets)
        self.assertEqual({item['name'] for item in assets}, self.names)
        for item in assets:
            data = (self.directory / item['name']).read_bytes()
            self.assertEqual(item['size'], len(data))
            self.assertEqual(item['sha256'], hashlib.sha256(data).hexdigest())
        self.assertEqual({p.name for p in self.directory.iterdir()}, self.names)

    def test_missing_one_edition_blocks_publication(self):
        (self.directory / next(n for n in self.names if n.endswith('linux-arm64-bundled.zip'))).unlink()
        with self.assertRaisesRegex(ValueError, 'missing'):
            module.verify(self.root, 'v4.64.6', self.directory)

    def test_system_archive_with_hidden_ffmpeg_fails(self):
        name = next(n for n in self.names if n.endswith('linux-amd64-system.zip'))
        with zipfile.ZipFile(self.directory / name, 'a') as archive:
            archive.writestr('ffmpeg', b'hidden')
        with self.assertRaisesRegex(ValueError, 'checksums|bundled FFmpeg'):
            module.verify(self.root, 'v4.64.6', self.directory)

    def test_fake_bundled_archive_with_no_ffmpeg_fails(self):
        name = next(n for n in self.names if n.endswith('linux-arm64-bundled.zip'))
        with zipfile.ZipFile(self.directory / name, 'w') as archive:
            archive.writestr('jeyvo', b'fixture')
            archive.writestr('install.sh', b'fixture')
            archive.writestr('SHA256SUMS', ''.join(
                f'{hashlib.sha256(b"fixture").hexdigest()}  {item}\n'
                for item in ('jeyvo', 'install.sh')))
        with self.assertRaisesRegex(ValueError, 'missing FFmpeg'):
            module.verify(self.root, 'v4.64.6', self.directory)

    def test_publication_tag_must_match_checked_out_git_tag(self):
        with self.assertRaisesRegex(ValueError, 'must match the checked-out Git tag'):
            module.verify(self.root, 'v4.64.5', self.directory)

    def test_missing_asset_blocks_publication(self):
        (self.directory / next(iter(self.names))).unlink()
        with self.assertRaisesRegex(ValueError, 'missing'):
            module.verify(self.root, 'v4.64.6', self.directory)

    def test_modified_archive_member_blocks_publication(self):
        name = next(n for n in self.names if n.endswith('linux-amd64-system.zip'))
        with zipfile.ZipFile(self.directory / name, 'w') as archive:
            archive.writestr('jeyvo', b'tampered')
            archive.writestr('SHA256SUMS', '0' * 64 + '  jeyvo\n')
        with self.assertRaisesRegex(ValueError, 'Checksum mismatch'):
            module.verify(self.root, 'v4.64.6', self.directory)

    def test_sbom_manifest_and_sha_file_are_not_release_assets(self):
        for unwanted in ('SBOM.spdx.json', 'RELEASE-MANIFEST.json', 'SHA256SUMS'):
            with self.subTest(unwanted=unwanted):
                (self.directory / unwanted).write_text('not a release package\n')
                with self.assertRaisesRegex(ValueError, 'extra'):
                    module.verify(self.root, 'v4.64.6', self.directory)
                (self.directory / unwanted).unlink()

    def test_notes_checksums_match_exact_downloads(self):
        assets = module.verify(self.root, 'v4.64.6', self.directory)
        sha = module.git_head(self.root)
        notes = self.root / 'release-notes.md'
        notes.write_text('## Download Jeyvo\n\n' + f'**Source:** [`{sha}`]\n\n'
                         + '<details>\n<summary>SHA-256 checksums</summary>\n\n```text\n'
                         + '\n'.join(f"{item['sha256']}  {item['name']}" for item in assets)
                         + '\n```\n\n</details>\n')
        module.verify_notes_hashes(notes, assets, source_commit=sha)
        for name in self.names:
            if name.endswith('Setup.exe'):
                (self.directory / name).write_bytes(b'MZ' + bytes(128) + b'tampered')
                break
        revised = module.verify(self.root, 'v4.64.6', self.directory)
        with self.assertRaisesRegex(ValueError, 'does not match'):
            module.verify_notes_hashes(notes, revised, source_commit=sha)

    def test_notes_reject_modified_or_missing_hash_line(self):
        assets = module.verify(self.root, 'v4.64.6', self.directory)
        note = self.root / 'release-notes.md'
        note.write_text('<details>\n<summary>SHA-256 checksums</summary>\n\n```text\n'
                        + '\n'.join(f"{item['sha256']}  {item['name']}" for item in assets[:-1])
                        + '\n```\n\n</details>')
        with self.assertRaisesRegex(ValueError, 'does not match'):
            module.verify_notes_hashes(note, assets)
        note.write_text('No checksums here\n')
        with self.assertRaisesRegex(ValueError, 'exactly one'):
            module.verify_notes_hashes(note, assets)

    def test_unexpected_release_asset_is_forbidden(self):
        (self.directory / 'installer-do-not-ship.exe').write_bytes(b'MZ' + bytes(128))
        with self.assertRaisesRegex(ValueError, 'extra'):
            module.verify(self.root, 'v4.64.6', self.directory)

    def test_bad_repository_slug_is_rejected(self):
        with self.assertRaisesRegex(ValueError, 'repository slug'):
            module.verify(self.root, 'v4.64.6', self.directory, '../../user/repo')

    def test_embedded_symlink_is_rejected(self):
        name = next(n for n in self.names if n.endswith('linux-arm64-system.zip'))
        with zipfile.ZipFile(self.directory / name, 'w') as archive:
            symlink = zipfile.ZipInfo('jeyvo')
            symlink.create_system = 3
            symlink.external_attr = (stat.S_IFLNK | 0o777) << 16
            archive.writestr(symlink, b'/tmp/escape')
            archive.writestr('SHA256SUMS', hashlib.sha256(b'/tmp/escape').hexdigest() + '  jeyvo\n')
        with self.assertRaisesRegex(ValueError, 'symbolic link'):
            module.verify(self.root, 'v4.64.6', self.directory)

    def test_zip_path_traversal_blocks_publication(self):
        name = next(n for n in self.names if n.endswith('linux-arm64-system.zip'))
        with zipfile.ZipFile(self.directory / name, 'w') as archive:
            archive.writestr('../unsafe', b'bad')
        with self.assertRaisesRegex(ValueError, 'Unsafe ZIP path'):
            module.verify(self.root, 'v4.64.6', self.directory)


if __name__ == '__main__':
    unittest.main()
