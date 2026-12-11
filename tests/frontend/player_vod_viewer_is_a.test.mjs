import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';

const base = new URL('../../internal/webui/static/', import.meta.url);
const read = name => readFileSync(new URL(name, base), 'utf8');
const html = read('index.html');
const app = read('app.js');
const player = read('player_ui.js');
const css = read('player_ui.css');
const workspace = read('workspace.js');

test('VOD viewer is a full workspace page, not an overlay or a nested dialog', () => {
  assert.match(html, /<section id="view-watch" class="view jv-player-page"/);
  assert.match(html, /<div id="videoDialog" class="jv-player-screen"/);
  assert.doesNotMatch(html, /<dialog id="videoDialog"/);
  assert.match(css, /\.content:has\(#view-watch\.active\)\{max-width:none/);
  assert.match(css, /\.jv-player-chat\{position:sticky/);
  assert.doesNotMatch(css, /\.jv-player-dialog::backdrop/);
  assert.doesNotMatch(player, /dialog\.showModal\(\)/);
  assert.match(html, /id="playerCopyLink"/);
  assert.match(html, /id="closeVideo"[^>]*Вернуться к медиатеке/);
  assert.match(workspace, /document\.getElementById\('view-watch'\)\?\.classList\?\.contains\?\.\('active'\)/);
});

test('watch deep links are validated, bookmarkable and optional timestamps are bounded', () => {
  const snippet = app.match(/function readWatchRoute\(\) \{[\s\S]*?\n\}/)?.[0];
  assert.ok(snippet, 'URL router not found');
  const location = {hash:'#watch/abc-123?t=3600'};
  const context = {window:{location}, URLSearchParams};
  vm.runInNewContext(snippet,context);
  assert.equal(context.readWatchRoute().id, 'abc-123');
  assert.equal(context.readWatchRoute().seconds, 3600);
  location.hash='#watch/record_44';
  assert.equal(context.readWatchRoute().seconds, 0);
  location.hash='#watch/%2fsecret';
  assert.equal(context.readWatchRoute(), null, 'path separators cannot become a record identifier');
  location.hash='#watch/abc?t=-1';
  assert.equal(context.readWatchRoute().seconds, 0);
  location.hash='#watch/abc?t=9999999999';
  assert.equal(context.readWatchRoute().seconds, 604800);
  location.hash='#watch/abc?utm=foo';
  assert.equal(context.readWatchRoute().id, 'abc');
});

test('opening a record uses the app router and leaving the page releases the video', () => {
  assert.match(app, /if \(currentView === 'watch' && name !== 'watch'\) window\.JeyvoPlayerUI\?\.close\(\)/);
  assert.match(app, /switchView\('watch', \{preserveHash:true\}\)/);
  assert.match(player, /switchView\('watch',\{preserveHash:true\}\)/);
  assert.match(player, /window\.location\.hash = 'watch\/'/);
  assert.match(player, /const response=await api\(recordURL\(id\)\)/);
  assert.match(player, /video\.pause\(\);\s*video\.removeAttribute\('src'\)/);
  assert.match(app, /window\.JeyvoPlayerUI\?\.back\(\)/);
  assert.match(player, /function back\(\) \{[\s\S]*?switchView\('library'\)/);
  assert.match(player, /window\.JeyvoPlayerUI=\{open,openById,back,close,seek,setMarkers,drawActivity,resumePosition,lastWatchedIndex\}/);
});

test('page viewport and chat adapt without hiding primary video controls', () => {
  assert.match(css, /max-height:min\(780px,calc\(100dvh - 205px\)\)/);
  assert.match(css, /@media\(max-width:780px\)\{[\s\S]*?\.jv-player-layout\{display:flex/);
  assert.match(css, /\.jv-player-chat\{order:2;position:static/);
  assert.match(css, /\.jv-player-control-row\{grid-template-columns:1fr/);
});
