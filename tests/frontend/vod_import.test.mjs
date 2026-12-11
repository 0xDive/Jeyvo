import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const base = new URL('../../internal/webui/static/', import.meta.url);
const read = name => readFileSync(new URL(name,base),'utf8');
const html = read('index.html'), js = read('vod_import_ui.js'), css = read('vod_import_ui.css'), app = read('app.js');

test('native video-only VOD import is its own page with a native Jeyvo API',()=>{
  for(const id of ['view-import','vodImportForm','vodImportURL','vodImportQuality','vodImportList','vodImportRefresh','vodImportSubmit']) {
    assert.ok(html.includes(`id="${id}"`), id);
  }
  assert.match(html,/src="\/vod_import_ui\.js"/);
  assert.doesNotMatch(html, /id="vodImportChat"/);
  assert.doesNotMatch(html, /id="vodImportRecord"/);
  assert.match(js,/video:true,chat:false/);
  assert.match(html,/href="\/vod_import_ui\.css"/);
  assert.match(html,/data-view="import"/);
  assert.match(js,/api\('\/api\/vod-imports','POST',payload\)/);
  assert.match(app,/if \(name === 'import'\) window\.JeyvoVODImports\?\.refresh\(\)/);
});

test('4.39 import job actions stay in the own app and never use external downloaders',()=>{
  assert.match(js,/data-import-action="cancel"/);
  assert.match(js,/data-import-action="retry"/);
  assert.match(js,/window\.location\.hash='watch\/'\+encodeURIComponent\(id\)/);
  assert.doesNotMatch(js,/yt-dlp|TwitchDownloaderCLI|window\.open\(/i);
  assert.doesNotMatch(html,/<script[^>]+https?:\/\//i);
  assert.match(css,/\.jv-vod-item-bar/);
});


test('VOD source removal requires explicit user confirmation after full verification',()=>{
  assert.match(js,/data-import-action="verify-source"/);
  assert.match(js,/data-import-action="cleanup-source"/);
  assert.match(js,/window\.confirm\(/);
  assert.match(js,/confirm:true/);
});
