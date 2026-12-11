import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const base=new URL('../../internal/webui/static/',import.meta.url);
const read=file=>readFileSync(new URL(file,base),'utf8');
const page=read('index.html');
const js=read('recording_pages.js');
const css=read('recording_pages.css');

test('журнал имеет живой список операций и отдельные блоки подробностей FFmpeg',()=>{
  assert.match(page,/id="sw24LiveFFmpeg"/);
  assert.match(page,/id="sw24EventJob"/);
  assert.match(js,/История операции|sw24EventJob/);
  assert.match(js,/api\/jobs\/page\?view=active&group=operation/);
  for(const key of ['video_encoder','hw_decode','backend','fps','frames','speed','bitrate','dropped_frames','duplicate_frames','output_bytes','exit_code','elapsed_ms','pid','container']) {
    assert.match(js,new RegExp(key));
  }
  assert.match(js,/eventDetailsHTML\(ev\)/);
  assert.match(js,/GPU ·/);
  assert.match(js,/Без перекодирования/);
  assert.match(js,/процент загрузки GPU или модель видеокарты/);
  assert.match(css,/sw24-media-group/);
});

test('подробности экранируются, обновление не закрывает инспектор и журнал не выдумывает GPU',()=>{
  assert.match(js,/\$\{html\(detailValue\(key,details\[key\]\)\)\}/);
  assert.match(js,/\$\{html\(ev\.message\)\}/);
  assert.match(js,/const active=journal\.activeEvent/);
  assert.doesNotMatch(js,/journal\.activeEvent=null;el\('sw24EventInspector'\)\.hidden=true;/);
  assert.match(js,/info\.mode==='copy'/);
  assert.match(js,/mode==='decode'/);
  assert.match(js,/Прогресс/);
});
