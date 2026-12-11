import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';
const html=readFileSync(new URL('../../internal/webui/static/index.html',import.meta.url),'utf8');
const js=readFileSync(new URL('../../internal/webui/static/media_backup_ui.js',import.meta.url),'utf8');

test('4.19 encrypted media, schedule and safe garbage collection UI',()=>{
 for(const id of ['mediaBackupEnabled','mediaBackupEncrypt','mediaBackupFrequency','mediaBackupKeep','mediaBackupWebDAV','mediaBackupGCPreview','mediaBackupGCApply','mediaBackupGCInfo','mediaBackupKeyStatus']) assert.ok(html.includes(`id="${id}"`),id);
 assert.match(html,/WebDAV/);
 assert.match(js,/\/gc\/preview/);
 assert.match(js,/\/gc\/apply/);
 assert.doesNotMatch(js,/\.innerHTML\s*=/);
 assert.doesNotMatch(js,/password\s*:/);
});
test('4.19 save all policy fields, preview and one-shot GC confirmation',async()=>{
 const elements=new Map();
 function make(id){return {id,value:'',checked:false,disabled:false,hidden:false,textContent:'',classList:{toggle(){}},children:[],listeners:{},addEventListener(t,f){this.listeners[t]=f;},appendChild(e){this.children.push(e);return e;},replaceChildren(...e){this.children=e;}};}
 const $=id=>{if(!elements.has(id))elements.set(id,make(id));return elements.get(id);};
 const requests=[];
 const policy={repository:'/srv/media-backup',enabled:true,frequency:'weekly',hour:3,minute:5,weekday:1,keep:5,encrypt:true,webdav_url:'https://files.example/dav'};
 async function fetch(url,opts={}){
  requests.push({url,opts});
  const body=opts.body?JSON.parse(opts.body):{};
  let data= {policy,key_ready:true,running:false,snapshots:[],attempts:[]};
  if(url.endsWith('gc/preview'))data={files:2,bytes:32,token:'test-token'};
  else if(url.endsWith('gc/apply')){assert.equal(body.token,'test-token');data={files:2,bytes:32};}
  else if(opts.method)data={ok:true};
  return {ok:true,json:async()=>data};
 }
 vm.runInNewContext(js,{document:{getElementById:$,createElement:make},window:{setInterval(){}},fetch,Date,Number});
 await new Promise(r=>setImmediate(r));
 assert.equal($('mediaBackupRepository').value,'/srv/media-backup');
 assert.equal($('mediaBackupEncrypt').checked,true);
 assert.equal($('mediaBackupKeyStatus').textContent.includes('доступен'),true);
 $('mediaBackupKeep').value='9';
 await $('mediaBackupSave').listeners.click();
 const sent=JSON.parse(requests.find(r=>r.opts.method==='PUT').opts.body);
 assert.deepEqual(JSON.parse(JSON.stringify(sent)),{...policy,keep:9});
 await $('mediaBackupGCPreview').listeners.click();
 assert.equal($('mediaBackupGCApply').disabled,false);
 await $('mediaBackupGCApply').listeners.click();
 assert.equal($('mediaBackupGCApply').disabled,true);
 assert.equal(requests.filter(r=>r.url.endsWith('/gc/apply')).length,1);
 await $('mediaBackupGCApply').listeners.click();
 assert.equal(requests.filter(r=>r.url.endsWith('/gc/apply')).length,1);
});
