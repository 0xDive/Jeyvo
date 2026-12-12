import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
const base = new URL('../../internal/webui/static/', import.meta.url);
const html = fs.readFileSync(new URL('index.html', base), 'utf8');
const app = fs.readFileSync(new URL('app.js', base), 'utf8');
const css = fs.readFileSync(new URL('styles.css', base), 'utf8');

const account = html.split('<section class="settings-section" id="settings-twitch"')[1]?.split('<section class="settings-section" id="settings-ads"')[0] || '';
const polling = html.split('<section class="settings-section" id="settings-channels"')[1]?.split('<section class="settings-section" id="settings-automation"')[0] || '';

test('both Twitch connection methods share account tab and keep independent statuses', () => {
  assert.ok(account, 'account category present');
  for(const id of ['twitchAccountBadge', 'twitchBrowserLogin', 'twitchLogout',
    'eventSubState', 'eventSubClientID', 'eventSubConnect', 'eventSubDisconnect',
    'eventSubActivate', 'eventSubCode', 'eventSubCopyCode', 'eventSubDescription']) {
    assert.ok(account.includes(`id="${id}"`), `${id} belongs to Twitch account tab`);
    assert.equal((html.match(new RegExp(`id="${id}"`, 'g')) || []).length, 1, `unique ${id}`);
  }
  assert.match(account, /Запись Twitch \(HLS\)/);
  assert.match(account, /События Twitch \(EventSub\)/);
  assert.match(account, /Запись чата \(IRC\)/);
  assert.match(account, /в гостевом режиме без EventSub/);
  assert.doesNotMatch(html, /Требуется действующий EventSub OAuth/);
  assert.match(account, /Отдельная авторизация Twitch OAuth/);
  assert.match(account, /Подключить EventSub/);
});

test('channel check tab contains only timings and directs to Twitch account', () => {
  for(const id of ['pollInterval', 'endGrace', 'stallTimeout', 'maxUncertain']){
    assert.ok(polling.includes(`id="${id}"`), id);
  }
  assert.doesNotMatch(polling, /eventSubClientID|eventSubConnect|eventSubState/);
  assert.match(polling, /data-settings-jump="settings-twitch"/);
  assert.match(app, /querySelectorAll\('\[data-settings-jump\]'\)/);
  assert.match(app, /setActiveSettingsSection\(btn\.dataset\.settingsJump\)/);
});

test('authorization callbacks and CSS remain compatible with moved controls', () => {
  assert.match(app, /renderEventSubStatus\(\)/);
  assert.match(app, /\$\('eventSubConnect'\)\.addEventListener/);
  assert.match(app, /\$\('eventSubDisconnect'\)\.addEventListener/);
  assert.match(app, /\$\('eventSubCopyCode'\)\.addEventListener/);
  assert.match(css, /\.twitch-connection-heading/);
  assert.match(css, /#settings-twitch \.eventsub-settings/);
  assert.doesNotMatch(html, /style="/);
});
