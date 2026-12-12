import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';
const read = path=>fs.readFileSync(new URL('../../internal/webui/static/'+path,import.meta.url),'utf8');
const html=read('index.html');
const processing=read('recording_pages.js');
const monitor=read('monitor_ui.js');
const app=read('app.js');
const cleanup=read('one_shot_ui.js');

test('system navigation removed and monitoring shows queue progress and GPU diagnosis',()=>{
 assert.doesNotMatch(html,/data-view="system"/);
 assert.match(app,/if \(name === 'system'\) name = 'monitor'/);
 for(const id of ['monitorJobs','monitorJobSummary','monitorJobsOpen','sysCheckGPU','sysGPUList'])
   assert.match(html,new RegExp(`id="${id}"`));
 assert.match(monitor,/api\/jobs\/page\?view=active&group=operation/);
 assert.match(monitor,/refreshMonitorJobs\(force\)/);
});

test('source format is truthful and cleanup is always discoverable, double-confirmed',()=>{
 assert.match(html,/Сохранять исходные части \(TS или fMP4\)/);
 assert.match(html,/id="sourceCleanupPanel"/);
 assert.doesNotMatch(html,/id="sourceCleanupPanel" open/);
 assert.match(html,/Сроки хранения и очистка/);
 assert.match(html,/sourceCleanupIgnoreRetention/);
 assert.match(cleanup,/ignore_retention:ignoreRetention/);
 assert.match(cleanup,/sourceCleanupConsent/);
 assert.match(cleanup,/sourceCleanupGo/);
 assert.match(app,/Исходный контейнер/);
});

test('processing progress displays actual ffmpeg data, not a moving fake progress indicator',()=>{
 const snippet=processing.slice(processing.indexOf('  function playbackClock'), processing.indexOf('  function rowLabel'));
 const scope={detailBytes:n=>n+' B',mediaMode:()=> 'copy'};
 vm.runInNewContext(snippet+'\nglobalThis.status=liveStatus;',scope);
 const now=new Date().toISOString();
 const result=scope.status({state:'running',progress:{seconds:154,duration_seconds:400,percent:38.5,speed:'3.0x',bytes:1234,pid:81,updated_at:now,stage:'Копирование потоков'}});
 assert.equal(result.percent,38.5);
 assert.match(result.metrics,/00:02:34 \/ 00:06:40/);
 assert.match(result.metrics,/3.0x/);
 assert.match(result.metrics,/1234 B/);
 const unknown=scope.status({state:'running'});
 assert.equal(unknown.percent,null);
 assert.match(unknown.text,/Подготовка/);
 const queued=scope.status({state:'pending'});
 assert.equal(queued.percent,null);
 assert.match(queued.text,/Ожидает/);
});
