import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const app=readFileSync('internal/webui/static/app.js','utf8');

test('4.61 source details show actual HLS split causes instead of inventing a 3.2 GB limit',()=>{
  for (const reason of ['filtered_ad_gap','hls_discontinuity','fmp4_init_changed','container_changed','missing_hls_segment']){
    assert.match(app,new RegExp(reason));
  }
  assert.match(app,/f\.boundary_reason/);
  assert.match(app,/escapeHtml\(hlsBoundaryLabels\[f\.boundary_reason\]\|\|f\.boundary_reason\)/);
  assert.match(app,/hlsBoundary\(f\)/);
});
