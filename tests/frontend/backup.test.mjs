import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';
const root = new URL('../../internal/webui/static/', import.meta.url);
const read = name => readFileSync(new URL(name,root),'utf8');
const html = read('index.html');
const js = read('backup_ui.js');

test('backups live in normal Settings navigation with accessible controls', () => {
  assert.match(html, /data-settings-target="settings-backups"/);
  assert.match(html, /id="settings-backups"/);
  assert.match(html, /<script defer src="\/backup_ui\.js"><\/script>/);
  for (const id of ['backupFile','backupPreview','backupStatus','backupConfirm','backupSummary','backupAcknowledged','backupApply','backupDownload']) {
    assert.ok(html.includes(`id="${id}"`), id);
  }
  assert.match(html, /href="\/api\/backups\/export"/);
  assert.match(html, /--backup-restore/);
});

test('preview makes a one-time confirmation necessary before settings import', async () => {
  const els = new Map();
  const make = id => ({id, disabled: id === 'backupApply', hidden: id === 'backupConfirm',
    checked:false, textContent:'', files:[], value:'', handlers:{},
    classList:{toggle(){}}, addEventListener(event,fn){this.handlers[event] = fn;}});
  const get = id => { if(!els.has(id)) els.set(id,make(id)); return els.get(id); };
  let requests = [];
  let reloads = 0;
  const fakeFile = {name:'private.zip',size:100};
  const sandbox = {
    document:{getElementById:get},
    window:{location:{reload(){reloads++}}},
    fetch:async (path,req) => { requests.push({path,req});
      if (path.endsWith('preview')) return {ok:true,json:async()=>({token:'t'.repeat(32),current_channels:1,manifest:{created_at:'2026-10-16T00:00:00Z',channels:2,groups:1,views:1,recordings:300}})};
      return {ok:true,json:async()=>({ok:true})};
    }
  };
  vm.runInNewContext(js,sandbox);
  get('backupFile').files=[fakeFile];
  get('backupFile').handlers.change();
  assert.equal(get('backupApply').disabled,true);
  await get('backupPreview').handlers.click();
  assert.equal(get('backupConfirm').hidden,false);
  assert.equal(get('backupApply').disabled,true,'no import without acknowledgement');
  get('backupAcknowledged').checked=true;
  get('backupAcknowledged').handlers.change();
  assert.equal(get('backupApply').disabled,false);
  await get('backupApply').handlers.click();
  assert.equal(reloads,1);
  assert.equal(requests.length,2);
  assert.equal(requests[0].req.headers['Content-Type'],'application/zip');
  assert.equal(requests[1].path,'/api/backups/apply');
  assert.deepEqual(JSON.parse(requests[1].req.body),{token:'t'.repeat(32)});
});
