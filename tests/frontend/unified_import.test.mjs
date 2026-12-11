import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
const url=new URL('../../internal/webui/static/',import.meta.url);
const read=name=>fs.readFileSync(new URL(name,url),'utf8');
const html=read('index.html'),imports=read('vod_import_ui.js'),catalog=read('one_shot_ui.js'),css=read('vod_import_ui.css');
test('VOD lookup and direct import share a single input and quality selector',()=>{
  assert.match(html, /id="vodImportURL" type="text"/);
  assert.match(html, /id="vodImportQuality"/);
  assert.equal((html.match(/id="vodImportURL"/g)||[]).length,1);
  assert.doesNotMatch(html, /vodCatalogLogin|vodCatalogForm|class="jv-vod-info"|Как это работает/);
  assert.match(html,/id="vodCatalogSection"[^>]*hidden/);
  assert.match(imports,/window\.JeyvoCatalogUI\?\.find\(\)/);
  assert.match(catalog,/const login=el\('vodImportURL'\)/);
  assert.match(imports,/nick\.test\(value\)/);
  assert.match(imports,/video:true,chat:false/);
  assert.match(css,/\.jv-vod-unified-controls/);
});
test('catalog list reflows at 3/2/1 columns, does not force horizontal overflow',()=>{
 assert.match(css,/grid-template-columns:repeat\(3,minmax\(0,1fr\)\)/);
 assert.match(css,/grid-template-columns:repeat\(2,minmax\(0,1fr\)\)/);
 assert.match(css,/grid-template-columns:minmax\(0,1fr\)/);
 assert.match(css,/overflow-wrap:anywhere/);
});
