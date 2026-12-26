import vm from 'node:vm';
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
const path = new URL('../../internal/webui/static/',import.meta.url);
const read = name => fs.readFileSync(new URL(name,path),'utf8');

test('updates have a local-only settings tab with a genuine install workflow', () => {
 const html = read('index.html');
 const script = read('updates_ui.js');
 const app = read('app.js');
 assert.match(html,/data-settings-target="settings-updates"/);
 for(const id of ['updateCurrent','updateLatest','updateEdition','updateStatus','updateProgress','updateCheck','updateDownload','updateInstall','updateReleaseLink','updateAutoDownload','updateSaveArchive'])
   assert.match(html,new RegExp(`id="${id}"`),id);
 assert.match(html,/src="\/updates_ui\.js"/);
 assert.match(html,/href="\/api\/updates\/file"/);
 assert.match(app,/sectionID === 'settings-updates'/);
 for(const api of ['/api/updates','check','download','install','preferences']) assert.ok(script.includes(api),api);
 assert.match(script,/install_safe/);
 assert.match(script,/window\.confirm/);
 assert.doesNotMatch(script,/innerHTML|insertAdjacentHTML|eval\(/);
});

test('delayed installation pins the release and waits for idle even in a hidden tab', async () => {
  const elements = new Map(), posts = [], timers = [];
  function getElementById(id) {
    if (!elements.has(id)) elements.set(id, {
      addEventListener(type, cb) { this[type] = cb; },
      classList: { toggle(){}, add(){} }
    });
    return elements.get(id);
  }
  const update = {state:'ready', current:'1.2.1', latest:'1.3.0', asset:'jeyvo.exe', changes:'<b>notes</b>'};
  let safe = false;
  vm.runInNewContext(read('updates_ui.js'), {
    document:{getElementById,hidden:true}, window:{confirm:()=>true},
    setInterval:cb=>timers.push(cb),
    fetch:async (url, opts)=>{
      if(opts.method==='POST') posts.push([url,opts.headers['X-Jeyvo-Package']]);
      return {ok:true,json:async()=>({update:{...update},install_safe:safe})};
    }
  });
  const flush = ()=>new Promise(resolve=>setImmediate(resolve));
  await flush();
  assert.equal(getElementById('updateChangesText').textContent,update.changes);
  const later=getElementById('updateLater');
  later.click();
  timers[0]();
  await flush();
  assert.equal(posts.length,0);
  update.latest='1.3.1';
  timers[0]();
  await flush();
  safe=true;
  timers[0]();
  await flush();
  assert.equal(posts.length,0);
  safe=false;
  later.click();
  safe=true;
  timers[0]();
  await flush();
  timers[0]();
  await flush();
  assert.deepEqual(posts,[['/api/updates/install','1.3.1|jeyvo.exe']]);
});
