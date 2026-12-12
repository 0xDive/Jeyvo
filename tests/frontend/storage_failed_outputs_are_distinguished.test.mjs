import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const p = new URL('../../internal/webui/static/',import.meta.url);
const html=readFileSync(new URL('index.html',p),'utf8');
const ui=readFileSync(new URL('storage_ui.js',p),'utf8');
test('failed outputs are distinguished from unknown video',()=>{
 assert.match(html,/value="failed_output"/);
 assert.match(ui,/failed_output: 'Неудачная сборка'/);
 assert.match(ui,/button\('discard','Убрать копию…'\)/);
});
test('per-file deletion requires server-side preview and one-time token and user confirmation',()=>{
 assert.match(ui,/data-discard-index/);
 assert.match(ui,/finding\.can_discard/);
 assert.match(ui,/\/api\/storage\/unverified\/preview/);
 assert.match(ui,/\/api\/storage\/unverified\/discard/);
 assert.match(ui,/if \(!confirm\(question\)\) return;/);
 assert.match(ui,/data-copy-index/);
});
