import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
const base = new URL('../../internal/webui/static/', import.meta.url);
const read = name => fs.readFileSync(new URL(name, base),'utf8');
const html = read('index.html');
const css = read('styles.css');
const app = read('app.js');
const prefs = read('prefs.js');

test('settings are real independent tabs, keeping all editable controls in a single form',()=>{
  const tabIDs = [...html.matchAll(/data-settings-target="(settings-[a-z]+)"/g)].map(a=>a[1]);
  assert.equal(tabIDs.length,11);
  for (const id of tabIDs) assert.match(html,new RegExp(`class="settings-section" id="${id}"`));
  assert.match(app,/section.hidden = section.id !== sectionID/);
  assert.match(app,/settingsForm'\)\.addEventListener\('invalid'/);
  assert.match(app,/setActiveSettingsSection\(section\.id\)/);
  assert.match(app,/sessionStorage\.setItem\('jeyvo.settingsTab'/);
  assert.match(html, /id="saveSettings"/);
  assert.doesNotMatch(html,/style="/i);
});

test('details dialog is bounded, semantic, and every existing action is retained',()=>{
  assert.match(read('recordings_layout.css'),/width: min\(880px, 100vw - 48px\)/);
  for(const id of ['recordFilesFold','recordDiagnosticFold','recordEncodingFold','recordMarkersFold','recordChatFold','recordRecoveryFold']){
    assert.match(html,new RegExp(`<details class="record-fold" id="${id}"`));
    assert.match(read('recording_pages.js'),new RegExp(`['"]${id}['"]`));
  }
  for(const id of ['recordDetailFiles','recordDetailDiagnostic','recordEncodingPanel','recordRecoveryRow','recordMarkers','recordChat','recordChatSearch','recordStartEncoding','recordRepair','recordVerifyFast','recordVerifyFull','recordDetailPreview','recordChatDownload','recordMarkersExport']){
    assert.match(html,new RegExp(`id="${id}"`));
  }
  assert.match(app,/recordEncodingFold'\)\.hidden = \$\('recordEncodingPanel'\)\.hidden/);
  assert.match(app,/recordRecoveryFold'\)\.hidden=!showRecoveryPanel/);
});

test('theme controls support true light and dark variants for every named family',()=>{
  const lightVariants = ['graphite-light','everforest-light','gruvbox-light','nord-light','catppuccin-light','tokyo-night-light'];
  for(const variant of lightVariants){
    assert.ok(html.includes(`<option value="${variant}">`),variant);
    assert.ok(css.includes(`data-theme="${variant}"`),variant);
    assert.ok(prefs.includes(`'${variant}'`),variant);
  }
  assert.match(prefs,/function toggle\(\)/);
  assert.match(read('workspace.js'),/JeyvoAppearance\?\.toggle/);
});
