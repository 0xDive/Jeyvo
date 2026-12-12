import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const location = new URL('../../internal/webui/static/',import.meta.url);
const html = readFileSync(new URL('index.html',location),'utf8');
const app = readFileSync(new URL('app.js',location),'utf8');
const ui = readFileSync(new URL('storage_ui.js',location),'utf8');
const css = readFileSync(new URL('styles.css',location),'utf8');
test('storage navigation is full width and scans only on demand',()=>{
 assert.match(html,/data-view="storage"/);assert.match(html,/id="view-storage"/);
 assert.match(html,/src="\/storage_ui\.js"/);
 assert.match(app,/storage:'Хранилище'/);assert.match(app,/JeyvoStorageUI\?\.refresh/);
 assert.match(ui,/\/api\/storage\/scan/);
 assert.doesNotMatch(app.slice(app.indexOf('async function refresh()'),app.indexOf('async function refresh()')+1500),/JeyvoStorageUI/);
});
test('storage UI offers preview before destructive confirmation and does not accept arbitrary paths',()=>{
 assert.match(html,/storageConsent/);assert.match(ui,/storageConsent'\)\.checked/);
 assert.match(ui,/\/api\/storage\/cleanup\/preview/);
 assert.match(ui,/\/api\/storage\/cleanup','POST',\{token\}/);
 assert.match(ui,/if \(!confirm\(/);assert.match(ui,/escapeHtml/);
 assert.match(css,/\.storage-volume/);
});
test('retention is explicit and recoverable media is described as protected',()=>{
 assert.match(html,/id="scratchRetention"/);assert.match(html,/value="0">Отключена/);
 assert.match(app,/scratch_retention_days:Number\(\$\('scratchRetention'\)\.value\)/);
 assert.match(html,/аварийные <code>\.part<\/code>/);
});
test('integrity checks have one home and orphan files use the shared removal review',()=>{
 const integrity=readFileSync(new URL('integrity_history_ui.js',location),'utf8');
 assert.doesNotMatch(html,/storageVerifyBatch|storageVerifyMode/);
 assert.match(integrity,/\/api\/integrity\/verify','POST',\{mode,scope,limit:20\}/);
 assert.match(ui,/openDeleteRecord\(null, \{ids:\[\.\.\.selected\]\}/);
 assert.match(app,/\/api\/storage\/removal\/preview/);
 assert.match(app,/\/api\/storage\/removal\/execute/);
 assert.match(app,/token: request.token/);
});
