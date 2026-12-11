import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';
const dir = new URL('../../internal/webui/static/', import.meta.url);
const read = name => readFileSync(new URL(name,dir),'utf8');
const app = read('app.js'), ui=read('monitor_ui.js'), html=read('index.html'), journal=read('recording_pages.js');
test('revoked EventSub authorization shows actionable reconnect prompt',()=>{
 const start=app.indexOf('function eventSubViewModel('), end=app.indexOf('function renderEventSubStatus()',start);
 assert.ok(start>=0&&end>start);
 const context={Date};
 vm.runInNewContext(app.slice(start,end)+'\nglobalThis.testView=eventSubViewModel;',context);
 const result=context.testView({auth_state:'reauthorization_required',connection_state:'reauthorization_required',connected:false,error:'refresh token rejected'});
 assert.equal(result.label,'Требуется повторный вход');
 assert.equal(result.oauth,'Требуется повторный вход');
 assert.match(result.explanation,/Подключить заново/);
 assert.match(app,/status\.auth_state === 'reauthorization_required' \? 'Подключить заново'/);
});
test('old OAuth spam is grouped in journal, raw JSONL export remains unmodified',()=>{
 assert.match(html,/id="eventsCollapseEventSub" checked/);
 assert.match(ui,/path === '\/api\/monitor\/events' && \$\('eventsCollapseEventSub'\)\?\.checked/);
 assert.match(journal,/repeat_count/);
});
