import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';

const base = new URL('../../internal/webui/static/', import.meta.url);
const read = filename => fs.readFileSync(new URL(filename, base), 'utf8');
const html = read('index.html');

// A real runtime simulation, rather than only searching for the presence of IDs.
// Chromium is unavailable in some build environments, so this checks DOM behavior
// in addition to requiring that no HTML-inline styles conflict with the CSP.
class FakeElement {
  constructor(id='') {
    this.id=id; this.style={}; this.children=[]; this.value=''; this.checked=false;
    this.disabled=false; this.hidden=false; this.attributes={}; this.className='';
    this.classList={ values:new Set(), toggle:(name,flag) => {
      if (flag) this.classList.values.add(name);
      else this.classList.values.delete(name);
    }};
    this.handlers={};this._html='';this.textContent='';
  }
  addEventListener(event,fn){this.handlers[event]=fn;}
  setAttribute(k,v){this.attributes[k]=v;}
  replaceChildren(...nodes){this.children=nodes;}
  set innerHTML(html){
    this._html=html;
    this.children=[];
    // Simulate precisely the bar nodes used in the analytics chart.
    for(const found of html.matchAll(/<span class="analytics-bar-fill"><\/span>/g)) {
      this.children.push(new FakeElement('bar'));
    }
  }
  get innerHTML(){return this._html;}
  querySelectorAll(selector){return selector==='.analytics-bar-fill'?this.children:[];}
}
function mockDOM() {
  const nodes = new Map();
  const get = id => {
    if (!nodes.has(id)) nodes.set(id,new FakeElement(id));
    return nodes.get(id);
  };
  const document = { hidden:false, getElementById:get, createElement:()=>new FakeElement() };
  const window = {location:{hash:''}};
  return {nodes,get,document,window};
}

test('strict CSP does not conflict with dynamic charts or channel folder indentation',()=>{
  for (const filename of fs.readdirSync(new URL('.',base)).filter(name=>name.endsWith('.js'))) {
    const source = read(filename);
    assert.doesNotMatch(source, /<[^>]+\sstyle\s*=/i, `${filename} generated an inline style blocked by CSP`);
  }
  assert.match(read('storage_ui.js'),/span\.style\.width\s*=/);
  assert.doesNotMatch(read('analytics_ui.js'),/bar\.style\.height\s*=/);
  assert.match(read('channel_hub_ui.js'),/data-indent/);
  assert.match(read('styles.css'),/\.channel-folder-row\[data-indent="6"\]/);
});

test('every menu view is permitted by switchView, including analytics',()=>{
  const app=read('app.js');
  const viewMatch=app.match(/function switchView\(name(?:,[^)]*)?\)\s*\{[\s\S]{0,400}?if\s*\(!\[([^\]]+)\]\.includes\(name\)\) return;/);
  assert.ok(viewMatch,'could not find allowed view names');
  const allowed=new Set([...viewMatch[1].matchAll(/'([^']+)'/g)].map(m=>m[1]));
  for(const [,view] of html.matchAll(/data-view="([\w-]+)"/g)) {
    assert.ok(allowed.has(view), `sidebar view '${view}' would not open`);
    assert.ok(html.includes(`id="view-${view}"`),`missing section view-${view}`);
  }
  // Avoid regressions where scripts target controls removed from the HTML.
  const ids=new Set([...html.matchAll(/\bid="([\w-]+)"/g)].map(m=>m[1]));
  for(const filename of fs.readdirSync(new URL('.',base)).filter(x=>x.endsWith('.js'))) {
    const source=read(filename);
    for(const match of source.matchAll(/(?:\$|el|byId)\(['"]([\w-]+)['"]\)/g)) {
      assert.ok(ids.has(match[1]),`${filename} binds to a missing DOM id: ${match[1]}`);
    }
  }
});

test('storage meter visually fills categories with the actual percentages',async()=>{
  const env=mockDOM();
  let response={
    scanned_at:'2026-10-16T20:38:00Z', files_scanned:40,
    total_bytes:1000, managed_bytes:260, untracked_bytes:740,
    recoverable_bytes:0, trash_bytes:0, deleting_bytes:0,
    scratch_bytes:0, other_bytes:0, verification_verified:1,
    verification_basic:0, verification_failed:0, verification_unchecked:0,
    free_available:true, free_bytes:10000, reserve_bytes:0,
    missing_count:0, mismatch_count:0, findings:[], warnings:[]
  };
  const ctx={...env,api:async(url)=>{
    assert.equal(url,'/api/storage/scan');return response;
  }, bytes:n=>`${n} Б`,escapeHtml:s=>String(s),toast:()=>{},confirm:()=>true,window:env.window};
  vm.runInNewContext(read('storage_ui.js'),ctx,{filename:'storage_ui.js'});
  await env.window.JeyvoStorageUI.refresh();
  const meter=env.get('storageMeter');
  assert.equal(meter.children.length,2,'expected both occupied categories to be shown');
  assert.deepEqual(meter.children.map(c=>c.style.width),['26.0000%','74.0000%']);
  assert.equal(env.get('storageTotal').textContent,'1000 Б');
  assert.match(meter.attributes['aria-label'],/Неучтённые: 740 Б/);
  response={...response,total_bytes:0,managed_bytes:0,untracked_bytes:0,files_scanned:0};
  await env.window.JeyvoStorageUI.refresh();
  assert.equal(meter.children.length,0);
  assert.ok(meter.classList.values.has('empty'));
});

test('analytics renders real attention records and links without any chart',async()=>{
  const env=mockDOM();
  env.get('analyticsDays').value='30';
  env.get('analyticsCalendarDays').value='7';
  const fetched=[];
  const ctx={...env,currentView:'overview',appState:{channels:[]},
    bytes:n=>`${n} Б`,escapeHtml:s=>String(s).replaceAll('&','&amp;').replaceAll('<','&lt;').replaceAll('"','&quot;'),
    api:async path => {
      fetched.push(path);
      return {totals:{recordings:2,incomplete:1,duration_seconds:7200,bytes:2048},
        incidents:{events_available:false},channels:[{id:'c1',name:'Канал',recordings:2,incomplete:1,bytes:2048,duration_seconds:7200}],
        attention:[{id:'r1',name:'Канал',started_at:'2026-10-15T15:00:00Z',status:'incomplete',duration_seconds:3600,bytes:1024}],daily:[]};
    },window:env.window};
  vm.runInNewContext(read('analytics_ui.js'),ctx,{filename:'analytics_ui.js'});
  ctx.currentView='analytics';
  await env.window.JeyvoAnalyticsUI.refresh(true);
  assert.deepEqual(fetched,['/api/analytics/summary?days=30']);
  assert.match(env.get('analyticsAttention').innerHTML,/data-analytics-record="r1"/);
  assert.match(env.get('analyticsChannelRows').innerHTML,/Канал/);
  assert.equal(env.get('analyticsIncomplete').textContent,'1');
  assert.doesNotMatch(read('index.html'),/id="analyticsBars"/);
});
