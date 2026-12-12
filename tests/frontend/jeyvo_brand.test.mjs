import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
const root = new URL('../../internal/webui/static/', import.meta.url);
const read = file => fs.readFileSync(new URL(file,root),'utf8');

test('Jeyvo branding is consistent in title and sidebar',()=>{
 const html=read('index.html');
 const app=read('app.js');
 assert.match(html, /<title>Jeyvo — запись трансляций<\/title>/);
 assert.match(html, /class="brand-name">Jeyvo<\/div>/);
 assert.match(html, /class="brand-symbol" src="\/favicon.svg"/);
 assert.match(app, /document.title = titles\[name\] \+ ' — Jeyvo'/);
});

test('Jeyvo icon ships locally and contains no external dependencies',()=>{
 const icon=read('favicon.svg');
 assert.match(icon, /viewBox="0 0 40 40"/);
 assert.match(icon, /#50dec2/i);
 assert.doesNotMatch(icon, /(?:href=|<script|<image)/i);
});

test('browser preferences use only Jeyvo keys and APIs',()=>{
 const prefs=read('prefs.js');
 const app=read('app.js');
 assert.match(prefs, /get\('jeyvo.theme'\)/);
 assert.match(prefs, /get\('jeyvo.sidebarWidth'\)/);
 assert.match(app, /window\.JeyvoPlayerUI/);
 assert.match(app, /localStorage\.setItem\('jeyvo-library-view'/);
});

test('browser extension and remote login use Jeyvo identities',()=>{
 const manifest=fs.readFileSync(new URL('../../browser-extension/zen-firefox/manifest.json',import.meta.url),'utf8');
 assert.match(manifest, /"name": "Jeyvo Twitch Login"/);
 assert.match(manifest, /"id": "jeyvo-twitch@local"/);
 const html=read('index.html');
 assert.match(html,/логин <code>jeyvo<\/code>/);
});
