import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
const staticRoot = new URL('../../internal/webui/static/', import.meta.url);
const read = f => readFileSync(new URL(f, staticRoot), 'utf8');
const player = read('player_ui.js');
const html = read('index.html');
const css = read('player_ui.css');

test('7TV channel emotes accept ULIDs while BTTV stays 24-hex', () => {
  assert.match(player, /provider === '7tv'/);
  assert.match(player, /\[0-9a-hjkmnp-tv-z\]\{26\}/i);
  assert.match(player, /provider === 'bttv'/);
  assert.match(player, /\/api\/emotes\//);
});

test('player reports streamer-specific emotes, archive snapshots and failures honestly', () => {
  assert.match(player, /response\.channel_status\?\.\[p\]/);
  assert.match(player, /response\.channel_counts\?\.\[p\]/);
  assert.match(player, /response\.twitch_login/);
  assert.match(player, /response\.snapshot/);
  assert.match(player, /не найден|ошибка загрузки/);
  assert.doesNotMatch(player, /\.join\(' · '\) \+ ' загружены'/);
});

test('per-channel emote reload and toggles exist without remote scripts', () => {
  assert.match(html, /id="playerEmoteReload"/);
  assert.match(html, /id="playerEmoteStatus"[^>]+role="status"/);
  assert.match(player, /\/emotes' \+ \(refresh \? '\?refresh=1'/);
  assert.match(player, /playerEmoteReload'\)\.addEventListener\('click'/);
  assert.match(css, /\.jv-player-emote-reload/);
  assert.doesNotMatch(player, /<img|innerHTML\s*=/);
});
