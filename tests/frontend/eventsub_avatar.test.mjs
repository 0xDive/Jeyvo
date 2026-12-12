import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';
const file = name => readFileSync(new URL('../../internal/webui/static/'+name,import.meta.url),'utf8');
const app=file('app.js'),hub=file('channel_hub_ui.js'),html=file('index.html');

test('EventSub UI differentiates OAuth and actual websocket subscriptions', () => {
  for(const id of ['eventSubAuthStatus','eventSubSubscriptions','eventSubLastConnected']) assert.match(html,new RegExp('id="'+id+'"'));
  const start=app.indexOf('function eventSubViewModel('),end=app.indexOf('function renderEventSubStatus()',start);
  assert.ok(start>=0 && end>start);
  const context={Date};vm.runInNewContext(app.slice(start,end)+'\nglobalThis.view = eventSubViewModel;',context);
  const v=context.view;
  let state=v({connected:true,auth_state:'validated',active:false,connection_state:'connecting'});
  assert.equal(state.label,'Подключается…');
  assert.equal(state.oauth,'Подтверждён Twitch');
  assert.equal(state.subscriptions,'Нет активных подписок');
  state=v({connected:true,connection_state:'active',subscribed:4,expected_subscriptions:4,last_connected:'2026-10-19T10:20:00Z'});
  assert.equal(state.label,'EventSub подключён');
  assert.equal(state.subscriptions,'4 из 4 активны');
  assert.notEqual(state.lastConnected,'Ещё не было');
  state=v({connected:true,connection_state:'partial',subscribed:1,expected_subscriptions:4});
  assert.equal(state.label,'Подключён частично');
  state=v({connected:true,connection_state:'error',error:'HTTP 401'});
  assert.equal(state.label,'Нет соединения');
  assert.match(state.explanation,/HTTP 401/);
  const retry=v({connected:true,connection_state:'error',auth_state:'restored',error:'обновление EventSub OAuth: HTTP 400 (повторим позже)'});
  assert.equal(retry.oauth,'Не удалось обновить токен');
  assert.match(retry.explanation,/Гостевой вход/);
  const warning=v({connected:true,connection_state:'active',subscribed:2,expected_subscriptions:2,error:'обновление EventSub OAuth: HTTP 400',retry_at:new Date(Date.now()+300000).toISOString()});
  assert.equal(warning.state,'degraded');
  assert.match(warning.explanation,/Следующая попытка/);
  assert.equal(warning.subscriptions,'2 из 2 активны');
  assert.equal(v({connected:true,auth_state:'validated',connection_state:'error',error:'Twitch отклонил refresh token; требуется повторная авторизация'}).oauth,'Требуется повторный вход');
  assert.equal(v({connected:false,connection_state:'disconnected'}).label,'EventSub отключён');
  assert.equal(v({connected:false,last_connected:'0001-01-01T00:00:00Z'}).lastConnected,'Ещё не было');
});

test('channel hub ignores byte-only refreshes to avoid resetting avatar network requests',()=>{
  assert.match(hub,/channels:state\.channels\.map\(ch=>\(\{\.\.\.ch, runtime:\{state:/);
  assert.match(hub,/updateLiveValues\(state\); return;/);
  assert.match(hub,/\[data-runtime-id\]/);
});
