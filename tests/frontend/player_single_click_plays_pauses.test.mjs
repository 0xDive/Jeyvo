import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const load = name => readFileSync(new URL('../../internal/webui/static/'+name, import.meta.url), 'utf8');
const html = load('index.html'), player = load('player_ui.js'), css = load('player_ui.css');

test('4.37 single click plays/pauses; double click fullscreens without double toggling playback', () => {
  assert.match(html, /id="playerStage"[^>]*tabindex="-1"/);
  assert.match(player, /function togglePlayback\(\)/);
  assert.match(player, /playerStage'\)\.addEventListener\('click', e =>/);
  assert.match(player, /playerStage'\)\.addEventListener\('dblclick', e =>/);
  assert.match(player, /clearTimeout\(stageClickTimer\)/);
  assert.match(player, /if \(e\.detail >= 2\) return/);
  assert.match(player, /stageClickTimer = setTimeout\(\(\) =>/);
  assert.match(player, /if \(run === session && currentRecord\) togglePlayback\(\)/);
  assert.match(player, /stageIsControl\(e\.target\)/);
  assert.match(player, /toggleFullscreen\(\)/);
});

test('4.37 watch shortcuts use document focus but never hijack text inputs or other views', () => {
  assert.match(player, /document\.addEventListener\('keydown', e =>/);
  assert.match(player, /watch\.hidden \|\| !watch\.classList\.contains\('active'\)/);
  assert.match(player, /\[contenteditable="true"\]/);
  assert.match(player, /dialog\[open\]/);
  assert.match(player, /case 'Space': case 'KeyK':/);
  for (const name of ['ArrowLeft','ArrowRight','ArrowUp','ArrowDown','KeyJ','KeyL','KeyM','KeyF','Home','End']) {
    assert.ok(player.includes(`case '${name}'`), name);
  }
  assert.match(player, /case 'KeyF': if \(!e\.repeat\) toggleFullscreen\(\)/);
  assert.match(player, /if \(handled\) e\.preventDefault\(\)/);
});

test('4.64.0 player keeps healthy chrome quiet but exposes source evidence on problems', () => {
  const diagnosticsStart = html.indexOf('<details id="playerDiagnostics"');
  const gap = html.indexOf('id="playerGapPanel"');
  const diagnosticsEnd = html.indexOf('</details>', diagnosticsStart);
  assert.ok(diagnosticsStart > 0 && gap > diagnosticsStart && diagnosticsEnd > gap, 'HLS card must live within optional diagnostics');
  assert.match(html, /id="playerDiagnostics"[^>]*hidden/);
  assert.match(player, /diagnostics\.hidden = !\(hardError \|\| playbackInfo\?\.metadata_disagreement \|\| hasIndexedGaps\)/);
  assert.match(player, /panel\.hidden = !captureTimeline\?\.available && !capturePassport/);
  assert.match(html, /id="playerIntegrityStatus"/);
  assert.match(player, /capturePassport\?\.missing_segments/);
  assert.ok(html.indexOf('id="playerSyncNotice"') > html.indexOf('id="playerChatSync"'), 'sync hint must belong to editor');
  assert.doesNotMatch(html, /class="jv-player-footer-note"/);
  assert.match(css, /\.jv-player-diagnostics\[hidden\].*display:none!important/);
});
