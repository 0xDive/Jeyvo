import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
const path = new URL('../../internal/webui/static/', import.meta.url);
const html = fs.readFileSync(new URL('index.html',path),'utf8');
const app = fs.readFileSync(new URL('app.js',path),'utf8');
const css = fs.readFileSync(new URL('styles.css',path),'utf8');
const sw24 = fs.readFileSync(new URL('recording_pages.js',path),'utf8');
test('H.265 panel has explicit CPU/GPU, quality and thread controls',()=>{
 for(const val of ['libx265','hevc_nvenc','hevc_videotoolbox','source','1080','720','480','360'])assert.ok(html.includes(`value="${val}"`));
 assert.match(html,/recordEncodingThreads/);assert.match(html,/recordEncodingCRF/);
 assert.match(html,/recordStartEncoding/);
 assert.match(html,/Оригинал сохраняется/);
});
test('UI submits only whitelisted settings and displays independent task progress',()=>{
 assert.match(app,/recordTask\('\/transcode'/);
 assert.match(app,/name="encodeQuality"\]:checked/);
 assert.match(sw24,/transcode:'H\.265/);
 assert.match(sw24,/p\.stage\|\|p\.variant/);
 assert.match(app,/\+encodeURIComponent\(id\)\+'\/variants'/);
 assert.match(css,/\.encode-options/);
});
