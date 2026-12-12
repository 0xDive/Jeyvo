import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const dir = new URL('../../internal/webui/static/', import.meta.url);
const html = fs.readFileSync(new URL('index.html', dir), 'utf8');
const js = fs.readFileSync(new URL('app.js', dir), 'utf8');
const css = fs.readFileSync(new URL('styles.css', dir), 'utf8');
const layoutScript = fs.existsSync(new URL('layout.js', dir)) ? fs.readFileSync(new URL('layout.js', dir), 'utf8') : '';

function helpers() {
  const context = {window: {}};
  vm.runInNewContext(layoutScript, context, {filename:'layout.js'});
  return context.window.JeyvoLayout;
}

test('controls for sidebar size are only in the sidebar, not in settings', () => {
  for (const id of ['sidebarWidthInput', 'sidebarWidthLabel', 'sidebarCollapseSetting', 'sidebarReset']) {
    assert.doesNotMatch(html, new RegExp(`id="${id}"`), `Duplicate settings control ${id}`);
    assert.doesNotMatch(js, new RegExp(`\\$\\('${id}'\\)`), `JS still depends on duplicate ${id}`);
  }
  assert.match(html, /id="sidebarToggle"/);
  assert.match(html, /id="sidebarResize"/);
  assert.match(html, /id="themeSelect"/);
});

test('sidebar dragging clamps at limits and never implicitly collapses', () => {
  const {widthFromDrag, clampWidth, MIN_WIDTH, MAX_WIDTH} = helpers();
  assert.equal(clampWidth(90), MIN_WIDTH);
  assert.equal(clampWidth(999), MAX_WIDTH);
  assert.equal(clampWidth(262), 262);
  assert.equal(clampWidth('bad'), 220);
  assert.equal(widthFromDrag(290, 450, -2000), MIN_WIDTH);
  assert.equal(widthFromDrag(290, 450, 9000), MAX_WIDTH);
  assert.equal(widthFromDrag(290, 450, 470), 310);
  assert.match(js, /widthFromDrag\(/);
  assert.match(css, /data-sidebar-collapsed="true"[^\n]*\.sidebar-resize\s*\{/);
});

test('settings navigation preserves separate sections and exposes active tab for accessibility', () => {
  const {activeSettingsSection} = helpers();
  const sections = [
    {id:'settings-appearance', top:-750},
    {id:'settings-files', top:80},
    {id:'settings-twitch', top:860}
  ];
  assert.equal(activeSettingsSection(sections, 185, false),'settings-files');
  assert.equal(activeSettingsSection(sections, 185, true),'settings-twitch');
  assert.equal(activeSettingsSection(sections, 20, false),'settings-appearance');
  assert.match(js, /setActiveSettingsSection\(/);
  assert.match(js, /section.hidden = section.id !== sectionID/);
  assert.match(js, /aria-controls/);
  assert.match(js, /role', 'tabpanel'/);
  assert.match(js, /aria-current/);
  assert.match(css, /\.settings-index button\.active/);
  const theme = fs.readFileSync(new URL('interface.css', dir), 'utf8');
  assert.match(theme, /\.nav-link\.active\s*\{[^}]*color: var\(--text\)[^}]*background: var\(--panel2\)/);
});
