import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
const markup = fs.readFileSync(new URL('../../internal/webui/static/index.html', import.meta.url),'utf8');
const js = fs.readFileSync(new URL('../../internal/webui/static/app.js', import.meta.url),'utf8');
const css = fs.readFileSync(new URL('../../internal/webui/static/styles.css', import.meta.url),'utf8');
test('Sidebar can collapse, resize and persist its width',()=>{
 assert.match(markup,/id="sidebarToggle"/);
 assert.match(markup,/id="sidebarResize"/);
 assert.match(js,/localStorage/);
 assert.match(js,/setPointerCapture|pointermove/);
 assert.match(css,/--sidebar-width/);
});
test('Themes include system, light, dark, Everforest, Gruvbox and alternatives',()=>{
 assert.match(markup,/id="themeSelect"/);
 for (const theme of ['system','light','dark','everforest-dark','everforest-light','gruvbox-dark','gruvbox-light','nord','catppuccin']) {
  assert.match(markup,new RegExp(`<option value="${theme}"`));
  if(theme!=='system') assert.match(css,new RegExp(`data-theme="${theme}"`));
 }
 assert.match(js,/matchMedia/);
});
test('Recording delete has separate history and disk modes with explicit confirmation',()=>{
 assert.match(markup,/id="deleteRecordDialog"/);
 assert.match(markup,/value="history"/);
 assert.match(markup,/value="disk"/);
 assert.match(markup,/id="confirmDeleteRecord"/);
 assert.match(js,/api\/recordings\//);
 assert.match(js,/DELETE/);
 assert.match(js,/loadArchive\(true\)/);
});
