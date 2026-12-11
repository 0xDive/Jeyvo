import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';
const root = new URL('../../internal/webui/static/',import.meta.url);
const read = name => readFileSync(new URL(name,root),'utf8');
const js=read('player_ui.js'), app=read('app.js'), css=read('player_ui.css'), html=read('index.html'), detail=read('recording_pages.css');

test('contact sheet is prepared when VOD opens and its preloaded frames switch without network per hover',()=>{
 assert.match(html,/id="playerSeekSprite" class="jv-player-seek-sprite"/);
 assert.match(js,/void preloadThumbnailSheet\(id,run\)/);
 assert.match(js,/function preloadThumbnailSheet\(id, run\)/);
 assert.match(js,/sprite\.style\.backgroundPosition =/);
 const extract=js.match(/  function showSeekPreview\(at, fraction\) \{[\s\S]*?\n  \}\n  const thumbImage/);
 assert.ok(extract);
 const elements={};
 const create=()=>({hidden:false,dataset:{},style:{},getAttribute:()=>null,removeAttribute(){}});
 for(const id of ['playerSeek','playerSeekPreview','playerSeekPreviewTime','playerSeekThumb','playerSeekSprite'])elements[id]=create();
 elements.playerSeek.parentElement={getBoundingClientRect(){return {width:500}}};
 const sheet={step_seconds:10,count:6,columns:10,rows:12};
 let requested=0;
 const ctx={el:id=>elements[id],preferredLength:()=>60,currentRecord:{id:'r'},selectedQuality:'original',thumbnailSheet:sheet,
  thumbnailSlot:'',thumbnailUnavailable:new Set(),thumbnailTimer:null,seekScale:100000,dvrRangeStart:()=>0,dvrMode:false,dvrOffset:0,
  clock:x=>String(x),Math,Number,clearTimeout(){},setTimeout(){requested++;return 42;},session:1,recordURL:()=>'/api/recordings/r',Image(){}};
 vm.runInNewContext(extract[0].slice(0,extract[0].lastIndexOf('  const thumbImage')),ctx);
 ctx.showSeekPreview(34, .56);
 assert.equal(elements.playerSeekSprite.hidden,false);
 assert.equal(elements.playerSeekThumb.hidden,true);
 assert.equal(elements.playerSeekSprite.style.backgroundPosition,'33.33333333333333% 0%');
 ctx.showSeekPreview(54,.90);
 assert.equal(elements.playerSeekSprite.style.backgroundPosition,'55.55555555555556% 0%');
 assert.equal(requested,0,'ready atlas must not schedule FFmpeg HTTP requests');
});

test('chat heading buttons stay on one horizontal row; seek preview is bounded on narrow desktops',()=>{
 assert.match(css,/\.jv-player-chat-top>\.jv-player-chat-head-actions\{display:grid;grid-template-columns:repeat\(3,30px\)/);
 assert.match(css,/@media\(min-width:801px\) and \(max-width:1190px\)/);
 assert.match(css,/\.jv-player-seek-sprite\{display:block/);
 assert.match(css,/\.jv-player-chat-row \.jv-player-chat-user\{font-weight:750;text-shadow:/);
});

test('record details reuse graphical chat with safe badges, emotes, and clear player navigation',()=>{
 assert.match(html,/id="recordChatOpenPlayer"/);
 assert.match(html,/id="recordChat" class="record-annotation-list jv-record-chat-history"/);
 assert.match(app,/function recordChatBadgeHTML/);
 assert.match(app,/function recordChatEmoteHTML/);
 assert.match(app,/loadRecordChatArtwork\(r.id\)/);
 assert.match(app,/escapeHtml\(m\.user \|\| 'Viewer'\)/);
 assert.match(detail,/\.jv-record-chat-user\{font-weight:750;text-shadow:/);
});
