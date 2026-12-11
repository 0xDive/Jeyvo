"""Architecture/publication invariants; intentionally no new production packages."""
import re
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
LEAVES = (
    "capturestore", "hlsclient", "hlsmanifest", "recorder", "jobs", "httpapi",
    "postprocess", "storageaudit", "mediaprocess", "mediaverify", "webdav",
    "chatbadges", "chatemotes", "twitchchat", "tsstream",
)


class RepositoryStructureTests(unittest.TestCase):
    def test_internal_components_do_not_import_the_application(self):
        for package in LEAVES:
            with self.subTest(package=package):
                for path in (ROOT / 'internal' / package).glob('*.go'):
                    self.assertNotIn('github.com/0xDive/jeyvo/internal/app', path.read_text(), path.as_posix())

    def test_makefile_is_build_only(self):
        makefile = (ROOT / 'Makefile').read_text()
        for name in ('test', 'test-race', 'test-integration', 'test-release', 'check', 'vet', 'fmt-check', 'lint-frontend'):
            self.assertIsNone(re.search(rf'(?m)^\s*{re.escape(name)}\s*:', makefile), name)
        self.assertNotIn('go test', makefile)
        self.assertNotIn('node --test', makefile)

    def test_one_main_binary_and_one_markdown(self):
        self.assertTrue((ROOT / 'cmd/jeyvo/main.go').is_file())
        self.assertFalse((ROOT / 'cmd' / ('stream' + 'watch')).exists())
        self.assertEqual([path.name for path in ROOT.glob('*.md')], ['README.md'])

    def test_ci_runs_tests_directly_and_gates_publication(self):
        ci = (ROOT / '.github/workflows/ci.yml').read_text()
        for entry in ('go test -race', 'go test -count=1', 'node --test', 'tests/e2e/native_smoke.py',
                      'tests/release/macos_app.sh', 'tests/release/macos_pkg.sh', 'tests/release/windows_installer.ps1',
                      'scripts/verify_release.py', 'gh release create'):
            self.assertIn(entry, ci, entry)
        self.assertNotIn('make test', ci)
        self.assertNotIn('make check', ci)

    def test_one_release_always_contains_system_and_bundled_editions(self):
        ci = (ROOT / '.github/workflows/ci.yml').read_text()
        self.assertIn('scripts/fetch_ffmpeg.py', ci)
        self.assertIn('scripts/fetch_appimagetool.py', ci)
        self.assertIn('scripts/package_appimage.sh', ci)
        self.assertIn('scripts/package_macos_pkg.sh', ci)
        self.assertIn('scripts/package_release.py', ci)
        self.assertIn('--edition system', ci)
        self.assertIn('--edition bundled', ci)
        self.assertIn('-Edition system', ci)
        self.assertIn('-Edition bundled', ci)
        self.assertIn('EDITION=system ./scripts/build_macos_app.sh', ci)
        self.assertIn('EDITION=bundled ./scripts/build_macos_app.sh', ci)
        verifier = (ROOT / 'scripts/verify_release.py').read_text()
        self.assertIn('for edition in ("system", "bundled")', verifier)
        notes = (ROOT / 'scripts/release_notes.py').read_text()
        self.assertIn('With FFmpeg (`bundled`)', notes)
        self.assertIn('Without FFmpeg (`system`)', notes)

    def test_publication_has_release_notes_hashes_without_metadata_assets(self):
        ci = (ROOT / '.github/workflows/ci.yml').read_text()
        for entry in ('scripts/release_notes.py', 'scripts/verify_release.py',
                      'actions/attest@v4', 'gh release create', '--notes-file dist/release-notes.md',
                      'artifact-metadata: write', 'attestations: write', 'id-token: write'):
            self.assertIn(entry, ci)
        for removed in ('anchore/sbom-action', 'SBOM.spdx.json', 'RELEASE-MANIFEST.json', 'dist/publish/*'):
            self.assertNotIn(removed, ci)
        self.assertIn('--notes-file dist/release-notes.md', ci)
        self.assertNotIn('--clobber', ci)
        self.assertNotIn('gh release upload ', ci)
        self.assertTrue((ROOT / '.github/release.yml').is_file())
        self.assertTrue((ROOT / 'docs/releases.md').is_file())
        self.assertTrue((ROOT / 'scripts/release_notes.py').is_file())


if __name__ == '__main__':
    unittest.main()
