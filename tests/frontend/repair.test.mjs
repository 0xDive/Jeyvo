import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const read = name => readFileSync(new URL('../../internal/webui/static/'+name,import.meta.url),'utf8');
const app=read('app.js'),player=read('player_ui.js'),html=read('index.html');
test('browser duration takes priority for seeking and chat length alone never triggers repair',()=>{
  assert.match(player,/if \(native > 0\) return native;/);
  assert.doesNotMatch(player,/chatLast>file\+30/);
  assert.match(player,/playbackFault/);
  assert.match(player,/video\.addEventListener\('error'/);
});
test('MP4 repair GPU options are discoverable and copy is not executed implicitly',()=>{
  assert.match(app,/recordRecoveryEncoder'\)\.value=rebuildFromParts\?'copy':'auto'/);
  assert.match(html,/value="auto">Автоматически/);
  assert.match(app,/JeyvoOpenRecordDetail/);
  assert.match(player,/window\.JeyvoOpenRecordDetail/);
  assert.doesNotMatch(player,/\/recover','POST',\{encoder:'copy'\}/);
  assert.match(html,/id="recordRecoveryEncoder"/);
});
