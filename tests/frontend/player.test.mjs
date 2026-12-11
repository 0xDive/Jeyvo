import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const base=new URL('../../internal/webui/static/',import.meta.url);
const read=name=>readFileSync(new URL(name,base),'utf8');
const html=read('index.html'),code=read('player_ui.js'),css=read('player_ui.css'),app=read('app.js');

test('record viewer is a first-party player with chat, markers and a real message timeline',()=>{
 for(const id of ['videoDialog','videoPlayer','playerStage','playerPlay','playerSeek','playerSpeed','playerQuality','playerVolume','playerFullscreen','playerPiP','playerActivityChart','playerActivityPeaks','playerMarkerList','playerChatMessages','playerChatFollow','playerChatSearch','playerChatSearchClear','playerChatSearchMore','playerEmote7TV','playerEmoteBTTV','playerEmoteFFZ']){
   assert.match(html,new RegExp(`id="${id}"`),id);
 }
 assert.match(html,/defer src="\/player_ui\.js"/);
 assert.match(html,/stylesheet" href="\/player_ui\.css"/);
 assert.match(app,/window\.JeyvoPlayerUI\?\.open\(record, seconds\)/);
 assert.match(code,/window\.JeyvoPlayerUI=\{open,openById,back,close,seek,setMarkers,drawActivity,resumePosition,lastWatchedIndex\}/);
 assert.match(code,/loadedmetadata/);
 assert.match(code,/timeupdate/);
 assert.match(code,/video\.requestPictureInPicture/);
 assert.match(code,/video\.playbackRate/);
 assert.match(code,/\/chat\/window\?at=/);
 assert.match(code,/\/chat\/summary/);
 assert.match(code,/\/emotes/);
 assert.match(code,/\/markers/);
 assert.match(code,/\/chat\?offset=/);
 assert.match(code,/loadSearchPage/);
 assert.match(code,/\/variants/);
});
test('chat uses safe DOM nodes, bounded rendering and same-origin emote images',()=>{
 assert.match(code,/document\.createTextNode\(token\)/);
 assert.match(code,/\.replaceChildren\(frag\)/);
 assert.match(code,/\.slice\(-85\)/);
 assert.match(code,/\/api\/emotes\//);
 assert.match(code,/validImage\(entry\.provider, entry\.id\)/);
 assert.match(code,/aria-pressed/);
 assert.doesNotMatch(code,/innerHTML\s*=/);
 assert.doesNotMatch(html,/<script[^>]+src="https?:\/\//);
});
test('record viewer follows Jeyvo themes and adapts to mobile',()=>{
 assert.match(css,/\.jv-player-screen\{[^}]*display:flex/);
 assert.match(html,/id="view-watch"/);
 assert.doesNotMatch(html,/<dialog id="videoDialog"/);
 assert.match(css,/var\(--accent\)/);
 assert.match(css,/@media\(max-width:780px\)/);
 assert.match(css,/\.jv-player-chat-messages\{[^}]+overflow-y:auto/);
});
