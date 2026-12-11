import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';

const base = new URL('../../internal/webui/static/', import.meta.url);
const html = readFileSync(new URL('index.html', base), 'utf8');
const code = readFileSync(new URL('app.js', base), 'utf8');
const helperCode = readFileSync(new URL('timecodes.js', base), 'utf8');
const context = {window:{}};
vm.runInNewContext(helperCode, context);
const {parseTimecode, formatTimecode} = context.window.JeyvoTimecodes;

test('timecodes support seconds and hours, reject garbage/out-of-range input', () => {
  assert.equal(parseTimecode('92.5'), 92.5);
  assert.equal(parseTimecode('01:32,5'), 92.5);
  assert.equal(parseTimecode('01:02:03'), 3723);
  assert.equal(parseTimecode('120:00'), 7200);
  for (const invalid of ['x:42', '1:60', '-1', '1:60:00', '01:02:99', '1:2:3:4', '99999999', 'Infinity', '1.5:22', '']) {
    assert.equal(parseTimecode(invalid), null, invalid);
  }
  assert.equal(formatTimecode(3723.5), '01:02:03');
  assert.equal(formatTimecode(0), '00:00:00');
});

test('timeline UI includes editing, chat search, exports and video seek', () => {
  for (const id of ['recordCancelMarkerEdit','recordChatSearch','recordChatStatus','recordMarkersExport','recordChatDownload','videoMarkers']) {
    assert.match(html, new RegExp('id="' + id + '"'));
  }
  assert.match(html, /\/timecodes\.js/);
  assert.match(code, /function openRecordingVideo\(/);
  assert.match(readFileSync(new URL('player_ui.js', base), 'utf8'), /loadedmetadata/);
  assert.match(code, /data-chat-marker/);
  assert.match(code, /editingMarkerId \? 'PATCH' : 'POST'/);
  assert.match(code, /'DELETE', \{\}/);
  assert.match(code, /encodeURIComponent\(query\)/);
  assert.match(code, /payload\.next_offset/);
});
