import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const folder=new URL('../../internal/webui/static/',import.meta.url);
const read=name=>readFileSync(new URL(name,folder),'utf8');
const html=read('index.html'),app=read('app.js'),js=read('analytics_ui.js'),css=read('recording_pages.css');
test('analytics is a compact report without unused chart or duplicate event tables',()=>{
  for(const id of ['view-analytics','analyticsDays','analyticsExport','analyticsAttention','analyticsOpenLibrary','analyticsChannelRows','analyticsChannelSearch','analyticsChannelSort','analyticsChannelPager','analyticsIssues','analyticsMethodology','analyticsCalendarRows','analyticsScheduleFold','analyticsCalendarDays','analyticsOpenJournal']){
    assert.ok(html.includes(`id="${id}"`),id);
  }
  for(const id of ['analyticsEventsRows','analyticsEventsPrev','analyticsObservedTwitch','analyticsTwitchUnrecorded']){
    assert.ok(!html.includes(`id="${id}"`),'duplicate/uncertain metric: '+id);
  }
  assert.match(html,/data-view="analytics"/);
  assert.match(app,/JeyvoAnalyticsUI\?\.refresh\(true\)/);
  assert.match(css,/\.sw26-analytics-kpis/);
  assert.doesNotMatch(html, /id="analyticsBars"|id="analyticsOutcome"/);
  assert.doesNotMatch(js, /renderBars|renderOutcomes|analytics-bar-fill/);
  assert.match(html,/id="analyticsScheduleFold"/);
});
test('analytics calls recording and calendar APIs only when visible, escapes server values and pages channels',()=>{
  for(const url of ['/api/analytics/summary','/api/analytics/calendar','/api/analytics/export'])assert.ok(js.includes(url),url);
  for(const expression of ['escapeHtml(ch.name)','escapeHtml(slot.name)','escapeHtml(rec.id)'])assert.ok(js.includes(expression),expression);
  assert.match(js,/currentView!=='analytics'/);
  assert.match(js,/document.hidden/);
  assert.match(js,/pageSize=10/);
  assert.match(js,/if\(el\('analyticsScheduleFold'\)\.open\)/);
  assert.match(js,/events\.events_available/);
  assert.match(js,/data-analytics-record/);
  assert.match(js,/data-analytics-channel/);
  assert.match(js,/нет зарегистрированных пропусков/);
});
test('automation events are inspected in journal, not duplicated in analytics',()=>{
  assert.match(html,/id="eventsKind"[\s\S]*?<option value="automation">/);
  assert.match(js,/switchView\('activity'\)/);
  assert.doesNotMatch(html,/id="analyticsEventsRows"/);
});
