import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const base = new URL('../../internal/webui/static/', import.meta.url);
const read = name => readFileSync(new URL(name, base), 'utf8');
const app = read('app.js');
const css = read('recording_pages.css');

test('record detail recognizes already restored outputs and renames the recovery panel',()=>{
  assert.match(app,/function recordHasRecoveredOutput/);
  assert.match(app,/function recordRecoveryHealthy/);
  assert.match(app,/dataset\.title = repairedHealthy \? 'Восстановлено' : repairedPartial \? 'Восстановлено частично'/);
  assert.match(app,/recordRecoveryRow'\)\.hidden\s*=\s*!recoverable \|\| repairedAny/);
  assert.match(app,/recordRepair'\)\.hidden = !showRecoveryPanel \|\| repairedAny/);
});

test('recording_pages styles use dynamic recovery title and a success state',()=>{
  assert.match(css,/#recordRecoveryFold:before\{content:attr\(data-title\)/);
  assert.match(css,/sw24-recovery-complete:before/);
});
