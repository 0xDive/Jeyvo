import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const read = name => readFileSync(new URL('../../internal/webui/static/' + name, import.meta.url), 'utf8');
const html = read('index.html'), css=read('player_ui.css'),js=read('player_ui.js');

test('4.36 layout: player first, title directly below and activity after, with independent docked replay chat',()=>{
 const stage=html.indexOf('id="playerStage"');
 const title=html.indexOf('id="videoDialogTitle"');
 const diagnostics=html.indexOf('id="playerDiagnostics"');
 const activity=html.indexOf('id="playerActivityChart"');
 assert.ok(stage>0 && title>stage && diagnostics>title && activity>diagnostics);
 assert.match(html,/class="jv-player-stream-info"/);
 assert.match(css,/\.jv-player-stage\{display:block;position:relative;isolation:isolate;width:100%;height:auto;max-height:none/);
 assert.match(css,/aspect-ratio:var\(--jv-player-ratio,16 \/ 9\)/);
 assert.match(css,/\.jv-player-chat\{position:sticky;top:56px;height:calc\(100dvh - 126px\)/);
 assert.match(css,/@media\(max-width:800px\)\{[\s\S]*?\.jv-player-main\{display:contents\}/);
 assert.match(js,/video\.videoWidth \/ video\.videoHeight/);
 assert.match(js,/setProperty\('--jv-player-ratio'/);
});

test('4.36 replay: Twitch graphics come from scoped badge catalog and only same-origin validated asset IDs',()=>{
 assert.match(js,/function loadBadges\(id, run\)/);
 assert.match(js,/recordURL\(id\) \+ '\/badges'/);
 assert.match(js,/img\.src = '\/api\/badges\/' \+ artwork\.image_id/);
 assert.match(js,/img\.addEventListener\('error', \(\) => \{/);
 assert.match(css,/\.jv-player-chat-badge-image\{height:17px/);
 assert.match(html,/class="jv-player-emote-settings jv-player-chat-settings-section"/);
});
