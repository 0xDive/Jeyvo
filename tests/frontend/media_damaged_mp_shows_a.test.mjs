import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const read = name => readFileSync(new URL('../../internal/webui/static/'+name, import.meta.url), 'utf8');
const app=read('app.js'), html=read('index.html'), css=read('styles.css');
test('damaged MP4 shows a first-class repair action',()=>{
  assert.match(html,/id="recordRepairPrimary"[^>]+>Пересобрать запись/);
  assert.match(html,/id="recordRecoveryHelp"/);
  assert.match(app,/const singleMP4=.*mp4\|mov/);
  assert.match(app,/requiresRepair=singleMP4 && recordState==='failed'/);
  assert.match(app,/recordRecoveryFold'\)\.open = showRecoveryPanel/);
  assert.match(app,/recordTask\('\/recover',\{encoder:/);
});
test('MP4 repair offers safe copy, CPU H.264 and supported GPU H.264 only',()=>{
  assert.match(app,/\['auto','copy','libx264','h264_nvenc','h264_videotoolbox'\]\.includes\(option\.value\)/);
  assert.match(html,/H\.264 CPU · спасение кадров \(с потерями\)/);
  assert.match(html,/Исходный MP4 и сохранённые части никогда не перезаписываются/);
  assert.match(app,/repairedPartial \? 'Сохранившаяся часть видео восстановлена/);
  assert.match(app,/refreshRecoveryGPU\(r.id,singleMP4\)/);
  assert.match(app,/recordRecoveryFold'\)\.hidden=!showRecoveryPanel/);
  assert.match(css,/\.record-recovery-message/);
});
