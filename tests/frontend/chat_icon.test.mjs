import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const staticRoot = new URL('../../internal/webui/static/', import.meta.url);
const html=readFileSync(new URL('index.html',staticRoot),'utf8');
const css=readFileSync(new URL('player_ui.css',staticRoot),'utf8');
test('4.40.7 uses a symmetric untransformed gear rather than an offset hand-drawn glyph',()=>{
  const match=html.match(/id="playerChatSettingsToggle"[\s\S]*?<svg\b([^>]*)>([\s\S]*?)<\/svg>/);
  assert.ok(match, 'gear button must contain an SVG');
  assert.doesNotMatch(match[2], /\btransform\s*=/);
  assert.match(match[2], /<circle cx="12" cy="12" r="3"\s*\/>/);
  assert.match(match[1], /viewBox="0 0 24 24"/);
  assert.match(css, /#playerChatSettingsToggle>svg\{/);
});
