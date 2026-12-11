import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const base=new URL('../../internal/webui/static/',import.meta.url);
const read=(name)=>readFileSync(new URL(name,base),'utf8');
const html=read('index.html'), layout=read('styles.css'), filters=read('navigation_ui.css');
const helpers=read('navigation_ui.js'), app=read('app.js'), hub=read('channel_hub_ui.js');
const vod=read('vod_import_ui.js'), monitor=read('monitor_ui.js'), settings=read('settings_ui.css');

test('all fourteen routed views are retained; the overview has one repair destination',()=>{
  const views=['overview','channels','library','search','import','processing','monitor','analytics','activity','integrity','storage','system','settings','watch'];
  for(const view of views) assert.equal((html.match(new RegExp(`id="view-${view}"`,'g'))||[]).length,1,view);
  const overview=html.split('id="view-overview"')[1].split('id="view-channels"')[0];
  assert.equal((overview.match(/data-goto="integrity"/g)||[]).length,1);
});
test('advanced archive filters are a sibling panel and never change toggle row position',()=>{
  const fragment=html.split('id="libraryToplineActions"')[1].split('id="libraryMetaStatus"')[0];
  assert.ok(fragment.includes('id="libraryAdvancedFilters"'));
  assert.ok(fragment.indexOf('id="libraryAdvancedFilters"') < fragment.indexOf('id="libraryAdvancedFields"'));
  assert.match(fragment,/<\/details>[\s\S]*?<\/header>\s*<div id="libraryRecordsPanel">\s*<div id="libraryAdvancedFields"/);
  assert.match(html,/aria-controls="libraryAdvancedFields"/);
  assert.match(filters,/#view-library \.ux-library-extra\[open\]\{flex:0 0 auto\}/);
  assert.doesNotMatch(filters,/#view-library \.ux-library-extra\[open\]\{flex:0 0 100%\}/);
  assert.match(filters,/#view-library \.ux-library-extra-fields\[hidden\]\{display:none!important\}/);
  assert.match(helpers,/advancedFields\.hidden = !advanced\.open/);
  assert.match(helpers,/setAttribute\('aria-expanded', String\(advanced\.open\)\)/);
});
test('settings notification history is bounded, expandable and links to event journal',()=>{
  assert.match(html,/id="alertShowMore"/);
  assert.match(html,/data-goto="activity">Журнал событий/);
  assert.match(app,/const alertBatchSize = 8/);
  assert.match(app,/recentAlertItems\.slice\(0, recentAlertVisible\)/);
  assert.match(app,/recentAlertVisible = Math\.min\(recentAlertVisible \+ alertBatchSize/);
  assert.match(settings,/#settings-telegram \.ux-alert-foot/);
});
test('channels have unified svg actions, 15-row pagination and responsive organizer',()=>{
  assert.match(hub,/const pageSize = 15/);
  assert.match(hub,/const actionIcon = \(name\) =>/);
  for(const icon of ['check','edit','pause','play','delete'])assert.ok(hub.includes(icon+':'),icon);
  assert.match(hub,/class="hub-action-glyph"/);
  assert.match(layout,/\.channel-page \.hub-layout-button\{display:inline-flex;align-items:center;justify-content:center/);
  assert.match(layout,/@media\(max-width:600px\)\{[\s\S]*?\.channel-page \.hub-organizer \.channel-folder-panel\{\s*position:absolute/);
});
test('VOD tasks and monitor channel tables are bounded and pageable',()=>{
  for(const id of ['vodImportPager','vodImportPrev','vodImportNext','monitorChannelPager','monitorChannelPrev','monitorChannelNext'])
    assert.equal((html.match(new RegExp(`id="${id}"`,'g'))||[]).length,1,id);
  assert.match(vod,/const historyPageSize = 12/);
  assert.match(vod,/knownJobs\.slice\(historyPage\*historyPageSize/);
  assert.match(vod,/el\('vodImportNext'\)\.addEventListener/);
  assert.match(monitor,/const monitorChannelPageSize = 15/);
  assert.match(monitor,/channels\.slice\(monitorChannelPage\*monitorChannelPageSize/);
  assert.match(monitor,/\$\('monitorChannelNext'\)\.addEventListener/);
});
