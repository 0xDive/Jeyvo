"""Git-tag-only version resolution: development, release, dirty trees and ZIPs."""
import importlib.util
import subprocess
import tempfile
import unittest
from pathlib import Path

SCRIPTS = Path(__file__).resolve().parents[2] / 'scripts'
spec = importlib.util.spec_from_file_location('jeyvo_version', SCRIPTS / 'version.py')
version = importlib.util.module_from_spec(spec)
spec.loader.exec_module(version)


def git(root, *args):
    return subprocess.check_output(['git', '-C', str(root), *args], text=True).strip()


class GitVersionTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)

    def create_repo(self):
        git(self.root, 'init', '-q')
        git(self.root, 'config', 'user.name', 'Version Tests')
        git(self.root, 'config', 'user.email', 'version-tests@example.invalid')
        (self.root / '.gitignore').write_text('dist/\n')
        (self.root / 'source.txt').write_text('first\n')
        git(self.root, 'add', '.')
        git(self.root, 'commit', '-qm', 'Initial')

    def test_zip_without_git_can_build_but_not_publish(self):
        self.assertEqual(version.build_version(self.root), '0.0.0-dev')
        with self.assertRaisesRegex(version.VersionError, 'Git checkout'):
            version.release_version(self.root)

    def test_untagged_checkout_uses_commit_dev_version(self):
        self.create_repo()
        self.assertRegex(version.build_version(self.root), r'^0\.0\.0-dev\+g[0-9a-f]+$')
        with self.assertRaisesRegex(version.VersionError, 'exactly one'):
            version.release_version(self.root)

    def test_release_tag_is_the_only_release_version(self):
        self.create_repo()
        git(self.root, 'tag', 'v1.2.3')
        self.assertEqual(version.release_version(self.root), '1.2.3')
        self.assertEqual(version.build_version(self.root), '1.2.3')
        (self.root / 'dist').mkdir()
        (self.root / 'dist' / 'app').write_bytes(b'ignored artifact')
        self.assertEqual(version.release_version(self.root), '1.2.3')

    def test_modified_or_untracked_source_blocks_release(self):
        self.create_repo()
        git(self.root, 'tag', 'v1.2.3')
        (self.root / 'source.txt').write_text('modified')
        with self.assertRaisesRegex(version.VersionError, 'clean'):
            version.release_version(self.root)
        self.assertRegex(version.build_version(self.root), r'^0\.0\.0-dev\+g[0-9a-f]+\.dirty$')
        (self.root / 'source.txt').write_text('first\n')
        (self.root / 'untracked.go').write_text('package main\n')
        with self.assertRaisesRegex(version.VersionError, 'clean'):
            version.release_version(self.root)

    def test_malformed_tag_does_not_become_release(self):
        self.create_repo()
        git(self.root, 'tag', 'v01.2.3')
        with self.assertRaisesRegex(version.VersionError, 'exactly one'):
            version.release_version(self.root)
        self.assertRegex(version.build_version(self.root), r'^0\.0\.0-dev\+g')

    def test_ambiguous_tags_block_release(self):
        self.create_repo()
        git(self.root, 'tag', 'v1.2.3')
        git(self.root, 'tag', 'v1.2.4')
        with self.assertRaisesRegex(version.VersionError, 'exactly one'):
            version.release_version(self.root)

    def test_tag_on_ancestor_does_not_label_next_commit_as_release(self):
        self.create_repo()
        git(self.root, 'tag', 'v1.2.3')
        (self.root / 'source.txt').write_text('second\n')
        git(self.root, 'add', '.')
        git(self.root, 'commit', '-qm', 'Next commit')
        self.assertRegex(version.build_version(self.root), r'^0\.0\.0-dev\+g[0-9a-f]+$')
        with self.assertRaisesRegex(version.VersionError, 'exactly one'):
            version.release_version(self.root)

    def test_parent_git_checkout_not_used_for_nested_source_zip(self):
        self.create_repo()
        git(self.root, 'tag', 'v1.2.3')
        nested = self.root / 'downloaded-source'
        nested.mkdir()
        self.assertEqual(version.build_version(nested), '0.0.0-dev')
        with self.assertRaisesRegex(version.VersionError, 'Git checkout'):
            version.release_version(nested)

    def test_ci_tag_is_local_and_idempotent(self):
        self.create_repo()
        # Run the real CI tag-preparation script from a simulated checkout.
        scripts = self.root / 'scripts'
        scripts.mkdir()
        for name in ('version.py', 'ci_prepare_test_tag.sh'):
            (scripts / name).write_bytes((SCRIPTS / name).read_bytes())
        # Script files are untracked source, commit them before preparing the tag.
        git(self.root, 'add', '.')
        git(self.root, 'commit', '-qm', 'Scripts')
        for _ in range(2):
            subprocess.run(['bash', str(scripts / 'ci_prepare_test_tag.sh')], check=True, capture_output=True)
        self.assertEqual(git(self.root, 'tag', '--points-at', 'HEAD'), 'v0.0.0')
        self.assertEqual(version.release_version(self.root), '0.0.0')


if __name__ == '__main__':
    unittest.main()
