import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const read = name => readFileSync(new URL('../../internal/webui/static/'+name, import.meta.url), 'utf8');
const app = read('app.js');
const ui = read('recording_pages.js');
const css = read('recording_pages.css');
const html = read('index.html');

test('4.60.1 multi-part incomplete recordings expose an actionable rebuild button', () => {
  assert.match(app, /const rebuildFromParts = recoverable && partsCount > 1/);
  assert.match(app, /recordRepairPrimary'\)\.hidden = !recoverable \|\| repairedAny/);
  assert.match(app, /Пересобрать из \$\{partsCount\} частей/);
  assert.match(app, /recordRecoveryFold'\)\.open = showRecoveryPanel/);
  assert.match(ui, /if \(active\) panel\.open = true/);
  assert.match(css, /#recordRecoveryFold>summary\{display:none\}/);
  assert.match(html, /id="recordRepairPrimary"/);
  assert.match(html, /id="recordRepair"/);
});

test('4.60.1 rebuild defaults to stream copy, keeps originals and disables meaningless verification', () => {
  assert.match(app, /recordRecoveryEncoder'\)\.value=rebuildFromParts\?'copy':'auto'/);
  assert.match(app, /Сначала пересоберите части в один файл/);
  assert.match(app, /recordTask\('\/recover',\{encoder:/);
  assert.match(app, /Исходники останутся на месте|исходники останутся на месте/i);
});
