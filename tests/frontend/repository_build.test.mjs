import test from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readFileSync, readdirSync, statSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { join, resolve, sep } from 'node:path';

const root = fileURLToPath(new URL('../../', import.meta.url));
const read = path => readFileSync(join(root, path), 'utf8');

test('all referenced web assets exist inside the Jeyvo bundle', () => {
  const html = read('internal/webui/static/index.html');
  const assets = [...html.matchAll(/(?:src|href)="\/([^"#?]+)"/g)]
    .map(([, asset]) => asset)
    .filter(asset => /\.(?:js|mjs|css|svg|png|ico|webp)$/.test(asset));

  assert.ok(assets.length > 0, 'index.html should reference local assets');
  for (const asset of assets) {
    const file = resolve(root, 'internal/webui/static', asset);
    assert.ok(file.startsWith(resolve(root, 'internal/webui/static') + sep), `unsafe asset path: ${asset}`);
    assert.ok(statSync(file).isFile(), `missing static asset: ${asset}`);
  }
});

test('release version and packaging agree on the Git tag as the single source', () => {
  assert.ok(!existsSync(join(root, 'VERSION')), 'the handwritten VERSION file must not exist');
  assert.match(read('scripts/version.py'), /def release_version\(/);
  assert.match(read('scripts/version.py'), /def build_version\(/);
  const inno = read('packaging/windows/Jeyvo.iss');
  assert.match(inno, /#ifndef AppVersion/);
  assert.match(inno, /AppVersion=\{#AppVersion\}/);
  const innoBuilder = read('packaging/windows/build_installer.ps1');
  assert.match(innoBuilder, /scripts\/version\.py/);
  assert.match(innoBuilder, /--release/);
  assert.match(innoBuilder, /\/DAppVersion=\$version/);
  assert.match(read('scripts/verify_release.py'), /release_version\(root\)/);
  assert.match(read('scripts/package_release.py'), /release_version\(ROOT\)/);
  assert.match(read('README.md'), /github\.com\/0xDive\/jeyvo\/releases/);
  for (const script of ['scripts/build_target.sh', 'scripts/build_macos_app.sh', 'scripts/package_macos_app.sh']) {
    assert.match(read(script), /scripts\/version\.py/, `${script} should call the shared version resolver`);
  }
  assert.match(read('scripts/build_windows.bat'), /scripts\\version\.py --build/);
});

test('each target builds exactly one named executable', () => {
  const build = read('scripts/build_target.sh');
  const windows = read('scripts/build_windows.bat');
  assert.match(build, /output="dist\/bin\/Jeyvo\.exe"/);
  assert.match(build, /go build -trimpath/);
  assert.doesNotMatch(build, /\bcp\s+-f\s+"\$output"/);
  assert.doesNotMatch(windows, /\bcopy\s+\/y\b/i);
  assert.match(read('packaging/windows/Jeyvo.iss'), /AppId=Jeyvo/);
  assert.match(read('packaging/linux/jeyvo.service'), /ExecStart=%h\/\.local\/share\/jeyvo\/app\/jeyvo/);
  assert.match(read('scripts/install_launch_agent.sh'), /app\.jeyvo\.server/);
  assert.ok(!existsSync(join(root, 'CHANGELOG.md')));
});

test('no retired product name remains in the tracked source tree', () => {
  const obsolete = ['Stream', 'Watch'].join('');
  const scan = directory => {
    for (const entry of readdirSync(directory, { withFileTypes: true })) {
      if (['.git', 'dist', 'node_modules'].includes(entry.name)) continue;
      const path = join(directory, entry.name);
      assert.ok(!entry.name.toLowerCase().includes(obsolete.toLowerCase()), `obsolete path: ${path}`);
      if (entry.isDirectory()) scan(path);
      else if (entry.isFile() && /\.(?:go|js|mjs|css|html|json|md|sh|ps1|cmd|bat|iss|service|yml|yaml|swift|svg|py)$/.test(entry.name)) {
        assert.ok(!readFileSync(path,'utf8').toLowerCase().includes(obsolete.toLowerCase()), `obsolete content: ${path}`);
      }
    }
  };
  scan(root);
});
