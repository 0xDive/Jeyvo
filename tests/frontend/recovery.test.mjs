import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
const root=new URL('../../internal/webui/static/',import.meta.url);
const read=(file)=>fs.readFileSync(new URL(file,root),'utf8');

test('4.64.0 recovery workbench is wired to real server resources and explicit consent',()=>{
 const html=read('index.html'),client=read('recovery_ui.js');
 for(const name of ['recoveryRows','recoveryPassport','recoveryStatus','recoveryPrev','recoveryNext','recoveryRefresh','recoveryScope'])assert.ok(html.includes(`id="${name}"`),name);
 assert.match(client,/api\('\/api\/recovery\/records\?/);
 assert.match(client,/api\('\/api\/recovery\/passport\?/);
 assert.match(client,/api\('\/api\/recovery\/prepare','POST'/);
 assert.match(client,/api\('\/api\/recovery\/queue','POST'/);
 assert.match(client,/confirm\(/);
 assert.match(client,/replaceChildren\(/); // no raw HTML from record metadata
 assert.match(client,/JeyvoPlayerUI\?\.openById\?\./);
 assert.doesNotMatch(client,/innerHTML\s*=/);
});

test('4.64.0 processing queue uses persisted paused state, never fake FFmpeg progress',()=>{
 const stream=read('recording_pages.js'),app=read('app.js');
 assert.match(stream,/paused:'На паузе'/);
 assert.match(stream,/prepare_sources:'Подготовка исходников'/);
 assert.match(stream,/state==='pending'\) result\.push/);
 assert.match(stream,/data-op="resume"/);
 assert.match(stream,/if \(!p \|\| !p\.updated_at\)/);
 assert.match(app,/\/api\/jobs\//);
 assert.doesNotMatch(stream,/Math\.random\(\).*percent/);
});

test('4.64.0 player uses real HLS/quality evidence and links to the recovery passport',()=>{
 const player=read('player_ui.js'),html=read('index.html');
 assert.match(player,/api\('\/api\/recovery\/passport\?/);
 assert.match(player,/capturePassport\?\.missing_segments/);
 assert.match(player,/damaged_intervals/);
 assert.match(html,/id="playerIntegrityStatus"/);
 assert.match(html,/id="playerGapTicks"/);
});
