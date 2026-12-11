import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const file = name => readFileSync(new URL('../../internal/webui/static/'+name,import.meta.url),'utf8');
const html = file('index.html'), js = file('app.js'), css = file('styles.css');
test('remote mode is optional, separate in settings and has no insecure default',()=>{
  assert.match(html,/data-settings-target="settings-access"/);
  assert.match(html,/<option value="local">Только этот компьютер/);
  for(const id of ['remoteAccessMode','remoteAccessPort','remoteAccessOrigin','remoteTailscaleIP',
      'remoteKeyRotate','remoteKeyRevoke','remoteKeyValue','remoteKeyCopy','remoteAccessStatus'])
    assert.match(html,new RegExp(`id="${id}"`));
  assert.match(html,/Cloudflare Tunnel \/ Tailscale Serve/);
  assert.match(html,/Tailscale · прямое подключение/);
  assert.doesNotMatch(html,/style="/);
});
test('access settings use protected API, keep key out of application state',()=>{
  assert.match(js,/remote_access_mode: \$\('remoteAccessMode'\)\.value/);
  assert.match(js,/remote_access_origin: \$\('remoteAccessOrigin'\)\.value\.trim\(\)/);
  assert.match(js,/remote_access_port: Number\(\$\('remoteAccessPort'\)\.value\)/);
  assert.match(js,/api\('\/api\/access\/key\/rotate', 'POST', \{\}\)/);
  assert.match(js,/api\('\/api\/access\/key\/revoke', 'POST', \{\}\)/);
  assert.match(js,/navigator\.clipboard\.writeText\(\$\('remoteKeyValue'\)\.value\)/);
  assert.doesNotMatch(js,/localStorage\.setItem\([^\n]*remoteKey/i);
  assert.doesNotMatch(js,/location\.href\s*=\s*[^\n]*remoteKey/i);
  assert.match(js,/window\.location\.hostname/);
  assert.match(css,/\.remote-access-key-box/);
});
