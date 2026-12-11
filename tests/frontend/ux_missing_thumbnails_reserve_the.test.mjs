import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const base=new URL('../../internal/webui/static/',import.meta.url);
const read=name=>readFileSync(new URL(name,base),'utf8');
const html=read('index.html'), css=read('recordings_layout.css'), app=read('app.js'), tabs=read('recording_pages.js');

test('missing thumbnails reserve the same 16:9 area as images, never a shorter stripe',()=>{
  assert.match(css,/\.library-card-poster\.is-missing\{aspect-ratio:16\/9;height:auto/);
  assert.doesNotMatch(css,/\.library-card-poster\.is-missing\{height:64px/);
});
test('all record detail tabs occupy full available grid width',()=>{
  assert.match(css,/#recordDetailDialog \.record-detail-sections\{[^}]*grid-template-columns:minmax\(0,1fr\)/);
  assert.match(css,/#recordDetailDialog \.record-detail-sections>\.record-fold\{[^}]*grid-column:1\/-1/);
  assert.match(css,/#recordDetailDialog #recordEncodingFold \.encode-options\{[^}]*repeat\(3,minmax\(0,1fr\)\)/);
  assert.match(css,/#recordDetailDialog \.record-detail-diagnostic\{[^}]*repeat\(3,minmax\(0,1fr\)\)/);
  assert.match(css,/@media\(max-width:700px\)\{[\s\S]*?#recordDetailDialog \.record-detail-diagnostic\{grid-template-columns:minmax\(0,1fr\)/);
});
test('diagnostics shows key-value definitions and macOS tools only as optional disclosure',()=>{
  assert.match(html,/<dl id="recordDetailDiagnostic" class="record-detail-diagnostic">/);
  assert.match(app,/record-diagnostic-item/);
  assert.match(html,/id="recordDiagnosticFold"[\s\S]*?id="recordMacFold"[\s\S]*?id="recordEncodingFold"/);
  assert.doesNotMatch(tabs,/\['recordMacFold','macOS'\]/);
  assert.match(app,/\$\('recordMacFold'\)\.open=false/);
});
test('streamer-history rows do not inherit nested card borders that overlap titles',()=>{
  assert.match(css,/#view-library \.jv-history-copy\{display:grid;grid-template-columns:minmax\(0,1fr\) auto;/);
  assert.match(css,/#view-library \.jv-history-copy\{[^}]*border:0;border-bottom:1px solid var\(--line\);border-radius:0;background:transparent/);
  assert.match(css,/#view-library \.jv-history-session\{[^}]*padding:16px 20px/);
});
test('folder reveal is an explicit host action from Sources and overflow for multi-part records',()=>{
  assert.match(html,/id="recordRevealFolder"[^>]*Показать расположение файлов и способы открытия/);
  assert.match(app,/function revealRecordFolder\(/);
  assert.match(app,/\(record\.files\|\|\[\]\)\.length\|\|\(record\.source_files\|\|\[\]\)\.length/);
  assert.match(app,/Открытие окна не подтверждено/);
});
