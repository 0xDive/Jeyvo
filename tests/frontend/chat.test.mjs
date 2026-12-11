import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';

const root = new URL('../../internal/webui/static/', import.meta.url);
const js = readFileSync(new URL('player_ui.js', root), 'utf8');
const css = readFileSync(new URL('player_ui.css', root), 'utf8');

function makeNode(tag) {
  return {
    tag, tagName:tag.toUpperCase(), children: [], dataset: {}, style: {}, className:'', title:'', textContent:'',
    classList:{add(){},toggle(){}}, addEventListener(){},setAttribute(k,v){this[k]=v;},
    append(...nodes){this.children.push(...nodes);}
  };
}

function renderChatMessage(m, badgeArtwork = new Map(), prefs = {}) {
  const extract = js.match(/  function makeChatRow\(m, currentSecond, inHistory = false\) \{[\s\S]*?\n  \}/)?.[0];
  assert.ok(extract, 'chat renderer missing');
  const context = {
    document:{createElement:makeNode}, n:Number,
    clock: seconds => String(seconds), videoAtChatTime:seconds => seconds, chatDisplayTime:()=> '14:25:26',
    chatPrefs:{badges:true,colors:true,timestamps:true,...prefs},
    seekToChatMoment:()=>{}, messageTextNode:()=>makeNode('text'), badgeArtwork
  };
  const scope = {...context, m};
  vm.runInNewContext(extract + '\n globalThis.result=makeChatRow(m, 0);', scope);
  return scope.result;
}

test('Twitch badges and nickname color use safe node and CSS paths', () => {
  const row = renderChatMessage({user:'Viewer', text:'Pog', at_seconds:10,
    color:'#ABC123', badges:[{name:'moderator', version:'1'}, {name:'vip', version:'1'}, {name:'injected', version:'1'}]});
  const body = row.children[1];
  assert.equal(body.children.length, 1, 'one grouped sender/message line');
  const sender = body.children[0];
  assert.equal(sender.children.length, 5);
  assert.equal(sender.children[0].textContent, 'Модератор. ');
  assert.equal(sender.children[1].textContent, 'VIP зритель. ');
  assert.equal(sender.children[2].textContent,'injected. ');
  assert.equal(sender.children[3].tag, 'button');
  assert.equal(sender.children[3]['aria-label'], 'Все сообщения Viewer');
  assert.equal(sender.children[3].style.color, '#ABC123');
  assert.match(css, /\.jv-player-chat-badge-image/);
  assert.equal(sender.children[0].className, 'sr-only', 'unavailable badge is accessible but not faked visually');
  assert.equal(row.children[0].textContent, '14:25:26');
});

test('Old messages and malicious IRC metadata never enable arbitrary HTML/CSS', () => {
  const legacy = renderChatMessage({user:'Old', text:'Hi', at_seconds:0});
  assert.equal(legacy.children[1].children.length, 1);
  assert.equal(legacy.children[1].children[0].children.length, 2);
  const bad = renderChatMessage({user:'<img src=x>', text:'Hi', at_seconds:0,
    color:'red;position:absolute',badges:[{name:'<svg/onload=alert(1)>',version:'evil'}]});
  const user = bad.children[1].children[0].children[0];
  assert.equal(user.textContent, '<img src=x>:');
  assert.equal(user.style.color, undefined);
  assert.equal(bad.children[1].children.length, 1);
  assert.doesNotMatch(js, /innerHTML\s*=/);
});


test('4.36 chat uses official image badges when present and keeps old archives compatible', () => {
  const uuid = 'e33d2521-c8ec-4e1a-a326-6f5c00fea0e0';
  const badgeMap = new Map([['moderator/1', {image_id:uuid,title:'Модератор'}]]);
  const row = renderChatMessage({user:'Viewer', text:'Pog',at_seconds:10,badges:[{name:'moderator',version:'1'}]},badgeMap);
  const icon = row.children[1].children[0].children[0];
  assert.equal(icon.tag, 'img');
  assert.equal(icon.src, '/api/badges/' + uuid);
  assert.match(css, /\.jv-player-chat-badge-image/);
  assert.match(js, /void loadBadges\(id,run\)/);
});


test('chat preferences hide badge/color and replies are rendered as safe text',()=>{
  const row = renderChatMessage({user:'Viewer',text:'reply',at_seconds:10,color:'#FA0000',badges:[{name:'moderator',version:'1'}],reply_to_user:'Mod',reply_to_text:'<script>alert(1)</script>'},new Map(),{badges:false,colors:false,timestamps:false});
  const body = row.children[1];
  assert.equal(body.children.length,2,'reply followed by sender/message line');
  assert.equal(body.children[0].children[0].textContent,'↳ Mod');
  assert.equal(body.children[0].children[1].textContent,' · <script>alert(1)</script>');
  assert.equal(body.children[1].children[0].style.color,undefined);
  assert.doesNotMatch(js,/innerHTML\s*=/);
});
