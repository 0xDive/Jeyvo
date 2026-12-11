import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const html = fs.readFileSync(new URL('../../internal/webui/static/index.html', import.meta.url), 'utf8');
const js = fs.readFileSync(new URL('../../internal/webui/static/app.js', import.meta.url), 'utf8');

function model(stats) {
  const scope = {};
  const beforeEvents = js.split("async function refresh()")[0];
  vm.runInNewContext(beforeEvents + '\nglobalThis.model = systemMetricsModel;', scope, {filename:'app.js'});
  return scope.model(stats);
}

test('Обработка и мониторинг доступны напрямую, а устаревшая Система скрыта из меню', () => {
  for (const page of ['overview', 'channels', 'library', 'processing', 'activity', 'monitor', 'settings']) {
    assert.match(html, new RegExp(`data-view="${page}"`), `Нет пункта ${page}`);
    assert.match(html, new RegExp(`id="view-${page}"`), `Нет страницы ${page}`);
  }
  assert.doesNotMatch(html, /data-view="system"/);
  assert.match(html, /id="view-system"/); // internal compatibility only
  assert.match(html, /id="processingJobs"/);
  assert.match(html, /id="sysCPU"/);
  assert.match(html, /id="sysDisk"/);
  assert.match(html, /id="sysQueueFailed"/);
  assert.match(html, /id="sysRecordingRate"/);
  assert.match(html, /id="sysCheckGPU"/);
  assert.doesNotMatch(html, /id="systemStats"/); // Системные показатели больше не одна строка.
});

test('Значения мониторинга берутся из API и имеют точные единицы измерения', () => {
  const info = model({
    cpu_percent: 12.5, cpu_sampled:true, memory_heap_bytes: 1073741824,
    disk_free_bytes: 214748364800, disk_available:true, disk_path:'F:\\Записи',
    recording_bps:1048576, recording_channels:2, goroutines:34, num_cpu:16,
    jobs:{pending:2, running:1, failed:3}, time:'2026-10-14T12:30:00Z'
  });
  assert.equal(info.cpu, '12,5%');
  assert.match(info.memory, /1 ГиБ/);
  assert.match(info.disk, /200 ГиБ/);
  assert.equal(info.diskPath, 'F:\\Записи');
  assert.match(info.speed, /1 МиБ\/с/);
  assert.equal(info.failed, '3');
  assert.equal(info.queueLabel, 'Есть ошибки обработки');
  assert.equal(info.cpuBar, 12.5);
});

test('Недоступность сведений о диске и начальный CPU не маскируются нулями', () => {
  const info = model({cpu_percent:0,cpu_sampled:false,disk_free_bytes:0,disk_available:false,
    jobs:{pending:0,running:0,failed:0}});
  assert.equal(info.cpu, 'Измерение…');
  assert.equal(info.disk, 'Нет данных');
  assert.equal(info.queueLabel, 'Нет ошибок');
});

test('GPU проверяется только по нажатию, а выбранная страница переживает перезагрузку', () => {
  assert.match(js, /sysCheckGPU['"]\)\.addEventListener\('click'/);
  assert.match(js, /window\.location\.hash/);
  assert.doesNotMatch(js, /setInterval\(.*queryGPU/);
});

test('Настройки имеют быстрый переход к основным разделам без длинного поиска по странице', () => {
  for (const id of ['settings-files','settings-twitch','settings-ads','settings-video','settings-channels','settings-telegram']) {
    assert.match(html,new RegExp(`id="${id}"`));
    assert.match(html,new RegExp(`data-settings-target="${id}"`));
  }
});
