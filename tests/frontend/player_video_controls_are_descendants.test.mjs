import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';
const read = n => readFileSync(new URL('../../internal/webui/static/'+n,import.meta.url),'utf8');
const html=read('index.html'),player=read('player_ui.js'),css=read('player_ui.css'),app=read('app.js');

test('4.35 video controls are descendants of fullscreen stage and can be collapsed with chat independently',()=>{
  const begin=html.indexOf('<div id="playerStage"');
  const end=html.indexOf('</section>', begin);
  const stage=html.slice(begin,end);
  for(const id of ['videoPlayer','playerSeek','playerVolume','playerQuality','playerSpeed','playerFullscreen']) {
    assert.ok(stage.includes(`id="${id}"`),`${id} must stay inside fullscreen element`);
  }
  assert.match(player, /el\('playerFullscreen'\)\.addEventListener\('click',toggleFullscreen\)/);
  assert.match(player, /classList\.toggle\('jv-player-chat-collapsed', !visible\)/);
  assert.match(player, /classList\.toggle\('jv-player-theater'\)/);
  assert.match(css,/\.jv-player-controls\{position:absolute;inset:auto 0 0/);
  assert.match(css,/@media \(min-width:781px\) and \(max-width:1180px\)/);
});

test('4.35 chat peaks can never silently seek to end of a shorter MP4',()=>{
  assert.match(player,/function chatMomentPlayable\(second\)/);
  assert.match(player,/const playable = points\.filter\(p => chatMomentPlayable\(n\(p\.at_seconds\)\)\)/);
  assert.match(player,/seekToChatMoment\(m\.at_seconds\)/);
  assert.match(player,/seekToChatMoment\(p\.at_seconds\)/);
  assert.match(player,/Открой синхронизацию чата и настрой смещение вручную/);
  assert.match(html,/id="playerAlignChat"/);
  assert.match(html,/id="playerChatCoverage"/);
});

test('4.35 recovery statuses distinguish complete, partial, failed, and mere timeline mismatch',()=>{
  const start=app.indexOf('function recordDurationDrift(');
  const end=app.indexOf('function toast(',start);
  assert.ok(start>0 && end>start);
  const ctx=vm.createContext({});
  vm.runInContext(app.slice(start,end),ctx);
  const base={duration_seconds:7200, verification:{status:'verified',duration_seconds:300},files:[{path:'F:\\Streams\\stream.mp4'}]};
  assert.equal(ctx.recordRecoveryState(base),'timeline_mismatch');
  assert.equal(ctx.recordNeedsRepair(base),false,'clock mismatch alone is not a corrupted MP4');
  const repaired={...base, files:[{path:'F:\\Streams\\stream - repaired.mp4'}], source_files:[{path:'F:\\Streams\\stream.mp4'}]};
  assert.equal(ctx.recordRecoveryState(repaired),'partial');
  assert.equal(ctx.recordNeedsRepair(repaired),false,'verified partial salvage is not a failed repair');
  assert.equal(ctx.recordRecoveryState({...repaired, recovery_partial:true, verification:{status:'verified',duration_seconds:7200}}),'partial');
  assert.equal(ctx.recordRecoveryState({...repaired, duration_seconds:300}),'recovered');
  assert.equal(ctx.recordNeedsRepair({...repaired,verification:{status:'failed',duration_seconds:300}}),true);
  assert.equal(ctx.recordHasRecoveredOutput({...base,source_files:[{path:'part01.ts'}]}),false,'raw sources are not proof of repair');
});
