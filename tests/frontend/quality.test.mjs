import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const base = new URL('../../internal/webui/static/', import.meta.url);
const read = filename => fs.readFileSync(new URL(filename, base), 'utf8');

class Element {
  constructor(id) {this.id=id;this.listeners=new Map();this.attrs={};this.dataset={};this.children=[];this.value='';this.hidden=false;this.clicks=0;this.innerHTML='';this.writes=0;}
  addEventListener(event, fn) {this.listeners.set(event, [...(this.listeners.get(event)||[]),fn]);}
  fire(event,data={}) {for(const fn of this.listeners.get(event)||[]) fn(data);}
  setAttribute(key, value){this.attrs[key]=value;}
  getAttribute(key){return this.attrs[key]||'';}
  focus(){this.focused=true;}
  querySelector(selector){if(selector==='.nav-link.active')return this.activeLink;return this.querySelectorAll(selector)[0]||null;}
  querySelectorAll(selector){return selector==='.workspace-command-item'?this.children.filter(el=>el.className==='workspace-command-item'):[];}
  removeAttribute(key){delete this.attrs[key];}
  scrollIntoView(){this.scrolled=true;}
  replaceChildren(...children){this.children=children;}
  append(child){this.children.push(child);}
  showModal(){this.open=true;}
  close(){this.open=false;}
  click(){this.clicks++;this.fire('click',{target:this});}
  get innerHTML(){return this._html || '';}
  set innerHTML(value){this._html=value;this.writes=(this.writes||0)+1;}
}

function environment({narrow=false, storage=new Map()}={}) {
  const elems=new Map();
  const byId=id=>{if(!elems.has(id))elems.set(id,new Element(id));return elems.get(id);};
  const nav=['Записи','Каналы','Обработка'].map(label=>{
    const e=new Element(label);e.title=label;e.getAttribute=k=>k==='aria-label'?label:'';return e;
  });
  const root={dataset:{theme:'graphite'},style:{setProperty(){}}};
  const document={documentElement:root,getElementById:byId,
    querySelectorAll:sel=>sel==='.nav-link[data-view]'?nav:[],
    querySelector:()=>nav[0],createElement:()=>new Element('created'),
    listeners:new Map(),addEventListener(event,fn){this.listeners.set(event,[...(this.listeners.get(event)||[]),fn]);},
    fire(event,payload){for(const f of this.listeners.get(event)||[]) f(payload);}};
  const sidebar=byId('appSidebar'); sidebar.activeLink=nav[0];
  const media={matches:narrow,addEventListener(){}};
  const window={matchMedia:()=>media};
  const localStorage={getItem:key=>storage.get(key)||null,setItem:(k,v)=>storage.set(k,v)};
  const context={document,window,localStorage,MutationObserver:class{observe(){}}};
  vm.runInNewContext(read('layout.js'),context);
  vm.runInNewContext(read('prefs.js'),context);
  vm.runInNewContext(read('workspace.js'),context);
  return {root,document,window,byId,storage,nav};
}

test('density is applied before first paint, toggled and saved separately from theme', () => {
  const storage=new Map([['jeyvo.density','compact'],['jeyvo.theme','everforest-dark']]);
  const ctx=environment({storage});
  assert.equal(ctx.root.dataset.density,'compact');
  assert.equal(ctx.root.dataset.theme,'everforest-dark');
  assert.equal(ctx.byId('workspaceDensityToggle').attrs['aria-pressed'],'true');
  ctx.byId('workspaceDensityToggle').click();
  assert.equal(ctx.root.dataset.density,'normal');
  assert.equal(storage.get('jeyvo.density'),'normal');
  assert.equal(ctx.root.dataset.theme,'everforest-dark');
  ctx.byId('densitySelect').value='compact';
  ctx.byId('densitySelect').fire('change');
  assert.equal(ctx.root.dataset.density,'compact');
});

test('invalid browser density preference falls back to the normal mode', () => {
  const ctx=environment({storage:new Map([['jeyvo.density','something-else']])});
  assert.equal(ctx.root.dataset.density,'normal');
});

test('mobile navigation has a backdrop, Escape-to-close and inert closed sidebar', () => {
  const ctx=environment({narrow:true});
  const button=ctx.byId('mobileNavToggle'), backdrop=ctx.byId('mobileNavBackdrop'), sidebar=ctx.byId('appSidebar');
  assert.equal(sidebar.inert,true);
  button.click();
  assert.equal(ctx.root.dataset.mobileNav,'open');
  assert.equal(backdrop.hidden,false);
  assert.equal(sidebar.inert,false);
  assert.equal(ctx.nav[0].focused,true);
  const escape={key:'Escape',preventDefault(){this.prevented=true;}};
  ctx.document.fire('keydown',escape);
  assert.equal(escape.prevented,true);
  assert.equal(ctx.root.dataset.mobileNav,'closed');
  assert.equal(backdrop.hidden,true);
  assert.equal(sidebar.inert,true);
  button.click();
  sidebar.fire('click',{target:{closest:()=>({})}});
  assert.equal(ctx.root.dataset.mobileNav,'closed');
});

test('quick command navigates search results with arrows and Enter', () => {
  const ctx=environment();
  ctx.byId('workspaceSearch').click();
  assert.equal(ctx.byId('workspaceCommand').open,true);
  const items=ctx.byId('workspaceCommandResults').children;
  assert.equal(items.length,3);
  assert.equal(items[0].getAttribute('aria-selected'),'true');
  const down={key:'ArrowDown',preventDefault(){this.prevented=true;}};
  ctx.byId('workspaceCommandInput').fire('keydown',down);
  assert.equal(down.prevented,true);
  assert.equal(items[1].getAttribute('aria-selected'),'true');
  assert.equal(ctx.byId('workspaceCommandInput').getAttribute('aria-activedescendant'),items[1].id);
  assert.equal(items[1].scrolled,true);
  ctx.byId('workspaceCommandInput').fire('keydown',{key:'Enter',preventDefault(){}});
  assert.equal(ctx.nav[1].clicks,1);
  assert.equal(ctx.byId('workspaceCommand').open,false);
});

test('channel hub skips unchanged re-renders and still handles filter changes', () => {
  const elems=new Map();
  const byId=id=>{if(!elems.has(id))elems.set(id,new Element(id));return elems.get(id);};
  const defaults={channelStateFilter:'all',channelPlatformFilter:'all',channelEnabledFilter:'all',channelSort:'name'};
  for(const [id,value] of Object.entries(defaults)) byId(id).value=value;
  const document={getElementById:byId};
  const storage=new Map();
  const window={localStorage:{getItem:k=>storage.get(k),setItem:(k,v)=>storage.set(k,v)},matchMedia:()=>({matches:false})};
  const ctx={document,window,escapeHtml:s=>String(s),stateNames:{},qualityLabels:{},bytes:n=>String(n),age:n=>String(n)};
  vm.runInNewContext(read('channel_hub_ui.js'),ctx);
  const state={channels:[],channel_groups:[],channel_views:[]};
  window.JeyvoChannelHub.render(state);
  const writes=byId('channelRows').writes;
  window.JeyvoChannelHub.render(JSON.parse(JSON.stringify(state)));
  assert.equal(byId('channelRows').writes,writes);
  byId('channelStateFilter').value='recording';
  byId('channelStateFilter').fire('change');
  assert.equal(byId('channelRows').writes,writes+1);
});

test('new controls do not require external assets, JS/CSS inline execution or API changes', () => {
  const html=read('index.html');
  for (const id of ['workspaceDensityToggle','densitySelect','mobileNavToggle','mobileNavBackdrop','workspaceConnectionStatus']) {
    assert.ok(html.includes(`id="${id}"`),id);
  }
  assert.doesNotMatch(html, /style="|onclick="|onerror="/);
  const css=read('styles.css');
  assert.match(css, /:root\[data-density="compact"\]/);
  assert.match(css, /:root\[data-mobile-nav="open"\]/);
});
