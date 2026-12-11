import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const player = fs.readFileSync(new URL('../../internal/webui/static/player_ui.js', import.meta.url), 'utf8');
const fragment = player.match(/  async function dvrHLSRuntime\(\)\{[\s\S]*?\n  \}\n  function dvrGoLive/);
assert.ok(fragment, 'continuous DVR runtime must exist');
const runtimeSource = fragment[0].slice(0, fragment[0].lastIndexOf('  function dvrGoLive'));

function fixture({native = false, mse = false, installed = false} = {}) {
  const scripts = [];
  const fake = {
    video: {canPlayType:()=>native?'probably':''},
    window: {MediaSource: mse ? {} : null, Hls: installed ? {isSupported:()=>true} : null},
    document: {createElement:()=>({remove(){}}), head: {append(el){scripts.push(el);queueMicrotask(()=>el.onerror?.());}}},
    setTimeout, clearTimeout, dvrHLSLoad: null,
  };
  vm.runInNewContext(runtimeSource, fake);
  return {scripts, run:()=>fake.dvrHLSRuntime()};
}

test('4.52 native browser HLS never fetches external JavaScript', async()=>{
  const f=fixture({native:true});
  assert.equal(await f.run(),'native');
  assert.equal(f.scripts.length,0);
});

test('4.52 preloaded Hls.js uses MSE without restarting player or loading CDN', async()=>{
  const f=fixture({mse:true,installed:true});
  assert.equal(await f.run(),'mse');
  assert.equal(f.scripts.length,0);
});

test('4.52 missing HLS support or offline CDN cleanly selects MP4 fallback', async()=>{
  const legacy=fixture();
  assert.equal(await legacy.run(),'');
  assert.equal(legacy.scripts.length,0);
  const offline=fixture({mse:true});
  assert.equal(await offline.run(),'');
  assert.equal(offline.scripts.length,1);
  assert.equal(offline.scripts[0].src,'https://cdn.jsdelivr.net/npm/hls.js@1.7.3/dist/hls.light.min.js');
  assert.equal(offline.scripts[0].referrerPolicy,'no-referrer');
});

test('4.52 HLS seekable window advances while the player stays attached',()=>{
  const m=player.match(/  function dvrSeekBounds\(\)\{[\s\S]*?\n  \}\n  const dvrRangeStart/);
  assert.ok(m);
  const seekable={length:1,start:()=>27,end:()=>87};
  const ctx={video:{seekable},dvrContinuous:true};
  vm.runInNewContext(m[0].slice(0,m[0].lastIndexOf('  const dvrRangeStart'))+'\nthis.getBounds=dvrSeekBounds;',ctx);
  assert.equal(ctx.getBounds().start,27);
  assert.equal(ctx.getBounds().end,87);
  seekable.start=()=>46;seekable.end=()=>110;
  assert.equal(ctx.getBounds().start,46);
  assert.equal(ctx.getBounds().end,110);
});

test('4.52 HLS fatal media recovery is bounded and active recording never marks finished MP4 corrupt',()=>{
  assert.match(player,/dvrMediaRecoveries\+\+ < 2/);
  assert.match(player,/if\(dvrMode\)\{[\s\S]*?dvrStreamingUnavailable=true;stopDVRStreaming\(\);[\s\S]*?return;[\s\S]*?reportPlaybackIssue\('media_error'\)/);
});
