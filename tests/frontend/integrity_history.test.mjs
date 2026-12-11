import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const read=file=>readFileSync(new URL('../../internal/webui/static/'+file,import.meta.url),'utf8');
const html=read('index.html'),js=read('integrity_history_ui.js'),app=read('app.js');
test('record-integrity remains a dedicated routed page, streamer-history was removed',()=>{
 for(const id of ['view-integrity','integrityRows','integrityVerifyBatch','integrityVerifyMode'])assert.match(html,new RegExp(`id="${id}"`));
 assert.doesNotMatch(html,/view-history|data-view="history"/);
 assert.match(html,/data-view="integrity"/);
 assert.match(app,/JeyvoIntegrityUI\?\.refresh\(\)/);
});
test('bulk verifies are capped and never delete files',()=>{
 assert.match(js,/api\('\/api\/integrity\/verify','POST',\{mode,scope,limit:20\}\)/);
 assert.match(js,/api\('\/api\/recordings\/'\+encodeURIComponent\(button.dataset.verifyIntegrity\)/);
 assert.doesNotMatch(js,/\/api\/storage\/cleanup|\bDELETE\b/);
 assert.match(js,/Полное декодирование/);
});
