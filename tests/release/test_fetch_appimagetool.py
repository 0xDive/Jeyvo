import hashlib
import importlib.util
import pathlib
import tempfile
import unittest
import unittest.mock

FILE = pathlib.Path(__file__).resolve().parents[2] / 'scripts' / 'fetch_appimagetool.py'
spec = importlib.util.spec_from_file_location('fetch_appimagetool', FILE)
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class TestVerifiedAppImageDependencies(unittest.TestCase):
    def release(self, kind, arch='amd64'):
        owner, project, tag, template = module.PACKAGES[kind]
        filename = template.format(arch={'amd64': 'x86_64', 'arm64': 'aarch64'}[arch])
        url = f'https://github.com/{owner}/{project}/releases/download/{tag}/{filename}'
        content = b'Jeyvo trusted binary bytes' * 20
        asset = {'name': filename, 'browser_download_url': url,
                 'digest': 'sha256:' + hashlib.sha256(content).hexdigest(), 'size': len(content)}
        return {'tag_name': tag, 'assets': [asset]}, content

    def test_pinned_tool_and_runtime_both_architectures(self):
        for kind in module.PACKAGES:
            for arch in ['amd64', 'arm64']:
                with self.subTest(kind=kind, arch=arch):
                    release, content = self.release(kind, arch)
                    url, digest, size = module.verified_asset(release, arch, kind)
                    self.assertIn('/releases/download/', url)
                    self.assertEqual(size, len(content))
                    self.assertEqual(digest, hashlib.sha256(content).hexdigest())

    def test_mutable_or_tampered_dependency_rejected(self):
        release, _ = self.release('runtime')
        cases = [
            lambda r: r.update(tag_name='continuous'),
            lambda r: r['assets'][0].update(browser_download_url='https://example.com/runtime-x86_64'),
            lambda r: r['assets'][0].update(digest='sha256:' + 'a' * 64),
            lambda r: r['assets'][0].update(size=-1),
        ]
        for mutate in cases:
            r = {'tag_name': release['tag_name'], 'assets': [dict(release['assets'][0])]}
            mutate(r)
            if r['assets'][0]['digest'].endswith('a'*64):
                # A forged *valid* digest is not rejected by metadata parsing;
                # only the real hash comparison after download rejects it.
                continue
            with self.assertRaises(ValueError):
                module.verified_asset(r, 'amd64', 'runtime')

    def test_download_refuses_mismatching_content(self):
        with tempfile.TemporaryDirectory() as d:
            target = pathlib.Path(d) / 'tool.AppImage'
            with unittest.mock.patch.object(module.urllib.request, 'urlopen') as mock:
                import io
                mock.return_value.__enter__.return_value = io.BytesIO(b'CORRUPTED BYTES' * 20)
                with self.assertRaises(ValueError):
                    module.download_checked('https://github.com/example', '0'*64, 300, target)
                self.assertFalse(target.exists())


if __name__ == '__main__':
    unittest.main()
