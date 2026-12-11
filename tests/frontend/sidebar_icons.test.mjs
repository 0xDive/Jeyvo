import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
const root = new URL('../../internal/webui/static/', import.meta.url);
const html = fs.readFileSync(new URL('index.html',root),'utf8');
const css = fs.readFileSync(new URL('sidebar_icons.css',root),'utf8');
const expected = [
  ['overview','layout-dashboard'],['channels','radio-tower'],['library','film'],
  ['search','message-square-search'],['import','download'],['processing','workflow'],
  ['monitor','activity'],['analytics','chart-column-increasing'],['activity','scroll-text'],
  ['integrity','shield-check'],['storage','hard-drive'],
  ['settings','sliders-horizontal'],
];

test('all menu sections have distinct locally embedded vector glyphs', () => {
  assert.match(html, /href="\/sidebar_icons\.css"/);
  assert.equal((html.match(/class="nav-glyph" data-icon=/g) || []).length,expected.length);
  assert.equal(new Set(expected.map(([,icon])=>icon)).size,expected.length);
  for (const [view,icon] of expected) {
    const button = html.match(new RegExp(`<button class="nav-link(?: active)?"[^>]*data-view="${view}"[^>]*>([\\s\\S]*?)<\\/button>`));
    assert.ok(button,`menu ${view} missing`);
    assert.match(button[1],new RegExp(`<svg class="nav-glyph" data-icon="${icon}"[^>]*viewBox="0 0 24 24"[^>]*aria-hidden="true"`));
    assert.match(button[1], /<\/svg>/);
    assert.match(button[1], /class="nav-label"/);
  }
  assert.doesNotMatch(html, /<span class="nav-glyph/);
});

test('icons inherit colors from theme, without images or third-party requests', () => {
  assert.match(css, /color: var\(--muted\)/);
  assert.match(css, /color: var\(--accent\)/);
  assert.match(css, /color: var\(--text\)/);
  assert.match(css, /18px/);
  assert.doesNotMatch(css, /url\(|https?:\/\//);
  assert.doesNotMatch(html, /<script[^>]+(?:lucide|iconify)/i);
});
