import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const src=name=>readFileSync(new URL('../../internal/webui/static/'+name,import.meta.url),'utf8');
const player=src('player_ui.js'), details=src('app.js'), css=src('player_ui.css');

test('4.40.4 never substitutes decorative fake symbols for Twitch badges',()=>{
  assert.match(player,/badgeArtwork\.get\(name \+ '\/' \+ version\)/);
  assert.match(player,/img\.src = '\/api\/badges\/' \+ artwork\.image_id/);
  assert.doesNotMatch(player,/const symbols = \{broadcaster:/);
  assert.doesNotMatch(details,/jv-record-chat-badge-placeholder[^\n]*✦/);
  assert.match(player,/поддельные значки не показываются/);
});
test('4.40.4 aligns chat toolbar icons and badge artwork without inherited grid or fake roles',()=>{
  assert.doesNotMatch(css,/\.jv-player-chat-top>div\{display:grid/);
  assert.match(css,/\.jv-player-chat-head-actions svg\{display:block/);
  assert.match(css,/\.jv-player-chat-row \.jv-player-chat-badge-image\{width:18px!important;height:18px!important/);
  assert.doesNotMatch(css,/\.jv-player-chat-badge-fallback\{/);
});
