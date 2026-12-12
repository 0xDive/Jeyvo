import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const read=file=>readFileSync(new URL('../../internal/webui/static/'+file,import.meta.url),'utf8');
const html=read('index.html'),app=read('app.js'),hub=read('channel_hub_ui.js'),monitor=read('monitor_ui.js'),css=read('recording_pages.css');
test('channel count and the failed queue are reachable from navigation',()=>{
  assert.match(app,/navChannelCount'\)\.textContent = channels\.length/);
  assert.match(html,/data-processing-view="failed"/);
  assert.match(app,/navFailedJobs'.*selectProcessingView\('failed'\)/);
});
test('Kick gets its local protected avatar and channel states link to precise monitoring',()=>{
  assert.match(hub,/p === 'twitch' \|\| p === 'kick'/);
  assert.match(hub,/data-action="monitor"/);
  assert.match(app,/JeyvoMonitorUI\?\.selectChannel\?\.\(id\)/);
  assert.match(monitor,/apiMonitor\.selectChannel = id/);
  assert.match(css,/\.state-badge\.recording:before/);
});
test('record row and card are keyboard clickable and recovery is accessible',()=>{
  assert.match(app,/class="sw22-clickable-record \$\{condition\}"/);
  assert.match(app,/data-record-open=/);
  assert.match(app,/for \(const id of \['historyRows','libraryGrid'\]\)/);
  assert.match(app,/recordRecoveryFold'\)\.hidden=!showRecoveryPanel/);
  assert.match(read('recording_pages.js'),/button\.hidden = panel\.hidden/);
  assert.match(app,/document\.addEventListener\('keydown',event=>\{/);
  assert.match(app,/if\(event\.key!=='Escape'/);
});
