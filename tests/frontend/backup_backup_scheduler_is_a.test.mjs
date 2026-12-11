import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';
const root = new URL('../../internal/webui/static/', import.meta.url);
const read = name => readFileSync(new URL(name,root),'utf8');
const html = read('index.html');
const js = read('backup_automation_ui.js');

test('4.16 backup scheduler is a native Settings section with explicit opt-in', () => {
  assert.match(html, /src="\/backup_automation_ui.js"/);
  for (const id of ['backupAutoEnabled','backupFrequency','backupHour','backupMinute','backupWeekday','backupKeep','backupNotifyFailure','backupRunNow','backupAutoSave','backupAutoRefresh','backupArchiveRows','backupAttemptRows','backupAutomationStatus']) {
    assert.ok(html.includes(`id="${id}"`),id);
  }
  assert.match(html,/По умолчанию выключено/);
  assert.doesNotMatch(js,/\.innerHTML\s*=/,'render the supplied ZIP filenames as text, not markup');
});

test('4.16 backup settings are validated and archive names are URL encoded', async () => {
  const el = new Map();
  const make = id => ({id,children:[], handlers:{},textContent:'',value:'',hidden:false,disabled:false,checked:false,
    classList:{toggle(){}},addEventListener(type,fn){this.handlers[type]=fn;},
    appendChild(child){this.children.push(child);return child;},replaceChildren(...children){this.children=children;}});
  const get = id => {if(!el.has(id))el.set(id,make(id));return el.get(id);};
  const requests=[];
  const archive='manual-20261016T120000Z-0000000012345678.zip';
  const state = {policy:{enabled:false,frequency:'weekly',hour:3,minute:20,weekday:1,keep:7,notify_failure:true},timezone:'Europe/Riga',archives:[{name:archive,at:'2026-10-16T12:00:00Z',kind:'manual',size:2048}],recent:[],busy:false};
  const fetch=async (url,options) => {
    requests.push({url,options});
    return {ok:true,json:async()=> url.endsWith('automation') && (!options || !options.method) ? state : {ok:true}};
  };
  vm.runInNewContext(js,{document:{getElementById:get,createElement:tag=>make(tag)},window:{setInterval(){}},fetch,Date,Number});
  await new Promise(resolve=>setImmediate(resolve));
  assert.equal(get('backupFrequency').value,'weekly');
  assert.equal(get('backupWeeklyField').hidden,false);
  assert.equal(get('backupAutoEnabled').checked,false);
  assert.equal(get('backupArchiveRows').children.length,1);
  const buttons = get('backupArchiveRows').children[0].children[3].children;
  assert.match(buttons[0].href,/\/api\/backups\/automation\/download\?name=/);
  get('backupHour').value='99';
  await get('backupAutoSave').handlers.click();
  assert.equal(requests.filter(x=>x.options?.method==='PUT').length,0,'invalid policy should not be sent');
  get('backupHour').value='5';
  get('backupAutoEnabled').checked=true;
  await get('backupAutoSave').handlers.click();
  const put=requests.find(x=>x.options?.method==='PUT');
  assert.ok(put);
  assert.equal(JSON.parse(put.options.body).enabled,true);
  assert.equal(JSON.parse(put.options.body).hour,5);
  await buttons[1].handlers.click();
  const verify=requests.find(x=>x.url.endsWith('/verify'));
  assert.equal(JSON.parse(verify.options.body).name,archive);
});
