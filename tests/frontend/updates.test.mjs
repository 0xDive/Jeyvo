import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
const path = new URL('../../internal/webui/static/',import.meta.url);
const read = name => fs.readFileSync(new URL(name,path),'utf8');

test('updates have a local-only settings tab with a genuine install workflow', () => {
 const html = read('index.html');
 const script = read('updates_ui.js');
 const app = read('app.js');
 assert.match(html,/data-settings-target="settings-updates"/);
 for(const id of ['updateCurrent','updateLatest','updateEdition','updateStatus','updateProgress','updateCheck','updateDownload','updateInstall','updateReleaseLink','updateAutoDownload','updateSaveArchive'])
   assert.match(html,new RegExp(`id="${id}"`),id);
 assert.match(html,/src="\/updates_ui\.js"/);
 assert.match(html,/href="\/api\/updates\/file"/);
 assert.match(app,/sectionID === 'settings-updates'/);
 for(const api of ['/api/updates','check','download','install','preferences']) assert.ok(script.includes(api),api);
 assert.match(script,/install_safe/);
 assert.match(script,/window\.confirm/);
 assert.doesNotMatch(script,/innerHTML|insertAdjacentHTML|eval\(/);
});
