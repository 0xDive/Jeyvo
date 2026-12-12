import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
const base=new URL('../../internal/webui/static/',import.meta.url);
const read=file=>fs.readFileSync(new URL(file,base),'utf8');
const html=read('index.html');
const css=read('navigation_ui.css');
const ux=read('navigation_ui.js');
const recovery=read('recovery_ui.js');
const workspace=read('workspace.js');

test('task-first navigation keeps all eleven real routes with a visible recovery path',()=>{
  assert.equal((html.match(/data-view="(?:channels|library|processing|integrity|search|import|monitor|activity|analytics|storage|settings)"/g)||[]).length,11);
  assert.match(html,/data-view="integrity"[^>]+aria-label="Проверка и ремонт"/);
  assert.match(html,/<details id="sidebarMore"/);
  const primary=html.split('<nav class="nav-list" aria-label="Основные разделы">')[1].split('</nav>')[0];
  for(const view of ['channels','library','processing','integrity'])assert.ok(primary.includes(`data-view="${view}"`),view);
  const sidebar=html.split('<aside id="appSidebar"')[1].split('</aside>')[0];
  assert.doesNotMatch(sidebar,/workspaceRecoveryQuick|workspaceDensityToggle|workspaceThemeToggle|sidebar-tools/);
  for(const name of ['integrity','settings'])assert.equal((sidebar.match(new RegExp('data-view="'+name+'"','g'))||[]).length,1);
  assert.match(ux,/MutationObserver\(sync\)/);
  assert.match(workspace,/page\.keywords/);
});

test('library uses progressive disclosure without losing existing controls',()=>{
  for(const id of ['libraryAdvancedFilters','libraryAdvancedCount','libraryResetFilters',
    'recordingChannelFilter','recordingVerifyFilter','libraryFolderFilter','libraryTagFilter',
    'libraryOnlyFavorites','recordingStatusFilter','libraryViewToggle','libraryFavoriteShelf']){
    assert.equal((html.match(new RegExp(`id="${id}"`,'g'))||[]).length,1,id);
  }
  assert.match(ux,/advanced\.open = false/);
  assert.match(ux,/control\.dispatchEvent\(new Event/);
  assert.match(css,/#view-library \.ux-library-extra\[open\]/);
});

test('repair dialog is accessible and requires opt-in before a server mutation',()=>{
  assert.match(html,/<dialog id="recoveryConfirmDialog"[^>]+aria-labelledby="uxRecoveryConfirmTitle"/);
  assert.match(html,/method="dialog"/);
  assert.match(html,/value="cancel"/);
  assert.match(html,/value="approve"/);
  assert.match(recovery,/dialog\.returnValue==='approve'/);
  assert.match(recovery,/if\(!await confirm\(row,'prepare'\)\)return;/);
  assert.match(recovery,/if\(!await confirm\(row,'repair'\)\)return;/);
  assert.match(recovery,/confirm:true/);
  assert.doesNotMatch(recovery,/innerHTML\s*=/);
});

test('repair precedes destructive maintenance and basic diagnostics',()=>{
  const view=html.split('<section id="view-integrity"')[1].split('<section id="view-storage"')[0];
  assert.ok(view.indexOf('id="recoveryWorkbench"')<view.indexOf('id="integrityVerifyBatch"'));
  const storage=html.split('<section id="view-storage"')[1].split('<section id="view-system"')[0];
  assert.doesNotMatch(view,/id="sourceCleanupPanel"/);
  assert.match(storage,/id="sourceCleanupPanel"/);
  assert.match(storage,/id="storageMaintenance"/);
  assert.match(view,/aria-label="Этапы восстановления"/);
});

test('error, empty, and loading states are distinct and keyboard focus stays visible',()=>{
  assert.match(recovery,/renderNetworkError\(err\)/);
  assert.match(recovery,/Проблемных записей не найдено/);
  assert.match(recovery,/aria-busy/);
  assert.match(css,/:focus-visible/);
  assert.match(css,/prefers-reduced-motion/);
  assert.match(ux,/event\.key !== '\/'/);
});
