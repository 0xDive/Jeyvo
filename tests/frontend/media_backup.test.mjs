import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';
const html=readFileSync(new URL('../../internal/webui/static/index.html',import.meta.url),'utf8');
const js=readFileSync(new URL('../../internal/webui/static/media_backup_ui.js',import.meta.url),'utf8');
test('4.18 incremental media management is integrated in backup settings',()=>{
  for(const id of ['mediaBackupRepository','mediaBackupSave','mediaBackupRun','mediaBackupRows','mediaBackupStatus','mediaBackupRefresh'])assert.ok(html.includes(`id="${id}"`),id);
  assert.ok(html.includes('/media-backup') || html.includes('--media-restore'));
  assert.match(html,/НЕ зашифрован/);
  assert.match(html,/4 МиБ/);
  assert.match(html,/--media-snapshot/);
  assert.doesNotMatch(js,/\.innerHTML\s*=/);
});
test('4.18 UI saves repo and starts verification safely',async()=>{
  const elements=new Map();
  function create(id){return {id,value:'',disabled:false,hidden:false,textContent:'',classList:{toggle(){}},children:[],listeners:{},
    addEventListener(type,handler){this.listeners[type]=handler;},appendChild(el){this.children.push(el);return el;},replaceChildren(...els){this.children=els;}};}
  const get=id=>{if(!elements.has(id))elements.set(id,create(id));return elements.get(id);};
  const state={policy:{repository:'/mnt/backup'},running:false,files_done:0,bytes_done:0,last_snapshot:'',snapshots:[{id:'media-20261016T070000Z-1234567890abcdef.json',created_at:'2026-10-16T07:00:00Z',files:2,records:1,total_bytes:4000}]};
  const requests=[];
  async function fetch(url,opts={}){requests.push({url,opts});return {ok:true,json:async()=>opts.method?{ok:true}:state};}
  vm.runInNewContext(js,{document:{getElementById:get,createElement:create},window:{setInterval(){}},fetch,Date,Number});
  await new Promise(resolve=>setImmediate(resolve));
  assert.equal(get('mediaBackupRepository').value,'/mnt/backup');
  assert.equal(get('mediaBackupRows').children.length,1);
  get('mediaBackupRepository').value='/mnt/other';
  await get('mediaBackupSave').listeners.click();
  await get('mediaBackupRun').listeners.click();
  await get('mediaBackupRows').children[0].children[3].children[0].listeners.click();
  const writes=requests.filter(i=>i.opts.method);
  assert.equal(JSON.parse(writes[0].opts.body).repository,'/mnt/other');
  assert.equal(JSON.parse(writes[0].opts.body).keep,7);
  assert.equal(writes[1].url,'/api/backups/media/run');
  assert.equal(writes[2].url,'/api/backups/media/verify');
  assert.equal(JSON.parse(writes[2].opts.body).id,'media-20261016T070000Z-1234567890abcdef.json');
});
