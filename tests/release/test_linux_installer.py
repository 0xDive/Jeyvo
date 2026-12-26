"""Exercise real Linux release install, update, rollback, and uninstall without altering the host."""
import hashlib
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

SOURCE = Path(__file__).resolve().parents[2]

class LinuxInstallerTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.home = self.root / 'home'
        self.home.mkdir()
        self.release = self.root / 'release'
        self.release.mkdir()
        self.sysbin = self.root / 'bin'
        self.sysbin.mkdir()
        systemctl = self.sysbin / 'systemctl'
        # Match the LF-only scripts and checksums shipped in the Linux ZIP
        # even when this test runs under Git Bash on Windows.
        systemctl.write_bytes(b'''#!/bin/bash
printf '%s\\n' "$*" >> "$HOME/commands.log"
if [[ "$*" == *"restart jeyvo.service"* && -f "$HOME/fail-next-restart" ]]; then
  rm -f "$HOME/fail-next-restart"; exit 1
fi
exit 0
''')
        systemctl.chmod(0o755)
        self.env = dict(os.environ, HOME=str(self.home), PATH=str(self.sysbin) + os.pathsep + os.environ['PATH'])
        for name in ('install.sh','uninstall.sh','jeyvo.service'):
            shutil.copy2(SOURCE / 'packaging/linux' / name, self.release / name)
        (self.home / '.config/jeyvo').mkdir(parents=True)
        (self.home / '.config/jeyvo/settings.json').write_text('preserve config')
        (self.home / 'Jeyvo_Recordings').mkdir()
        (self.home / 'Jeyvo_Recordings/video.ts').write_bytes(b'RECORDING')

    def install_files(self, version, bundled=False):
        (self.release / 'jeyvo').write_text(version)
        (self.release / 'jeyvo').chmod(0o755)
        paths = ['jeyvo','jeyvo.service']
        for tool in ('ffmpeg', 'ffprobe'):
            path = self.release / tool
            if bundled:
                path.write_text(f'{tool} fixture')
                path.chmod(0o755)
                paths.append(tool)
            elif path.exists():
                path.unlink()
        hashes = [f'{hashlib.sha256((self.release/name).read_bytes()).hexdigest()}  {name}' for name in paths]
        (self.release / 'SHA256SUMS').write_bytes(('\n'.join(hashes)+'\n').encode('ascii'))

    def run_script(self, name, success=True):
        result = subprocess.run(['bash',str(self.release/name)], env=self.env, text=True, capture_output=True)
        if success and result.returncode != 0:
            raise AssertionError(f'{name}: {result.returncode}\n{result.stdout}\n{result.stderr}')
        return result

    def data_intact(self):
        self.assertEqual((self.home / '.config/jeyvo/settings.json').read_text(), 'preserve config')
        self.assertEqual((self.home / 'Jeyvo_Recordings/video.ts').read_bytes(), b'RECORDING')

    def test_install_upgrade_uninstall_preserves_data(self):
        app = self.home / '.local/share/jeyvo/app/jeyvo'
        self.install_files('version 1')
        self.run_script('install.sh')
        self.assertEqual(app.read_text(), 'version 1')
        self.install_files('version 2')
        self.run_script('install.sh')
        self.assertEqual(app.read_text(), 'version 2')
        self.run_script('uninstall.sh')
        self.assertFalse(app.exists())
        self.data_intact()

    def test_switch_from_bundled_to_system_removes_old_ffmpeg_without_losing_data(self):
        app = self.home / '.local/share/jeyvo/app'
        self.install_files('bundled', bundled=True)
        self.run_script('install.sh')
        self.assertTrue((app / 'ffmpeg').is_file())
        self.assertTrue((app / 'ffprobe').is_file())
        self.install_files('system', bundled=False)
        self.run_script('install.sh')
        self.assertEqual((app / 'jeyvo').read_text(), 'system')
        self.assertFalse((app / 'ffmpeg').exists())
        self.assertFalse((app / 'ffprobe').exists())
        self.data_intact()
        self.install_files('bundled-again', bundled=True)
        self.run_script('install.sh')
        self.assertTrue((app / 'ffmpeg').is_file())
        self.data_intact()

    def test_update_rollback_restores_previous_program(self):
        app = self.home / '.local/share/jeyvo/app/jeyvo'
        self.install_files('safe')
        self.run_script('install.sh')
        (self.home / 'fail-next-restart').touch()
        self.install_files('bad update')
        result = self.run_script('install.sh',success=False)
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(app.read_text(), 'safe')
        self.data_intact()

    def test_tampered_binary_is_not_installed(self):
        self.install_files('safe')
        self.run_script('install.sh')
        (self.release / 'jeyvo').write_text('tampered')
        self.assertNotEqual(self.run_script('install.sh',success=False).returncode, 0)
        app = self.home / '.local/share/jeyvo/app/jeyvo'
        self.assertEqual(app.read_text(),'safe')
        self.data_intact()

if __name__ == '__main__': unittest.main()
