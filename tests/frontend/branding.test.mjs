import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';

const root = new URL('../../', import.meta.url);
const file = path => fs.readFileSync(new URL(path, root), 'utf8');

test('Jeyvo is the sole product name in the UI and browser extension', () => {
  const html = file('internal/webui/static/index.html');
  const app = file('internal/webui/static/app.js');
  const addon = JSON.parse(file('browser-extension/zen-firefox/manifest.json'));

  assert.match(html, /<title>Jeyvo — запись трансляций<\/title>/);
  assert.match(html, /class="brand-name">Jeyvo<\/div>/);
  assert.match(app, /document\.title = titles\[name\] \+ ' — Jeyvo'/);
  assert.equal(addon.name, 'Jeyvo Twitch Login');
  assert.equal(addon.browser_specific_settings.gecko.id, 'jeyvo-twitch@local');
});

test('browser preferences and shared UI APIs use the Jeyvo namespace', () => {
  const prefs = file('internal/webui/static/prefs.js');
  const app = file('internal/webui/static/app.js');

  assert.match(prefs, /jeyvo\.theme/);
  assert.match(prefs, /jeyvo\.sidebarWidth/);
  assert.match(app, /jeyvo-library-view/);
  assert.match(app, /window\.JeyvoPlayerUI/);
  assert.match(app, /window\.JeyvoOneShot/);
});
