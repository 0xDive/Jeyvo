import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const base=new URL('../../internal/webui/static/',import.meta.url);
const load=name=>readFileSync(new URL(name,base),'utf8');
const html=load('index.html'),player=load('player_ui.js'),css=load('player_ui.css');

test('4.40.2 chat has a single compact bar and a gear overlay, not duplicate footers',()=>{
 for (const id of ['playerChatSettingsMenu','playerChatSettingsToggle','playerChatSettingsClose','playerChatSearchPanel','playerChatSearchToggle','playerChatTimeMode','playerChatFontSize','playerChatShowColors','playerChatShowBadges','playerChatShowTimestamps']) {
   assert.match(html,new RegExp(`id="${id}"`),id);
 }
 assert.doesNotMatch(html,/class="jv-player-chat-footer"/);
 assert.match(css,/\.jv-player-chat-settings-menu\{position:absolute/);
 assert.match(css,/\.jv-player-chat-settings-menu\[hidden\]\{display:none!important\}/);
 assert.ok(html.indexOf('id="playerChatSettingsMenu"') < html.indexOf('id="playerChatMessages"'));
 assert.match(player,/chatPrefsKey = 'jeyvo.chat.preferences.v1'/);
 assert.match(player,/setChatSettingsOpen\(false,true\)/);
});

test('4.40.2 chat renders official badges, replies, colors and original message safely',()=>{
 assert.match(player,/badgeArtwork\.get\(name \+ '\/' \+ version\)/);
 assert.match(player,/badges\.slice\(0,12\)/);
 assert.match(player,/user\.style\.color = m\.color/);
 assert.match(player,/reply\.className = 'jv-player-chat-reply'/);
 assert.match(player,/fragment\.textContent = ' · ' \+ m\.reply_to_text\.slice\(0,160\)/);
 assert.match(player,/new Date\(message\.timestamp\)/);
 assert.match(player,/localStorage\.setItem\(chatPrefsKey/);
 assert.doesNotMatch(player,/innerHTML\s*=/);
});
