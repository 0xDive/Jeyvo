import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const base=new URL('../../internal/webui/static/',import.meta.url);
const monitor=fs.readFileSync(new URL('monitor.js',base),'utf8');
const client=fs.readFileSync(new URL('monitor_ui.js',base),'utf8');
const app=fs.readFileSync(new URL('app.js',base),'utf8');

test('Мониторинг использует границы выбранного периода, даже когда имеются только новые измерения',()=>{
 const ctx={window:{},URLSearchParams};vm.runInNewContext(monitor,ctx);
 const end=Date.parse('2026-10-16T18:55:00Z');
 const short=ctx.window.JeyvoMonitor.chartWindow('15m',end);
 const long=ctx.window.JeyvoMonitor.chartWindow('6h',end);
 assert.equal(short.end-short.start,900000);
 assert.equal(long.end-long.start,21600000);
 assert.equal(long.end,short.end);
 assert.notEqual(long.start,short.start);
 assert.match(client,/historyWindow\?\.start/);
 assert.match(client,/historyWindow\?\.end/);
 assert.match(client,/first-historyWindow\.start/);
});

test('Изменение периода не блокируется медленной выдачей общего мониторинга',async()=>{
 const elements=new Map();
 const elem=id=>{
  if(!elements.has(id)){
   const e={value:'',textContent:'',innerHTML:'',hidden:false,disabled:false,style:{},handlers:{},
     addEventListener(event,callback){this.handlers[event]=callback},scrollIntoView(){},
     getBoundingClientRect(){return {width:600}},
     getContext(){const noop=()=>{};return {setTransform:noop,beginPath:noop,moveTo:noop,lineTo:noop,stroke:noop,fillText:noop,fillRect:noop}},
     parentElement:{},selectedOptions:[{textContent:'1 час'}]};
   elements.set(id,e);
  }
  return elements.get(id);
 };
 elem('monitorRange').value='1h';
 let oldResolve, snapshotResolve;
 const requests=[];
 const scope={window:{addEventListener(){},devicePixelRatio:1},URLSearchParams,Date,
  document:{hidden:false,documentElement:{}},currentView:'overview',$:elem,
  getComputedStyle(){return {getPropertyValue(){return '#aaa'}}},
  api(url){requests.push(url);
   if(url.endsWith('snapshot'))return new Promise(resolve=>{snapshotResolve=resolve});
   if(url.includes('range=1h'))return new Promise(resolve=>{oldResolve=resolve});
   if(url.includes('range=6h'))return Promise.resolve({points:[{at:'2026-10-16T18:49:00Z',recording_bps:100,cpu_percent:5,cpu_sampled:true}],window_start:'2026-10-16T12:50:00Z',window_end:'2026-10-16T18:50:00Z',interval_seconds:10,retention_hours:24});
   throw Error(url);
  },bytes:n=>String(n)+' B',duration:n=>String(n),escapeHtml:x=>String(x),stateNames:{},
  loadSystemStats(){},switchView(){},openRecordDetail(){}};
 vm.runInNewContext(monitor,scope);
 vm.runInNewContext(client,scope);
 scope.currentView='monitor';
 const promise=scope.window.JeyvoMonitorUI.refresh(true);
 await Promise.resolve();
 elem('monitorRange').value='6h';elem('monitorRange').selectedOptions=[{textContent:'6 часов'}];
 elem('monitorRange').handlers.change();
 await new Promise(resolve=>setImmediate(resolve));
 assert.ok(requests.some(r=>r.includes('range=6h')),'range selection lost behind busy snapshot');
 assert.match(elem('monitorSampleNote').textContent,/6 часов/);
 oldResolve({points:[{at:'2026-10-16T18:50:00Z',recording_bps:100}],window_start:'2026-10-16T17:50:00Z',window_end:'2026-10-16T18:50:00Z'});
 snapshotResolve({at:'2026-10-16T18:50:00Z',channels:[],summary:{recording:0,warning:0,critical:0}});
 await promise;await new Promise(resolve=>setImmediate(resolve));
 assert.match(elem('monitorSampleNote').textContent,/6 часов/,'stale history result overwrote new selection');
});

test('Новая очередь отображает серверные страницы и не дублирует вкладки',()=>{
 const sw24=fs.readFileSync(new URL('recording_pages.js',base),'utf8');
 const html=fs.readFileSync(new URL('index.html',base),'utf8');
 assert.ok(sw24.includes("api('/api/jobs/page?'+params)"));
 assert.match(sw24,/view:jobsUI.view,group:jobsUI.group,q:jobsUI.q,offset:jobsUI.offset,limit:20/);
 assert.ok(sw24.includes("j.state==='failed'"));
 assert.ok(sw24.includes("j.state==='pending'||j.state==='paused'||j.state==='running'"));
 assert.match(sw24,/data-op="pause"/);
 assert.match(sw24,/data-op="resume"/);
 assert.match(sw24,/data-job=/);
 assert.match(sw24,/data-op=/);
 assert.match(html,/id="sw24JobsSearch"/);
 assert.doesNotMatch(html,/processing-intro/);
 assert.match(app,/button.dataset.jobState!=='pending'/);
});
