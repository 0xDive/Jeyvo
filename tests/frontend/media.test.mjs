import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const read = name => readFileSync(new URL('../../internal/webui/static/'+name, import.meta.url), 'utf8');
const app=read('app.js'), css=read('styles.css');
test('media detail distinguishes captured and probed duration and warns about timeline drift',()=>{
  assert.match(app,/Длительность MP4/);
  assert.match(app,/timelineWrong/);
  assert.match(app,/не доказывает повреждение/);
  assert.match(app,/возможны пропуски, реклама или неполный эфир/);
  assert.match(css,/\.record-detail-stats \.problem dd/);
});
test('verification UI never describes metadata-only ffprobe as full decoding',()=>{
  assert.match(app,/Только контейнер/);
  assert.match(app,/Декодирование пройдено/);
  assert.match(app,/полное декодирование/i);
});
