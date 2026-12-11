import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const root=new URL('../../internal/webui/static/',import.meta.url);
const html=readFileSync(new URL('index.html',root),'utf8');
const js=readFileSync(new URL('app.js',root),'utf8');
const css=readFileSync(new URL('styles.css',root),'utf8');
test('automation settings and per-channel schedules accessible',()=>{
 for (const id of ['maxConcurrentCaptures','captureLimitStatus','channelScheduleMode','channelTimeZone','channelScheduleWindows','channelAddWindow','channelPriority','channelPauseAfterErrors','channelPauseMinutes'])
  assert.ok(html.includes(`id="${id}"`),id);
 assert.match(html,/data-settings-target="settings-automation"/);
 assert.match(css,/\.schedule-days input:focus-visible\+span/);
});
test('per-channel schedule and error rules are sent and loaded through API',()=>{
 for (const key of ['pause_after_errors','pause_minutes','timezone','priority','mode'])
  assert.match(js,new RegExp(`${key}:`));
 assert.match(js,/ch\?\.automation/);
 assert.match(js,/readScheduleWindows\(\)/);
 assert.match(js,/max_concurrent_captures: Number/);
 assert.match(js,/capture_limits/);
});
test('UI escapes channel names and separates scheduled/queued/cooldown state',()=>{
 for (const state of ['scheduled','queued','cooldown']) assert.match(js,new RegExp(`${state}:`));
 assert.match(js,/escapeHtml\(ch.name\)/);
 assert.match(js,/\.textContent = `\$\{slots.active/);
});
