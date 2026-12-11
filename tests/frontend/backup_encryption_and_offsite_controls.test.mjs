import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';
const root = new URL('../../internal/webui/static/', import.meta.url);
const read = name => readFileSync(new URL(name, root), 'utf8');
const html = read('index.html');
const js = read('backup_automation_ui.js');

test('4.17 encryption and offsite controls are in the existing Settings UI',()=>{
  for(const id of ['backupEncrypt','backupMirrorDirectory','backupWebDAVURL','backupKeyStatus','backupWebDAVStatus','backupDownloadSealed']){
    assert.ok(html.includes(`id="${id}"`),id);
  }
  assert.match(html, /AES-256-GCM/);
  assert.match(html, /JEYVO_BACKUP_PASSPHRASE_FILE/);
  assert.match(html, /JEYVO_BACKUP_WEBDAV_PASSWORD/);
  assert.match(html, /\.jvbak/);
  assert.doesNotMatch(js, /\.innerHTML\s*=/);
});

test('4.17 WebDAV policy requires encryption and settings never send a passphrase', async()=>{
  const elements=new Map();
  const create=id=>({id,value:'',checked:false,hidden:false,disabled:false,textContent:'',children:[],listeners:{},classList:{toggle(){}},
    addEventListener(evt,fn){this.listeners[evt]=fn;},
    appendChild(el){this.children.push(el);return el;}, replaceChildren(...els){this.children=els;}});
  const get=id=>{if(!elements.has(id))elements.set(id,create(id));return elements.get(id);};
  const requests=[];
  const state={policy:{enabled:false,frequency:'daily',hour:3,minute:0,weekday:1,keep:7,notify_failure:true,
    encrypt:false,mirror_directory:'',webdav_url:''},archives:[],recent:[],busy:false,key_ready:false,webdav_credentials_ready:false};
  const fetch=async(url,options)=>{
    requests.push({url,options});
    return {ok:true,json:async()=> !options || !options.method || options.method==='GET' ? state : {ok:true}};
  };
  vm.runInNewContext(js,{document:{getElementById:get,createElement:tag=>create(tag)},window:{setInterval(){}},fetch,Date,Number});
  await new Promise(resolve=>setImmediate(resolve));
  assert.equal(get('backupDownloadSealed').hidden,true);
  assert.match(get('backupKeyStatus').textContent,/не настроен/);
  get('backupWebDAVURL').value='https://cloud.example.test/dav/';
  await get('backupAutoSave').listeners.click();
  assert.equal(requests.filter(req=>req.options?.method==='PUT').length,0,'unencrypted WebDAV must be blocked');
  get('backupEncrypt').checked=true;
  get('backupMirrorDirectory').value='/mnt/offsite/backups';
  await get('backupAutoSave').listeners.click();
  const writes=requests.filter(req=>req.options?.method==='PUT');
  assert.equal(writes.length,1);
  const body=JSON.parse(writes[0].options.body);
  assert.equal(body.encrypt,true);
  assert.equal(body.webdav_url,'https://cloud.example.test/dav/');
  assert.equal(body.mirror_directory,'/mnt/offsite/backups');
  assert.equal(Object.hasOwn(body,'passphrase'),false);
  assert.equal(Object.hasOwn(body,'password'),false);
});
