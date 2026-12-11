import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const load = name => readFileSync(new URL('../../internal/webui/static/'+name, import.meta.url), 'utf8');
const html=load('index.html'), player=load('player_ui.js'), css=load('player_ui.css');

test('4.31 precise scrub range does not issue repeated seeks while dragging',()=>{
  assert.match(html, /id="playerSeek"[^>]+max="100000"/);
  assert.match(player, /const seekScale = 100000/);
  assert.match(player, /Math\.round\(Math\.min\(1, Math\.max\(0,\(at-first\)\/\(length-first\)\)\) \* seekScale\)/);
  assert.match(player, /const fraction = Number\(el\('playerSeek'\).value\) \/ seekScale/);
  assert.match(player, /const at = dvrRangeStart\(\) \+ \(length-dvrRangeStart\(\)\) \* Number\(el\('playerSeek'\).value\) \/ seekScale/);
  assert.match(player, /addEventListener\('input',previewSeek\)/);
  assert.match(player, /addEventListener\('change',commitSeek\)/);
  assert.match(player, /if \(length\) seek\(at\)/);
  assert.match(player, /e\.shiftKey \? 60 : 5/);
  assert.match(player, /e\.shiftKey \? 300 : 10/);
});

test('4.31 hover thumbnails load from the own indexed video and survive old recordings',()=>{
  for(const id of ['playerSeekPreview','playerSeekThumb','playerSeekPreviewTime'])assert.ok(html.includes(`id="${id}"`),id);
  assert.match(player, /recordURL\(id\) \+ '\/thumbnail\?at='/);
  assert.match(player, /setTimeout\(\(\) => \{/);
  assert.match(player, /const thumbnailUnavailable = new Set\(\)/);
  assert.match(player, /selectedQuality !== 'original'/);
  assert.match(player, /seekTrack\.addEventListener\('pointermove'/);
  assert.match(player, /if \(!seekingPreview\) \{ clearTimeout\(thumbnailTimer\)/);
  assert.match(css, /\.jv-player-seek-preview img\{/);
  assert.match(css, /\.jv-player-seek-preview\[hidden\]/);
});
