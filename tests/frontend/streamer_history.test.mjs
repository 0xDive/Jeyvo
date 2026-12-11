import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
const root=new URL('../../internal/webui/static/',import.meta.url);
const read=file=>fs.readFileSync(new URL(file,root),'utf8');
test('4.64.0 shared history is an actual library tab rather than an unlinked backend API',()=>{
 const html=read('index.html'),app=read('app.js'),history=read('streamer_history_ui.js');
 assert.match(html,/id="libraryShowHistory"/);
 assert.match(html,/id="streamerHistoryPanel"/);
 assert.match(html,/src="\/streamer_history_ui\.js"/);
 assert.match(app,/setLibraryTab\('streamers'\)/);
 assert.match(app,/JeyvoHistory4640\?\.refresh/);
 assert.match(history,/api\('\/api\/streamer-history\?/);
 assert.match(history,/possible_overlap:'Возможное совпадение по времени'/);
 assert.match(history,/can_play/);
 assert.doesNotMatch(history,/JeyvoRecovery4640\?\.loadPassport/);
 assert.match(history,/if\(copy\.can_play\)buttons\.append/);
 assert.doesNotMatch(history,/innerHTML\s*=/);
});
