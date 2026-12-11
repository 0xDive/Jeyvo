import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const dir=new URL('../../internal/webui/static/',import.meta.url);
const html=readFileSync(new URL('index.html',dir),'utf8');
const app=readFileSync(new URL('app.js',dir),'utf8');
const css=readFileSync(new URL('styles.css',dir),'utf8');
test('Telegram settings have explicit per-event rules and limits',()=>{
 for(const id of ['notifyStart','notifyEnd','notifyReconnect','notifyRecovery','notifyMissing','notifyDisk','notifyProcessing','notifyProbe','notifyCooldown','notifyDiskGB'])
   assert.ok(html.includes(`id="${id}"`), id);
 assert.match(html,/id="alertHistoryRows"/);
 assert.match(html,/id="refreshAlerts"/);
 assert.match(css,/\.alerts-rules-grid/);
});
test('alert preferences are saved as a complete, bounded nested config',()=>{
 for(const field of ['start','end','reconnect','recovery','missing_segments','disk_low','processing','probe_errors','cooldown_minutes','disk_alert_gb'])
   assert.match(app,new RegExp(`${field}:`));
 assert.match(app,/notification_rules: \{/);
 assert.match(app,/rules = s\.notification_rules/);
});
test('notification history is read-only and escaped; storage navigation stays usable',()=>{
 assert.match(app,/api\('\/api\/alerts'\)/);
 assert.match(app,/escapeHtml\(alertKinds\[item\.kind\]/);
 assert.match(app,/escapeHtml\(name\)/);
 assert.match(app,/escapeHtml\(status\)/);
 assert.match(app,/storage', 'system', 'settings', 'watch'\]\.includes\(name\)/);
 assert.doesNotMatch(app,/item\.body/);
});
