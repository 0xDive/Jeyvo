import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';
const read = name => readFileSync(new URL('../../internal/webui/static/'+name, import.meta.url), 'utf8');
const html=read('index.html'), app=read('app.js');
test('EventSub shows actual Twitch keepalives separately from OAuth status and stream events',()=>{
  assert.match(html, /id="eventSubLastHeartbeat"/);
  assert.match(html, /30 дней/);
  const start=app.indexOf('function eventSubViewModel('), end=app.indexOf('function renderEventSubStatus()',start);
  const ctx={Date}; vm.runInNewContext(app.slice(start,end)+'\nglobalThis.view=eventSubViewModel;',ctx);
  const view=ctx.view({connected:true,connection_state:'active',subscribed:4,expected_subscriptions:4,last_heartbeat:'2026-10-22T19:00:00Z'});
  assert.notEqual(view.lastHeartbeat,'Ещё не было');
  assert.equal(view.subscriptions,'4 из 4 активны');
  assert.equal(ctx.view({connected:true,connection_state:'connecting'}).lastHeartbeat,'Ещё не было');
});
