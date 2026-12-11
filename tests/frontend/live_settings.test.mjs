import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const base = new URL('../../internal/webui/static/', import.meta.url);
const html = readFileSync(new URL('index.html',base),'utf8');
const app = readFileSync(new URL('app.js',base),'utf8');

test('4.40.5 channel chat can be enabled while HLS capture continues',()=>{
  assert.match(html, /Чат включается или выключается сразу, даже посреди записи/);
  assert.match(html, /Сохраняются только сообщения после включения/);
  assert.match(app,/chat_enabled: \$\('channelChatEnabled'\)\.checked/);
  assert.match(app,/Сохранено\. Запись продолжается|Настройки сохранены без перезапуска записи/);
});
