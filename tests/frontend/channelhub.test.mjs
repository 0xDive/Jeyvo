import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const root = new URL('../../internal/webui/static/',import.meta.url);
const read = name => readFileSync(new URL(name,root),'utf8');
const html=read('index.html'), js=read('channel_hub_ui.js'),app=read('app.js'),css=read('styles.css');
test('folder workspace, filters, saved views and batch actions are available',()=>{
  for (const id of ['channelGroupTree','channelGroupDialog','channelGroupForm','channelGroupName','channelGroupParent','channelGroupDelete','channelGroup','channelSaveViewForm','channelSavedViews','channelViewName','channelDeleteView','channelStateFilter','channelPlatformFilter','channelEnabledFilter','channelSort','channelBulkBar','channelBulkTarget','channelSelectAll','channelClearSelection','channelPageInfo','channelNext','channelPrev'])
    assert.ok(html.includes(`id="${id}"`),id);
  assert.match(html,/<script defer src="\/channel_hub_ui\.js">/);
  assert.match(app,/window\.JeyvoChannelHub\.render\(appState\)/);
  assert.match(app,/group_id: \$\('channelGroup'\)\.value/);
  assert.match(css,/\.channel-workspace\{/);
});
test('mass actions and group mutations only call local validated APIs',()=>{
  for(const url of ['/api/channel-groups','/api/channel-views','/api/channels/bulk']) assert.ok(js.includes(url),url);
  for(const action of ['enable','disable','check','move']) assert.ok(html.includes(`data-bulk="${action}"`),action);
  assert.match(js,/const pageSize = 15/);
  assert.match(js,/const selected = new Set\(\)/);
  assert.match(js,/const descendants = id/);
  assert.match(js,/selected\.clear\(\)/);
});
test('untrusted server names and URLs are escaped in HTML templates',()=>{
  for (const field of ['g.name','ch.name','ch.url','ch.id','v.name','v.id'])
    assert.ok(js.includes(`escapeHtml(${field})`),field);
  assert.match(js,/escapeHtml\(statusHint\(rt\)\)/);
  assert.match(js,/rel="noopener noreferrer"/);
  assert.match(js,/\/\^https\?:\\\/\\\/\/i\.test\(ch\.url\)/);
});
