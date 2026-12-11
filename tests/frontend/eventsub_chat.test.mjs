import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';
const read = name => readFileSync(new URL('../../internal/webui/static/'+name, import.meta.url), 'utf8');
const html=read('index.html'), app=read('app.js');
test('Twitch EventSub and IRC chat have separate readable health indicators', () => {
  assert.match(html, /id="eventSubChatArchive"/);
  assert.match(html, /id="eventSubChatDescription"/);
  assert.match(app, /appState\?\.chat_archives/);
  const start=app.indexOf('function chatArchiveViewModel('), end=app.indexOf('function renderEventSubStatus()',start);
  assert.ok(start>0 && end>start);
  const ctx={Date};vm.runInNewContext(app.slice(start,end)+'\nglobalThis.chatView=chatArchiveViewModel;',ctx);
  assert.match(ctx.chatView({c1:{state:'connected'}},[{id:'c1',name:'Stintik'}]).label,/1 записывается/);
  const failed=ctx.chatView({c1:{state:'retrying',last_error:'socket timed out'}},[{id:'c1',name:'Stintik'}]);
  assert.match(failed.label,/переподключается/);
  assert.match(failed.explanation,/Stintik/);
  assert.match(ctx.chatView({c1:{state:'stopped'}}).label,/Нет активной записи/);
});
