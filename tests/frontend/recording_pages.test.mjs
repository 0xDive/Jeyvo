import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';

const staticRoot = new URL('../../internal/webui/static/', import.meta.url);
const read = name => readFileSync(new URL(name, staticRoot), 'utf8');
const page = read('index.html');
const ui = read('recording_pages.js');
const app = read('app.js');

test('production processing page uses the paginated backend, not a demo queue', () => {
  assert.match(ui, /api\('\/api\/jobs\/page\?/);
  assert.match(ui, /offset:jobsUI\.offset,limit:20/);
  assert.match(page, /id="processingJobs"/);
  assert.match(page, /id="sw24JobsClear"/);
  assert.doesNotMatch(page, /Здесь отображены примеры задач|8 завершённых задач · по записям/);
  assert.match(ui, /data-op="retry"/);
  assert.match(ui, /data-op="cancel"/);
});

test('journal scope suggestions never produce an unlimited multi-kind popup', () => {
  // Evaluate the pure merge expression extracted from the real UI code; the
  // previous implementation capped records and jobs separately (16 items).
  const match = ui.match(/options=(\[\.\.\.recordMatches\.slice\(0,4\).*?\.slice\(0,8\));/);
  assert.ok(match, 'scope suggestions must have an explicit total cap');
  const merge = new Function('recordMatches', 'jobMatches', `return ${match[1]};`);
  const records = Array.from({length: 16}, (_, i) => ({type: 'record', id: i}));
  const jobs = Array.from({length: 16}, (_, i) => ({type: 'job', id: i}));
  const mixed = merge(records, jobs);
  assert.equal(mixed.length, 8);
  assert.equal(mixed.filter(x => x.type === 'record').length, 4);
  assert.equal(mixed.filter(x => x.type === 'job').length, 4);
  assert.equal(merge(records, []).length, 8);
  assert.equal(merge([], jobs).length, 8);
  assert.equal(merge([], []).length, 0);
});

test('the record detail retains the working media actions and uses one recovery panel', () => {
  assert.match(ui, /const recovery=el\('recordRecoveryFold'\)/);
  assert.match(ui, /setRecordTab\(!recovery\.hidden \? 'recordRecoveryFold' : 'recordFilesFold'\)/);
  assert.match(ui, /\['recordEncodingFold','Обработка'\]/);
  assert.match(ui, /\['recordChatFold','Чат'\]/);
  assert.match(app, /window\.JeyvoRecordingPages\.updateRecord/);
});
