import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const root=new URL('../../internal/webui/static/',import.meta.url);
const read=name=>readFileSync(new URL(name,root),'utf8');
const html=read('index.html'),app=read('app.js'),css=read('recordings_layout.css');

test('sidebar no longer injects the dead settings gear',()=>{
  assert.doesNotMatch(read('styles.css'),/\.nav-settings:after\s*\{\s*content:'⚙'/);
  assert.match(html,/data-view="settings"[\s\S]*?data-icon="sliders-horizontal"/);
});

test('record detail is centered and bounded, not an entire screen',()=>{
  assert.match(css,/#recordDetailDialog\{[\s\S]*?margin:auto/);
  assert.match(css,/#recordDetailDialog\{[\s\S]*?width:min\(1120px,calc\(100vw - 48px\)\)/);
  assert.match(css,/#recordDetailDialog\{[\s\S]*?max-height:calc\(100dvh - 48px\)/);
  assert.doesNotMatch(css,/#recordDetailDialog\{\s*position:fixed;inset:0;width:100vw;height:100dvh/);
  assert.match(css,/#recordDetailDialog \.record-detail-stats\{grid-template-columns:repeat\(3,minmax\(0,1fr\)\)/);
});

test('archive uses balanced grid pages with a meaningful missing-poster state',()=>{
  assert.match(app,/function archiveDesiredPageSize\(\)/);
  assert.match(app,/columns \* 3/);
  assert.match(app,/function syncArchivePageSize\(\)/);
  assert.match(app,/const filters = \{limit:archivePageSize,offset:archiveOffset/);
  assert.match(app,/library-card-poster-fallback/);
  assert.match(app,/\.closest\('\.library-card-poster'\)\?\.classList\.add\('is-missing'\)/);
  assert.match(css,/library-card-poster\.is-missing\{aspect-ratio:16\/9;height:auto/);
  assert.match(css,/\.library-card-state\[data-tone="attention"\]/);
  assert.doesNotMatch(app,/const warning=recordNeedsAction\(r\)/);
});

test('tablet layout uses accessible drawer rather than squeezing app columns',()=>{
  assert.match(read('workspace.js'),/matchMedia\('\(max-width: 900px\)'\)/);
  assert.match(read('styles.css'),/@media\(max-width:900px\)\{\s*\.mobile-nav-toggle/);
  assert.match(css,/@media \(max-width:900px\)\{[\s\S]*?\.app-shell\{display:block\}/);
  assert.match(read('workspace.js'),/sidebar\.inert = !open && narrow\.matches/);
});

test('VOD description uses available width on desktop and wraps on mobile',()=>{
  assert.match(css,/#view-import \.page-heading p\{max-width:none/);
  assert.match(css,/@media \(min-width:1120px\)\{[\s\S]*?white-space:nowrap/);
  assert.match(css,/@media \(max-width:720px\)\{[\s\S]*?white-space:normal/);
  assert.match(html,/Загрузка прошлых эфиров прямо в Jeyvo\. Собственный HLS-загрузчик Go — без сторонних программ\./);
});

test('unused damage map is excluded from daily workflow; core integrity verification remains',()=>{
  assert.match(html,/class="surface jv-next-quality" aria-label="Устаревшая диагностическая карта" hidden/);
  assert.doesNotMatch(read('integrity_history_ui.js'),/>Карта<\/button>/);
  assert.match(read('integrity_history_ui.js'),/const pageSize=12/);
  for(const id of ['integrityVerifyBatch','qualityMapBar','recoveryRows'])assert.match(html,new RegExp(`id="${id}"`));
});

test('streamer chronology advances in bounded pages without dropping records',()=>{
  const js=read('streamer_history_ui.js');
  assert.match(js,/const pageSize=12/);
  assert.match(js,/offset\+=pageSize;void refresh\(\)/);
  assert.doesNotMatch(js,/offset\+=20/);
});

test('macOS explanation is optional without deleting existing native operations',()=>{
  assert.match(html,/class="record-mac-explanation"><summary>Что изменится при подготовке для macOS<\/summary>/);
  for(const id of ['recordMacCopy','recordMacRecode','recordMacInspect','recordRecoveryFold','recordDiagnosticFold'])assert.match(html,new RegExp(`id="${id}"`));
});
