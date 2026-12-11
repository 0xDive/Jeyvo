import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const source = file => readFileSync(new URL('../../internal/webui/static/'+file,import.meta.url),'utf8');

test('VOD importer shows actual Go mux stage, throughput and remaining time',()=>{
  const ui=source('vod_import_ui.js');
  const journal=source('recording_pages.js');
  assert.match(ui,/const remaining = seconds =>/);
  assert.match(ui,/progress\.speed \? 'Скорость '/);
  assert.match(ui,/measurable\?`value=/);
  assert.match(journal,/import_vod:'Импорт VOD'/);
  assert.match(journal,/Текущий этап и прогресс задачи/);
  assert.doesNotMatch(journal,/holder\.innerHTML=`<div class="sw24-live-head"><strong>Выполняется сейчас<\/strong><span>Данные процесса FFmpeg/);
});
