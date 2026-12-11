import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

const ui = new URL('../../internal/webui/static/', import.meta.url);
const html = readFileSync(new URL('index.html', ui), 'utf8');
const css = readFileSync(new URL('design_unslop.css', ui), 'utf8');
const app = readFileSync(new URL('app.js', ui), 'utf8');
const prefs = readFileSync(new URL('prefs.js', ui), 'utf8');
function cssBlock(selector) {
  const start = css.indexOf(selector);
  assert.ok(start >= 0, `missing CSS selector ${selector}`);
  const left = css.indexOf('{', start);
  const right = css.indexOf('}', left);
  return css.slice(left + 1, right);
}
function rgb(hex) {
  return hex.slice(1).match(/.{2}/g).map(v => parseInt(v, 16) / 255).map(x =>
    x <= 0.04045 ? x / 12.92 : ((x + 0.055) / 1.055) ** 2.4);
}
function contrast(a, b) {
  const lum = hex => rgb(hex).reduce((sum, x, i) => sum + x * [0.2126, 0.7152, 0.0722][i], 0);
  const [l1, l2] = [lum(a), lum(b)].sort((x, y) => y - x);
  return (l1 + 0.05) / (l2 + 0.05);
}

test('new design sheet is last, with no extra CDN scripts, and keeps app IDs', () => {
  assert.match(html, /<link rel="stylesheet" href="\/design_unslop\.css">/);
  assert.ok(html.indexOf('/design_unslop.css') > html.indexOf('/sidebar_icons.css'));
  for (const id of ['appSidebar', 'workspaceThemeToggle', 'workspaceDensityToggle',
      'view-overview', 'view-channels', 'view-library', 'view-processing', 'view-monitor',
      'view-settings', 'liveRows', 'recentRecords', 'newChannel']) {
    assert.ok(html.includes(`id="${id}"`), id);
  }
  assert.doesNotMatch(html, /<script[^>]+src="https?:\/\//);
});

test('graphite and light accents meet accessible contrast', () => {
  assert.ok(contrast('#e7b852', '#22201b') >= 4.5, 'amber primary on graphite');
  assert.ok(contrast('#885919', '#ffffff') >= 4.5, 'amber on light surface');
  assert.ok(contrast('#969791', '#171819') >= 4.5, 'muted text on graphite');
  assert.ok(contrast('#686b65', '#faf9f6') >= 4.5, 'muted text on light surface');
});

test('theme choices, mobile drawer and reduced-motion remain supported', () => {
  for (const theme of ['graphite', 'graphite-light', 'dark', 'light', 'everforest-dark',
    'everforest-light', 'gruvbox-dark', 'gruvbox-light', 'nord', 'nord-light',
    'catppuccin', 'catppuccin-light', 'tokyo-night', 'tokyo-night-light']) {
    assert.ok(html.includes(`value="${theme}"`), `theme ${theme}`);
  }
  assert.ok(css.includes('@media (prefers-color-scheme: light)'));
  assert.ok(css.includes('@media (prefers-reduced-motion: reduce)'));
  assert.ok(css.includes('.mobile-nav-toggle { display: none; }'));
  assert.ok(css.includes('.mobile-nav-toggle { display: inline-flex; }'));
  assert.ok(prefs.includes('clampWidth(width || 252)'));
});

test('recording overview shows only real capture bytes, not a fake progress', () => {
  assert.ok(app.includes('const captured = Number(ch.runtime?.bytes)'));
  assert.ok(app.includes('live && Number.isFinite(captured) && captured > 0'));
  assert.ok(app.includes('${escapeHtml(platform)}${captureNote}'));
});

test('header controls use unified inline SVG, not unrelated unicode glyphs', () => {
  for (const id of ['mobileNavToggle', 'workspaceDensityToggle', 'workspaceThemeToggle',
    'channelViewTable', 'channelViewCards']) {
    const node = html.match(new RegExp(`<button\\b[^>]*id="${id}"[^>]*>[\\s\\S]*?<\\/button>`));
    assert.ok(node, `button ${id}`);
    assert.match(node[0], /<svg class="chrome-icon"/);
  }
  assert.ok(cssBlock('.sidebar .nav-link svg.nav-glyph').includes('stroke-width: 1.5'));
});

test('tablet settings and theme thumbnails use the new visual system', () => {
  assert.match(css, /@media \(min-width: 651px\) and \(max-width: 960px\)/);
  assert.match(css, /#view-settings \.settings-layout \{ display: flex; flex-direction: column/);
  assert.match(css, /\.workspace-search-trigger > span, \.workspace-search-trigger kbd \{ display: none; \}/);
  for (const part of ['.jv-theme-option[data-theme-choice="graphite"]',
      '.jv-theme-option[data-theme-choice="graphite-light"]']) {
    assert.ok(css.includes(part), part);
  }
  assert.match(css, /--tp-accent: #e7b852/);
  assert.match(css, /--tp-accent: #885919/);
});
