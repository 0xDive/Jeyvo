import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const root=new URL('../../internal/webui/static/',import.meta.url);
const read=name=>readFileSync(new URL(name,root),'utf8');
const html=read('index.html'),app=read('app.js'),css=read('recordings_layout.css');
const recovery=read('recovery_ui.js'),history=read('streamer_history_ui.js');
const storage=read('storage_ui.js'),sw24=read('recording_pages.js');

test('recorded media has one primary action and secondary actions in an overflow menu',()=>{
  assert.match(app,/function recordMainAction\(/);
  assert.match(app,/function recordMoreMenu\(/);
  assert.match(app,/<details class="jv-record-menu"><summary/);
  assert.match(app,/data-action="\$\{main\.action\}"/);
  assert.doesNotMatch(app,/class="record-actions"><button type="button" class="path-button" data-action="details"/);
  assert.match(app,/class="record-menu-danger"/);
  assert.match(app,/if\(!\['recording','finalizing'\]\.includes\(record\.status\)\)/);
  assert.match(app,/closest\('button,a,input,select,textarea,details,summary/);
});

test('record details keep functional media workflows and accessible tabs',()=>{
  assert.match(html,/id="recordDetailDialog"/);
  assert.match(html,/class="record-commands">[\s\S]*?id="recordRevealFolder"[\s\S]*?<\/header>/);
  assert.doesNotMatch(html,/recordDetailMore/);
  assert.match(html,/id="recordDiagnosticFold"[\s\S]*?id="recordVerifyFast"/);
  assert.match(sw24,/setAttribute\('aria-controls',id\)/);
  assert.match(sw24,/selectRecordTab:setRecordTab/);
  assert.match(sw24,/\['recordRecoveryFold','Восстановление'\]/);
  assert.match(app,/const showRecoveryPanel = recoverable/);
  assert.match(app,/recordRepairPrimary'\)\.hidden = !showRecoveryPanel/);
  for(const id of ['recordVerifyFast','recordVerifyFull','recordDetailPreview','recordRepairPrimary','sw24RecordLog','recordChat','recordRawSources']){
    assert.equal((html.match(new RegExp(`id="${id}"`,'g'))||[]).length,1,id);
  }
});

test('repair scans show a bounded problem queue; extended checking and deletion are elsewhere',()=>{
  const repair=html.split('<section id="view-integrity"')[1].split('<section id="view-storage"')[0];
  const inventory=html.split('<section id="view-storage"')[1].split('<section id="view-system"')[0];
  assert.match(repair,/id="integrityAdvanced"/);
  assert.match(inventory,/id="storageMaintenance"/);
  assert.doesNotMatch(repair,/id="sourceCleanupPanel"/);
  assert.match(inventory,/id="sourceCleanupPanel"/);
  assert.match(recovery,/const pageSize=12/);
  assert.match(recovery,/if\(row\.can_prepare\)/);
  assert.match(recovery,/else if\(row\.can_repair\)/);
  assert.match(recovery,/jv-recovery-more/);
  assert.match(recovery,/confirm:true/);
});

test('storage scans show bounded findings with correct original finding indices',()=>{
  for(const id of ['storagePagePrev','storagePageNext','storagePageLabel'])assert.match(html,new RegExp(`id="${id}"`));
  assert.match(storage,/storagePageSize=12/);
  assert.match(storage,/rows\.slice\(storageOffset,storageOffset\+storagePageSize\)/);
  assert.match(storage,/const i = d\.findings\.indexOf\(f\)/);
  assert.match(storage,/storageOffset=0;render\(\)/);
  assert.match(storage,/storagePagePrev'\)\.addEventListener/);
});

test('streamer history prefers viewing an existing copy to duplicate details and passport buttons',()=>{
  assert.match(history,/const pageSize=12/);
  assert.match(history,/if\(copy\.can_play\)buttons\.append\(action\('Смотреть'/);
  assert.doesNotMatch(history,/action\('Паспорт'/);
  assert.doesNotMatch(history,/action\('Подробнее'/);
});

test('scoped responsive styles preserve every existing theme and reduced-motion support',()=>{
  assert.match(html,/href="\/recordings_layout.css"/);
  assert.match(html,/src="\/recording_menus.js"/);
  assert.match(css,/@media\(max-width:700px\)/);
  assert.match(css,/@media\(prefers-reduced-motion:reduce\)/);
  assert.doesNotMatch(css,/#(?:000000|9B9B9B)/);
});

test('archive uses full grid rows and preserves bounded pagination',()=>{
  assert.match(app,/let archivePageSize = 15;/);
  assert.match(app,/function archiveDesiredPageSize\(\)/);
  assert.match(app,/syncArchivePageSize\(\)/);
  assert.match(app,/archiveOffset \+ archivePageSize >= total/);
  assert.match(app,/limit:archivePageSize,offset:archiveOffset/);
});
