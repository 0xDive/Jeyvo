import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const read=f=>readFileSync(new URL('../../internal/webui/static/'+f,import.meta.url),'utf8');
const html=read('index.html'),app=read('app.js'),integrity=read('integrity_history_ui.js');
test('4.53 removes the redundant streamer-history menu and page without touching recordings',()=>{
  assert.doesNotMatch(html, /id="view-history"|data-view="history"|id="historyStreamers"/);
  assert.doesNotMatch(app, /JeyvoIntegrityUI\?\.refreshHistory/);
  assert.match(app, /restoredView.*'history'.*'library'/);
  assert.match(app, /if \(page === 'history' \|\| page === 'overview'\) \{ switchView\('library'\)/);
  assert.match(html, /id="view-library"/);
});
test('integrity still checks actual files; history UI makes no obsolete network calls',()=>{
  assert.match(integrity, /\/api\/integrity\?/);
  assert.doesNotMatch(integrity, /\/api\/streamer-history/);
  assert.match(integrity, /window\.JeyvoIntegrityUI=/);
  assert.doesNotMatch(integrity, /\bDELETE\b|removeFile/);
});
