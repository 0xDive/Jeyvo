import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const html=readFileSync('internal/webui/static/index.html','utf8');
const js=readFileSync('internal/webui/static/app.js','utf8');
test('channel editor exposes independent video, notifications and chat settings',()=>{
 for (const id of ['channelRecordingsDir','channelOutputContainer','channelVideoMode','channelGPUBackend','channelTelegramEnabled','channelChatEnabled']) assert.match(html,new RegExp('id="'+id+'"'));
 assert.match(js,/profile:\s*\{/);
});
test('official EventSub has its own OAuth interface',()=>{
 for (const id of ['eventSubClientID','eventSubConnect','eventSubDisconnect','eventSubState','eventSubCode']) assert.match(html,new RegExp('id="'+id+'"'));
 assert.match(js,/\/api\/eventsub\/connect/);
 assert.match(js,/\/api\/eventsub\/disconnect/);
});
test('record details exposes markers and Twitch chat',()=>{
 for (const id of ['recordMarkers','recordChat','recordMarkerLabel','recordMarkerTime','recordAddMarker']) assert.match(html,new RegExp('id="'+id+'"'));
 assert.match(js,/\/markers/);
 assert.match(js,/\/chat/);
});
