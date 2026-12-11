import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';
const base = new URL('../../internal/webui/static/', import.meta.url);
const load = file => readFileSync(new URL(file, base), 'utf8');
const html = load('index.html'), player = load('player_ui.js'), css = load('player_ui.css');
function mapping(){
  const context = {window:{}};
  vm.runInNewContext(load('capture_timeline_math.js'),context);
  return context.window.JeyvoTimelineMath;
}

test('4.30 piecewise HLS sync maps before and after missing bytes, without imaginary footage', () => {
  const timeline = mapping();
  const points = [{at_seconds:0,chat_seconds:1}, {at_seconds:2,chat_seconds:11}, {at_seconds:180,chat_seconds:189}];
  assert.equal(timeline.offsetAt(points, 0), 1);
  assert.equal(timeline.offsetAt(points, 1.99), 1);
  assert.equal(timeline.offsetAt(points, 2), 9);
  assert.equal(timeline.offsetAt(points, 179.9), 9);
  assert.ok(Math.abs(timeline.videoAtChat(points, 2.8) - 1.8) < 1e-9);
  assert.equal(timeline.videoAtChat(points, 7), 2, 'missing interval should snap to first available frame');
  assert.equal(timeline.videoAtChat(points, 11), 2);
  assert.equal(timeline.videoAtChat(points, 16), 7);
  assert.equal(timeline.videoAtChat(points, -1), 0);
  assert.equal(timeline.videoAtChat([], 10), 10);
  assert.equal(timeline.offsetAt([], 10), 0);
});

test('4.30 VOD UI exposes non-destructive gap map with disableable automatic sync', () => {
  for (const id of ['playerGapTicks','playerGapPanel','playerGapList','playerGapSummary','playerGapNote','playerAutoSync','playerAutoSyncStatus']) {
    assert.ok(html.includes(`id="${id}"`),id);
  }
  assert.match(html,/defer src="\/capture_timeline_math.js"/);
  assert.match(css,/\.jv-player-gap-ticks/);
  assert.match(player,/recordURL\(id\) \+ '\/capture-timeline'/);
  assert.match(player,/captureTimeline\?\.auto_sync/);
  assert.match(player,/selectedQuality !== 'original'/);
  assert.match(player,/math|Math\.abs\(file - captured\)/);
  assert.match(player,/lastRequestedTime=-Infinity;\s*void refreshWindow\(true\)/);
  assert.match(player,/window\.JeyvoTimelineMath\.offsetAt/);
  assert.match(player,/window\.JeyvoTimelineMath\.videoAtChat/);
  assert.match(player,/renderCaptureTimeline\(\)/);
  assert.match(player,/playerGapTicks/);
});
