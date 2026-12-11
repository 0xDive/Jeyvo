import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';
const base=new URL('../../internal/webui/static/',import.meta.url);
const read=name=>readFileSync(new URL(name,base),'utf8');
const src=read('channel_hub_ui.js');

function hubScene(initialView='table') {
  const nodes=new Map();const storage=new Map([['jeyvo.channelLayout',initialView]]);
  const get=id=>{
    if(!nodes.has(id)) {
      const listeners={};
      nodes.set(id,{id,innerHTML:'',textContent:'',value:'',dataset:{},hidden:false,checked:false,disabled:false,selectedIndex:0,listeners,
        addEventListener(type,fn){listeners[type]=fn;},setAttribute(key,value){this[key]=value;},querySelector(){return {disabled:false}},focus(){},showModal(){},close(){}});
    }
    return nodes.get(id);
  };
  for(const id of ['channelStateFilter','channelPlatformFilter','channelEnabledFilter'])get(id).value='all';
  get('channelSort').value='name';
  const escapeHtml=value=>String(value??'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
  const context={URL,window:{localStorage:{getItem:key=>storage.get(key),setItem:(key,value)=>storage.set(key,value)}},document:{getElementById:get},
    escapeHtml,api:async()=>({}),refresh:async()=>{},toast(){},confirm:()=>true,qualityLabels:{best:'Лучшее доступное'},
    stateNames:{recording:'Запись',offline:'Не в эфире',waiting:'Ожидание'},bytes:n=>`${n} Б`,age:()=> '02:00'};
  vm.runInNewContext(src,context,{filename:'channel_hub_ui.js'});
  return {get,storage,hub:context.window.JeyvoChannelHub};
}
const channels=[
  {id:'123',name:'Тест <X>',url:'https://www.twitch.tv/stintik',enabled:true,quality:'best',runtime:{state:'offline'}},
  {id:'another',name:'Неля',url:'https://kick.com/nelya',enabled:true,quality:'best',runtime:{state:'recording',bytes:123}}
];
const state={channels,channel_groups:[{id:'games',name:'Игры'}],channel_views:[]};

test('variant 1 is full width, uses a safe local avatar URL and preserves editing',()=>{
  const html=read('index.html'),css=read('styles.css'),app=read('app.js');
  for(const id of ['channelViewCards','channelViewTable','channelCards','channelQuickFolder','channelOrganizer','channelRows','channelBulkBar'])
    assert.ok(html.includes(`id="${id}"`),id);
  assert.match(css,/\.channel-workspace\.hub-list-layout\{display:block/);
  assert.match(app,/\$\('channelCards'\)/);
  const {hub,get}=hubScene();hub.render(state);
  assert.match(get('channelRows').innerHTML,/\/api\/channels\/123\/avatar/);
  assert.match(get('channelRows').innerHTML,/Тест &lt;X&gt;/);
  assert.doesNotMatch(get('channelRows').innerHTML,/<X>/);
  assert.doesNotMatch(get('channelRows').innerHTML,/https:\/\/static-cdn/);
  assert.equal(get('channelTableSurface').hidden,false);
  assert.equal(get('channelCards').hidden,true);
  assert.match(get('channelRows').innerHTML,/data-action="edit"/);
});

test('switching cards/table stores user preference, selection works in cards',()=>{
  const {hub,get,storage}=hubScene();hub.render(state);
  get('channelViewCards').listeners.click();
  assert.equal(storage.get('jeyvo.channelLayout'),'cards');
  assert.equal(get('channelTableSurface').hidden,true);
  assert.equal(get('channelCards').hidden,false);
  assert.match(get('channelCards').innerHTML,/\/api\/channels\/123\/avatar/);
  get('channelCards').listeners.change({target:{closest(selector){return selector==='input[data-select-id]'?{dataset:{selectId:'123'},checked:true}:null}}});
  assert.equal(get('channelBulkBar').hidden,false);
  assert.match(get('channelSelectedCount').textContent,/1/);
  get('channelViewTable').listeners.click();
  assert.equal(storage.get('jeyvo.channelLayout'),'table');
  assert.match(get('channelRows').innerHTML,/checked/);
  // A new session restores the selected view.
  const saved=hubScene('cards');saved.hub.render(state);
  assert.equal(saved.get('channelCards').hidden,false);
});

test('folders are selectable without a permanent sidebar, filters remain functional',()=>{
  const {hub,get}=hubScene();hub.render(state);
  assert.match(get('channelQuickFolder').innerHTML,/Игры/);
  get('channelQuickFolder').listeners.change({target:{value:'ungrouped'}});
  assert.match(get('channelCount').textContent,/2 из 2/);
  get('channelSearch').value='twitch.tv';get('channelSearch').listeners.input();
  assert.match(get('channelCount').textContent,/1 из 2/);
  get('channelClearFilters').listeners.click();
  assert.match(get('channelCount').textContent,/2 из 2/);
});
