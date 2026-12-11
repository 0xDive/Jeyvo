import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';

const html=readFileSync(new URL('../../internal/webui/static/index.html',import.meta.url),'utf8');
const app=readFileSync(new URL('../../internal/webui/static/app.js',import.meta.url),'utf8');
const monitor=readFileSync(new URL('../../internal/webui/static/monitor_ui.js',import.meta.url),'utf8');

test('the record diagnostic tab provides a record-scoped ZIP export',()=>{
  assert.match(html,/id="recordDiagnosticExport"[^>]*download="jeyvo-record-diagnostics.zip"/);
  assert.match(app,/recordDiagnosticExport.*\/api\/monitor\/record-report\?record_id=/);
});
test('journal can isolate FFmpeg and FFprobe events',()=>{
  assert.match(html,/<option value="ffmpeg">FFmpeg<\/option>/);
  assert.match(html,/<option value="ffprobe">FFprobe<\/option>/);
  assert.match(monitor,/ffprobe:'FFprobe'/);
});
