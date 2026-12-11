import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const base=new URL('../../internal/webui/static/',import.meta.url);
const read=name=>readFileSync(new URL(name,base),'utf8');
const html=read('index.html'),js=read('app.js'),tabs=read('recording_pages.js'),css=read('recording_pages.css');
test('QuickTime inspector is optional inside diagnostics, not a separate top-level tab',()=>{
  for(const id of ['recordMacFold','recordMacInspect','recordMacCopy','recordMacRecode','recordMacReport']){
    assert.equal((html.match(new RegExp(`id="${id}"`,'g'))||[]).length,1);
  }
  assert.doesNotMatch(tabs,/\['recordMacFold','macOS'\]/);
  assert.match(html,/id="recordDiagnosticFold"[\s\S]*?id="recordMacFold"/);
  assert.match(js,/recordMacFold'\)\.hidden=!singleMP4/);
  assert.match(css,/#recordMacFold \.record-mac-actions/);
});
test('report and destructive-cost choices are wired to real API and existing durable queue',()=>{
  assert.match(js,/\+'\/mac-compat'/);
  assert.match(js,/encoder:'mac_copy'/);
  assert.match(js,/encoder:'mac_h264'/);
  assert.match(js,/if\(!confirm\('Создать новую H\.264\/AAC-копию/);
  assert.match(js,/recordMacRecode'\)\.disabled=!singleMP4/);
  assert.match(html,/Оригинал остаётся в списке исходных файлов/);
  assert.match(html,/QuickTime нужно проверить на Mac/);
});
