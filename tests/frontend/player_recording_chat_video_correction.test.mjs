import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';
const base = new URL('../../internal/webui/static/', import.meta.url);
const read = file => readFileSync(new URL(file, base), 'utf8');
const html = read('index.html'), js = read('player_ui.js'), css = read('player_ui.css');

test('recording chat/video correction has accessible controls, saves per recording and survives navigation', () => {
  for (const id of ['playerChatSync','playerSyncOffset','playerSyncMinus10','playerSyncMinus1','playerSyncPlus1','playerSyncPlus10','playerSyncReset','playerSyncSaveStatus','playerSyncOffsetLabel'])
    assert.ok(html.includes(`id="${id}"`), id);
  assert.match(html, /Синхронизация видео и чата/);
  assert.match(js, /recordURL\(next\.id\) \+ '\/chat\/sync', 'POST'/);
  assert.match(js, /recordURL\(id\) \+ '\/chat\/sync'/);
  assert.match(js, /syncSaveChain = syncSaveChain\.catch/);
  assert.match(js, /flushChatSyncSave\(\);\s*\+\+routeRequest/);
  assert.match(js, /flushChatSyncSave\(\);\s*requestSerial\+\+/);
  assert.match(css, /\.jv-player-chat:has\(\.jv-player-sync\[open\]\)/);
});

test('chat offset affects searches, timestamps and peaks, not the underlying video time', () => {
  const sources = js.match(/const chatAtVideoTime = [^\n]+\n  const videoAtChatTime = [^\n]+/)?.[0];
  assert.ok(sources);
  const context = {video:{currentTime:100}, chatOffset:25, n: value => Math.max(0,Number(value))};
  vm.runInNewContext(sources.replaceAll('const ','var '),context);
  assert.equal(context.chatAtVideoTime(),125);
  assert.equal(context.videoAtChatTime(180),155);
  assert.equal(context.videoAtChatTime(5),0);
  assert.match(js, /const at = Math\.max\(0, chatAtVideoTime\(\)\)/);
  assert.match(js, /const currentSecond = chatAtVideoTime\(\)/);
  assert.match(js, /seekToChatMoment\(m\.at_seconds\)/);
  assert.match(js, /seekToChatMoment\(p\.at_seconds\)/);
  assert.match(js, /const at = n\(point\.at_seconds\) - chatOffset/);
  assert.match(js, /seek\(proportion \* preferredLength\(\)\)/);
});

test('timeline scrubbing previews before committing one seek and chat rows retain emote image nodes', () => {
  assert.ok(html.includes('id="playerSeekPreview"'));
  assert.match(js, /addEventListener\('input',previewSeek\)/);
  assert.match(js, /addEventListener\('change',commitSeek\)/);
  assert.doesNotMatch(js, /playerSeek'\)\.addEventListener\('input',e=>\{[^\n]*seek\(/);
  assert.match(js, /if \(!seekingPreview\) el\('playerSeek'\)\.value/);
  assert.match(js, /renderedRevision === emoteRevision/);
  assert.match(js, /container\.insertBefore\(desired\[i\]/);
  assert.match(js, /if \(searchText \|\| \(!followChat && !keepScroll\)\) return/);
  assert.match(js, /chatScroll\.addEventListener\('scroll'/);
  assert.match(js, /if \(atBottom && !followChat\) activateChatFollow\(true\)/);
  assert.match(js, /el\('playerChatSearch'\)\.addEventListener\('input'/);
});
