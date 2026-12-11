import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';
const base=new URL('../../internal/webui/static/',import.meta.url);
const html=fs.readFileSync(new URL('index.html',base),'utf8');
const app=fs.readFileSync(new URL('app.js',base),'utf8');
const script=fs.readFileSync(new URL('monitor.js',base),'utf8');
const client=fs.readFileSync(new URL('monitor_ui.js',base),'utf8');
const ctx={window:{},URLSearchParams};
vm.runInNewContext(script,ctx);
const m=ctx.window.JeyvoMonitor;

test('Мониторинг виден в главном меню и имеет настоящие рабочие элементы',()=>{
 for(const id of ['view-monitor','monitorRows','monitorSpeedChart','monitorCPUChart','monitorRange','monitorSelectedEvents','monitorSelectedRecord','eventsExport','eventsLevel','eventsKind','eventsChannel','eventsSearch'])
   assert.match(html,new RegExp(`id="${id}"`));
 assert.match(html,/data-view="monitor"/);
 assert.match(html,/monitor_ui\.js/);
 assert.match(app,/monitor:'Мониторинг'/);
 assert.match(app,/if \(!\['overview', 'channels', 'library', 'integrity', 'import', 'processing', 'monitor', 'analytics', 'activity'/);
 assert.match(client,/\/api\/monitor\/snapshot/);
 assert.match(client,/\/api\/monitor\/history\?range=/);
 assert.match(client,/\/api\/monitor\/events/);
 assert.match(client,/openRecordDetail\(id\)/);
});

test('Фильтры безопасно URL-encode, пустые не добавляются, лимиты обрезаются',()=>{
 const data=m.eventParams({level:'error',channel:'abc&/ test',search:'запись + c'},-10,400);
 const qp=new URLSearchParams(data);
 assert.equal(qp.get('level'),'error');
 assert.equal(qp.get('channel_id'),'abc&/ test');
 assert.equal(qp.get('q'),'запись + c');
 assert.equal(qp.get('offset'),'0');
 assert.equal(qp.get('limit'),'200');
 assert.equal(new URLSearchParams(m.eventParams({},0,50)).get('level'),null);
});

test('Графики не делают вид, что CPU был измерен до первого сэмпла',()=>{
 const list=m.chartSeries([{at:'2026-10-15T10:00:00Z',cpu_percent:0,cpu_sampled:false,recording_bps:1024},
 {at:'2026-10-15T10:00:10Z',cpu_percent:12.5,cpu_sampled:true,recording_bps:2048}], 'cpu_percent');
 assert.equal(list.length,2);
 assert.equal(list[0].y,null);
 assert.equal(list[1].y,12.5);
 assert.equal(m.chartSeries([{at:'garbage',cpu_percent:100}],'cpu_percent').length,0);
 assert.equal(m.indicator('critical'),'Критично');
});

test('Мониторинг не выдумывает значения и экранирует сообщения',()=>{
 assert.match(client,/escapeHtml\(ev\.message\)/);
 assert.match(client,/setText\('monitorSelectedNote',stalled/); // textContent with stale HLS warning
 assert.match(client,/data-monitor-channel/);
 assert.match(client,/Number\(r\.missing_segments\)/);
 assert.match(client,/Number\(r\.reconnects\)/);
 assert.match(client,/redraw|drawCharts/);
});
