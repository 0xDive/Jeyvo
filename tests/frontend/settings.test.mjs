import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';
const source=name=>readFileSync(new URL('../../internal/webui/static/'+name,import.meta.url),'utf8');
const html=source('index.html');
const css=source('settings_ui.css');
const script=source('settings_ui.js');

class FakeNode {
  constructor(tag='div') {
    this.tag=tag;this.children=[];this.dataset={};this.attributes={};this.textContent='';
    this.listeners=new Map();this.hidden=false;this.value='';this.open=false;
  }
  append(...nodes){this.children.push(...nodes)}
  setAttribute(name,value){this.attributes[name]=String(value)}
  getAttribute(name){return this.attributes[name]}
  addEventListener(event,fn){const list=this.listeners.get(event)||[];this.listeners.set(event,[...list,fn])}
  click(){for(const f of this.listeners.get('click')||[])f({target:this})}
  showModal(){this.open=true}
  close(){this.open=false}
}
function makePage() {
  const names=['themePickerDialog','themePickerGrid','openThemePicker','themePickerStatus','themePickerClose','themePickerDone','currentThemeName','themeSelect'];
  const ids=new Map(names.map(id=>[id,new FakeNode()]));
  const filters=['all','dark','light'].map(value=>{const el=new FakeNode('button');el.dataset.themeFilter=value;return el});
  const densities=['normal','compact'].map(value=>{const el=new FakeNode('button');el.dataset.densityChoice=value;return el});
  let selected='graphite',density='normal';
  const win={JeyvoAppearance:{current:()=>selected,set:v=>{selected=v;win.JeyvoSettingsUI?.syncAppearance?.()}},
    JeyvoDensity:{current:()=>density,set:v=>{density=v;win.JeyvoSettingsUI?.syncAppearance?.()}}};
  const doc={getElementById:id=>ids.get(id),createElement:t=>new FakeNode(t),
    querySelectorAll:s=>s==='[data-theme-filter]'?filters:s==='[data-density-choice]'?densities:[]};
  vm.runInNewContext(script,{window:win,document:doc});
  const allCards=ids.get('themePickerGrid').children.flatMap(section=>section.children[1].children);
  const card=id=>allCards.find(c=>c.dataset.themeChoice===id);
  return {win,ids,filters,densities,allCards,card};
}

test('4.38: appearance has a visual dialog, immediate-mode controls and a separate server save action',()=>{
  for(const id of ['openThemePicker','themePickerDialog','themePickerGrid','themePickerClose','themePickerDone','settingsSaveBar','themeSelect','densitySelect'])
    assert.match(html,new RegExp(`id="${id}"`));
  assert.match(html,/type="button" class="jv-theme-current" id="openThemePicker"/);
  assert.match(html,/id="themeSelect"[^>]*hidden/);
  assert.match(html,/id="densitySelect"[^>]*hidden/);
  assert.match(html,/src="\/settings_ui\.js"/);
  assert.match(html,/href="\/settings_ui\.css"/);
  assert.doesNotMatch(html, /style="/);
  assert.match(css,/\.jv-theme-dialog-cards\{display:grid/);
  assert.match(css, /@media\(max-width:480px\)/);
});

test('4.38: all themes have previews and selection applies immediately without form submit',()=>{
  const page=makePage();
  assert.equal(page.allCards.length,15);
  assert.equal(page.card('graphite').getAttribute('aria-pressed'),'true');
  page.ids.get('openThemePicker').click();
  assert.equal(page.ids.get('themePickerDialog').open,true);
  page.card('gruvbox-light').click();
  assert.equal(page.win.JeyvoAppearance.current(),'gruvbox-light');
  assert.equal(page.ids.get('currentThemeName').textContent,'Gruvbox · светлая');
  assert.equal(page.ids.get('themeSelect').value,'gruvbox-light');
  assert.equal(page.card('gruvbox-light').getAttribute('aria-pressed'),'true');
  assert.equal(page.card('graphite').getAttribute('aria-pressed'),'false');
  page.ids.get('themePickerDone').click();
  assert.equal(page.ids.get('themePickerDialog').open,false);
  page.ids.get('openThemePicker').click();
  page.ids.get('themePickerClose').click();
  assert.equal(page.ids.get('themePickerDialog').open,false);
});

test('4.38: dark/light filters and compact density buttons stay in sync',()=>{
  const page=makePage();
  page.filters[2].click();
  assert.equal(page.card('graphite').hidden,true);
  assert.equal(page.card('nord-light').hidden,false);
  assert.equal(page.card('system').hidden,false);
  page.filters[1].click();
  assert.equal(page.card('graphite').hidden,false);
  assert.equal(page.card('nord-light').hidden,true);
  page.filters[0].click();
  assert.equal(page.allCards.every(card=>!card.hidden),true);
  page.densities[1].click();
  assert.equal(page.win.JeyvoDensity.current(),'compact');
  assert.equal(page.densities[1].getAttribute('aria-pressed'),'true');
  assert.equal(page.densities[0].getAttribute('aria-pressed'),'false');
});
