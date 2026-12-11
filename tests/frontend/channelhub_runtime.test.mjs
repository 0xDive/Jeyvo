import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';
const src = readFileSync(new URL('../../internal/webui/static/channel_hub_ui.js',import.meta.url),'utf8');
function launchHub() {
  const elements=new Map();
  const get=id=>{
    if(!elements.has(id)) {
      const listeners={};
      const el={id,innerHTML:'',textContent:'',value:'',checked:false,hidden:false,indeterminate:false,disabled:false,style:{},dataset:{},listeners,
        addEventListener(name,handler){listeners[name]=handler;},focus(){},showModal(){},close(){},querySelector(){return {disabled:false}}};
      elements.set(id,el);
    }
    return elements.get(id);
  };
  Object.entries({channelStateFilter:'all',channelPlatformFilter:'all',channelEnabledFilter:'all',channelSort:'name',channelSavedViews:'',channelBulkTarget:''}).forEach(([id,value])=>get(id).value=value);
  const escapeHtml=(s)=>String(s??'').replace(/[&<>"']/g,ch=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[ch]));
  const context={window:{},document:{getElementById:get},escapeHtml,api:async()=>({}),refresh:async()=>{},toast(){},confirm:()=>true,
    qualityLabels:{best:'Лучшее'},stateNames:{offline:'Не в эфире',recording:'Запись'},bytes:()=> '0 Б',age:()=> '01:00'};
  vm.runInNewContext(src,context,{filename:'channel_hub_ui.js'});
  return {hub:context.window.JeyvoChannelHub,get};
}
test('channel statuses avoid duplicate hints and keep diagnostic text escaped',()=>{
  const {hub,get}=launchHub();
  const channel={name:'Demo',url:'https://twitch.tv/demo',enabled:true,quality:'best'};
  const channels=Array.from({length:16},(_,i)=>({...channel,id:String(i),runtime:{
    state:'offline',detail:i===0?'Тест <b>текст</b>':'Не в эфире'
  }}));
  hub.render({channels,channel_groups:[],channel_views:[]});
  assert.equal(get('channelPagination').hidden,false);
  assert.match(get('channelRows').innerHTML,/Тест &lt;b&gt;текст&lt;\/b&gt;/);
  assert.doesNotMatch(get('channelRows').innerHTML,/class="state-hint" title="Не в эфире"/);
  hub.render({channels:channels.slice(0,2),channel_groups:[],channel_views:[]});
  assert.equal(get('channelPagination').hidden,true);
});
test('render: escaping, folder descendants, runtime state, filters and selection',()=>{
  const {hub,get}=launchHub();
  const state={channel_groups:[{id:'root',name:'Игры'},{id:'child',parent_id:'root',name:'Турниры'}],channel_views:[],channels:[
    {id:'a',name:'<script>alert(1)</script>',url:'https://twitch.tv/test',group_id:'root',enabled:true,quality:'best',runtime:{state:'recording',bytes:1}},
    {id:'b',name:'Стример 2',url:'https://kick.com/test',group_id:'child',enabled:true,quality:'best',runtime:{state:'offline'}},
    {id:'c',name:'Стример 3',url:'https://twitch.tv/other',enabled:false,quality:'best',runtime:{state:'offline'}}
  ]};
  hub.render(state);
  assert.match(get('channelGroupTree').innerHTML,/Турниры/);
  assert.match(get('channelRows').innerHTML,/&lt;script&gt;/);
  assert.doesNotMatch(get('channelRows').innerHTML,/<script>/);
  assert.match(get('channelCount').textContent,/3 из 3/);
  get('channelGroupTree').listeners.click({target:{closest(selector){return selector==='[data-folder]'?{dataset:{folder:'root'}}:null;}}});
  assert.match(get('channelCount').textContent,/2 из 3/);
  get('channelStateFilter').value='recording';
  get('channelStateFilter').listeners.change();
  assert.match(get('channelCount').textContent,/1 из 3/);
  get('channelRows').listeners.change({target:{closest(selector){return selector==='input[data-select-id]'?{dataset:{selectId:'a'},checked:true}:null;}}});
  assert.match(get('channelSelectedCount').textContent,/1/);
  assert.equal(get('channelBulkBar').hidden,false);
  get('channelClearSelection').listeners.click();
  assert.equal(get('channelBulkBar').hidden,true);
});
