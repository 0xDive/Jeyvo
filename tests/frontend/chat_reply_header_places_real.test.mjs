import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const load = name => readFileSync(new URL('../../internal/webui/static/' + name, import.meta.url), 'utf8');
const player = load('player_ui.js');
const css = load('player_ui.css');
const html = load('index.html');

test('4.40.6 reply header places real Twitch badges next to its author, below reply preview', () => {
  const start = player.indexOf('  function makeChatRow(');
  const end = player.indexOf('  function renderSearchRows()', start);
  assert.ok(start !== -1 && end > start);
  const source = player.slice(start, end);
  assert.match(source, /const messageLine = document\.createElement\('span'\)/);
  assert.match(source, /messageLine\.append\(img\)/);
  assert.match(source, /body\.append\(reply\)/);
  assert.match(source, /messageLine\.append\(user, messageTextNode\(m\)\)/);
  assert.match(source, /body\.append\(messageLine\)/);
  assert.ok(source.indexOf('body.append(reply)') < source.indexOf('body.append(messageLine)'));
  assert.doesNotMatch(source, /body\.append\(img\)/);
  assert.match(css, /\.jv-player-chat-row \.jv-player-chat-message-line\{display:block/);
});

test('4.40.6 scrolling to bottom resumes follow and paused history does not change with video time', () => {
  assert.match(player, /const chatBottomTolerance = 28/);
  assert.match(player, /list\.scrollHeight - list\.clientHeight - list\.scrollTop <= chatBottomTolerance/);
  assert.match(player, /chatScroll\.addEventListener\('scroll'/);
  assert.match(player, /if \(atBottom && !followChat\) activateChatFollow\(true\)/);
  assert.match(player, /else if \(!atBottom && followChat\) activateChatFollow\(false\)/);
  assert.match(player, /if \(chat\.length && followChat\) renderChat\(\)/);
  assert.doesNotMatch(player, /chatScroll\.addEventListener\('touchstart'/);
});

test('4.40.6 fixed button geometry uses centered SVG icons instead of glyph baseline', () => {
  assert.match(html, /id="playerEmoteReload"[^>]*><svg viewBox="0 0 24 24"/);
  assert.match(css, /\.jv-player-chat-top>\.jv-player-chat-head-actions\{display:grid;grid-template-columns:repeat\(3,30px\)/);
  assert.match(css, /\.jv-player-chat-settings-menu \.jv-player-emote-strip>\.jv-player-emote-reload\{grid-column:5;grid-row:1;[^}]*display:grid;place-items:center/);
  assert.match(css, /\.jv-player-chat-settings-menu \.jv-player-emote-strip>\.jv-player-secondary\{grid-column:1\/-1;grid-row:2/);
});
