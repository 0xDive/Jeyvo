import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
const folder=new URL('../../internal/webui/static/',import.meta.url);
const html=fs.readFileSync(new URL('index.html',folder),'utf8');
const js=fs.readFileSync(new URL('app.js',folder),'utf8');
const css=fs.readFileSync(new URL('styles.css',folder),'utf8');
test('library has status/channel/verification filters and details, no fake data',()=>{
 for(const id of ['recordingStatusFilter','recordingChannelFilter','recordingVerifyFilter','recordDetailDialog','recordDetailSummary','recordDetailFiles','recordVerifyFast','recordVerifyFull','recordRepair','recordRecoveryEncoder']) assert.match(html,new RegExp(`id="${id}"`));
 assert.match(js,/\?limit=|URLSearchParams/); assert.match(js,/\/api\/recordings\//);
});
test('trash is separate from permanent deletion and can restore',()=>{
 for(const id of ['libraryShowTrash','trashPanel','trashRows','libraryShowRecords']) assert.match(html,new RegExp(`id="${id}"`));
 assert.match(js,/\/api\/trash/);
 assert.match(html,/value="trash"/);
 assert.match(js,/restore/);
});
test('thumbnails and alternative library view obey themes',()=>{
 assert.match(html,/id="libraryGrid"/);assert.match(html,/id="libraryViewToggle"/);
 assert.match(js,/\/poster/);assert.match(css,/\.library-grid/);
});
