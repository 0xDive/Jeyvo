import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';
const base = new URL('../../internal/webui/static/', import.meta.url);
const read = name => fs.readFileSync(new URL(name, base), 'utf8');
const html = read('index.html');
const css = read('styles.css');
const prefs = read('prefs.js');
const source = read('workspace.js');

class Element {
  constructor(name='') {this.name=name;this.children=[];this.listeners={};this.attrs={};this.open=false;this.value='';this.textContent='';this.title=name;this.className='';this.type='';this.clicked=0;}
  addEventListener(name,cb) {this.listeners[name]=cb;}
  fire(name, data={}) {return this.listeners[name]?.(data);}
  setAttribute(name,value){this.attrs[name]=value;}
  getAttribute(name){return this.attrs[name]||'';}
  replaceChildren(...children){this.children=children;}
  append(child){this.children.push(child);}
  showModal(){this.open=true;}
  close(){this.open=false;}
  focus(){this.focused=true;}
  click(){this.clicked++;this.fire('click',{target:this});}
  querySelector(selector){return this.children.find(x=>x.className==='workspace-command-item')||null;}
}
function mock() {
  const ids=new Map();
  const get=(id)=>{if(!ids.has(id))ids.set(id,new Element(id));return ids.get(id);};
  const navLabels=['Записи','Каналы','Проверка и ремонт','Обработка','Мониторинг','Аналитика','Журнал','Хранилище','Система','Настройки'];
  const navs=navLabels.map(label=>{const el=new Element(label);el.getAttribute=k=>k==='aria-label'?label:'';return el;});
  const document={
    documentElement:{dataset:{theme:'graphite'},style:{setProperty(){}}},
    getElementById:get,
    querySelectorAll:(selector)=>selector==='.nav-link[data-view]'?navs:[],
    querySelector:()=>navs[0],
    createElement:()=>new Element(),
    listeners:{},
    addEventListener(name,cb){this.listeners[name]=cb;},
    fire(name,event){this.listeners[name]?.(event);}
  };
  const storage=new Map();
  const window={JeyvoLayout:{clampWidth:n=>n},matchMedia:()=>({matches:false,addEventListener(){}})};
  const context={window,document,localStorage:{getItem:k=>storage.get(k)??null,setItem:(k,v)=>storage.set(k,v)},MutationObserver:class{observe(){}}};
  vm.runInNewContext(prefs,context,{filename:'prefs.js'});
  vm.runInNewContext(source,context,{filename:'workspace.js'});
  return {get,navs,document,storage,window,get theme(){return document.documentElement.dataset.theme}};
}

test('global Ctrl+K navigation opens, filters and navigates to a real sidebar route',()=>{
  const m=mock();
  const event={ctrlKey:true,metaKey:false,key:'k',preventDefault(){this.prevented=true;}};
  m.document.fire('keydown',event);
  assert.equal(event.prevented,true);
  assert.equal(m.get('workspaceCommand').open,true);
  assert.equal(m.get('workspaceCommandResults').children.length,10);
  m.get('workspaceCommandInput').value='аналит';
  m.get('workspaceCommandInput').fire('input');
  const items=m.get('workspaceCommandResults').children;
  assert.equal(items.length,1);
  assert.equal(items[0].textContent,'Аналитика');
  items[0].click();
  assert.equal(m.navs[5].clicked,1);
  assert.equal(m.get('workspaceCommand').open,false);
  assert.equal(m.get('workspaceCommandResults').children.some(n=>n.className==='workspace-command-item'),true);
});
test('toolbar theme switch persists and synchronizes settings dropdown',()=>{
  const m=mock();
  m.get('workspaceThemeToggle').click();
  assert.equal(m.theme,'graphite-light');
  assert.equal(m.get('themeSelect').value,'graphite-light');
  assert.equal(m.storage.get('jeyvo.theme'),'graphite-light');
  m.get('workspaceThemeToggle').click();
  assert.equal(m.theme,'graphite');
});
test('new theme and grouped workspace have no external dependencies or inline styles',()=>{
  for(const id of ['workspaceSearch','workspaceCommand','workspaceCommandInput','workspaceCommandResults','workspaceThemeToggle','workspacePageName']){
    assert.ok(html.includes(`id="${id}"`),`missing ${id}`);
  }
  assert.match(html,/src="\/workspace\.js"/);
  assert.match(css,/:root\[data-theme="graphite"\]/);
  assert.match(css,/:root\[data-theme="graphite-light"\]/);
  assert.match(prefs,/graphite: 'graphite-light'/);
  assert.doesNotMatch(html, /style="/i);
  assert.doesNotMatch(source, /https?:\/\/|innerHTML\s*=/);
  assert.match(css,/\.workspace-command::backdrop/);
});

test('day/night control preserves the chosen palette on every toggle',()=>{
  const m=mock();
  const pairs=[['everforest-dark','everforest-light'],['gruvbox-dark','gruvbox-light'],['nord','nord-light'],['catppuccin','catppuccin-light'],['tokyo-night','tokyo-night-light']];
  for (const [dark,light] of pairs) {
    m.window.JeyvoAppearance.set(dark);
    m.get('workspaceThemeToggle').click();
    assert.equal(m.theme,light,`not ${light}`);
    assert.equal(m.get('themeSelect').value,light);
    m.get('workspaceThemeToggle').click();
    assert.equal(m.theme,dark,`not ${dark}`);
    assert.equal(m.storage.get('jeyvo.theme'),dark);
  }
});
