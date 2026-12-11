import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const base=new URL('../../internal/webui/static/',import.meta.url);
const read=name=>readFileSync(new URL(name,base),'utf8');
const html=read('index.html'),js=read('player_ui.js'),css=read('player_ui.css');

test('viewer distinguishes probed file duration from capture and last chat message',()=>{
  for(const id of ['playerMediaLengths','playerTimelineWarning','playerTimelineWarningText','playerRepairCopy']) assert.ok(html.includes(`id="${id}"`),id);
  assert.match(js,/\/playback-info/);
  assert.match(js,/last_message_seconds/);
  assert.match(js,/captured_seconds/);
  assert.match(js,/metadata_seconds/);
  assert.match(js,/video\.addEventListener\('durationchange'/);
  assert.match(js,/video\.addEventListener\('seeked'/);
  assert.match(js,/browserLength\(\)/);
  assert.match(js,/Предупреждение|Метаданные MP4 нестабильны|метаданным; перемотка|метаданных; перемотка/);
});
test('full-page viewer keeps desktop playback controls visible and stacks mobile controls',()=>{
  assert.match(css,/\.jv-player-stage\{[^}]+max-height:min\(780px,calc\(100dvh - 205px\)\)/);
  assert.match(css,/\.jv-player-stage video\{[^}]*position:absolute/);
  assert.match(css,/\.jv-player-control-row\{display:grid;grid-template-columns:minmax\(0,1fr\) auto/);
  assert.match(css,/\.jv-player-control-group-secondary\{justify-content:flex-end;flex-wrap:wrap\}/);
  assert.match(css,/\.jv-player-control-row\{grid-template-columns:1fr;gap:10px\}/);
});
test('MP4 repair opens explicit encoder choices and does not silently queue CPU/copy',()=>{
  assert.match(js,/JeyvoOpenRecordDetail/);
  assert.doesNotMatch(js,/\/recover','POST',\{encoder:'copy'\}/);
  assert.match(html,/Открыть диагностику записи/);
});


test('recovered recordings are not presented as needing repair again',()=>{
  assert.match(js,/function recordLooksRecovered/);
  assert.match(js,/hardError && selectedQuality === 'original'/);
  assert.match(js,/Архив чата длиннее восстановленного видеофайла/);
});
