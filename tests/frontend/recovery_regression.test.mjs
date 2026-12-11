import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
const base = new URL('../../internal/webui/static/', import.meta.url);
const html = fs.readFileSync(new URL('index.html', base), 'utf8');
const monitor = fs.readFileSync(new URL('monitor_ui.js', base), 'utf8');
const app = fs.readFileSync(new URL('app.js', base), 'utf8');

test('Восстановление видно в журнале и подробностях выбранного канала', () => {
  assert.match(html, /<option value="recovery">Восстановление<\/option>/);
  assert.match(monitor, /recovery:'Восстановление'/);
  for (const name of ['r.segment_retries', 'r.recovered_segments', 'r.retry_streak', 'r.next_retry_at']) {
    assert.ok(monitor.includes(name), `missing real runtime field ${name}`);
  }
  assert.match(monitor, /timeStamp\(r\.next_retry_at\)/);
});

test('Статистика перезапусков и восстановленных сегментов показывается в медиатеке', () => {
  for (const name of ['r.reconnects', 'r.segment_retries', 'r.recovered_segments']) {
    assert.ok(app.includes(name), `missing recording field ${name}`);
  }
  assert.match(monitor, /escapeHtml\(value\)/);
});
