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
 assert.doesNotMatch(app,/currentView === 'storage'\) window.JeyvoStorageUI\?\.refresh/);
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
test('bulk integrity checks are queued rather than processed in the browser',()=>{
 assert.match(html,/storageVerifyBatch/);
 assert.match(html,/storageVerifyMode/);
 assert.match(ui,/\/api\/storage\/verify','POST',\{mode,limit:count\}/);
 assert.match(ui,/Math\.min\(amount, 20\)/);
});
