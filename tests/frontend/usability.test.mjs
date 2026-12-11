import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const read=file=>readFileSync(new URL('../../internal/webui/static/'+file,import.meta.url),'utf8');
const html=read('index.html'),app=read('app.js'),hub=read('channel_hub_ui.js'),monitor=read('monitor_ui.js'),css=read('recording_pages.css');
test('overview total matches the channels list and error link opens the failed queue',()=>{
  assert.match(app,/statChannels'\)\.textContent = channels\.length/);
  assert.match(html,/id="overviewQueueText"[^>]+data-processing-view="failed"/);
  assert.match(html,/data-goto="processing" data-processing-view="failed"/);
  assert.match(app,/JeyvoRecordingPages\?\.selectProcessingView\(btn\.dataset\.processingView\)/);
});
test('Kick gets its local protected avatar and channel states link to precise monitoring',()=>{
  assert.match(hub,/p === 'twitch' \|\| p === 'kick'/);
  assert.match(hub,/data-action="monitor"/);
  assert.match(app,/JeyvoMonitorUI\?\.selectChannel\?\.\(row\.dataset\.homeChannel\)/);
  assert.match(monitor,/apiMonitor\.selectChannel = id/);
  assert.match(css,/\.state-badge\.recording:before/);
  assert.match(css,/\.sw24-home-state\.recording:before/);
});
test('record row and card are keyboard clickable and recovery is accessible',()=>{
  assert.match(app,/class="sw22-clickable-record \$\{condition\}"/);
  assert.match(app,/data-record-open=/);
  assert.match(app,/for \(const id of \['historyRows','libraryGrid'\]\)/);
  assert.match(app,/recordRecoveryFold'\)\.hidden=!showRecoveryPanel/);
  assert.match(css,/\.sw24-record-grid\.sw24-healthy-record/);
  assert.match(app,/document\.addEventListener\('keydown',event=>\{/);
  assert.match(app,/if\(event\.key!=='Escape'/);
});
