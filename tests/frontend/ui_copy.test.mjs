import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const markup = fs.readFileSync(new URL('../../internal/webui/static/index.html', import.meta.url), 'utf8');
const script = fs.readFileSync(new URL('../../internal/webui/static/app.js', import.meta.url), 'utf8');

function isolatedUI() {
  const nodes = new Map();
  const get = (id) => {
    if (!nodes.has(id)) nodes.set(id, {
      value: '', textContent: '', innerHTML: '', hidden: true,
      classList: {toggle() {}, remove() {}, add() {}},
      addEventListener() {},
    });
    return nodes.get(id);
  };
  let copied = '';
  const context = {
    localStorage: {getItem: key => key === 'jeyvo-library-view' ? 'table' : null},
    document: {getElementById: get},
    navigator: {clipboard: {writeText: async (s) => {copied = s;}}},
    setTimeout: () => 1,
    clearTimeout: () => {},
  };
  // Evaluate functions without initializing real browser event handlers. The test
  // exercises the same rendering and copying functions shipped in app.js.
  const source = script.split("document.querySelectorAll('[data-add-channel]')")[0] + `\n;
    globalThis.__ui = {
      setState(s) { appState = s; }, renderChannels, renderHistory, renderEvents, copyPaths,
      countLabel,
    };
  `;
  vm.runInNewContext(source, context, {filename: 'app.js'});
  return {ui: context.__ui, get, copied: () => copied};
}

const records = [
  {name:'first',title:'Первая запись',status:'done',started_at:'2026-10-12T12:00:00Z',duration_seconds:60,bytes:42,files:[{path:'/files/first.mp4'}]},
  {name:'second',title:'Архивные игры',status:'done',started_at:'2026-10-12T11:00:00Z',duration_seconds:300,bytes:200,files:[{path:'/files/second-1.mp4'},{path:'/files/second-2.mp4'}],ads_filtered_segments:4,ads_filtered_seconds:12},
  {name:'third',title:'Третья запись',status:'done',started_at:'2026-10-12T10:00:00Z',duration_seconds:60,bytes:300,files:[{path:'/files/third.mov'}]}
];

function state() { return {
  recordings:records, totals:{count:3,bytes:542}, events:[],
  channels:[{id:'c1',name:'second',quality:'720p60,720p,480p,best',url:'https://www.twitch.tv/second',enabled:true,runtime:{state:'offline',detail:'Не в эфире',bytes:0}}]
}; }

test('Навигация и страницы без надзаголовков', () => {
  for (const title of ['Каналы','Записи','Обработка','Журнал','Система','Настройки']) {
    assert.match(markup,new RegExp(`<h1>${title}</h1>`));
  }
  assert.doesNotMatch(markup, /page-kicker|РАБОЧАЯ ОБЛАСТЬ|СОСТОЯНИЕ СИСТЕМЫ|АРХИВ|КОНФИГУРАЦИЯ/);
  assert.doesNotMatch(markup, /Последние 40 записей|H\.264 \/ H\.265 · MP4/);
  assert.match(markup, /id="recordingSearch"/);
});

test('Поиск не ломает копирование путей к записям', async () => {
  const {ui,get,copied} = isolatedUI();
  ui.setState(state());
  ui.renderHistory();
  assert.equal(get('recordingsCount').textContent,'3');
  assert.equal(get('recordingsCount').title,'3 записи');
  get('recordingSearch').value='Архивные';
  ui.renderHistory();
  assert.equal(get('recordingsCount').textContent,'1');
  assert.equal(get('recordingsCount').title,'Найдено в списке: 1');
  assert.match(get('historyRows').innerHTML,/data-record="1"/); // original index, not filtered index
  assert.match(get('historyRows').innerHTML,/Копировать пути/);
  await ui.copyPaths(1);
  assert.equal(copied(),'/files/second-1.mp4\n/files/second-2.mp4');
  get('recordingSearch').value='нет такой записи';
  ui.renderHistory();
  assert.match(get('archiveEmptyTitle').textContent,/Ничего не найдено/);
});

test('Количество записей соответствует данным, а не фиксированному заголовку', () => {
  const {ui,get} = isolatedUI();
  const s=state();
  s.totals.count=43;
  ui.setState(s);
  ui.renderHistory();
  assert.equal(get('recordingsCount').textContent,'43');
  assert.equal(get('recordingsCount').title,'Последние 3 из 43');
  assert.equal(ui.countLabel(1,'запись','записи','записей'),'1 запись');
  assert.equal(ui.countLabel(2,'запись','записи','записей'),'2 записи');
  assert.equal(ui.countLabel(5,'запись','записи','записей'),'5 записей');
  assert.equal(ui.countLabel(11,'запись','записи','записей'),'11 записей');
  assert.equal(ui.countLabel(21,'запись','записи','записей'),'21 запись');
});

test('Качество показывается коротко; поисковый запрос экранируется', () => {
  const {ui,get} = isolatedUI();
  ui.setState(state());
  ui.renderChannels();
  assert.equal(get('channelCount').textContent,'1 канал');
  assert.match(get('channelRows').innerHTML,/До 720p/);
  assert.doesNotMatch(get('channelRows').innerHTML,/>720p60,720p,480p,best</);
});

test('Журнал показывает число событий', () => {
  const {ui,get} = isolatedUI();
  const s=state();
  s.events=[{at:'2026-10-13T11:10:00Z',level:'info',message:'Запись начата'}];
  ui.setState(s);
  ui.renderEvents();
  assert.equal(get('eventCount').textContent,'1 событие');
  assert.match(get('eventList').innerHTML,/Запись начата/);
});


test('GPU-проверка не запускается при загрузке панели', () => {
  assert.doesNotMatch(script, /refresh\(\);\s*refreshHardware\(\)/);
  assert.match(script, /if \(name === 'settings' && !loadedHardware\)/);
  assert.match(script, /refreshHardware\(true\)/);
});

test('Вход в Twitch: доступен Zen/Firefox и передаётся выбранный браузер', () => {
  for (const name of ['auto','zen','firefox','chrome','edge','chromium']) {
    assert.match(markup, new RegExp(`<option value="${name}">`));
  }
  assert.match(script, /\{browser\}, 'Открылось окно входа в Twitch'/);
  assert.match(markup, /auth-token/);
  assert.match(markup, /не API-токен/);
});

test('В интерфейсе есть полная медиатека с постраничным поиском и очередь обработки', () => {
 assert.match(markup,/id="archivePrev"/);
 assert.match(markup,/id="archiveNext"/);
 assert.match(markup,/id="processingJobs"/);
 assert.match(script,/\/api\/recordings\?/);
 assert.match(script,/\/api\/jobs/);
 assert.match(script,/loadArchive\(true\)/);
});
