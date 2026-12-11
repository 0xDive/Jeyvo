import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

const ui = readFileSync(new URL('../../internal/webui/static/index.html', import.meta.url), 'utf8');
const app = readFileSync(new URL('../../internal/webui/static/app.js', import.meta.url), 'utf8');
const shell = readFileSync(new URL('../../internal/webui/static/recording_pages.js', import.meta.url), 'utf8');

test('4.34: auto is a usable repair mode and profiles are sent to the server', () => {
  assert.match(ui, /id="recordRecoveryEncoder"[\s\S]*?<option value="auto"/);
  for (const id of ['recordRepairProfile', 'recordRepairHWDecode', 'encodeProfile', 'hardwareDecode']) {
    assert.match(ui, new RegExp('id="' + id + '"'));
  }
  assert.match(app, /recordTask\('\/recover',\{encoder:\$\('recordRecoveryEncoder'\)\.value,profile:/);
  assert.match(app, /hardware_decode:\$\('recordRepairHWDecode'\)\.checked/);
  assert.match(app, /encode_profile:\s*\$\('encodeProfile'\)\.value/);
});

test('4.34: progress distinguishes a real ETA from unknown duration', () => {
  assert.match(shell, /Number\(p\.eta_seconds\)>0 && Number\(p\.duration_seconds\)>0/);
  assert.match(shell, /Number\(p\.duration_seconds\)>0/);
  assert.match(shell, /<progress max="100"/);
  assert.match(shell, /'total_seconds','percent','eta_seconds'/);
});
