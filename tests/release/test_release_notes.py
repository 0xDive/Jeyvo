"""GitHub release description: download table, source SHA and embedded hashes."""

import hashlib
import subprocess
import sys
import tempfile
import unittest
import zipfile
from pathlib import Path
sys.path.insert(0, str(Path(__file__).resolve().parent))
from release_fixtures import write_asset

SCRIPTS = Path(__file__).resolve().parents[2] / 'scripts'
sys.path.insert(0, str(SCRIPTS))
from release_notes import create_notes, github_changelog, previous_tag
from verify_release import expected, git_head, verify, verify_notes_hashes


class ReleaseNotesTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        subprocess.run(['git', 'init', '-q', str(self.root)], check=True)
        for name, value in (('user.name', 'Release Tests'), ('user.email', 'test@example.invalid')):
            subprocess.run(['git', '-C', str(self.root), 'config', name, value], check=True)
        (self.root / '.gitignore').write_text('assets/\nrelease-notes.md\n')
        self.commit('chore: initial commit')
        subprocess.run(['git', '-C', str(self.root), 'tag', 'v1.0.0'], check=True)
        (self.root / 'feature.txt').write_text('A feature')
        self.commit('feat: add stream analytics')
        (self.root / 'bugfix.txt').write_text('A fix')
        highlights = self.root / 'docs' / 'releases'
        highlights.mkdir(parents=True)
        (highlights / 'v1.0.0.md').write_text('Previous highlights')
        (highlights / 'v1.1.0.md').write_text('New release highlights')
        self.commit('fix: restore Twitch event connection')
        subprocess.run(['git', '-C', str(self.root), 'tag', 'v1.1.0'], check=True)
        self.assets = self.root / 'assets'
        self.assets.mkdir()
        self.names = expected('1.1.0')
        for name in self.names:
            write_asset(self.assets / name)

    def commit(self, subject):
        subprocess.run(['git', '-C', str(self.root), 'add', '.'], check=True)
        subprocess.run(['git', '-C', str(self.root), 'commit', '-qm', subject], check=True)

    def test_release_has_downloads_first_and_verified_sha256_in_body(self):
        self.assertEqual(previous_tag(self.root, 'v1.1.0'), 'v1.0.0')
        notes = create_notes(self.root, 'v1.1.0', '0xDive/jeyvo', self.assets, workflow_run='1234')
        self.assertTrue(notes.startswith('## Download Jeyvo'))
        for field in ('| Platform | With FFmpeg (`bundled`) | Without FFmpeg (`system`) |',
                      'Windows (x64)', 'Installer (.exe)', 'Installer + FFmpeg (.exe)', 'Portable + FFmpeg',
                      'macOS (Apple Silicon / Intel)', 'Universal .app (.zip)',
                      'Linux (ARM64)', 'AppImage', 'Installer (.pkg)', 'Additional macOS command-line packages',
                      '### Features', 'add stream analytics', '### Fixes',
                      'restore Twitch event connection', "## What's Changed", '## SHA-256',
                      '<summary>SHA-256 checksums</summary>', 'Build #1234',
                      'compare/v1.0.0...v1.1.0', git_head(self.root),
                      'two editions per platform', 'macos-universal-bundled.zip', 'macos-universal-system.zip'):
            self.assertIn(field, notes)
        for field in ('SBOM.spdx.json', 'RELEASE-MANIFEST.json', 'SHA256SUMS',
                      'gh attestation verify', '## Integrity and provenance'):
            self.assertNotIn(field, notes)
        self.assertIn('New release highlights', notes)
        self.assertNotIn('Previous highlights', notes)
        for row in notes.splitlines():
            if row.startswith('| ') and '/releases/download/' in row:
                _, _, bundled, system, _ = row.split('|')
                self.assertIn('-bundled', bundled)
                self.assertNotIn('-system', bundled)
                self.assertIn('-system', system)
                self.assertNotIn('-bundled', system)
        self.assertEqual(notes.count('## SHA-256'), 1)
        self.assertLess(notes.index('## Download Jeyvo'), notes.index("## What's Changed"))
        self.assertLess(notes.index("## What's Changed"), notes.index('## SHA-256'))
        file = self.root / 'release-notes.md'
        file.write_text(notes)
        verify_notes_hashes(file, verify(self.root, 'v1.1.0', self.assets), source_commit=git_head(self.root))
        self.assertEqual({f.name for f in self.assets.iterdir()}, self.names)
        self.assertEqual(len(self.names), 20)

    def test_github_pull_request_notes_take_priority(self):
        external = self.root.parent / (self.root.name + '-pr.md')
        external.write_text("## What's Changed\n\n### Features\n* New recorder by @contributor in #123\n\n**Full Changelog**: https://example.invalid\n")
        self.addCleanup(external.unlink)
        notes = create_notes(self.root, 'v1.1.0', '0xDive/jeyvo', self.assets, github_notes=external)
        self.assertIn('New recorder by @contributor', notes)
        self.assertNotIn('add stream analytics', notes)
        self.assertNotIn('https://example.invalid', notes)
        self.assertEqual(notes.count("## What's Changed"), 1)

    def test_github_empty_changes_use_commits(self):
        external = self.root.parent / (self.root.name + '-empty.md')
        external.write_text("## What's Changed\n\n**Full Changelog**: compare")
        self.addCleanup(external.unlink)
        notes = create_notes(self.root, 'v1.1.0', '0xDive/jeyvo', self.assets, github_notes=external)
        self.assertIn('restore Twitch event connection', notes)

    def test_notes_refuse_incomplete_assets(self):
        (self.assets / next(iter(self.names))).unlink()
        with self.assertRaisesRegex(ValueError, 'missing'):
            create_notes(self.root, 'v1.1.0', '0xDive/jeyvo', self.assets)

    def test_notes_refuse_invalid_workflow_run(self):
        with self.assertRaisesRegex(ValueError, 'workflow run ID'):
            create_notes(self.root, 'v1.1.0', '0xDive/jeyvo', self.assets, workflow_run='123/456')


if __name__ == '__main__':
    unittest.main()
