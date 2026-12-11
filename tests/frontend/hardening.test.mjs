import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
const folder=new URL('../../internal/webui/static/',import.meta.url);
const read = name => fs.readFileSync(new URL(name,folder),'utf8');
const html=read('index.html'),css=read('styles.css'),ui=read('app.js'),monitor=read('monitor_ui.js'),analytics=read('analytics_ui.js');
test('remote activity is available only from the local settings panel and never renders HTML from event fields',()=>{
 for(const id of ['remoteActivityPanel','remoteActivityRefresh','remoteActivitySummary','remoteActivityEvents'])assert.ok(html.includes(`id="${id}"`),id);
 assert.match(ui,/api\('\/api\/access\/activity'\)/);
 assert.match(ui,/!local\) \{ box\.hidden = true/);
 assert.match(ui,/line\.textContent =/);
 assert.doesNotMatch(ui,/remoteActivityEvents'\)\.innerHTML/);
 assert.match(html,/не список активных сессий/);
});
test('monitor displays fresh HLS age and never mislabels reconnects as segment retries',()=>{
 assert.match(html,/<th>Переподключения<\/th>/);
 assert.match(monitor,/stalled \? 'Нет новых сегментов/);
 assert.match(monitor,/r\.last_segment_at \? timeStamp/);
 assert.match(monitor,/r\.reconnects/);
 assert.match(monitor,/tabindex=\"0\"/);
 assert.match(monitor,/e\.target\.matches\('tr\[data-monitor-channel\]'\)/);
});
test('analytics has no historical bar renderer or misleading peak labels',()=>{
 assert.doesNotMatch(html,/id="analyticsBars"|id="analyticsDayPeak"/);
 assert.doesNotMatch(css,/\.analytics-bar-fill/);
 assert.doesNotMatch(analytics,/renderBars|renderOutcomes|Пик:/);
 assert.match(analytics,/data-analytics-record/);
});
