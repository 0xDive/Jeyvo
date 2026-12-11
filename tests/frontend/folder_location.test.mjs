import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const root = new URL('../../internal/webui/static/', import.meta.url);
const read = name => readFileSync(new URL(name,root), 'utf8');
const html=read('index.html'), js=read('app.js'), css=read('recordings_layout.css');

test('recording location is an actual dialog with a copyable path',()=>{
  for(const id of ['recordFolderDialog','recordFolderPath','recordFolderCopy','recordFolderOpenHost','recordFolderStatus','recordFolderClose'])
    assert.match(html,new RegExp('id="'+id+'"'));
  assert.match(js,/const info=await api\('\/api\/recordings\//);
  assert.match(js,/info\.can_open_on_host/);
  assert.match(js,/\['localhost','127\.0\.0\.1','::1'\]/);
});
test('the UI never tells the user that a file manager window definitely opened',()=>{
  assert.doesNotMatch(js,/toast\('Папка открыта/);
  assert.doesNotMatch(js,/toast\('Команда открытия отправлена/);
  assert.match(js,/Открытие окна не подтверждено/);
  assert.match(js,/Скопируйте выделенный путь вручную/);
});
test('responsive folder dialog keeps path in bounds',()=>{
  assert.match(css,/\.record-folder-location\{display:grid;grid-template-columns:minmax\(0,1fr\) auto/);
  assert.match(css,/@media\(max-width:520px\)[\s\S]*?\.record-folder-location\{grid-template-columns:minmax\(0,1fr\)/);
});
