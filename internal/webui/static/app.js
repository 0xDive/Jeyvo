'use strict';

const $ = (id) => document.getElementById(id);
let appState = null;
let archivePage = null;
let archiveOffset = 0;
let archiveScroll = 0;
let lastArchiveCount;
let archiveSearchTimer;
let archivePageSize = 15;
function archiveDesiredPageSize() {
  const parent = $('libraryRecordsPanel');
  const width = (parent && parent.getBoundingClientRect().width) || Math.max(320, window.innerWidth - 280);
  // Match the 316px minimum poster width and 22px gutter in library_compact.css.
  const columns = Math.max(1, Math.floor((width + 22) / 338));
  return columns >= 4 ? columns * 3 : columns >= 2 ? columns * 4 : 8;
}
function syncArchivePageSize() {
  const desired = archiveDesiredPageSize();
  if (desired === archivePageSize) return false;
  archivePageSize = desired;
  archiveOffset = 0;
  return true;
}
let libraryTab = 'records';
let libraryView = 'grid';
try { if (typeof localStorage !== 'undefined' && localStorage.getItem('jeyvo-library-view') === 'table') libraryView = 'table'; } catch (_) {}
let focusedRecordId = null;
let loadedSettings = false;
let lastAlertFetch = 0;
let loadedHardware = false;
let requestInFlight = false;
let toastTimer;
let currentView = 'library';
let systemRequestInFlight = false;
let systemLastFetch = 0;
const systemRefreshInterval = 10000;
const stateNames = {
  recording: 'Запись', ads: 'Реклама Twitch', connecting: 'Подключение', reconnecting: 'Переподключение',
  checking: 'Проверка', finalizing: 'Обработка файла', offline: 'Не в эфире', paused: 'Отключён',
  error: 'Ошибка', waiting: 'Ожидание', stopped: 'Остановлен', scheduled: 'По расписанию', queued: 'В очереди', cooldown: 'Пауза ошибок'
};
const recordStates = {
  done: 'Сохранена', stopped: 'Остановлена', interrupted: 'Прервана',
  incomplete: 'Записана не полностью', recording: 'Записывается', finalizing: 'Обработка'
};

function platformName(url) {
  try { return new URL(url).hostname.replace(/^www\./, ''); }
  catch (_) { return 'HLS'; }
}

// Presentation only: all values come from /api/system, never guessed or estimated.
function systemMetricsModel(stats) {
  const jobs = stats.jobs || {};
  const failed = Math.max(0, Number(jobs.failed) || 0);
  const pct = Math.max(0, Math.min(100, Number(stats.cpu_percent) || 0));
  const diskAvailable = stats.disk_available === true;
  return {
    cpu: stats.cpu_sampled ? pct.toLocaleString('ru-RU', {maximumFractionDigits: 1}) + '%' : 'Измерение…',
    cpuBar: stats.cpu_sampled ? pct : 0,
    memory: bytes(stats.memory_heap_bytes),
    cores: String(stats.num_cpu ?? '—'),
    goroutines: String(stats.goroutines ?? '—'),
    disk: diskAvailable ? bytes(stats.disk_free_bytes) : 'Нет данных',
    diskPath: stats.disk_path || 'Не задана',
    speed: bytes(stats.recording_bps) + '/с',
    recordingChannels: String(stats.recording_channels ?? 0),
    pending: String(Math.max(0, Number(jobs.pending) || 0)),
    running: String(Math.max(0, Number(jobs.running) || 0)),
    failed: String(failed),
    queueLabel: failed > 0 ? 'Есть ошибки обработки' : 'Нет ошибок',
  };
}

function countLabel(n, one, few, many) {
  const mod10 = n % 10, mod100 = n % 100;
  return `${n} ${mod10 === 1 && mod100 !== 11 ? one : mod10 >= 2 && mod10 <= 4 && (mod100 < 12 || mod100 > 14) ? few : many}`;
}
const qualityLabels = {
  best: 'Лучшее доступное',
  '1080p60,1080p,720p60,720p,best': 'До 1080p',
  '720p60,720p,480p,best': 'До 720p',
  '480p,360p,best': 'До 480p',
  worst: 'Минимальное'
};
function escapeHtml(value) {
  return String(value == null ? '' : value).replace(/[&<>"']/g, (ch) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'
  })[ch]);
}
function bytes(value) {
  const names = ['Б', 'КиБ', 'МиБ', 'ГиБ', 'ТиБ'];
  let size = Math.max(0, Number(value) || 0), i = 0;
  while (size >= 1024 && i < names.length - 1) { size /= 1024; i += 1; }
  return (i === 0 ? size.toFixed(0) : size.toLocaleString('ru-RU', {maximumFractionDigits: 1})) + ' ' + names[i];
}
function duration(sec) {
  const s = Math.max(0, Math.floor(Number(sec) || 0));
  return `${String(Math.floor(s/3600)).padStart(2, '0')}:${String(Math.floor(s/60)%60).padStart(2, '0')}:${String(s%60).padStart(2, '0')}`;
}
function dateTime(s) {
  if (!s) return ['—', ''];
  const d = new Date(s);
  if (Number.isNaN(d.getTime())) return [String(s), ''];
  return [d.toLocaleDateString('ru-RU', {day: '2-digit', month: '2-digit', year: 'numeric'}),
          d.toLocaleTimeString('ru-RU', {hour: '2-digit', minute: '2-digit'})];
}
function age(s) {
  if (!s) return '—';
  return duration((Date.now() - new Date(s).getTime())/1000);
}
function recordDurationDrift(rec) {
  const captured = Number(rec?.duration_seconds) || 0;
  const inFile = Number(rec?.verification?.duration_seconds) || 0;
  return !!(captured && inFile && Math.abs(captured - inFile) > Math.max(2.5, Math.min(15, captured * 0.001)));
}
function recordHasRecoveredOutput(rec) {
  // source_files alone does not prove recovery: capturers also retain raw TS.
  const path = String(rec?.files?.[0]?.path || '');
  return /(?: - repaired|_repaired| - macOS H264| - quicktime-remux| - VOD [0-9]+)\.(mp4|mov)$/i.test(path) ||
    /^(?:Повторная сборка MP4 завершена|Частичное спасение MP4)/i.test(String(rec?.reason || ''));
}
function recordRecoveryState(rec) {
  const repaired = recordHasRecoveredOutput(rec);
  const result = rec?.verification?.status;
  if (result === 'failed') return 'failed';
  if (repaired && result !== 'verified') return 'unverified_repair';
  if (repaired && (rec?.recovery_partial || recordDurationDrift(rec))) return 'partial';
  if (repaired && result === 'verified') return 'recovered';
  if (recordDurationDrift(rec)) return 'timeline_mismatch';
  return result === 'verified' ? 'verified' : 'unverified';
}
function recordRecoveryHealthy(rec) { return recordRecoveryState(rec) === 'recovered'; }
function recordNeedsRepair(rec) { return recordRecoveryState(rec) === 'failed'; }
function toast(message, bad = false) {
  const node = $('toast');
  node.textContent = message;
  node.classList.toggle('error', bad);
  node.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => node.hidden = true, 3700);
}
async function api(path, method = 'GET', payload = undefined, signal = undefined) {
  const options = { method, headers: {}, signal };
  if (payload !== undefined) {
    options.headers['Content-Type'] = 'application/json';
    options.body = JSON.stringify(payload);
  }
  const res = await fetch(path, options);
  let json;
  try { json = await res.json(); } catch (_) { throw new Error('Сервер вернул некорректный ответ'); }
  if (!res.ok) {
    const error = new Error(json.error || json.message || `Ошибка HTTP ${res.status}`);
    error.status = res.status;
    throw error;
  }
  return json;
}
async function refresh() {
  if (requestInFlight || document.hidden) return;
  requestInFlight = true;
  const controller = typeof AbortController !== 'undefined' ? new AbortController() : null;
  const timeout = controller ? setTimeout(() => controller.abort(), 15000) : null;
  try {
    appState = await api('/api/state', 'GET', undefined, controller?.signal);
    $('appVersion').textContent = appState.version || '—';
    const slots = appState.capture_limits || {};
    $('captureLimitStatus').textContent = `${slots.active || 0} записывается · ${slots.queued || 0} ожидает · лимит: ${slots.maximum ? slots.maximum : 'нет'}`;
    if (!loadedSettings) { fillSettings(appState.settings); loadedSettings = true; }
    render();
    if (currentView === 'system' || currentView === 'monitor') loadSystemStats();
    if (currentView === 'monitor') window.JeyvoMonitorUI?.refresh();
    if (currentView === 'analytics') window.JeyvoAnalyticsUI?.refresh();
    if (currentView === 'activity') window.JeyvoMonitorUI?.refreshEvents();
    if (currentView === 'processing') loadJobs();
    if (currentView === 'settings' && Date.now() - lastAlertFetch > 10000) loadAlerts();
    $('lastUpdate').textContent = 'Обновлено в ' + new Date().toLocaleTimeString('ru-RU', {hour:'2-digit', minute:'2-digit'});
    $('sidebarStatusDot').title = $('sidebarStatus').textContent = 'Сервер работает';
    $('sidebarStatusDot').classList.remove('disconnected', 'pending');
    $('workspaceConnectionStatus').classList.remove('disconnected', 'pending');
    $('workspaceConnectionText').textContent = ['localhost','127.0.0.1','::1'].includes(window.location.hostname) ? 'Локальная панель' : 'Удалённая панель';
  } catch (err) {
    $('lastUpdate').textContent = 'Соединение потеряно';
    $('sidebarStatusDot').title = $('sidebarStatus').textContent = 'Нет соединения';
    $('sidebarStatusDot').classList.remove('pending');
    $('sidebarStatusDot').classList.add('disconnected');
    $('workspaceConnectionStatus').classList.remove('pending');
    $('workspaceConnectionStatus').classList.add('disconnected');
    $('workspaceConnectionText').textContent = 'Нет соединения';
    if (!appState) $('channelRows').innerHTML = `<tr><td colspan="5" class="empty">${escapeHtml(err.message)}</td></tr>`;
  } finally {
    if (timeout !== null) clearTimeout(timeout);
    requestInFlight = false;
  }
}
function render() {
  const channels = appState.channels;
  $('navChannelCount').textContent = channels.length;
  // Render only the visible workspace. Hidden tables must not be rebuilt
  // every four seconds: that loses keyboard focus, selection and scroll.
  if (currentView === 'channels') renderChannels();
  // Only refetch when the collection changes. Ordinary status polls must
  // preserve playback progress, keyboard focus and open action menus.
  const count = appState.totals.count;
  if (lastArchiveCount !== undefined && lastArchiveCount !== count && currentView === 'library' &&
      libraryTab === 'records' && archivePage && !archiveHasFilters()) loadArchive();
  lastArchiveCount = count;
  if (currentView === 'activity' && !window.JeyvoMonitorUI?.eventsLoaded) renderEvents();
  if (currentView === 'settings') { renderTwitchAccount(); renderEventSubStatus(); updateRemoteStatus(appState.web_access); }
  window.JeyvoMonitorUI?.updateChannels(channels);
}
// OAuth credentials and an active EventSub WebSocket are independent states.
// Render the server's real subscription status, never guess it from a saved token.
function eventSubViewModel(status = {}) {
  let state = status.connection_state || (status.active ? 'active' : status.pending ? 'authorizing' : status.connected ? 'connecting' : 'disconnected');
  const expected = Math.max(0, Number(status.expected_subscriptions) || 0);
  const subscribed = Math.max(0, Number(status.subscribed) || 0);
  const labels = {
    degraded: 'Требуется внимание', active: 'EventSub подключён', partial: 'Подключён частично',
    reauthorization_required: 'Требуется повторный вход',
    connecting: 'Подключается…', authorizing: 'Ожидает подтверждения',
    waiting_channels: 'Нет включённых Twitch-каналов',
    error: 'Нет соединения', disconnected: 'EventSub отключён'
  };
  const authorized = !!status.connected;
  const needsReauth = status.auth_state === 'reauthorization_required' || state === 'reauthorization_required' || /отклонил refresh|OAuth.*(?:ист[её]к|не принял)|требуется повторная авторизация|переподключи аккаунт|подключи EventSub заново/i.test(status.error || '');
  const refreshFailed = /обновление EventSub OAuth: HTTP 400/i.test(status.error || '');
  if (!status.pending && needsReauth) state = 'reauthorization_required';
  else if (status.error && ['active','partial'].includes(state)) state = 'degraded';
  const retryAt = Date.parse(status.retry_at || '');
  const nextRetry = retryAt > Date.now() ? ' Следующая попытка в ' + new Date(retryAt).toLocaleTimeString('ru-RU') + '.' : '';
  const oauth = needsReauth ? 'Требуется повторный вход' : !authorized ? 'Не авторизован' :
    refreshFailed ? 'Не удалось обновить токен' : state === 'degraded' ? 'Проверка не удалась' : status.auth_state === 'validated' ? 'Подтверждён Twitch' :
    status.auth_state === 'refreshed' ? 'Токен обновлён' :
    status.auth_state === 'restored' ? 'Токен сохранён · проверяется' : 'Авторизован';
  const active = ['active', 'partial', 'degraded'].includes(state);
  const subscriptions = active ? `${subscribed} из ${expected || subscribed} активны` : 'Нет активных подписок';
  // Go's zero time serializes as year 0001; never show it as a connection.
  const lastConnected = Date.parse(status.last_connected || '') > 0
    ? new Date(status.last_connected).toLocaleString('ru-RU', {day:'2-digit',month:'2-digit',hour:'2-digit',minute:'2-digit'})
    : 'Ещё не было';
  const lastHeartbeat = Date.parse(status.last_heartbeat || '') > 0
    ? new Date(status.last_heartbeat).toLocaleString('ru-RU', {day:'2-digit',month:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit'})
    : 'Ещё не было';
  const explanation = state === 'authorizing' ? 'Подтвердите вход на Twitch. После подтверждения Jeyvo подключится автоматически.' : needsReauth ? 'Twitch отклонил прежний refresh token. Нажмите «Подключить заново» и подтвердите вход на Twitch. Jeyvo продолжит проверять каналы по расписанию.' :
    refreshFailed ? 'Twitch отклонил запрос на обновление OAuth (HTTP 400). Jeyvo повторит попытку. Если ошибка останется, подключите EventSub заново. Гостевой вход в чат работает отдельно.' :
    status.error || (state === 'active' ? 'События Twitch поступают через EventSub. Остальные каналы проверяются обычным опросом.' :
    state === 'partial' ? 'Не все подписки удалось создать. Каналы без подписок продолжают проверяться обычным опросом.' :
    state === 'waiting_channels' ? 'Включи хотя бы один Twitch-канал: EventSub создаст подписки автоматически.' :
    state === 'authorizing' ? 'Подтверди вход на twitch.tv/activate. После подтверждения соединение устанавливается автоматически.' :
    state === 'connecting' ? 'OAuth сохранён, но подписки ещё не работают. Jeyvo пытается подключиться; запись по опросу продолжится.' :
    state === 'error' ? 'Соединение EventSub недоступно. Запись по обычному опросу продолжится.' :
    'Включи EventSub, чтобы быстрее узнавать о начале эфиров. Публичный чат доступен по IRC без подключения к EventSub.');
  const detail = state === 'degraded' ? 'Подписки ещё работают. ' : '';
  return {state, label: labels[state] || 'Состояние неизвестно', oauth, subscriptions, lastConnected, lastHeartbeat,
    explanation: detail + explanation + (status.error && !needsReauth ? nextRetry : ''), active};
}
// EventSub online/offline events and the IRC chat writer use different
// connections. Never imply that JSONL archiving works just because OAuth or
// EventSub is green. These statuses come from the actual recording workers.
function chatArchiveViewModel(archives = {}, channels = []) {
  const entries = Object.entries(archives || {});
  const connected = entries.filter(([, value]) => value?.state === 'connected');
  const retrying = entries.filter(([, value]) => value?.state === 'retrying');
  const pending = entries.filter(([, value]) => value?.state === 'connecting');
  const channelName = id => channels.find(ch => ch.id === id)?.name || 'канал';
  if (!connected.length && !retrying.length && !pending.length) return {
    label: 'Нет активной записи', explanation: 'В настройках канала включи «Сохранять чат Twitch в JSONL». Сбор сообщений начнётся во время записи эфира.'
  };
  const guests = connected.filter(([,status]) => status.mode === 'guest').length;
  const mode = guests && guests === connected.length ? 'Гостевой вход' :
    guests ? 'Гостевой вход и OAuth' : connected.some(([,status]) => status.mode === 'oauth') ? 'Вход через OAuth' : '';
  const label = [mode, connected.length && `${connected.length} записывается`, retrying.length && `${retrying.length} переподключается`, pending.length && `${pending.length} ожидает`].filter(Boolean).join(' · ');
  if (retrying.length) {
    const [id, status] = retrying[0];
    return {label, retrying:true, explanation: `Чат ${channelName(id)}: ${status.last_error || 'нет соединения с Twitch IRC'}. Повторное подключение выполняется автоматически.`};
  }
  if (pending.length) return {label, explanation: 'Подключаемся к чату Twitch по IRC…'};
  const recent = connected.reduce((acc, [, status]) => Math.max(acc, Date.parse(status.last_message || '') || 0), 0);
  return {label, connected:true, explanation: recent ? `Последнее сохранённое сообщение: ${new Date(recent).toLocaleTimeString('ru-RU')}. При тихом чате отсутствие новых сообщений не означает обрыв.` : 'Twitch подтвердил вход в чат. Ждём первое сообщение.'};
}
function renderEventSubStatus() {
  const status = appState?.eventsub || {};
  const view = eventSubViewModel(status);
  const chat = chatArchiveViewModel(appState?.chat_archives, appState?.channels);
  $('eventSubState').textContent = view.label;
  $('eventSubState').classList.toggle('active', view.state === 'active');
  $('eventSubState').classList.toggle('warning', ['partial','degraded','error','reauthorization_required'].includes(view.state));
  $('eventSubAuthStatus').textContent = view.oauth;
  $('eventSubSubscriptions').textContent = view.subscriptions;
  $('eventSubLastConnected').textContent = view.lastConnected;
  $('eventSubLastHeartbeat').textContent = view.lastHeartbeat;
  $('eventSubChatArchive').textContent = chat.label;
  $('eventSubChatArchive').classList.toggle('active', !!chat.connected);
  $('eventSubChatArchive').classList.toggle('warning', !!chat.retrying);
  $('eventSubChatDescription').textContent = chat.explanation;
  if (status.client_id && !$('eventSubClientID').value) $('eventSubClientID').value = status.client_id;
  $('eventSubDisconnect').hidden = !status.connected && !status.pending && status.auth_state !== 'reauthorization_required';
  const setup = $('eventSubSetup');
  if (!setup.dataset.initialized) {
    setup.open = !status.client_id;
    setup.dataset.initialized = 'true';
  }
  $('eventSubConnect').textContent = status.pending ? 'Ожидаем подтверждения' :
    (status.connected || view.state === 'reauthorization_required') ? 'Подключить заново' : 'Подключить EventSub';
  $('eventSubDescription').classList.toggle('warning', ['degraded','error','reauthorization_required'].includes(view.state));
  $('eventSubConnect').disabled = !!status.pending;
  $('eventSubActivate').hidden = !status.pending || !status.user_code;
  $('eventSubCode').textContent = status.pending ? (status.user_code || '') : '';
  $('eventSubDescription').textContent = view.explanation;
}
$('eventSubConnect').addEventListener('click', async () => {
  const btn = $('eventSubConnect'); btn.disabled = true;
  try {
    const client_id = $('eventSubClientID').value.trim();
    if (!/^[a-zA-Z0-9]{10,64}$/.test(client_id)) throw new Error('Укажите Client ID Twitch Developer приложения');
    await api('/api/eventsub/connect', 'POST', {client_id});
    toast('Введи код на twitch.tv/activate');
    await refresh();
  } catch(e) { $('eventSubSetup').open = true; toast(e.message, true); }
  finally { btn.disabled = !!appState?.eventsub?.pending; }
});
$('eventSubDisconnect').addEventListener('click', async () => {
  if (!confirm('Отключить EventSub? Гостевое чтение публичного чата по IRC останется доступно.')) return;
  try {await api('/api/eventsub/disconnect', 'POST', {});toast('EventSub отключён');await refresh();}
  catch(e) {toast(e.message, true);}
});
$('eventSubCopyCode').addEventListener('click', async () => {
  try { await navigator.clipboard.writeText($('eventSubCode').textContent); toast('Код скопирован'); }
  catch(e) {toast('Не удалось скопировать код', true);}
});
function renderChannels() {
  if (typeof window !== 'undefined' && window.JeyvoChannelHub) { window.JeyvoChannelHub.render(appState); return; }
  const search = $('channelSearch').value.trim().toLowerCase();
  const channels = appState.channels.filter(ch => `${ch.name} ${ch.url}`.toLowerCase().includes(search));
  $('channelCount').textContent = search
    ? `Найдено: ${channels.length} из ${appState.channels.length}`
    : countLabel(appState.channels.length, 'канал', 'канала', 'каналов');
  if (!channels.length) {
    $('channelRows').innerHTML = `<tr><td colspan="5" class="empty">${search ? 'Ничего не найдено' : 'Каналов пока нет. Добавьте канал, чтобы отслеживать эфиры.'}</td></tr>`;
    return;
  }
  $('channelRows').innerHTML = channels.map(ch => {
    const st = ch.runtime, stateName = stateNames[st.state] || st.state;
    const active = ['recording', 'ads', 'connecting', 'reconnecting', 'finalizing'].includes(st.state);
    const value = active ? `<div class="record-bytes">${bytes(st.bytes)}</div><div class="record-elapsed">${st.started_at ? age(st.started_at) : 'Ожидание данных'}</div>` : '<div class="status-text">—</div>';
    const link = /^https?:\/\//i.test(ch.url) ? `<a href="${escapeHtml(ch.url)}" target="_blank" rel="noopener noreferrer">${escapeHtml(ch.url)}</a>` : escapeHtml(ch.url);
    const platform = (() => { try { return new URL(ch.url).hostname.replace(/^www\./, ''); } catch (_) { return 'HLS'; } })();
    const profileNote = [ch.profile?.output_container, ch.profile?.video_mode, ch.profile?.chat_enabled ? 'чат' : '', ch.automation?.mode === 'window' ? 'расписание' : '', ch.automation?.priority ? `приоритет ${ch.automation.priority}` : ''].filter(Boolean).join(' · ');
    return `<tr>
      <td><div class="cell-primary" title="${escapeHtml(ch.name)}">${escapeHtml(ch.name)}${profileNote ? ` <span class="field-note" title="Свои настройки">· ${escapeHtml(profileNote)}</span>` : ''}</div><div class="cell-secondary"><span class="platform-tag">${escapeHtml(platform)}</span>${link}</div></td>
      <td><div class="state-badge ${escapeHtml(st.state)}">${escapeHtml(stateName)}</div><div class="state-hint" title="${escapeHtml(st.detail)}">${escapeHtml(st.detail || '')}</div></td>
      <td><span class="quality" title="${escapeHtml(ch.quality)}">${escapeHtml(qualityLabels[ch.quality] || ch.quality)}</span></td>
      <td>${value}</td>
      <td class="right"><div class="action-buttons">
        <button type="button" class="icon-button" title="Проверить сейчас" aria-label="Проверить канал" data-action="check" data-id="${ch.id}">↻</button>
        <button type="button" class="icon-button" title="Редактировать" aria-label="Редактировать канал" data-action="edit" data-id="${ch.id}">✎</button>
        <button type="button" class="icon-button" title="${ch.enabled ? 'Приостановить' : 'Включить'}" aria-label="${ch.enabled ? 'Приостановить' : 'Включить'} канал" data-action="toggle" data-id="${ch.id}">${ch.enabled ? 'Ⅱ' : '▶'}</button>
        <button type="button" class="icon-button danger" title="Удалить" aria-label="Удалить канал" data-action="delete" data-id="${ch.id}">×</button>
      </div></td>
    </tr>`;
  }).join('');
}
// One relevant action per recording. Secondary, potentially destructive
// operations live behind a native disclosure menu instead of filling every row.
async function setIssueDismissed(id, dismiss) {
  try {
    await api('/api/recovery/dismiss', 'POST', {record_id:id, dismiss});
    if (currentView === 'integrity') {
      await window.JeyvoRecovery4640?.refresh(true);
      window.JeyvoIntegrityUI?.refresh();
    }
    await loadArchive();
    toast(dismiss ? 'Скрыто до изменения файлов или новой проверки' : 'Предупреждение возвращено');
  } catch (err) { toast(err.message, true); }
}
function recordNeedsAction(record) {
  if (record.dismissed_issue) return false;
  return record.verification?.status === 'failed' ||
    (Number(record.missing_segments) || 0) > 0 ||
    (record.remux_errors || []).length > 0 ||
    ['incomplete', 'interrupted'].includes(record.status);
}
function recordMainAction(record) {
  if (recordNeedsAction(record)) return {action:'details',label:'Проверить'};
  if (typeof playableRecord==='function' && playableRecord(record)) return {action:'preview',label:record.status==='recording'?'Смотреть эфир':'Смотреть'};
  return {action:'details',label:'Открыть'};
}
function recordMoreMenu(record,index) {
  const id=escapeHtml(record.id);
  const count=(record.files||[]).length;
  const actions=[`<button type="button" data-action="details" data-id="${id}">Информация о записи</button>`];
  if((record.files||[]).length||(record.source_files||[]).length)actions.push(`<button type="button" data-action="reveal" data-id="${id}" title="Показать расположение файлов записи">Папка записи</button>`);
  if(count)actions.push(`<button type="button" data-action="copy" data-record="${index}">Копировать ${count>1?'пути':'путь'}</button>`);
  if(record.dismissed_issue || recordNeedsAction(record)) actions.push(`<button type="button" data-action="dismiss" data-id="${id}" data-dismiss="${!record.dismissed_issue}">${record.dismissed_issue?'Вернуть предупреждение':'Скрыть предупреждение'}</button>`);
  if(!['recording','finalizing'].includes(record.status))actions.push(`<button type="button" class="record-menu-danger" data-action="delete" data-id="${id}">Удалить запись…</button>`);
  return `<details class="jv-record-menu"><summary aria-label="Действия с записью ${escapeHtml(record.title || record.name || 'Без названия')}" title="Дополнительные действия"><svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true"><circle cx="4" cy="10" r="1.6"/><circle cx="10" cy="10" r="1.6"/><circle cx="16" cy="10" r="1.6"/></svg></summary><div class="jv-record-menu-items">${actions.join('')}</div></details>`;
}
function watchProgress(record, position) {
  return position ? `<progress value="${position}" max="${Number(record.duration_seconds)}" aria-label="Просмотрено"></progress>` : '';
}

function archiveCard(r, index) {
  const main = recordMainAction(r);
  const title = r.title || r.name || 'Без названия';
  // Keep the part number visible even when the shared stream title is truncated.
  const part = title.match(/\s+(\((?:часть|part)\s+\d+\))$/iu);
  const titleText = part ? title.slice(0, part.index) : title;
  const channel = r.name || 'Запись';
  const [day, time] = dateTime(r.started_at);
  const resume = main.action === 'preview' ? globalThis.JeyvoPlayerUI?.resumePosition(r) : 0;
  const label = main.label;
  const tone = recordNeedsAction(r) ? 'attention' : r.status === 'recording' ? 'live' : 'normal';
  const state = r.status === 'incomplete' ? 'Неполная' : tone === 'attention' && r.status === 'done'
    ? 'Нужна проверка' : recordStates[r.status] || r.status;
  const badge = tone === 'normal' && r.status === 'done' ? '' :
    `<span class="library-card-state" data-tone="${tone}">${escapeHtml(state)}</span>`;
  const length = r.status === 'recording' ? age(r.started_at) : duration(r.duration_seconds);
  return `<article class="library-card">
    <button class="archive-play" type="button" data-action="${main.action}" data-id="${escapeHtml(r.id)}"
      title="${escapeHtml(title)}" aria-label="${escapeHtml(label + ' — ' + title + ', ' + channel)}">
      <span class="library-card-poster">
        <img loading="lazy" decoding="async" src="/api/recordings/${encodeURIComponent(r.id)}/poster?size=cover" alt="">
        <span class="library-card-poster-fallback" aria-hidden="true">
          <svg width="32" height="32" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round"><rect x="2.5" y="4.5" width="19" height="15" rx="2"/><path d="m10 9 5 3-5 3z"/></svg>
        </span>
        ${badge}<span class="archive-duration">${escapeHtml(length)}</span>
        <span class="archive-action">${escapeHtml(label)}</span>
        ${watchProgress(r, resume)}
      </span>
      <strong><span dir="auto">${escapeHtml(titleText)}</span>${part ? ` <span>${escapeHtml(part[1])}</span>` : ''}</strong>
    </button>
    ${recordMoreMenu(r,index)}
    <div class="library-card-meta">
      <span dir="auto" title="${escapeHtml(channel)}">${escapeHtml(channel)}</span>
      <span title="${escapeHtml(day + ' ' + time)}">${escapeHtml(day)}</span>
      <span>${bytes(r.bytes)}</span>
    </div>
  </article>`;
}

function archiveHasFilters(includeFavorites = true) {
  return (includeFavorites && $('libraryOnlyFavorites').checked) || ['recordingSearch','recordingChannelFilter','recordingStatusFilter',
    'recordingVerifyFilter','libraryFolderFilter','libraryTagFilter'].some(id => $(id).value.trim());
}

function showArchiveMessage(mode) {
  const [title, hint, action] = {
    error: ['Не удалось загрузить записи', 'Проверьте соединение с Jeyvo и попробуйте ещё раз.', 'Повторить'],
    favorites: ['В избранном пока пусто', 'Откройте запись и отметьте её в разделе «Медиатека» под плеером.', 'Все записи'],
    filtered: ['Ничего не найдено', 'Измените запрос или сбросьте фильтры.', 'Сбросить поиск и фильтры'],
    empty: ['Здесь будут ваши записи', 'Добавьте канал для записи эфиров или скачайте готовое видео.', 'Добавить канал']
  }[mode];
  $('archiveEmptyTitle').textContent = title;
  $('archiveEmptyHint').textContent = hint;
  $('archiveEmptyAction').textContent = action;
  $('archiveEmptyAction').value = mode;
  $('archiveEmpty').hidden = false;
  $('libraryList').hidden = $('libraryGrid').hidden = $('archivePager').hidden = true;
}

function renderHistory() {
  const search = $('recordingSearch').value.trim().toLowerCase();
  const fromArchive = archivePage !== null;
  const source = fromArchive ? archivePage.records : appState.recordings;
  const records = source.map((r, index) => ({r, index})).filter(({r}) =>
    fromArchive || (`${r.name} ${r.title} ${(r.files || []).map(f => f.path).join(' ')}`.toLowerCase().includes(search)
      && (!$('recordingStatusFilter').value || r.status === $('recordingStatusFilter').value)
      && (!$('recordingChannelFilter').value || r.name.toLowerCase().includes($('recordingChannelFilter').value.trim().toLowerCase()))
      && (!$('recordingVerifyFilter').value || r.verification?.status === $('recordingVerifyFilter').value))
  );
  const shown = source.length;
  const total = fromArchive ? archivePage.total : appState.totals.count;
  const count = fromArchive || !search ? total : records.length;
  $('recordingsCount').textContent = String(count);
  $('recordingsCount').title = !fromArchive && search ? `Найдено в списке: ${records.length}`
    : !fromArchive && total > shown ? `Последние ${shown} из ${total}`
    : countLabel(count, 'запись', 'записи', 'записей');
  const pageText = $('archivePageInfo');
  if (pageText) pageText.textContent = total ? `${archiveOffset + 1}–${Math.min(total, archiveOffset + shown)} из ${total}` : 'Записей нет';
  const previous = $('archivePrev'), next = $('archiveNext');
  if (previous) previous.disabled = archiveOffset === 0 || !fromArchive;
  if (next) next.disabled = !fromArchive || archiveOffset + archivePageSize >= total;
  $('libraryList').hidden = libraryView === 'grid';
  $('libraryGrid').hidden = libraryView !== 'grid';
  $('libraryGridView').setAttribute?.('aria-pressed', String(libraryView === 'grid'));
  $('libraryViewToggle').setAttribute?.('aria-pressed', String(libraryView === 'table'));
  $('archiveEmpty').hidden = true;
  $('archivePager').hidden = !fromArchive || total <= archivePageSize;
  $('libraryGrid').innerHTML = libraryView === 'grid' ? records.map(({r,index}) => archiveCard(r,index)).join('') : '';
  if (!records.length) {
    const mode = archiveHasFilters(false) ? 'filtered' : $('libraryOnlyFavorites').checked ? 'favorites' : 'empty';
    showArchiveMessage(mode);
    $('historyRows').innerHTML = '';
    return;
  }
  if (libraryView === 'grid') {
    $('historyRows').innerHTML = '';
    return;
  }
  $('historyRows').innerHTML = records.map(({r,index}) => {
    const [d,t]=dateTime(r.started_at);
    const title = r.title || r.name || 'Без названия';
    const statusText = r.status === 'done' ? '' : r.status === 'incomplete' ? 'Неполная' : recordStates[r.status] || r.status;
    const count=(r.files||[]).length;
    const problems=(r.remux_errors||[]).length;
    const lost=Number(r.missing_segments)||0;
    const main=recordMainAction(r),id=escapeHtml(r.id);
    const resume = main.action === 'preview' ? globalThis.JeyvoPlayerUI?.resumePosition(r) : 0;
    const condition=recordNeedsAction(r) ? 'jv-record-row-attention' : '';
    const icon = main.action === 'preview' ? '<path fill="currentColor" stroke="none" d="M6 3v18l15-9z"/>'
      : '<circle cx="12" cy="12" r="9"/><path d="M12 11v5m0-9v.5"/>';
    const detail=[statusText,count>1?countLabel(count, 'часть', 'части', 'частей'):'',lost?`Потеряно сегментов: ${lost}`:'',problems?'Ошибка обработки':''].filter(Boolean).join(' · ');
    return `<tr class="sw22-clickable-record ${condition}" tabindex="0" data-record-open="${id}" aria-label="${escapeHtml(main.label + ' — ' + title)}"><td><div class="record-title-with-thumb"><span class="library-card-poster record-thumb">
        <img loading="lazy" src="/api/recordings/${encodeURIComponent(r.id)}/poster" alt="">
        <span class="library-card-poster-fallback" aria-hidden="true"><svg class="chrome-icon" viewBox="0 0 24 24"><path d="M7 4v16l13-8z"/></svg></span>
        ${watchProgress(r, resume)}
      </span><div class="record-caption">
        <div class="cell-primary" dir="auto" title="${escapeHtml(title)}">${escapeHtml(title)}</div>
        <div class="cell-secondary"><span dir="auto" title="${escapeHtml(r.name)}">${escapeHtml(r.name)}</span>
          ${detail ? `<span class="row-state ${escapeHtml(r.status)}" title="${escapeHtml(detail)}">${escapeHtml(detail)}</span>` : ''}
        </div>
      </div></div></td>
      <td><div class="date-primary">${escapeHtml(d)}</div><div class="date-sub">${escapeHtml(t)}</div></td>
      <td class="date-primary">${r.status==='recording'?age(r.started_at):duration(r.duration_seconds)}</td>
      <td class="date-primary">${bytes(r.bytes)}</td>
      <td class="right"><div class="record-actions"><button type="button" class="path-button jv-record-primary" data-action="${main.action}" data-id="${id}" title="${main.label}" aria-label="${main.label}">
        <svg class="chrome-icon" viewBox="0 0 24 24" aria-hidden="true">${icon}</svg><span>${main.label}</span>
      </button>${recordMoreMenu(r,index)}</div></td></tr>`;
  }).join('');
}
function openRecordOnSurface(event) {
  if (event.target.closest('button,a,input,select,textarea,details,summary,[data-action]')) return;
  const target=event.target.closest('[data-record-open]');
  if (target?.dataset.recordOpen) target.querySelector('.jv-record-primary')?.click();
}
for (const id of ['historyRows','libraryGrid']) {
  $(id).addEventListener('click',openRecordOnSurface);
  $(id).addEventListener('keydown',event=>{
    if (event.key==='Enter' || event.key===' ') {
      const target=event.target.closest('[data-record-open]');
      if (target === event.target) {event.preventDefault();openRecordOnSurface(event);}
    }
  });
}
function renderEvents() {
  $('eventCount').textContent = appState.events.length === 50
    ? 'Последние 50 событий'
    : countLabel(appState.events.length, 'событие', 'события', 'событий');
  if (!appState.events.length) { $('eventList').innerHTML = '<p class="empty">Событий пока нет</p>'; return; }
  $('eventList').innerHTML = appState.events.map(ev => {
    const date = dateTime(ev.at);
    return `<div class="event-row"><div class="event-time" title="${escapeHtml(date[0])}">${escapeHtml(date[1])}</div><div class="event-body ${escapeHtml(ev.level)}">${escapeHtml(ev.message)}</div></div>`;
  }).join('');
}
function renderTwitchAccount() {
  const state = appState && appState.twitch ? appState.twitch : {connected:false, playback:'anonymous', browser:'idle'};
  const pending = state.browser === 'waiting';
  $('twitchAccountBadge').textContent = state.connected ? 'Подключён' : pending ? 'Вход...' : 'Не подключён';
  $('twitchAccountBadge').classList.toggle('active', !!state.connected);
  $('twitchAccountName').textContent = state.connected ? state.login : pending ? 'Ожидаем вход в Twitch' : 'Аккаунт не подключён';
  const info = [];
  if (state.connected) {
    if (state.playback === 'accepted') info.push('Twitch принял авторизованный запрос на поток.');
    else if (state.playback === 'fallback') info.push('Сейчас используется запись без авторизации.');
    else info.push('Авторизация проверена. Доступ к HLS проверится при следующем эфире.');
  } else if (pending) info.push('Войдите в Twitch в открывшемся ' + ({zen:'Zen',firefox:'Firefox',chrome:'Chrome',edge:'Edge',chromium:'Chromium'}[state.login_browser] || 'браузере') + '.');
  else info.push('Записи выполняются без авторизации.');
  if (state.connected && state.expiry_unknown && state.playback !== 'accepted') {
    info.push('Срок токена не определён. Доступ к HLS проверится при записи.');
  }
  if (state.warning) info.push(state.warning);
  if ((pending || state.browser === 'error') && state.error) info.push(state.error);
  $('twitchAccountDetail').textContent = info.join(' ');
  $('twitchBrowserLogin').hidden = pending;
  $('twitchCancelLogin').hidden = !pending;
  $('twitchLogout').hidden = !state.connected;
  const ci = state.integrity || {state:'missing'};
  const text = {
    ready: ci.expires_at ? ('Готов · действует до ' + new Date(ci.expires_at).toLocaleString('ru-RU')) : 'Готов',
    refreshing:'Получаем через Chromium…',
    expired:'Срок действия истёк',
    missing:'Не получен',
    error:ci.error || 'Не удалось обновить',
  };
  $('twitchIntegrityStatus').textContent = text[ci.state] || 'Не получен';
  $('twitchRefreshIntegrity').disabled = ci.state === 'refreshing';
}

async function twitchAction(btn, path, body, success) {
  btn.disabled = true;
  try {
    await api(path, 'POST', body);
    if (success) toast(success);
    await refresh();
  } catch (err) { toast(err.message, true); } finally { btn.disabled = false; }
}

function fillSettings(s) {
  $('recordingsDir').value = s.recordings_dir || '';
  $('trashRetention').value = String(s.trash_retention_days || 0);
  $('scratchRetention').value = String(s.scratch_retention_days || 0);
  $('minFreeGB').value=Number.isInteger(s.min_free_gb) ? s.min_free_gb : 2;
  $('outputContainer').value = s.output_container || 'mp4';
  $('keepSourceTS').checked = !!s.keep_source_ts;
  $('joinEncode').checked = !s.disable_join_encode;
  $('autoFillVOD').checked=!!s.auto_fill_vod;
  $('twitchSkipAds').checked = !!s.twitch_skip_ads;
  $('videoMode').value = s.video_mode || 'copy';
  $('verifyMode').value = s.verify_mode || 'fast';
  $('gpuBackend').value = s.gpu_backend || 'auto';
  $('encodeProfile').value = s.encode_profile || 'balanced';
  $('hardwareDecode').checked = !!s.hardware_decode;
  $('pollInterval').value = s.poll_interval;
  $('maxConcurrentCaptures').value = Number(s.max_concurrent_captures) || 0;
  $('endGrace').value = s.end_grace;
  $('stallTimeout').value = s.stall_timeout;
  $('maxUncertain').value = s.max_uncertain;
  $('remoteAccessMode').value = s.remote_access_mode || 'local';
  $('remoteAccessPort').value = String(s.remote_access_port || 8766);
  $('remoteAccessOrigin').value = s.remote_access_origin || '';
  $('remoteTailscaleIP').value = s.remote_tailscale_ip || '';
  remoteKeySaved = !!s.remote_access_key_set;
  updateRemoteControls();
  updateRemoteStatus(appState?.web_access);
  $('telegramChat').value = s.telegram_chat_id || '';
  $('telegramToken').value = '';
  $('telegramToken').placeholder = s.telegram_token_saved ? 'Токен сохранён' : 'Токен от BotFather';
  $('telegramState').textContent = s.telegram_connected ? '● Подключён' : '○ Не настроен';
  $('telegramState').classList.toggle('active', s.telegram_connected);
  const rules = s.notification_rules || {};
  for (const [id, key] of Object.entries({notifyStart:'start', notifyEnd:'end', notifyReconnect:'reconnect', notifyRecovery:'recovery', notifyMissing:'missing_segments', notifyDisk:'disk_low', notifyProcessing:'processing', notifyProbe:'probe_errors'})) $(id).checked = !!rules[key];
  $('notifyCooldown').value = Number(rules.cooldown_minutes) || 15;
  $('notifyDiskGB').value = Number.isInteger(rules.disk_alert_gb) ? rules.disk_alert_gb : 5;
}
const weekdayLabels = ['Пн','Вт','Ср','Чт','Пт','Сб','Вс'];
function addScheduleWindow(windowData = {days:[1,2,3,4,5],start:'18:00',end:'23:00'}) {
  const container = $('channelScheduleWindows');
  if (container.children.length >= 21) { toast('Не более 21 окна', true); return; }
  const row = document.createElement('div');
  row.className = 'schedule-window';
  const days = Array.isArray(windowData.days) ? windowData.days : [];
  row.innerHTML = `<div class="schedule-window-head"><strong>Окно ${container.children.length + 1}</strong><button type="button" class="quiet-link danger-text schedule-remove">Удалить</button></div>
    <div class="schedule-days">${weekdayLabels.map((d,i) => `<label><input type="checkbox" value="${i+1}" ${days.includes(i+1)?'checked':''}><span>${d}</span></label>`).join('')}</div>
    <div class="field-row"><div class="field"><label>Начало</label><input class="schedule-start" type="time" required></div><div class="field"><label>Конец</label><input class="schedule-end" type="time" required></div></div>`;
  row.querySelector('.schedule-start').value = /^([01]\d|2[0-3]):[0-5]\d$/.test(windowData.start || '') ? windowData.start : '18:00';
  row.querySelector('.schedule-end').value = /^([01]\d|2[0-3]):[0-5]\d$/.test(windowData.end || '') ? windowData.end : '23:00';
  row.querySelector('.schedule-remove').addEventListener('click', () => {
    row.remove();
    [...container.children].forEach((child,i) => child.querySelector('strong').textContent = `Окно ${i+1}`);
  });
  container.append(row);
}
function readScheduleWindows() {
  return [...$('channelScheduleWindows').querySelectorAll('.schedule-window')].map(row => {
    const days = [...row.querySelectorAll('.schedule-days input:checked')].map(input => Number(input.value));
    const start = row.querySelector('.schedule-start').value;
    const end = row.querySelector('.schedule-end').value;
    if (!days.length || !start || !end || start === end) throw new Error('В каждом окне выберите дни, начало и отличающееся время окончания');
    return {days,start,end};
  });
}
function toggleScheduleMode() { $('channelScheduleFields').hidden = $('channelScheduleMode').value !== 'window'; }
$('channelScheduleMode').addEventListener('change',toggleScheduleMode);
$('channelAddWindow').addEventListener('click',() => addScheduleWindow());
function openChannel(ch) {
  $('channelId').value = ch ? ch.id : '';
  $('dialogTitle').textContent = ch ? 'Изменить канал' : 'Добавить канал';
  $('channelSubmit').textContent = ch ? 'Сохранить' : 'Добавить';
  $('channelName').value = ch ? ch.name : '';
  $('channelUrl').value = ch ? ch.url : '';
  window.JeyvoChannelHub?.updateDialogGroups(ch?.group_id || '');
  $('channelQuality').value = ch ? ch.quality : 'best';
  if (ch && $('channelQuality').value !== ch.quality) {
    // Existing custom quality values should not be silently overwritten.
    const custom = document.createElement('option');
    custom.textContent = ch.quality + ' (свой вариант)';
    custom.value = ch.quality;
    custom.dataset.custom = '1';
    $('channelQuality').append(custom);
    $('channelQuality').value = ch.quality;
  }
  const profile = ch?.profile || {};
  $('channelRecordingsDir').value = profile.recordings_dir || '';
  $('channelOutputContainer').value = profile.output_container || '';
  $('channelVideoMode').value = profile.video_mode || '';
  $('channelGPUBackend').value = profile.gpu_backend || '';
  $('channelTelegramEnabled').value = profile.telegram_enabled === true ? 'on' : profile.telegram_enabled === false ? 'off' : 'inherit';
  $('channelChatEnabled').checked = !!profile.chat_enabled;
  $('channelEnabled').checked = ch ? ch.enabled : true;
  const automation = ch?.automation || {};
  $('channelScheduleMode').value = automation.mode === 'window' ? 'window' : 'always';
  $('channelTimeZone').value = automation.timezone || '';
  $('channelPriority').value = automation.priority || 0;
  const errors = Number(automation.pause_after_errors) || 0;
  $('channelPauseAfterErrors').value = ['0','3','5','10'].includes(String(errors)) ? String(errors) : '0';
  $('channelPauseMinutes').value = automation.pause_minutes || 15;
  $('channelScheduleWindows').replaceChildren();
  for (const w of automation.windows || []) addScheduleWindow(w);
  if (!(automation.windows || []).length) addScheduleWindow();
  toggleScheduleMode();
  $('channelAutomationDetails').open = !!(automation.mode === 'window' || automation.priority || automation.pause_after_errors);
  $('channelDialog').showModal();
  $('channelUrl').focus();
}
function closeChannel() {
  $('channelDialog').close();
  $('channelQuality').querySelectorAll('[data-custom]').forEach(node => node.remove());
}
async function saveChannel(event) {
  event.preventDefault();
  const id = $('channelId').value;
  const telegramValue = $('channelTelegramEnabled').value;
  let windows;
  try { windows = readScheduleWindows(); } catch (err) { toast(err.message,true); return; }
  if ($('channelScheduleMode').value === 'window' && !windows.length) { toast('Добавьте хотя бы одно окно расписания',true); return; }
  const body = {url: $('channelUrl').value.trim(), name: $('channelName').value.trim(),
                quality: $('channelQuality').value, group_id: $('channelGroup').value, enabled: $('channelEnabled').checked,
                profile: {
                  recordings_dir: $('channelRecordingsDir').value.trim(),
                  output_container: $('channelOutputContainer').value,
                  video_mode: $('channelVideoMode').value,
                  gpu_backend: $('channelGPUBackend').value,
                  telegram_enabled: telegramValue === 'inherit' ? null : telegramValue === 'on',
                  chat_enabled: $('channelChatEnabled').checked
                }, automation: {
                  mode: $('channelScheduleMode').value,
                  timezone: $('channelTimeZone').value.trim(),
                  windows,
                  priority: Number($('channelPriority').value),
                  pause_after_errors: Number($('channelPauseAfterErrors').value),
                  pause_minutes: Number($('channelPauseMinutes').value)
                }};
  const submit = $('channelForm').querySelector('button[type=submit]');
  submit.disabled = true;
  try {
    await api(id ? '/api/channels/' + id : '/api/channels', id ? 'PATCH' : 'POST', body);
    closeChannel();
    toast(id ? (body.enabled ? 'Сохранено. Запись продолжается; чат переключается сразу.' : 'Канал отключён; текущая запись завершается.') : 'Канал добавлен');
    await refresh();
  } catch (err) { toast(err.message, true); } finally { submit.disabled = false; }
}
async function saveSettings(event) {
  event.preventDefault();
  const button = $('saveSettings'); button.disabled = true;
  try {
    const body = {
      remote_access_mode: $('remoteAccessMode').value,
      remote_access_port: Number($('remoteAccessPort').value),
      remote_access_origin: $('remoteAccessOrigin').value.trim(),
      remote_tailscale_ip: $('remoteTailscaleIP').value.trim(),
      recordings_dir: $('recordingsDir').value.trim(), output_container: $('outputContainer').value,
      auto_fill_vod:$('autoFillVOD').checked, keep_source_ts: $('keepSourceTS').checked, twitch_skip_ads: $('twitchSkipAds').checked, video_mode: $('videoMode').value,
      disable_join_encode: !$('joinEncode').checked,
      gpu_backend: $('gpuBackend').value, encode_profile: $('encodeProfile').value, hardware_decode: $('hardwareDecode').checked, verify_mode:$('verifyMode').value, poll_interval: Number($('pollInterval').value),
      max_concurrent_captures: Number($('maxConcurrentCaptures').value), end_grace: Number($('endGrace').value), stall_timeout: Number($('stallTimeout').value),
      max_uncertain: Number($('maxUncertain').value), min_free_gb:Number($('minFreeGB').value), trash_retention_days:Number($('trashRetention').value), scratch_retention_days:Number($('scratchRetention').value), telegram_chat_id: $('telegramChat').value.trim(),
      notification_rules: {
        start: $('notifyStart').checked, end: $('notifyEnd').checked, reconnect: $('notifyReconnect').checked,
        recovery: $('notifyRecovery').checked, missing_segments: $('notifyMissing').checked, disk_low: $('notifyDisk').checked,
        processing: $('notifyProcessing').checked, probe_errors: $('notifyProbe').checked,
        cooldown_minutes: Number($('notifyCooldown').value), disk_alert_gb: Number($('notifyDiskGB').value)
      }
    };
    const token = $('telegramToken').value.trim();
    if (token) body.telegram_token = token;
    const response = await api('/api/settings', 'PATCH', body);
    fillSettings(response.settings);
    markServerSettingsSaved();
    if (response.web_access) updateRemoteStatus(response.web_access);
    toast(response.web_access?.restart_required ? 'Настройки сохранены. Перезапусти Jeyvo для применения сетевого режима.' : 'Настройки сохранены');
    await refresh();
  } catch (err) { toast(err.message, true); } finally { button.disabled = false; }
}
async function copyPaths(i) {
  const record = archivePage ? archivePage.records[i] : appState.recordings[i];
  if (!record || !record.files.length) return;
  const paths = record.files.map(row => row.path).join('\n');
  try { await navigator.clipboard.writeText(paths); toast(record.files.length > 1 ? 'Пути скопированы' : 'Путь скопирован'); }
  catch (_) { toast('Не удалось скопировать путь. Проверьте доступ к буферу обмена.', true); }
}

$('twitchBrowserLogin').addEventListener('click', () => {
  const browser = $('twitchLoginBrowser').value || 'auto';
  try { localStorage.setItem('jeyvo.twitchBrowser', browser); } catch (_) {}
  twitchAction($('twitchBrowserLogin'), '/api/twitch/login', {browser}, 'Открылось окно входа в Twitch');
});
try {
  const preferred = localStorage.getItem('jeyvo.twitchBrowser');
  if (['auto', 'zen', 'firefox', 'chrome', 'edge', 'chromium'].includes(preferred)) $('twitchLoginBrowser').value = preferred;
} catch (_) {}
$('twitchCancelLogin').addEventListener('click', () => twitchAction($('twitchCancelLogin'), '/api/twitch/login/cancel', {}, 'Вход отменён'));
$('twitchLogout').addEventListener('click', () => {
  if (!confirm('Отключить аккаунт Twitch в Jeyvo? Вход на самом twitch.tv останется активным.')) return;
  twitchAction($('twitchLogout'), '/api/twitch/logout', {}, 'Аккаунт отключён');
});
$('twitchImport').addEventListener('click', async () => {
  const el = $('twitchSessionToken'), token = el.value.trim();
  el.value = '';
  if (!token) { toast('Вставьте токен сессии Twitch', true); return; }
  const button = $('twitchImport'); button.disabled = true;
  try {
    const result = await api('/api/twitch/import', 'POST', {token});
    el.value = '';
    toast('Подключён аккаунт ' + result.login);
    await refresh();
  } catch(err) { toast(err.message, true); }
  finally { button.disabled = false; }
});
let archiveRequest = 0;
async function loadArchive(reset = false) {
  clearTimeout(archiveSearchTimer);
  const request = ++archiveRequest;
  $('libraryRecordsPanel').setAttribute('aria-busy','true');
  syncArchivePageSize();
  if (reset) archiveOffset = 0;
  const query = $('recordingSearch').value.trim();
  const filters = {limit:archivePageSize,offset:archiveOffset,q:query,status:$('recordingStatusFilter').value,channel:$('recordingChannelFilter').value.trim(),verified:$('recordingVerifyFilter').value};
  const metaFilters = window.JeyvoOneShot?.libraryFilters?.() || {};
  const filteredMeta = metaFilters.favorite === '1' || Boolean(metaFilters.folder || metaFilters.tag);
  const target = (filteredMeta ? '/api/library-meta/browse?' : '/api/recordings?') + new URLSearchParams({...filters,...(filteredMeta?metaFilters:{})}).toString();
  try {
    const result = await api(target);
    // Avoid showing an old response if the user has changed the query.
    if (request !== archiveRequest || $('recordingSearch').value.trim() !== query || $('recordingStatusFilter').value !== filters.status || $('recordingChannelFilter').value.trim() !== filters.channel || $('recordingVerifyFilter').value !== filters.verified || archiveOffset !== filters.offset) return;
    if (archiveOffset && Number.isFinite(result.total) && !result.records?.length) {
      archiveOffset = Math.max(0, Math.ceil(result.total / archivePageSize) - 1) * archivePageSize;
      if (archiveOffset !== filters.offset) return loadArchive();
    }
    archivePage = {...result, records: result.records || []};
    renderHistory();
  } catch (err) {
    if (request !== archiveRequest) return;
    archivePage = null;
    $('recordingsCount').textContent = '';
    showArchiveMessage('error');
    toast('Не удалось загрузить записи: ' + err.message, true);
  } finally {
    if (request === archiveRequest) $('libraryRecordsPanel').setAttribute('aria-busy','false');
  }
}
let jobsRequestSerial = 0;
function jobWaitLabel(j) {
  const due = Date.parse(j.due);
  if(Number.isFinite(due) && due>Date.now()+1200)
    return 'Повтор не раньше '+new Date(due).toLocaleTimeString('ru-RU',{hour:'2-digit',minute:'2-digit'});
  if(Number(j.queue_position)>0) return 'В очереди №'+Number(j.queue_position);
  return 'Ожидает свободный слот';
}
function jobDuration(when) {
  const elapsed=Date.now()-Date.parse(when);
  if(!Number.isFinite(elapsed)||elapsed<0)return '';
  if(elapsed<60000)return Math.floor(elapsed/1000)+' сек.';
  if(elapsed<3600000)return Math.floor(elapsed/60000)+' мин.';
  return (elapsed/3600000).toFixed(1)+' ч.';
}
async function loadJobs() {
  if (window.JeyvoRecordingPages) return window.JeyvoRecordingPages.loadJobs();
  // The separate module is deferred and will refresh itself when initialized.
}


document.querySelectorAll('[data-add-channel]').forEach(btn => btn.addEventListener('click', () => openChannel(null)));
const settingsNavButtons = Array.from(document.querySelectorAll('[data-settings-target]'));
const settingsNavSections = settingsNavButtons.map(btn => $(btn.dataset.settingsTarget)).filter(Boolean);
// Settings are separate pages inside the same form. Hidden controls are still
// submitted by saveSettings, so switching tabs never discards unsaved edits.
function setActiveSettingsSection(sectionID) {
  if (!settingsNavSections.some(section => section.id === sectionID)) sectionID = 'settings-appearance';
  settingsNavButtons.forEach(btn => {
    const active = btn.dataset.settingsTarget === sectionID;
    btn.classList.toggle('active', active);
    btn.setAttribute('aria-selected', String(active));
    btn.setAttribute('tabindex', active ? '0' : '-1');
    if (active) btn.setAttribute('aria-current', 'page');
    else btn.removeAttribute('aria-current');
  });
  settingsNavSections.forEach(section => { section.hidden = section.id !== sectionID; });
  // Appearance/density are persisted immediately in the browser, while backup
  // actions have their own buttons. The global PATCH button applies only to
  // server-side settings and must never appear beneath the appearance page.
  $('settingsSaveBar').hidden = sectionID === 'settings-appearance' || sectionID === 'settings-backups' || sectionID === 'settings-updates' || sectionID === 'settings-twitch';
  try { sessionStorage.setItem('jeyvo.settingsTab', sectionID); } catch (_) {}
}
settingsNavButtons.forEach((btn, index) => {
  btn.id = 'settings-tab-' + btn.dataset.settingsTarget;
  btn.setAttribute('role', 'tab');
  btn.setAttribute('aria-controls', btn.dataset.settingsTarget);
  const panel = $(btn.dataset.settingsTarget);
  panel.setAttribute('role', 'tabpanel');
  panel.setAttribute('aria-labelledby', btn.id);
  btn.addEventListener('click', () => {
    setActiveSettingsSection(btn.dataset.settingsTarget);
    if (window.matchMedia('(max-width: 900px)').matches) {
      document.querySelector('.settings-main')?.scrollIntoView({block:'start',behavior:'smooth'});
    }
  });
  btn.addEventListener('keydown', event => {
    let next = index;
    if (event.key === 'ArrowDown' || event.key === 'ArrowRight') next = (index + 1) % settingsNavButtons.length;
    else if (event.key === 'ArrowUp' || event.key === 'ArrowLeft') next = (index - 1 + settingsNavButtons.length) % settingsNavButtons.length;
    else if (event.key === 'Home') next = 0;
    else if (event.key === 'End') next = settingsNavButtons.length - 1;
    else return;
    event.preventDefault();
    setActiveSettingsSection(settingsNavButtons[next].dataset.settingsTarget);
    settingsNavButtons[next].focus();
  });
});
// Cross-link for users who previously connected EventSub from channel checks.
document.querySelectorAll('[data-settings-jump]').forEach(btn => btn.addEventListener('click', () => {
  setActiveSettingsSection(btn.dataset.settingsJump);
  document.querySelector('.settings-main')?.scrollIntoView({block: 'start', behavior: 'smooth'});
}));
$('settingsForm').addEventListener('invalid', event => {
  // HTML form validation must be able to focus invalid controls in inactive tabs.
  const section = event.target.closest('.settings-section');
  if (section) setActiveSettingsSection(section.id);
}, true);
let initialSettingsTab = 'settings-appearance';
try { initialSettingsTab = sessionStorage.getItem('jeyvo.settingsTab') || initialSettingsTab; } catch (_) {}
setActiveSettingsSection(initialSettingsTab);
document.querySelectorAll('.nav-link[data-view]').forEach(btn => btn.addEventListener('click', () => switchView(btn.dataset.view)));
// Clicking the sidebar's *error badge* opens active problems, not whichever
// processing tab happened to be open last time.
$('navFailedJobs').addEventListener('click',()=>window.JeyvoRecordingPages?.selectProcessingView('failed'));
document.querySelectorAll('[data-goto]').forEach(btn => btn.addEventListener('click', () => {switchView(btn.dataset.goto);if(btn.dataset.openCleanup && $('sourceCleanupPanel')){$('sourceCleanupPanel').open=true;$('sourceCleanupPanel').scrollIntoView({block:'center'});}if(btn.dataset.processingView)window.JeyvoRecordingPages?.selectProcessingView(btn.dataset.processingView);}));
$('refreshGPU').addEventListener('click', () => refreshHardware(true));
$('twitchPair').addEventListener('click', async () => {
 const btn=$('twitchPair');btn.disabled=true;
 try {
  const pair=await api('/api/twitch/extension/pair','POST',{});
  $('twitchPairCode').value=pair.code;
  $('twitchPairRow').hidden=false;
  toast('Код действителен 5 минут. Вставьте его в расширении Zen.');
 } catch(e){toast(e.message,true);} finally {btn.disabled=false;}
});
$('twitchCopyPair').addEventListener('click',async()=>{
 try {await navigator.clipboard.writeText($('twitchPairCode').value);toast('Код скопирован');}
 catch(e){toast('Не удалось скопировать код',true);}
});
$('videoMode').addEventListener('change', syncVideoControls);
$('joinEncode').addEventListener('change', syncVideoControls);
$('outputContainer').addEventListener('change', syncVideoControls);
$('closeDialog').addEventListener('click', closeChannel);
$('cancelDialog').addEventListener('click', closeChannel);
$('channelForm').addEventListener('submit', saveChannel);
$('settingsForm').addEventListener('submit', saveSettings);
$('settingsForm').addEventListener('input', markServerSettingsDirty);
$('settingsForm').addEventListener('change', markServerSettingsDirty);
const trackedServerSettings = new Set([
  'remoteAccessMode','remoteAccessPort','remoteAccessOrigin','remoteTailscaleIP',
  'recordingsDir','outputContainer','keepSourceTS','joinEncode','autoFillVOD','twitchSkipAds','videoMode',
  'gpuBackend','encodeProfile','hardwareDecode','verifyMode','pollInterval',
  'maxConcurrentCaptures','endGrace','stallTimeout','maxUncertain','minFreeGB',
  'trashRetention','scratchRetention','telegramChat','telegramToken','notifyStart',
  'notifyEnd','notifyReconnect','notifyRecovery','notifyMissing','notifyDisk',
  'notifyProcessing','notifyProbe','notifyCooldown','notifyDiskGB'
]);
function markServerSettingsDirty(event) {
  if (!trackedServerSettings.has(event.target?.id)) return;
  $('settingsSaveBar').classList.add('is-unsaved');
  $('settingsSaveHint').textContent = 'Есть несохранённые изменения.';
}
function markServerSettingsSaved() {
  $('settingsSaveBar').classList.remove('is-unsaved');
  $('settingsSaveHint').textContent = 'Настройки сохранены.';
}
$('channelSearch').addEventListener('input', () => { if (appState && !window.JeyvoChannelHub) renderChannels(); });
$('recordingSearch').addEventListener('input', () => {
  clearTimeout(archiveSearchTimer);
  archiveSearchTimer = setTimeout(() => loadArchive(true), 280);
});
$('archivePrev').addEventListener('click', () => { archiveOffset = Math.max(0, archiveOffset - archivePageSize); loadArchive(); });
$('archiveNext').addEventListener('click', () => { archiveOffset += archivePageSize; loadArchive(); });
let archiveResizeTimer;
window.addEventListener('resize', () => { clearTimeout(archiveResizeTimer); archiveResizeTimer = setTimeout(() => { if ($('view-library')?.classList.contains('active') && syncArchivePageSize()) loadArchive(true); }, 180); });
$('refreshJobs').addEventListener('click', loadJobs);
$('processingJobs').addEventListener('click', async (event) => {
  const button = event.target.closest('button[data-job]');
  if (!button) return;
  const op=button.dataset.op || 'retry';
  if (op==='cancel' && button.dataset.jobState!=='pending' && !confirm('Остановить эту задачу? Исходные файлы сохранятся.')) return;
  button.disabled=true;
  try {
    const body=op==='priority' ? {priority:Number(button.dataset.priority)} : {};
    await api('/api/jobs/' + encodeURIComponent(button.dataset.job) + '/' + op,'POST',body);
    toast(op==='cancel' && button.dataset.jobState==='pending'?'Задача убрана из очереди.':{retry:'Задача возвращена в очередь. Она стартует, когда освободится обработчик.',cancel:'Отмена принята. Останавливаем процесс…',priority:'Приоритет обновлён',pause:'Ожидающая задача поставлена на паузу.',resume:'Задача снова в очереди.'}[op]);
    await loadJobs();
  } catch(err) {toast(err.message,true);button.disabled=false;}
});
for (const channelContainer of [$('channelRows'), $('channelCards')]) channelContainer.addEventListener('click', async event => {
  const btn = event.target.closest('button[data-action]'); if (!btn || !appState) return;
  const id = btn.dataset.id, ch = appState.channels.find(item => item.id === id);
  if (!ch) return;
  if (btn.dataset.action === 'monitor') {switchView('monitor'); window.JeyvoMonitorUI?.selectChannel?.(id);return;}
  if (btn.dataset.action === 'edit') return openChannel(ch);
  if (btn.dataset.action === 'delete' && !confirm(`Удалить «${ch.name}» из списка? Сохранённые файлы не удалятся.`)) return;
  btn.disabled = true;
  try {
    if (btn.dataset.action === 'toggle') await api('/api/channels/' + id, 'PATCH', {enabled: !ch.enabled});
    if (btn.dataset.action === 'delete') await api('/api/channels/' + id, 'DELETE');
    if (btn.dataset.action === 'check') await api('/api/channels/' + id + '/check', 'POST', {});
    toast({toggle: ch.enabled ? 'Отслеживание выключено' : 'Отслеживание включено', delete: 'Канал удалён', check: 'Проверка начата'}[btn.dataset.action]);
    await refresh();
  } catch (err) { toast(err.message, true); } finally { btn.disabled = false; }
});
let pendingDeleteRecord;
const deleteFileNotices = {
  missing: 'Видеофайл не найден.',
  partial: 'Часть файлов записи отсутствует.',
  offline: 'Папка архива недоступна. Если диск отключён временно, нажмите «Отмена».',
  unavailable: 'Не удалось проверить файлы записи. Проверьте путь и права доступа.'
};
function updateDeleteRecordMode() {
  const mode = $('deleteRecordForm').elements.deleteMode.value;
  $('deleteDiskConfirmRow').hidden = mode !== 'disk';
  if (mode !== 'disk') $('deleteDiskConfirmed').checked = false;
  $('confirmDeleteRecord').disabled = mode === 'disk' && !$('deleteDiskConfirmed').checked;
  $('confirmDeleteRecord').textContent = {
    disk: 'Удалить навсегда', trash: 'Переместить в корзину', history: pendingDeleteRecord?.selection ? 'Удалить задачи' : 'Удалить из базы'
  }[mode];
}
async function refreshDeletedRecord(message) {
  $('deleteRecordDialog').close();
  toast(message);
  await Promise.allSettled([loadArchive(), refresh(), loadSystemStats(true), window.JeyvoRecordingPages?.loadJobs()]);
  if (currentView === 'integrity') {
    window.JeyvoRecovery4640?.refresh(true);
    window.JeyvoIntegrityUI?.refresh();
  }
  if (currentView === 'storage') window.JeyvoStorageUI?.refresh();
}
async function openDeleteRecord(id, selection = null) {
  if ((!id && !selection) || pendingDeleteRecord) return;
  document.querySelectorAll('.jv-record-menu[open]').forEach(menu => menu.open = false);
  const request = {url: '/api/recordings/' + encodeURIComponent(id), controller: new AbortController(), ready: false};
  request.selection = selection;
  pendingDeleteRecord = request;
  $('deleteFiles').hidden = true;
  $('deleteFileList').replaceChildren();
  $('deleteStorageLink').hidden = true;
  const notice = $('deleteRecordNotice');
  $('deleteRecordHeading').textContent = 'Удалить запись';
  $('deleteRecordTitle').textContent = '';
  $('deleteRecordOptions').hidden = true;
  $('deleteRecordOptions').disabled = false;
  $('deleteRecordError').hidden = true;
  $('deleteDiskConfirmRow').hidden = true;
  $('deleteDiskConfirmed').checked = false;
  $('confirmDeleteRecord').hidden = true;
  notice.hidden = false;
  notice.textContent = 'Проверяем файлы…';
  $('deleteRecordDialog').showModal();
  try {
    const result = selection
      ? {removal: await api('/api/storage/removal/preview', 'POST', selection, request.controller.signal)}
      : await api(request.url + '?check_files=1', 'GET', undefined, request.controller.signal);
    if (pendingDeleteRecord !== request || !$('deleteRecordDialog').open) return;
    const {record, file_issue, removal, delete_error} = result;
    $('deleteRecordTitle').textContent = record ? [record.name, record.title].filter(Boolean).join(' · ') :
      selection.job_id ? 'Все завершённые задачи этой записи' : 'Файлы вне медиатеки';
    if (delete_error || !removal) {
      notice.textContent = delete_error || deleteFileNotices.unavailable;
      return;
    }
    request.token = removal.token;
    const count = removal.files.length;
    $('deleteRecordOptions').hidden = !!selection || !count;
    $('deleteRecordHeading').textContent = selection ? (count ? 'Удалить с диска?' : 'Удалить задачи?') :
      (count ? 'Удалить запись?' : 'Удалить из медиатеки?');
    $('deleteStorageLink').hidden = !selection?.job_id;
    if (count) {
      $('deleteFiles').hidden = false;
      $('deleteFiles').open = !!selection;
      $('deleteFileSummary').textContent = 'Файлов на диске — ' + count + ' · ' + bytes(removal.bytes);
      $('deleteFileRoot').textContent = removal.root;
      $('deleteFileList').replaceChildren(...removal.files.map(file => {
        const li = document.createElement('li');
        li.textContent = file.path + ' · ' + bytes(file.bytes);
        return li;
      }));
      notice.textContent = selection ? 'Проверьте список. Файлы удалятся без корзины.' :
        [deleteFileNotices[file_issue], 'Вместе с записью будут убраны её части и завершённые задачи.'].filter(Boolean).join(' ');
    } else {
      notice.textContent = selection
        ? 'По ID задач файлы не найдены. Проверьте оставшиеся части в хранилище. Удалятся только задачи.'
        : 'Видеофайл не найден. В папке записи нет связанных файлов. Удалятся карточка и завершённые задачи.';
    }
    $('deleteRecordForm').elements.deleteMode.value = !count ? 'history' : selection ? 'disk' : 'trash';
    request.ready = true;
    updateDeleteRecordMode();
    $('confirmDeleteRecord').hidden = false;
  } catch (error) {
    if (request.controller.signal.aborted) return;
    if (!selection && error.status === 404) return refreshDeletedRecord('Карточка уже удалена из медиатеки');
    notice.textContent = error.message;
    $('deleteStorageLink').hidden = !selection?.job_id;
  }
}
$('deleteStorageLink').addEventListener('click', () => { closeDeleteRecord(); switchView('storage'); });
function closeDeleteRecord() { $('deleteRecordDialog').close(); }
$('deleteRecordOptions').addEventListener('change', updateDeleteRecordMode);
$('deleteDiskConfirmed').addEventListener('change', updateDeleteRecordMode);
$('closeDeleteRecord').addEventListener('click', closeDeleteRecord);
$('cancelDeleteRecord').addEventListener('click', closeDeleteRecord);
$('deleteRecordDialog').addEventListener('close', () => {
  pendingDeleteRecord?.controller.abort();
  pendingDeleteRecord = null;
});
$('deleteRecordForm').addEventListener('submit', async event => {
  event.preventDefault();
  const request = pendingDeleteRecord;
  if (!request?.ready) return;
  const mode = $('deleteRecordForm').elements.deleteMode.value;
  if (mode === 'disk' && !$('deleteDiskConfirmed').checked) return;
  request.ready = false;
  $('deleteRecordError').hidden = true;
  $('deleteRecordOptions').disabled = true;
  $('confirmDeleteRecord').disabled = true;
  try {
    const result = request.selection
      ? await api('/api/storage/removal/execute', 'POST', {...request.selection, token: request.token})
      : await api(request.url, 'DELETE', {mode, token: request.token});
    if (request !== pendingDeleteRecord) return loadArchive();
    await refreshDeletedRecord(result.message || 'Запись удалена');
  } catch (error) {
    if (request !== pendingDeleteRecord) return;
    if (error.status === 404) return refreshDeletedRecord('Карточка уже удалена из медиатеки');
    request.ready = true;
    $('deleteRecordOptions').disabled = false;
    updateDeleteRecordMode();
    $('deleteRecordError').textContent = error.message;
    $('deleteRecordError').hidden = false;
  }
});
$('historyRows').addEventListener('click', async event => {
  const btn = event.target.closest('button[data-action]'); if (!btn) return;
  if (btn.dataset.action === 'copy') return copyPaths(Number(btn.dataset.record));
  if (btn.dataset.action === 'dismiss') return setIssueDismissed(btn.dataset.id,btn.dataset.dismiss==='true');
  if (btn.dataset.action === 'delete') return openDeleteRecord(btn.dataset.id);
  if (btn.dataset.action === 'details') return openRecordDetail(btn.dataset.id);
  if (btn.dataset.action === 'preview') {
    const source = archivePage ? archivePage.records : appState.recordings;
    const rec = source.find(item => item.id === btn.dataset.id);
    openRecordingVideo(0, rec);
    return;
  }
  if (btn.dataset.action === 'reveal') return revealRecordFolder(btn.dataset.id,btn);
});

// Library views and filters. Every filter is applied server-side to the full
// history; pagination never filters only the currently loaded 50 entries.
$('libraryShowRecords').addEventListener('click',()=>setLibraryTab('records'));
$('libraryShowTrash').addEventListener('click',()=>setLibraryTab('trash'));
$('libraryShowHistory').addEventListener('click',()=>setLibraryTab('streamers'));
$('archiveEmptyAction').addEventListener('click', event => {
  if (event.currentTarget.value === 'error') return loadArchive();
  if (['filtered','favorites'].includes(event.currentTarget.value)) return $('libraryResetFilters').click();
  openChannel(null);
});
$('libraryViewToggle').addEventListener('click', () => setLibraryView('table'));
$('libraryGridView').addEventListener('click', () => setLibraryView('grid'));
function setLibraryView(view) {
  libraryView = view;
  try { localStorage.setItem('jeyvo-library-view',libraryView); } catch (_) {}
  if (archivePage) renderHistory();
  else loadArchive();
}
for(const id of ['recordingStatusFilter','recordingVerifyFilter']) $(id).addEventListener('change',()=>loadArchive(true));
$('recordingChannelFilter').addEventListener('input',()=>{clearTimeout(archiveSearchTimer);archiveSearchTimer=setTimeout(()=>loadArchive(true),320);});
// The brand opens the start of the archive. Player Back keeps the previous view.
function openLibraryHome() {
  libraryTab = 'records';
  archiveOffset = 0;
  archiveScroll = 0;
  switchView('library');
}
function setLibraryTab(tab) {
  libraryTab=tab;
  $('libraryRecordsPanel').hidden=tab!=='records';
  $('trashPanel').hidden=tab!=='trash';
  $('streamerHistoryPanel').hidden=tab!=='streamers';
  $('libraryToplineActions').hidden=tab!=='records';
  $('recordingsCount').hidden=tab!=='records';
  for(const [id,value] of [['libraryShowRecords','records'],['libraryShowHistory','streamers'],['libraryShowTrash','trash']]) {
    $(id).classList.toggle('active',tab===value);$(id).setAttribute('aria-pressed',String(tab===value));
  }
  if(tab==='trash') loadTrash();
  else if(tab==='streamers') window.JeyvoHistory4640?.refresh?.();
  else loadArchive();
}
async function loadTrash(){
  try{
    const data=await api('/api/trash');
    const items=data.items||[];
    $('trashCount').textContent=countLabel(items.length,'запись','записи','записей')+' в корзине';
    $('trashRows').innerHTML=items.length?items.map(item=>`<tr>
      <td><div class="cell-primary">${escapeHtml(item.name||'Запись')}</div><div class="cell-secondary">${escapeHtml(item.title||'')}</div></td>
      <td class="date-primary">${escapeHtml(dateTime(item.created_at).join(' '))}</td><td>${bytes(item.bytes)}</td>
      <td class="right"><button class="path-button" type="button" data-trash="restore" data-id="${escapeHtml(item.id)}">Восстановить</button>
      <button class="path-button delete-record-action" type="button" data-trash="purge" data-id="${escapeHtml(item.id)}">Удалить навсегда</button></td></tr>`).join(''):'<tr><td colspan="4" class="empty">Корзина пуста</td></tr>';
  }catch(e){toast('Корзина: '+e.message,true)}
}
$('trashRows').addEventListener('click',async event=>{
 const button=event.target.closest('button[data-trash]');if(!button)return;
 const id=button.dataset.id;
 if(button.dataset.trash==='purge'&&!confirm('Окончательно удалить файлы из корзины? Это действие нельзя отменить.'))return;
 button.disabled=true;
 try{
  if(button.dataset.trash==='restore') await api('/api/trash/'+encodeURIComponent(id)+'/restore','POST',{});
  else await api('/api/trash/'+encodeURIComponent(id),'DELETE',{});
  toast(button.dataset.trash==='restore'?'Запись восстановлена':'Файлы удалены окончательно');
  await loadTrash();await refresh();archivePage=null;
 }catch(e){toast(e.message,true)}finally{button.disabled=false}
});
for (const container of [$('libraryGrid'), $('historyRows')]) {
  container.addEventListener('error', event => {
    if (event.target?.tagName !== 'IMG') return;
    event.target.hidden = true;
    event.target.closest('.library-card-poster')?.classList.add('is-missing');
  }, true);
}
$('libraryGrid').addEventListener('click',async event=>{
  const btn=event.target.closest('button[data-action]');if(!btn)return;
  const action=btn.dataset.action;
  if(action==='details')return openRecordDetail(btn.dataset.id);
  if(action==='preview'){
    const rec=(archivePage?.records||appState?.recordings||[]).find(r=>r.id===btn.dataset.id);
    if(rec)openRecordingVideo(0,rec);
    return;
  }
  if(action==='copy')return copyPaths(Number(btn.dataset.record));
  if(action==='dismiss')return setIssueDismissed(btn.dataset.id,btn.dataset.dismiss==='true');
  if(action==='delete')return openDeleteRecord(btn.dataset.id);
  if(action==='reveal')return revealRecordFolder(btn.dataset.id,btn);
});
// Only one overflow menu should be open; Escape or an outside click closes it.
document.addEventListener('click',event=>{
  for(const menu of document.querySelectorAll('.jv-record-menu[open]')){
    if(!menu.contains(event.target))menu.open=false;
  }
});
document.addEventListener('keydown',event=>{
  if(event.key==='Escape')document.querySelectorAll('.jv-record-menu[open]').forEach(menu=>menu.open=false);
});
const {parseTimecode, formatTimecode} = window.JeyvoTimecodes;
const recordChatPageSize = 50;
const recordChatList = $('recordChat');
let recordChatWindow;
let recordChatArtwork;
let recordChatAuthor = '';
let recordChatSearchTimer;
const recordChatBadges = new Map();
const recordChatEmotes = new Map();
let loadedMarkers = [];
let editingMarkerId = null;
function playableRecord(record) {
  if(record?.status === 'recording') return (record.files||[]).some(file=>/\.ts(?:\.part)?$/i.test(file.path||''));
  return record?.files?.length === 1 && /\.(mp4|mov)$/i.test(record.files[0].path || '') &&
    ['done', 'stopped', 'incomplete'].includes(record.status);
}
function resetMarkerEditor() {
  editingMarkerId = null;
  $('recordMarkerLabel').value = '';
  $('recordMarkerTime').value = '';
  $('recordAddMarker').textContent = 'Добавить';
  $('recordCancelMarkerEdit').hidden = true;
}
function renderVideoMarkers(markers = loadedMarkers) {
  const select = $('videoMarkers');
  select.hidden = !markers.length;
  select.innerHTML = '<option value="">Перейти к маркеру…</option>' + markers.map(m =>
    `<option value="${Number(m.at_seconds)}">${formatTimecode(m.at_seconds)} · ${escapeHtml(m.label)}</option>`).join('');
}
async function loadRecordingAnnotations(id) {
  try {
    const payload = await api('/api/recordings/' + encodeURIComponent(id) + '/markers');
    if (focusedRecordId !== id) return;
    loadedMarkers = (payload.markers || []).slice().sort((a, b) => a.at_seconds - b.at_seconds || String(a.id).localeCompare(String(b.id)));
    const canSeek = playableRecord(focusedRecord);
    $('recordMarkerCount').textContent = loadedMarkers.length ? '(' + loadedMarkers.length + ')' : '';
    $('recordMarkers').innerHTML = loadedMarkers.length ? loadedMarkers.map(m =>
      `<div class="record-annotation-item"><button type="button" class="annotation-time" data-seek="${Number(m.at_seconds)}" title="Перейти к моменту" ${canSeek ? '' : 'disabled'}>${formatTimecode(m.at_seconds)}</button>` +
      `<span>${escapeHtml(m.label)}</span><div class="annotation-actions"><button class="icon-button" type="button" data-marker-edit="${escapeHtml(m.id)}" aria-label="Изменить маркер">Изменить</button>` +
      `<button class="icon-button danger" type="button" data-marker-delete="${escapeHtml(m.id)}" aria-label="Удалить маркер">Удалить</button></div></div>`).join('') : '<p class="record-annotation-empty">Маркеров нет</p>';
    renderVideoMarkers();
  } catch(e) {if (focusedRecordId === id) $('recordMarkers').textContent = e.message;}
}
function recordChatEmoteHTML(m) {
  const builtIn = new Map();
  for (const entry of Array.isArray(m?.twitch_emotes) ? m.twitch_emotes : []) {
    if (/^[0-9]{1,16}$/.test(entry?.id || '') && typeof entry.code === 'string') {
      builtIn.set(entry.code,{provider:'twitch',id:entry.id});
    }
  }
  return String(m?.text || '').split(/(\s+)/u).map(token=>{
    const item = builtIn.get(token) || recordChatEmotes.get(token);
    if (!item) return escapeHtml(token);
    if (!/^(?:twitch|7tv|bttv|ffz)$/.test(item.provider) || !/^[a-zA-Z0-9]{1,32}$/.test(item.id)) return escapeHtml(token);
    return `<img class="jv-record-chat-emote" src="/api/emotes/${item.provider}/${item.id}" alt="${escapeHtml(token)}" loading="lazy" decoding="async">`;
  }).join('');
}
function recordChatBadgeHTML(m) {
  const shown = new Set();
  return (Array.isArray(m?.badges) ? m.badges.slice(0,12) : []).map(b=>{
    const name = String(b?.name || ''), version = String(b?.version || '');
    if (!/^[a-z0-9_-]{1,32}$/.test(name) || !/^[a-zA-Z0-9_-]{1,24}$/.test(version) || shown.has(name)) return '';
    shown.add(name);
    const artwork = recordChatBadges.get(name+'/'+version);
    if (artwork && /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/.test(artwork.image_id)) {
      return `<img class="jv-record-chat-badge" src="/api/badges/${artwork.image_id}" title="${escapeHtml(artwork.title || name)}" alt="${escapeHtml(name)}" loading="lazy">`;
    }
    // Missing official Twitch artwork must never be impersonated by fake icons.
    return `<span class="sr-only">${escapeHtml(name)} · ${escapeHtml(version)}</span>`;
  }).join('');
}
function renderRecordChatPage(page){
  const canSeek=playableRecord(focusedRecord);
  const rows=page.messages.map((m,index)=>{
    const at=Number.isFinite(Number(m.at_seconds)) ? Math.max(0,Number(m.at_seconds)) : 0;
    const color=typeof m.color==='string' && /^#[0-9a-fA-F]{6}$/.test(m.color) ? ` style="color:${m.color}"` : '';
    const reply=(typeof m.reply_to_user==='string' && m.reply_to_user.length<81 && m.reply_to_user)
      ? `<div class="jv-record-chat-reply">↳ ${escapeHtml(m.reply_to_user)}${m.reply_to_text ? ' · '+escapeHtml(String(m.reply_to_text).slice(0,100)) : ''}</div>`:'';
    return `<div class="record-annotation-item jv-record-chat-row">`+
     `<button type="button" class="annotation-time" data-seek="${at}" title="Перейти к моменту" ${canSeek ? '' : 'disabled'}>${formatTimecode(at)}</button>`+
     `<span class="jv-record-chat-message">${reply}${recordChatBadgeHTML(m)}<button type="button" class="jv-record-chat-user" data-chat-author="${index}" title="Все сообщения автора"${color}>${escapeHtml(m.user || 'Viewer')}:</button> ${recordChatEmoteHTML(m)}</span>`+
     `<div class="annotation-actions"><button class="icon-button" type="button" data-chat-marker="${index}" title="Сохранить момент из чата">+ Маркер</button></div></div>`;
  });
  page.node.innerHTML = rows.join('');
}
function recordChatMessage(button, index) {
  const page = recordChatWindow?.pages.find(item => item.node === button.closest('.record-chat-page'));
  return page?.messages[Number(index)];
}
async function loadRecordChatArtwork(id){
  const {signal} = recordChatArtwork;
  recordChatBadges.clear();
  recordChatEmotes.clear();
  const [badges,emotes]=await Promise.allSettled([
    api('/api/recordings/'+encodeURIComponent(id)+'/badges','GET',undefined,signal),
    api('/api/recordings/'+encodeURIComponent(id)+'/emotes','GET',undefined,signal)
  ]);
  if (signal.aborted || focusedRecordId!==id) return;
  if(badges.status==='fulfilled')for(const item of Array.isArray(badges.value.badges)?badges.value.badges:[]){
    if(typeof item.name==='string' && typeof item.version==='string' && /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/.test(item.image_id||'')) recordChatBadges.set(item.name+'/'+item.version,item);
  }
  if(emotes.status==='fulfilled')for(const item of Array.isArray(emotes.value.emotes)?emotes.value.emotes:[]){
    if(typeof item.code==='string' && item.code.length<101 && /^(?:twitch|7tv|bttv|ffz)$/.test(item.provider||'') && /^[a-zA-Z0-9]{1,32}$/.test(item.id||'')) recordChatEmotes.set(item.code,{provider:item.provider,id:item.id});
  }
  const pages = recordChatWindow?.pages;
  if (!pages?.length || (!recordChatBadges.size && !recordChatEmotes.size)) return;
  const top = recordChatList.getBoundingClientRect().top;
  const row = Array.from(recordChatList.querySelectorAll('.jv-record-chat-row')).find(el => el.getBoundingClientRect().bottom > top);
  const anchor = row?.querySelector('[data-chat-author]');
  const container = row?.parentElement;
  const before = row?.getBoundingClientRect().top;
  pages.forEach(renderRecordChatPage);
  if (anchor) recordChatList.scrollTop += container.children[anchor.dataset.chatAuthor].getBoundingClientRect().top - before;
}
$('recordChatOpenPlayer').addEventListener('click',()=>{
  if(!focusedRecord || !playableRecord(focusedRecord)) return;
  const record = focusedRecord;
  $('recordDetailDialog').close();
  window.JeyvoPlayerUI?.open?.(record);
});
$('recordChat').addEventListener('error', event=>{
  const img = event.target;
  if(img?.tagName!=='IMG')return;
  if(img.classList.contains('jv-record-chat-badge')) {
    img.remove();
  }else if(img.classList.contains('jv-record-chat-emote')) {
    img.replaceWith(document.createTextNode(img.alt || ''));
  }
},true);
// Keep three batches of variable-height rows. Only the server's physical
// line offsets survive eviction, so filtered searches can page back exactly.
function clearRecordChat() {
  clearTimeout(recordChatSearchTimer);
  recordChatWindow?.controller.abort();
  recordChatWindow = null;
  recordChatList.replaceChildren();
  $('recordChatRetry').hidden = true;
  $('recordChatStatus').textContent = '';
}
function resetRecordChat() {
  clearRecordChat();
  if (!focusedRecordId) return;
  recordChatWindow = {
    id: focusedRecordId, author: recordChatAuthor, query: $('recordChatSearch').value.trim(),
    pages: [], offsets: [0], controller: new AbortController(), loading: false
  };
  recordChatList.scrollTop = 0;
  checkRecordChatEdges();
}
function checkRecordChatEdges() {
  const state = recordChatWindow;
  if (!state || state.loading || !$('recordChatRetry').hidden || !recordChatList.clientHeight) return;
  const {scrollHeight, scrollTop, clientHeight} = recordChatList;
  const threshold = Math.min(300, clientHeight * 0.75);
  const first = state.pages[0], last = state.pages.at(-1);
  if (first?.number > 0 && scrollTop < threshold) {
    void loadRecordingChat(state, first.number - 1, true);
  } else if (scrollHeight - scrollTop - clientHeight < threshold) {
    const next = last ? last.number + 1 : 0;
    if (state.offsets[next] !== undefined) void loadRecordingChat(state, next, false);
  }
}
async function loadRecordingChat(state, number, backwards) {
  state.loading = true;
  const {id, query, author, controller, pages, offsets} = state;
  const messages = [];
  let offset = offsets[number], more = true;
  if (!pages.length) $('recordChatStatus').textContent = 'Загрузка…';
  try {
    // A sparse search can hit the server scan budget before finding a match.
    while (more && messages.length < recordChatPageSize) {
      const url = '/api/recordings/' + encodeURIComponent(id) + '/chat?offset=' + offset +
        '&limit=' + (recordChatPageSize - messages.length) + '&q=' + encodeURIComponent(query) +
        (author ? '&author=' + encodeURIComponent(author) : '');
      const payload = await api(url, 'GET', undefined, controller.signal);
      if (state !== recordChatWindow || !recordChatList.clientHeight) return;
      const batch = payload.messages || [];
      messages.push(...batch);
      const next = Number.isSafeInteger(payload.next_offset) ? payload.next_offset : offset + batch.length;
      more = payload.has_more && next > offset;
      offset = next;
    }
    if (!messages.length) {
      offsets.length = number;
      if (!pages.length) {
        recordChatList.innerHTML = '<p class="record-annotation-empty">' +
          (query || author ? 'Совпадений нет' : 'Сообщений нет') + '</p>';
        $('recordChatStatus').textContent = '';
      }
      return;
    }
    // The reader may have reversed direction while the request was in flight.
    const {scrollTop, scrollHeight, clientHeight} = recordChatList;
    const distance = backwards ? scrollTop : scrollHeight - scrollTop - clientHeight;
    if (pages.length && distance > clientHeight) {
      requestAnimationFrame(checkRecordChatEdges);
      return;
    }
    if (!recordChatArtwork) {
      recordChatArtwork = new AbortController();
      void loadRecordChatArtwork(id);
    }
    const page = {number, messages, node: document.createElement('div')};
    page.node.className = 'record-chat-page';
    renderRecordChatPage(page);
    if (more) offsets[number + 1] = offset;
    else offsets.length = number + 1;

    // Measure a retained page, not the total height. Prepending one page
    // and removing another can otherwise shift the message being read.
    const anchor = (backwards ? pages[0] : pages.at(-1))?.node;
    const before = anchor?.getBoundingClientRect().top;
    if (backwards) {
      pages.unshift(page);
      recordChatList.prepend(page.node);
      if (pages.length > 3) pages.pop().node.remove();
    } else {
      pages.push(page);
      recordChatList.append(page.node);
      if (pages.length > 3) pages.shift().node.remove();
    }
    if (anchor) recordChatList.scrollTop += anchor.getBoundingClientRect().top - before;
    const start = pages[0].number * recordChatPageSize + 1;
    const last = pages.at(-1);
    $('recordChatStatus').textContent = start + '–' + (last.number * recordChatPageSize + last.messages.length);
  } catch (e) {
    if (state !== recordChatWindow) return;
    $('recordChatStatus').textContent = 'Ошибка загрузки';
    $('recordChatRetry').hidden = false;
  } finally {
    state.loading = false;
  }
}
recordChatList.addEventListener('scroll', checkRecordChatEdges, {passive:true});
new ResizeObserver(checkRecordChatEdges).observe(recordChatList);
$('recordChatRetry').addEventListener('click', () => {
  $('recordChatRetry').hidden = true;
  checkRecordChatEdges();
});
function filterRecordChatByAuthor(name) {
  if (!focusedRecordId) return;
  clearTimeout(recordChatSearchTimer);
  recordChatAuthor = name;
  $('recordChatAuthor').hidden = !name;
  $('recordChatAuthor').textContent = name + ' ×';
  $('recordChatSearch').value = '';
  $('recordChatSearch').placeholder = name ? 'Поиск в сообщениях автора' : 'Поиск по всему архиву чата';
  resetRecordChat();
}
$('recordChatAuthor').addEventListener('click', () => filterRecordChatByAuthor(''));
$('recordChatSearch').addEventListener('input', () => {
  clearRecordChat();
  recordChatSearchTimer = setTimeout(resetRecordChat, 300);
});
$('recordCancelMarkerEdit').addEventListener('click', resetMarkerEditor);
$('recordMarkers').addEventListener('click', async event => {
  const seek = event.target.closest('button[data-seek]');
  if (seek) { openRecordingVideo(Number(seek.dataset.seek)); return; }
  const edit = event.target.closest('button[data-marker-edit]');
  if (edit) {
    const marker = loadedMarkers.find(m => m.id === edit.dataset.markerEdit);
    if (!marker) return;
    editingMarkerId = marker.id;
    $('recordMarkerLabel').value = marker.label;
    $('recordMarkerTime').value = String(marker.at_seconds);
    $('recordAddMarker').textContent = 'Сохранить';
    $('recordCancelMarkerEdit').hidden = false;
    $('recordMarkerLabel').focus();
    return;
  }
  const remove = event.target.closest('button[data-marker-delete]');
  if (!remove) return;
  const id = focusedRecordId;
  const marker = loadedMarkers.find(m => m.id === remove.dataset.markerDelete);
  if (!marker || !id || !confirm('Удалить маркер «' + marker.label + '»?')) return;
  remove.disabled = true;
  try {
    await api('/api/recordings/' + encodeURIComponent(id) + '/markers/' + encodeURIComponent(marker.id), 'DELETE', {});
    if (editingMarkerId === marker.id) resetMarkerEditor();
    toast('Маркер удалён');
    await loadRecordingAnnotations(id);
  } catch(e) { toast(e.message, true); } finally { remove.disabled = false; }
});
$('recordChat').addEventListener('click', event => {
  const author = event.target.closest('button[data-chat-author]');
  if (author) return filterRecordChatByAuthor(recordChatMessage(author, author.dataset.chatAuthor)?.user || '');
  const seek = event.target.closest('button[data-seek]');
  if (seek) { openRecordingVideo(Number(seek.dataset.seek)); return; }
  const add = event.target.closest('button[data-chat-marker]');
  if (!add) return;
  const msg = recordChatMessage(add, add.dataset.chatMarker);
  if (!msg) return;
  resetMarkerEditor();
  window.JeyvoRecordingPages?.selectRecordTab('recordMarkersFold');
  $('recordMarkerLabel').value = ('Чат: ' + msg.user + ' — ' + msg.text).slice(0, 160);
  $('recordMarkerTime').value = String(msg.at_seconds || 0);
  $('recordMarkerLabel').focus();
});
$('recordAddMarker').addEventListener('click', async () => {
  const id = focusedRecordId;
  if (!id) return;
  const label = $('recordMarkerLabel').value.trim();
  if (!label) return toast('Укажи название маркера', true);
  const input = $('recordMarkerTime').value.trim();
  const at_seconds = input ? parseTimecode(input) : Math.max(0, Number(focusedRecord?.duration_seconds) || 0);
  if (at_seconds === null) return toast('Введи секунды, ММ:СС или ЧЧ:ММ:СС', true);
  const button = $('recordAddMarker');
  button.disabled = true;
  try {
    const path = '/api/recordings/' + encodeURIComponent(id) + '/markers' +
      (editingMarkerId ? '/' + encodeURIComponent(editingMarkerId) : '');
    await api(path, editingMarkerId ? 'PATCH' : 'POST', {label, at_seconds});
    toast(editingMarkerId ? 'Маркер обновлён' : 'Маркер сохранён');
    resetMarkerEditor();
    await loadRecordingAnnotations(id);
  } catch(e) {toast(e.message, true);} finally {button.disabled = false;}
});
function recoverableSummaryDetails(details) {
  // Keep capture and file durations visible together; hiding them prevents
  // diagnosis of truncated captures or successful partial recoveries.
  return details;
}
let focusedRecord=null;
// GPU availability is detected by the installed FFmpeg encoder list.
// The encoder driver is still validated during an actual repair job.
window.JeyvoGPU={capabilities:null,has(name){
  const c=this.capabilities||{};
  return name==='h264_nvenc'?!!c.nvenc_h264:name==='h264_videotoolbox'?!!c.videotoolbox_h264:false;
}};
async function refreshRecoveryGPU(recordID,singleMP4){
  const info=$('recordRecoveryGPUInfo');
  if (!singleMP4) {info.hidden=true;return;}
  info.hidden=false;info.textContent='Проверяем доступные GPU-энкодеры…';
  try {
    const caps=await api('/api/video/capabilities');
    if(focusedRecordId!==recordID)return;
    window.JeyvoGPU.capabilities=caps;
    for (const option of $('recordRecoveryEncoder').options) {
      if(['h264_nvenc','h264_videotoolbox'].includes(option.value)) {
        option.hidden=!window.JeyvoGPU.has(option.value);
        option.disabled=option.hidden;
      }
    }
    const available=[caps.nvenc_h264?'NVIDIA NVENC':'',caps.videotoolbox_h264?'Apple VideoToolbox':''].filter(Boolean);
    info.textContent=available.length?'GPU H.264: '+available.join(', ')+'. При ошибке GPU автоматическое восстановление может перейти на CPU. Драйвер проверяется во время обработки.':'GPU H.264 не обнаружен в FFmpeg. Без перекодирования можно использовать copy; при автоматическом восстановлении возможно кодирование на CPU.';
    // Auto keeps the verified stream-copy attempt ahead of GPU re-encoding.
  }catch(err){if(focusedRecordId===recordID)info.textContent='GPU недоступен: '+err.message;}
}
// Short names stay readable even when the archive sits several folders deep.
function recordFileInfo(path, label, note) {
  const name = String(path || '').split(/[\\/]/).pop();
  const location = name && name !== path
    ? `<details class="record-location"><summary>${escapeHtml(name)}</summary><div>${escapeHtml(path)}</div></details>`
    : `<div>${escapeHtml(name)}</div>`;
  return `<div class="record-file-info"><strong>${escapeHtml(label)}</strong>${location}<small>${note}</small></div>`;
}

async function openRecordDetail(id, onMissing){
 try{
  const payload=await api('/api/recordings/'+encodeURIComponent(id));
  const r=payload.record;focusedRecord=r;focusedRecordId=r.id;
  $('recordDetailTitle').textContent=r.title||r.name||'Запись';
  $('recordDiagnosticExport').href='/api/monitor/record-report?record_id='+encodeURIComponent(r.id);
  const recordState = recordRecoveryState(r);
  const restorationLabel = recordState === 'recovered' ? ' · Восстановлено и проверено' : recordState === 'partial' ? ' · Восстановлено частично' : '';
  $('recordDetailSubtitle').textContent=[r.title && r.name, dateTime(r.started_at).join(' ')].filter(Boolean).join(' · ') + restorationLabel;
  const poster=$('recordDetailPoster');
  poster.hidden=true;
  poster.onload=()=>{if(focusedRecordId===r.id)poster.hidden=false;};
  poster.src='/api/recordings/'+encodeURIComponent(r.id)+'/poster?size=cover';
  const mediaLength=Number(r.verification?.duration_seconds)||0;
  const captureLength=Number(r.duration_seconds)||0;
  const timelineWrong=recordDurationDrift(r);
  const verificationText = r.verification?.status === 'failed' ? 'Ошибка проверки' :
    r.verification?.status === 'verified' ? (r.verification.deep_verified || /^(?:Полная проверка декодирования FFmpeg пройдена|Полное декодирование FFmpeg и профиль)/i.test(r.verification?.warning||'') ? 'Декодирование пройдено' : 'Проверено') :
    r.verification?.status === 'basic' ? 'Только контейнер' : 'Не проводилась';
  const details=[['Состояние',recordStates[r.status]||r.status],['Восстановление',recordState === 'recovered' ? 'Готово' : recordState === 'partial' ? 'Частичное' : recordState === 'failed' ? 'Ошибка проверки' : recordState === 'timeline_mismatch' ? 'Неясная временная шкала' : 'Не требовалось'],['Время захвата',duration(r.duration_seconds)],['Длительность MP4',mediaLength>0?duration(mediaLength):'—'],['Размер',bytes(r.bytes)],['Части',String((r.source_files?.length||0) || (r.files?.length||0))],['Исходный контейнер',(()=>{const fs=[...(r.source_files||[]),...(r.files||[])];if(!fs.length)return 'Не определён';const kinds=new Set(fs.map(f=>/\.ts(?:\.part)?$/i.test(f.path||'')?'MPEG-TS':/\.(mp4|m4s|mov)$/i.test(f.path||'')?'fMP4/MP4':'Другой'));return [...kinds].join(', ');})()],['Кодек',r.verification?.video_codec||'Не определён'],['Разрешение',r.verification?.width?`${r.verification.width} × ${r.verification.height}`:'—'],['Звук',r.verification?.audio_codec||'Не определён'],['Проверка',verificationText]];
  const mediaCheck=r.verification||{};
  if(mediaCheck.video_seconds && mediaCheck.audio_seconds) details.push(['Видео / звук',duration(mediaCheck.video_seconds)+' / '+duration(mediaCheck.audio_seconds)],['Разница длительности',Math.abs(mediaCheck.video_seconds-mediaCheck.audio_seconds).toFixed(2)+' с']);
  if(mediaCheck.video_frames) details.push(['Кадры',Number(mediaCheck.video_frames).toLocaleString('ru-RU')]);
  if(mediaCheck.seek_checks) details.push(['Перемотки',String(mediaCheck.seek_checks)]);
  const resolution = r.verification?.width && r.verification?.height ? r.verification.width + ' × ' + r.verification.height : '';
  $('recordMediaInfo').textContent = [recordStates[r.status] || r.status, duration(mediaLength || captureLength), resolution, bytes(r.bytes)].filter(Boolean).join('  ·  ');
  $('recordRevealFolder').hidden = !(r.files?.length || r.source_files?.length);
  const shownDetails = recoverableSummaryDetails(details);
  $('recordDetailSummary').innerHTML=shownDetails.map(([name,value])=>`<div class="${recordState === 'failed' && name==='Проверка'?'problem':''}"><dt>${escapeHtml(name)}</dt><dd>${escapeHtml(value)}</dd></div>`).join('');
  const hlsBoundaryLabels={filtered_ad_gap:'Разрыв после рекламной паузы',hls_discontinuity:'HLS DISCONTINUITY',container_changed:'Изменился формат исходных сегментов',fmp4_init_changed:'Изменились данные fMP4 init',missing_hls_segment:'Не удалось восстановить HLS-сегмент'};
  const hlsBoundary=(f)=>f.boundary_reason?` <span class="field-note">· ${escapeHtml(hlsBoundaryLabels[f.boundary_reason]||f.boundary_reason)}</span>`:'';
  const mainFiles=(r.files||[]).map((f,i)=>{
    const label = r.files.length === 1 ? 'Видео' : 'Часть ' + (i + 1);
    return `<div class="record-file">${recordFileInfo(f.path, label, bytes(f.bytes) + hlsBoundary(f))}</div>`;
  });
  const sources=(r.source_files||[]).map((f,i)=>
    `<div class="record-file" data-original="${i}">${recordFileInfo(f.path, 'Исходник ' + (i + 1), bytes(f.bytes) + hlsBoundary(f))}</div>`);
  $('recordDetailFiles').innerHTML=[...mainFiles,...sources].join('');
  $('recordRawSources').textContent='Проверяем исходники…';
  const issues=[['Потеряно HLS-сегментов',r.missing_segments||0],['Переподключений',r.reconnects||0],['Повторных запросов сегментов',r.segment_retries||0],['Спасено сегментов',r.recovered_segments||0],['Пропущено рекламы',duration(r.ads_filtered_seconds)],['Причина',r.reason||'—'],['Проверка',r.verification?.warning||'—'],['Ошибки обработки',(r.remux_errors||[]).join('; ')||'—'],['Длительность',r.recovery_partial?`Частично спасено ${duration(mediaLength)} из ${duration(captureLength)}; оригинал сохранён`:timelineWrong?`В MP4 ${duration(mediaLength)}, время захвата ${duration(captureLength)}. Это не доказывает повреждение: возможны пропуски, реклама или неполный эфир`:'Совпадает с захваченной']];
  $('recordDetailDiagnostic').innerHTML=issues.map(([key,value])=>`<div class="record-diagnostic-item ${(key==='Проверка'&&r.verification?.status==='failed')||(key==='Длительность'&&timelineWrong&&r.verification?.status==='failed')||(key==='Потеряно HLS-сегментов'&&value>0)?'problem':''} ${['Причина','Проверка','Ошибки обработки','Длительность'].includes(key)?'record-diagnostic-item--wide':''}"><dt>${escapeHtml(key)}</dt><dd>${escapeHtml(value)}</dd></div>`).join('');
  const singleMP4=r.files?.length===1 && /\.(mp4|mov)$/i.test(r.files[0].path||'');
  const recoverable=(r.files?.length>1 || (r.files?.length===1 && /\.(ts|mp4|mov)$/i.test(r.files[0].path||''))) && !['recording','finalizing'].includes(r.status);
  const repairedHealthy=recordState==='recovered';
  const repairedPartial=recordState==='partial';
  const repairedAny=repairedHealthy || repairedPartial;
  const requiresRepair=singleMP4 && recordState==='failed';
  $('recordMacFold').hidden=!singleMP4;
  $('recordMacFold').open=false;
  $('recordMacInspect').disabled=!singleMP4;
  $('recordMacRecode').disabled=!singleMP4 || / - macOS H264\.(?:mp4|mov)$/i.test(r.files?.[0]?.path||'');
  $('recordMacCopy').disabled=!singleMP4;
  $('recordMacReport').textContent = 'Проверка ещё не запускалась. Даже обычные параметры H.264/AAC не гарантируют работу QuickTime.';
  const partsCount = r.files?.length || 0;
  const rebuildFromParts = recoverable && partsCount > 1;
  $('recordRepairPrimary').hidden = !recoverable || repairedAny;
  $('recordRepairPrimary').textContent = rebuildFromParts ? `Пересобрать из ${partsCount} частей` : 'Исправить MP4';
  $('recordRecoveryRow').hidden = !recoverable || repairedAny;
  const canFill = recoverable && r.platform?.toLowerCase()==='twitch' && !r.import_vod_id && r.missing_segments>0 && [...(r.files||[]),...(r.source_files||[])].some(p=>/\.ts$/i.test(p.path||''));
  $('recordVodUrl').value='';
  $('recordVodFill').hidden=!canFill;
  const showRecoveryPanel = recoverable && (canFill || requiresRepair || repairedPartial || rebuildFromParts || (r.remux_errors||[]).length>0 || ['incomplete','interrupted'].includes(r.status));
  $('recordRepairPrimary').hidden = !showRecoveryPanel || (repairedAny && !canFill);
  if(canFill) $('recordRepairPrimary').textContent='Восстановить из VOD';
  $('recordRecoveryFold').hidden=!showRecoveryPanel;
  $('recordRecoveryFold').dataset.title = repairedHealthy ? 'Восстановлено' : repairedPartial ? 'Восстановлено частично' : requiresRepair ? 'Проблема с видео' : 'Дополнительная обработка';
  $('recordRecoveryFold').classList.toggle('sw24-recovery-complete', repairedAny);
  $('recordRecoveryFold').classList.toggle('sw24-recovery-partial', repairedPartial);
  // The compact record view deliberately hides <summary>. A closed <details>
  // would therefore show only a decorative title and make repair unreachable.
  $('recordRecoveryFold').open = showRecoveryPanel;
  $('recordRecoveryHelp').textContent=singleMP4 ?
    (repairedHealthy ? 'Эта запись уже восстановлена и проверена. Исходный файл сохранён. Повторное исправление не требуется.' :
      repairedPartial ? 'Сохранившаяся часть видео восстановлена и проверена, но длительность меньше времени захвата. Это не означает повреждение текущего MP4. Оригинал сохранён; повторное кодирование не вернёт потерянные кадры.' :
      r.recovery_partial ? 'Сохранены доступные кадры, но часть записи утрачена. Оригинал находится в разделе «Файлы». Перекодирование не восстановит отсутствующие кадры.' :
      'Сначала проверь архив исходных частей. Если их нет, попробуй H.264 на GPU (NVENC/VideoToolbox) или быструю сборку copy без перекодирования. В автоматическом режиме после ошибки GPU возможен переход на CPU. Потерянные кадры восстановить нельзя.') :
    partsCount===1 ? 'Jeyvo соберёт MP4 из сохранённого TS. В режиме «Автоматически» сначала попробует копирование без потерь, при повреждении пакетов — GPU, затем CPU. Пропущенные сегменты вернуть нельзя. Исходник сохранится.' :
    `Jeyvo повторно соберёт ${partsCount} исходных частей в отдельный MP4. Начни с «Без перекодирования» — исходники останутся на месте. Для результата потребуется примерно столько же свободного места, сколько занимают части (${bytes(r.files?.reduce((sum, part) => sum + Number(part.bytes || 0), 0))}), плюс резерв.`;
  for (const option of $('recordRecoveryEncoder').options) {
    const onlyForParts=singleMP4 && !['auto','copy','libx264','h264_nvenc','h264_videotoolbox'].includes(option.value);
    const unsupportedGPU=singleMP4 && ['h264_nvenc','h264_videotoolbox'].includes(option.value) && !window.JeyvoGPU?.has?.(option.value);
    option.hidden=onlyForParts || unsupportedGPU;
    option.disabled=onlyForParts || unsupportedGPU;
  }
  if ($('recordRecoveryEncoder').selectedOptions[0]?.disabled) $('recordRecoveryEncoder').value='copy';
  // A failed eight-hour recording must never silently start an expensive
  // GPU/CPU recode just because the user opened its detail card.
  $('recordRecoveryEncoder').value=rebuildFromParts?'copy':'auto';
  refreshRecoveryCodecControls();
  $('recordRepair').hidden = !showRecoveryPanel || repairedAny;
  $('recordRepair').textContent=rebuildFromParts?`Начать сборку ${partsCount} частей`:singleMP4?'Исправить запись':'Собрать из частей';
  // Verification operates on one finished media file, not a set of chunks.
  for (const id of ['recordVerifyFast', 'recordVerifyFull']) {
    $(id).disabled=partsCount!==1;
    $(id).title=partsCount!==1?'Сначала пересоберите части в один файл':'';
  }
  $('recordDetailPreview').hidden=!playableRecord(r);
  resetMarkerEditor();
  loadedMarkers = [];
  $('recordMarkers').textContent = 'Загрузка…';
  $('recordEncodingPanel').hidden = !Array.isArray(r.files) || r.files.length !== 1 || !['done','stopped','incomplete'].includes(r.status);
  $('recordEncodingFold').hidden = $('recordEncodingPanel').hidden;
  if (window.JeyvoRecordingPages) window.JeyvoRecordingPages.updateRecord(r,{timelineWrong,mediaLength,captureLength,recoverable,requiresRepair,repairedHealthy,repairedPartial});
  if (!$('recordEncodingPanel').hidden) void loadRecordVariants(r.id);
  recordChatAuthor = '';
  $('recordChatAuthor').hidden = true;
  $('recordChatSearch').placeholder = 'Поиск по всему архиву чата';
  $('recordChatSearch').value = '';
  $('recordChatStatus').textContent = '';
  $('recordMarkersExport').href = '/api/recordings/' + encodeURIComponent(r.id) + '/markers/export';
  $('recordChatDownload').href = '/api/recordings/' + encodeURIComponent(r.id) + '/chat/export';
  document.querySelectorAll('.jv-record-menu[open]').forEach(menu => menu.open = false);
  $('recordDetailDialog').dataset.recordId=r.id;
  $('recordDetailDialog').showModal();
  $('recordDetailDialog').scrollTop = 0;
  $('recordDetailDialog').querySelector('.record-tabs').scrollLeft = 0;
  void updateRecordRawSources(r.id);
  if(recoverable && singleMP4 && !repairedAny)void refreshRecoveryGPU(r.id,singleMP4);
  void loadRecordingAnnotations(r.id);
  recordChatArtwork?.abort();
  recordChatArtwork = null;
  resetRecordChat();
 } catch (e) {
   if (e.status === 404 && onMissing) return onMissing();
   toast(e.message, true);
 }
}
// A live source is a hard link to the capture writer. Only committed bytes
// are advertised by the API; the file can be larger while a segment is being
// received. Keep the view fresh while the record dialog is open.
let rawSourceRefreshTimer = null;
async function updateRecordRawSources(id) {
  const dialog = $('recordDetailDialog');
  if (!dialog.open || dialog.dataset.recordId !== id) return;
  try {
    const payload = await api('/api/recordings/'+encodeURIComponent(id)+'/sources');
    if (!dialog.open || dialog.dataset.recordId !== id) return;
    const sources = Array.isArray(payload.sources) ? payload.sources : [];
    const section = $('recordRawSources');
    const listed = new Set(sources.map(source => source.path).filter(Boolean));
    for (const row of $('recordDetailFiles').querySelectorAll('[data-original]')) {
      const part = focusedRecord?.source_files?.[Number(row.dataset.original)];
      row.hidden = !!part && !part.boundary_reason && listed.has(part.path);
    }
    const rows = sources.map(source => {
      const confirmed = Number(source.committed_bytes || 0);
      const disk = Number(source.file_bytes || 0);
      const ready = Boolean(source.available && confirmed > 0);
      const state = source.growing ? 'Записывается' : ready ? 'Сохранён' : 'Исходник недоступен';
      const format = /\.aac(?:\.part)?$/i.test(String(source.filename||'')) ? 'AAC' : /\.mp4(?:\.part)?$/i.test(String(source.filename || '')) ? 'fMP4' : 'TS';
      const track = source.track === 'audio' ? 'Аудиодорожка' : 'Видеодорожка';
      const part = `${track} · ${format} ${Number(source.index)}`;
      const checkpoint = source.last_committed_at ?
        ` · последний сегмент #${String(source.last_sequence)} (${new Date(source.last_committed_at).toLocaleTimeString('ru-RU')})` : '';
      const queued = disk > confirmed ? ` · получено на диск ${bytes(disk)}, подтверждено ${bytes(confirmed)}` : '';
      const note = escapeHtml(state) + (confirmed ? ' · ' + bytes(confirmed) : '') +
        escapeHtml(checkpoint) + escapeHtml(queued) +
        (source.error ? `<span class="problem">${escapeHtml(source.error)}</span>` : '');
      const download = ready ? `<a class="button secondary" href="/api/recordings/${encodeURIComponent(id)}/sources/${Number(source.index)}" download="${escapeHtml(source.filename||('source.'+(format === 'fMP4' ? 'mp4' : 'ts')))}">Скачать ${format}</a>` : '';
      return `<div class="record-file">${recordFileInfo(source.path || source.filename, part, note)}${download}</div>`;
    }).join('');
    const expanded = new Set([...section.querySelectorAll('details[open]')].map(node => node.textContent));
    section.innerHTML = rows || ($('recordDetailFiles').childElementCount ? '' : 'Файлы не найдены');
    for (const node of section.querySelectorAll('details')) node.open = expanded.has(node.textContent);
    // Poll the actual journal, not an estimated bitrate or a fabricated progress bar.
    clearTimeout(rawSourceRefreshTimer);
    if (['recording','interrupted','finalizing'].includes(payload.status)) {
      rawSourceRefreshTimer = setTimeout(() => updateRecordRawSources(id), 5000);
    }
  } catch (err) {
    if (dialog.open && dialog.dataset.recordId === id) {
      $('recordRawSources').textContent = 'Не удалось прочитать состояние исходных файлов: ' + err.message;
    }
  }
}
let recordFolderId = null;
async function revealRecordFolder(id, button) {
  if(!id)return;
  if(button)button.disabled=true;
  try {
    const info=await api('/api/recordings/'+encodeURIComponent(id)+'/reveal');
    recordFolderId=id;
    $('recordFolderPath').value=String(info.folder||'');
    const canOpen=Boolean(info.can_open_on_host);
    $('recordFolderOpenHost').hidden=!canOpen;
    $('recordFolderStatus').textContent=canOpen
      ? 'Можно попробовать открыть папку на компьютере с Jeyvo. Если его рабочий стол недоступен из текущей сессии, воспользуйтесь путём выше.'
      : 'У Jeyvo нет доступного графического рабочего стола. Скопируйте путь и откройте его на компьютере с Jeyvo.';
    $('recordFolderDialog').showModal();
    // One click for a local, interactive Jeyvo installation. For remote
    // browser sessions the server path is shown first; it is not a path on
    // the browser user's own machine.
    if(canOpen && ['localhost','127.0.0.1','::1'].includes(window.location.hostname)) {
      void requestHostFolderOpen($('recordFolderOpenHost'));
    }
  } catch(error) { toast(error.message,true); }
  finally { if(button)button.disabled=false; }
}
async function requestHostFolderOpen(button) {
  if(!recordFolderId || button.disabled)return;
  button.disabled=true;
  try {
    const result=await api('/api/recordings/'+encodeURIComponent(recordFolderId)+'/reveal','POST',{});
    $('recordFolderStatus').textContent=result.message||'Команда передана операционной системе компьютера с Jeyvo. Открытие окна не подтверждено.';
  } catch(error) {
    $('recordFolderStatus').textContent='Не удалось открыть папку автоматически: '+error.message+' Скопируйте путь выше.';
  } finally {button.disabled=false;}
}
$('recordFolderOpenHost').addEventListener('click',event=>{void requestHostFolderOpen(event.currentTarget);});
$('recordFolderCopy').addEventListener('click',async()=>{
  const input=$('recordFolderPath');
  if(!input.value)return;
  try {
    if(!navigator.clipboard?.writeText)throw new Error('Буфер обмена недоступен');
    await navigator.clipboard.writeText(input.value);
    $('recordFolderStatus').textContent='Путь скопирован. Откройте его в файловом менеджере на компьютере с Jeyvo.';
  }catch(_){
    input.focus();input.select();
    $('recordFolderStatus').textContent='Скопируйте выделенный путь вручную: браузер не разрешил доступ к буферу обмена.';
  }
});
$('recordFolderClose').addEventListener('click',()=>{$('recordFolderDialog').close();});
$('recordFolderDialog').addEventListener('close',()=>{recordFolderId=null;});
$('recordRevealFolder').addEventListener('click',event=>{
  if(focusedRecordId)void revealRecordFolder(focusedRecordId,event.currentTarget);
});
$('recordDetailDialog').addEventListener('close', () => {
  clearTimeout(rawSourceRefreshTimer);
  rawSourceRefreshTimer = null;
  delete $('recordDetailDialog').dataset.recordId;
});

$('recordDetailPoster').addEventListener('error', () => { $('recordDetailPoster').hidden = true; });
$('closeRecordDetail').addEventListener('click',()=>$('recordDetailDialog').close());
$('recordDetailDialog').addEventListener('close', () => {
  clearRecordChat();
  recordChatArtwork?.abort();
  recordChatBadges.clear();
  recordChatEmotes.clear();
  focusedRecord = null;
  focusedRecordId = null;
  loadedMarkers = [];
  $('recordDetailPoster').removeAttribute('src');
});
async function loadRecordVariants(id){
 const target=$('recordEncodingVariants');
 target.textContent='Проверка вариантов…';
 try{
  const result=await api('/api/recordings/'+encodeURIComponent(id)+'/variants');
  if(focusedRecordId!==id)return;
  const items=Array.isArray(result.variants)?result.variants:[];
  const order={source:0,'1080':1,'720':2,'480':3,'360':4};
  items.sort((a,b)=>(order[a.quality]??9)-(order[b.quality]??9));
  target.innerHTML=items.length?items.map(v=>`<div class="variant-item"><div><strong>${escapeHtml(v.quality==='source'?'Исходное':v.quality+'p')}</strong><small>${escapeHtml(v.width)} × ${escapeHtml(v.height)} · ${bytes(v.bytes)}</small></div><a class="button secondary" href="/api/recordings/${encodeURIComponent(id)}/variants/${encodeURIComponent(v.quality)}" download="${escapeHtml(v.quality)}.mp4">Скачать MP4</a></div>`).join(''):'Готовых вариантов пока нет';
 }catch(e){if(focusedRecordId===id)target.textContent=e.message}
}
$('recordStartEncoding').addEventListener('click',async()=>{
 if(!focusedRecordId)return;
 const qualities=Array.from(document.querySelectorAll('input[name="encodeQuality"]:checked')).map(el=>el.value);
 if(!qualities.length)return toast('Выберите хотя бы одно качество',true);
 const button=$('recordStartEncoding');button.disabled=true;
 try{await recordTask('/transcode',{encoder:$('recordEncodingEncoder').value,qualities,crf:Number($('recordEncodingCRF').value),threads:Number($('recordEncodingThreads').value)},'Кодирование H.265 поставлено в очередь')}
 finally{button.disabled=false}
});
async function recordTask(path,data,msg){
 if(!focusedRecordId)return;
 const id=focusedRecordId;
 try{await api('/api/recordings/'+encodeURIComponent(id)+path,'POST',data);toast(msg);$('recordDetailDialog').close();switchView('processing');loadJobs()}
 catch(e){toast(e.message,true)}
}
$('recordFillStart').addEventListener('click',async()=>{
 const button=$('recordFillStart');
 button.disabled=true;
 try{await recordTask('/recover',{encoder:'auto',vod:$('recordVodUrl').value.trim()||'auto'},'Восстановление из VOD поставлено в очередь')}
 finally{button.disabled=false}
});
$('recordVerifyFast').addEventListener('click',()=>recordTask('/verify',{mode:'fast'},'Проверка поставлена в очередь'));
$('recordVerifyFull').addEventListener('click',()=>recordTask('/verify',{mode:'full'},'Полная проверка поставлена в очередь'));
window.JeyvoOpenRecordDetail = async (id, expandRecovery=false) => {
  await openRecordDetail(id);
  if (expandRecovery && $('recordDetailDialog').open) {
    window.JeyvoRecordingPages?.selectRecordTab?.('recordRecoveryFold');
    $('recordRecoveryFold').open=true;
    $('recordRecoveryFold').scrollIntoView({behavior:'smooth',block:'nearest'});
  }
};
$('recordRepairPrimary').addEventListener('click',()=>{
  window.JeyvoRecordingPages?.selectRecordTab?.('recordRecoveryFold');
  $('recordRecoveryFold').open=true;
  $('recordRecoveryFold').scrollIntoView({behavior:'smooth',block:'nearest'});
  ($('recordVodFill').hidden?$('recordRecoveryEncoder'):$('recordVodUrl')).focus({preventScroll:true});
});
function refreshRecoveryCodecControls(){
  const copyOnly=$('recordRecoveryEncoder').value==='copy';
  $('recordRepairProfile').disabled=copyOnly;
  $('recordRepairHWDecode').disabled=copyOnly;
}
$('recordRecoveryEncoder').addEventListener('change',refreshRecoveryCodecControls);
$('recordRepair').addEventListener('click',()=>recordTask('/recover',{encoder:$('recordRecoveryEncoder').value,profile:$('recordRepairProfile').value,hardware_decode:$('recordRepairHWDecode').checked},'Исправление записи поставлено в очередь. Оригинал сохранится'));
$('recordMacInspect').addEventListener('click',async()=>{
  if(!focusedRecordId)return;
  const id=focusedRecordId;
  const button=$('recordMacInspect');
  button.disabled=true;
  $('recordMacReport').textContent='FFprobe проверяет формат файла…';
  try{
    const report=await api('/api/recordings/'+encodeURIComponent(id)+'/mac-compat');
    if(focusedRecordId!==id)return;
    const headline=report.status==='recode_suggested'?'Рекомендуется H.264/AAC':report.status==='remux_suggested'?'Возможна перепаковка без потерь':'Параметры выглядят обычными для QuickTime';
    const fields=[report.video_codec,report.video_profile,report.pixel_format,report.codec_tag,report.audio_codec].filter(Boolean).join(' · ');
    $('recordMacReport').innerHTML='<strong>'+escapeHtml(headline)+'</strong><p>'+escapeHtml(fields)+'</p><ul>'+(Array.isArray(report.reasons)?report.reasons:[]).map(r=>'<li>'+escapeHtml(r)+'</li>').join('')+'</ul><p>'+escapeHtml(report.caveat||'')+'</p>';
  }catch(e){if(focusedRecordId===id)$('recordMacReport').textContent='Не удалось проверить: '+e.message;}
  finally{if(focusedRecordId===id)button.disabled=false;}
});
$('recordMacCopy').addEventListener('click',()=>{
  if(!confirm('Создать отдельную перепакованную MP4-копию без перекодирования? Оригинал не будет изменён. Это не устраняет повреждения кадров.'))return;
  recordTask('/recover',{encoder:'mac_copy'},'Перепаковка MP4 поставлена в очередь. Оригинал сохранится');
});
$('recordMacRecode').addEventListener('click',()=>{
  if(!confirm('Создать новую H.264/AAC-копию для macOS программным кодированием? Большой эфир может обрабатываться несколько часов и потребует свободное место. Оригинал останется нетронутым.'))return;
  recordTask('/recover',{encoder:'mac_h264'},'Создание H.264/AAC для macOS поставлено в очередь');
});

// Recording playback is handled by the dedicated Jeyvo viewer. The
// existing library actions, timecode links and annotation editors reuse it.
function seekPlayer(seconds) {
  window.JeyvoPlayerUI?.seek(seconds);
}
function openRecordingVideo(seconds = 0, record = focusedRecord) {
  if (!playableRecord(record)) { toast('Для этой записи просмотр недоступен', true); return; }
  // The viewer is a first-class workspace page. Never leave an unrelated
  // record-details modal layered over it.
  if ($('recordDetailDialog').open) $('recordDetailDialog').close();
  window.JeyvoPlayerUI?.open(record, seconds);
}
$('recordDetailPreview').addEventListener('click', () => openRecordingVideo(0));
$('closeVideo').addEventListener('click', () => window.JeyvoPlayerUI?.back());
const alertKinds = {
  start:'Начало записи', end:'Завершение записи', reconnect:'Обрыв соединения',
  recovery:'Восстановление', missing:'Пропуски HLS', disk:'Мало места',
  processing_done:'Обработка готова', processing_failed:'Ошибка обработки', probe_error:'Ошибка проверки эфира'
};
const alertStates = {pending:'В очереди', running:'Отправляется', done:'Доставлено', failed:'Ошибка', unknown:'Нет данных'};
let recentAlertItems = [];
let recentAlertVisible = 8;
const alertBatchSize = 8;
function renderRecentAlerts() {
  const channelNames = new Map((appState?.channels || []).map(ch => [ch.id, ch.name]));
  const total = recentAlertItems.length;
  const visible = recentAlertItems.slice(0, recentAlertVisible);
  $('alertHistoryRows').innerHTML = visible.length ? visible.map(item => {
    const when = dateTime(item.at).join(' ');
    const name = channelNames.get(item.channel_id) || (item.channel_id ? 'Удалённый канал' : 'Система');
    const status = alertStates[item.state] || 'Нет данных';
    return `<tr><td>${escapeHtml(alertKinds[item.kind] || item.kind)}</td><td>${escapeHtml(name)}</td><td>${escapeHtml(when)}</td><td>${escapeHtml(status)}</td></tr>`;
  }).join('') : '<tr><td colspan="4" class="empty">Уведомлений пока не было</td></tr>';
  $('alertHistoryStatus').textContent = total ? `Показано ${visible.length} из ${total} последних событий · только метаданные` : 'Уведомлений пока не было';
  const more = $('alertShowMore');
  more.hidden = total <= alertBatchSize;
  more.textContent = visible.length >= total ? 'Свернуть список' : `Показать ещё (${Math.min(alertBatchSize, total-visible.length)})`;
  more.setAttribute('aria-expanded', String(visible.length > alertBatchSize));
}
async function loadAlerts() {
  lastAlertFetch = Date.now();
  try {
    const result = await api('/api/alerts');
    recentAlertItems = Array.isArray(result.recent) ? result.recent : [];
    recentAlertVisible = alertBatchSize;
    renderRecentAlerts();
  } catch(err) { $('alertHistoryStatus').textContent = `История недоступна: ${err.message}`; }
}
$('alertShowMore').addEventListener('click', () => {
  if (recentAlertVisible >= recentAlertItems.length) recentAlertVisible = alertBatchSize;
  else recentAlertVisible = Math.min(recentAlertVisible + alertBatchSize, recentAlertItems.length);
  renderRecentAlerts();
});
$('refreshAlerts').addEventListener('click', loadAlerts);
$('testTelegram').addEventListener('click', async () => {
  const btn = $('testTelegram'); btn.disabled = true;
  try { const result = await api('/api/telegram/test', 'POST', {}); toast(result.message); }
  catch (err) { toast(err.message, true); } finally { btn.disabled = false; }
});
$('clearTelegram').addEventListener('click', async () => {
  if (!confirm('Удалить сохранённый токен Telegram? Уведомления перестанут работать.')) return;
  try { const res = await api('/api/settings', 'PATCH', {telegram_clear_token: true}); fillSettings(res.settings); toast('Токен удалён'); }
  catch (err) { toast(err.message, true); }
});
document.addEventListener('visibilitychange', () => { if (!document.hidden) refresh(); });
setInterval(refresh, 4000);
refresh();
$('sidebarAddress').textContent = window.location.host || '127.0.0.1:8765';
// Each recording has its own bookmarked workspace route. The URL contains
// only a stable record ID and an optional seek time, never a local file path.
function readWatchRoute() {
  const match = /^#watch\/([^?]+)(?:\?(.*))?$/.exec(window.location.hash);
  if (!match) return null;
  try {
    const id = decodeURIComponent(match[1]);
    if (!/^[a-zA-Z0-9_-]{1,160}$/.test(id)) return null;
    const seconds = Number(new URLSearchParams(match[2] || '').get('t') || '0');
    return {id, seconds: Number.isFinite(seconds) && seconds > 0 ? Math.min(seconds, 604800) : 0};
  } catch (_) { return null; }
}
const restoredView = window.location.hash.replace(/^#/, '') === 'history' ? 'library' : window.location.hash.replace(/^#/, '');
const initialWatch = readWatchRoute();
switchView(initialWatch ? 'watch' : ['channels','library','integrity','import','processing','monitor','analytics','activity','storage','system','settings','search'].includes(restoredView) ? restoredView : 'library', {preserveHash: Boolean(initialWatch)});
window.addEventListener('hashchange', () => {
  const watch = readWatchRoute();
  if (watch) {
    if (currentView !== 'watch') switchView('watch', {preserveHash:true});
    void window.JeyvoPlayerUI?.openById(watch.id,watch.seconds);
    return;
  }
  const page = window.location.hash.slice(1) || 'library';
  if (page === 'history' || page === 'overview') { switchView('library'); return; }
  if (page !== currentView) switchView(page);
});


function switchView(name, {preserveHash=false}={}) {
  // Old saved /#system links remain valid, but the duplicate page is removed.
  if (name === 'system') name = 'monitor';
  if (!['channels', 'library', 'integrity', 'import', 'processing', 'monitor', 'analytics', 'activity', 'search', 'storage', 'system', 'settings', 'watch'].includes(name)) return;
  if (currentView === 'watch' && name !== 'watch') window.JeyvoPlayerUI?.close();
  const returningToArchive = currentView === 'watch' && name === 'library';
  if (currentView === 'library' && name === 'watch') archiveScroll = window.scrollY;
  currentView = name;
  if (!preserveHash && window.location.hash !== '#' + name) window.location.hash = name;
  const titles = {channels:'Каналы',library:'Записи',search:'Поиск по чатам',integrity:'Проверка и ремонт',import:'Скачать VOD',processing:'Обработка',monitor:'Мониторинг',analytics:'Аналитика',activity:'Журнал',storage:'Хранилище',system:'Система',settings:'Настройки',watch:'Просмотр записи'};
  document.title = titles[name] + ' — Jeyvo';
  document.querySelectorAll('.view').forEach(node => {
    const isActive = node.id === 'view-' + name;
    node.classList.toggle('active', isActive);
    node.hidden = !isActive;
  });
  document.querySelectorAll('.nav-link[data-view]').forEach(node => {
    const isActive = node.dataset.view === name || (name === 'watch' && node.dataset.view === 'library');
    node.classList.toggle('active', isActive);
    if (isActive) node.setAttribute('aria-current','page');
    else node.removeAttribute('aria-current');
  });
  // The player is a real page while library remains its owning sidebar item.
  if ($('workspacePageName')) $('workspacePageName').textContent = name === 'watch' ? 'Просмотр записи' : titles[name];
  // Populate each page on entry, then refresh only what is visible.
  if (appState && name === 'channels') renderChannels();
  if (appState && name === 'settings') { renderTwitchAccount(); renderEventSubStatus(); }
  // Returning to Settings preserves the selected subsection and unsaved form values.
  if (name === 'settings' && !loadedHardware) { loadedHardware = true; refreshHardware(); }
  if (name === 'library') {
    setLibraryTab(libraryTab);
    window.JeyvoOneShot?.refreshLibrary();
  }
  if (name === 'import') window.JeyvoVODImports?.refresh();
  if (name === 'search') window.JeyvoOneShot?.refreshSearch();
  if (name === 'storage') window.JeyvoOneShot?.refreshStorage();
  if (name === 'integrity') { window.JeyvoIntegrityUI?.refresh(); window.JeyvoRecovery4640?.refresh?.(); }
  if (name === 'processing') loadJobs();
  if (name === 'system' || name === 'monitor') loadSystemStats(true);
  if (name === 'monitor') window.JeyvoMonitorUI?.refresh(true);
  if (name === 'analytics') window.JeyvoAnalyticsUI?.refresh(true);
  if (name === 'activity') window.JeyvoMonitorUI?.refreshEvents(true);
  if (name === 'storage') window.JeyvoStorageUI?.refresh();
  window.scrollTo({top: returningToArchive ? archiveScroll : 0, behavior:'instant'});
}
async function refreshHardware(force = false) {
  const node = $('gpuCapabilities');
  node.textContent = 'Загрузка данных FFmpeg…';
  try {
    const hw = await api('/api/video/capabilities' + (force ? '?refresh=1' : ''));
    if (!hw.ffmpeg_present) {
      node.textContent = 'FFmpeg не найден. Для кодирования, миниатюр и полной проверки установите FFmpeg и FFprobe либо используйте комплектную сборку Jeyvo. Запись исходного потока доступна.';
      return;
    }
    const sourceLabel = { bundled: 'в комплекте с Jeyvo', system: 'системный', custom: 'указанный вручную' }[hw.ffmpeg_source] || 'обнаружен';
    const probeLabel = hw.ffprobe_present ? 'FFprobe доступен' : 'FFprobe отсутствует — некоторые проверки недоступны';
    const found = [];
    if (hw.nvenc_h264 || hw.nvenc_hevc) found.push('NVIDIA NVENC' + (hw.nvenc_hevc ? ' / H.265' : ''));
    if (hw.videotoolbox_h264 || hw.videotoolbox_hevc) found.push('Apple VideoToolbox' + (hw.videotoolbox_hevc ? ' / H.265' : ''));
    const gpu = found.length ? `Найдены: ${found.join(', ')}. Доступность GPU проверится при обработке.` : 'NVENC и VideoToolbox не обнаружены.';
    node.textContent = `FFmpeg: ${sourceLabel}. ${probeLabel}. ${gpu}`;
  } catch (err) { node.textContent = 'Не удалось проверить GPU: ' + err.message; }
}
function syncVideoControls() {
  if ($('videoMode').value !== 'copy' && $('outputContainer').value === 'ts') {
    $('outputContainer').value = 'mp4';
    toast('Для перекодирования выбран MP4');
  }
  $('gpuBackend').disabled = $('videoMode').value === 'copy' && !$('joinEncode').checked;
}
const originalFillSettings = fillSettings;
fillSettings = function(s) { originalFillSettings(s); syncVideoControls(); };

$('twitchRefreshIntegrity').addEventListener('click', () => twitchAction($('twitchRefreshIntegrity'), '/api/twitch/integrity/refresh', {}, 'Обновление Client-Integrity запущено'));

function renderSystemStats(stat) {
  window.JeyvoMonitorUI?.system(stat);
  const model = systemMetricsModel(stat);
  $('sysCPU').textContent = model.cpu;
  $('sysCPUBar').value = model.cpuBar;
  $('sysMemory').textContent = model.memory;
  $('sysCores').textContent = model.cores;
  $('sysGoroutines').textContent = model.goroutines;
  $('sysRecordingRate').textContent = model.speed;
  $('sysRecordingChannels').textContent = model.recordingChannels;
  $('sysDisk').textContent = model.disk;
  $('sysDiskPath').textContent = model.diskPath;
  $('sysDiskPath').title = model.diskPath;
  $('sysQueuePending').textContent = model.pending;
  $('sysQueueRunning').textContent = model.running;
  $('sysQueueFailed').textContent = model.failed;
  $('sysQueueFailed').classList.toggle('has-error', Number(model.failed) > 0);
  $('sysQueueHealth').textContent = model.queueLabel;
  $('sysQueueHealth').classList.toggle('has-error', Number(model.failed) > 0);
  $('navFailedJobs').textContent = model.failed;
  $('navFailedJobs').hidden = Number(model.failed) === 0;
  $('sysHealthDot').classList.remove('disconnected');
  $('sysHealth').textContent = 'Сервер работает';
  const serverTime = stat.time ? new Date(stat.time) : new Date();
  $('sysUpdated').textContent = `Обновлено ${serverTime.toLocaleTimeString('ru-RU', {hour:'2-digit', minute:'2-digit', second:'2-digit'})}`;
}

async function loadSystemStats(force = false) {
  if (document.hidden || systemRequestInFlight || !appState) return;
  const now = Date.now();
  if (!force && now - systemLastFetch < systemRefreshInterval) return;
  systemRequestInFlight = true;
  systemLastFetch = now;
  try {
    const stat = await api('/api/system');
    renderSystemStats(stat);
  } catch (_) {
    $('sysHealth').textContent = 'Мониторинг недоступен';
    $('sysHealthDot').classList.add('disconnected');
    $('sysUpdated').textContent = 'Не удалось обновить показатели';
    systemLastFetch = 0;
  } finally {
    systemRequestInFlight = false;
  }
}

$('sysRefresh').addEventListener('click', () => loadSystemStats(true));
$('sysCheckGPU').addEventListener('click', async () => {
  const button = $('sysCheckGPU');
  button.disabled = true;
  const output = $('sysGPUList');
  output.textContent = 'Проверка GPU…';
  try {
    // No periodic GPU polling: nvidia-smi runs only on this click.
    const result = await api('/api/system/gpu');
    if (!result.available || !result.devices?.length) {
      output.textContent = result.reason || 'NVIDIA GPU не обнаружен';
      return;
    }
    output.innerHTML = result.devices.map(g => {
      const percent = Math.max(0, Math.min(100, Number(g.percent) || 0));
      return `<div class="gpu-device"><div><strong>${escapeHtml(g.name)}</strong><span>Нагрузка: ${percent.toFixed(0)}% · Память: ${Number(g.memory_used_mb)||0} из ${Number(g.memory_total_mb)||0} МиБ</span></div><progress class="meter" value="${percent}" max="100" aria-label="Нагрузка GPU"></progress></div>`;
    }).join('');
  } catch (_) {
    output.textContent = 'Не удалось запросить данные видеокарты';
  } finally {
    button.disabled = false;
  }
});

// UI layout settings live in the user's browser and never touch the Go server.
(function initAppearanceControls() {
  const keyWidth = 'jeyvo.sidebarWidth';
  const keyCollapsed = 'jeyvo.sidebarCollapsed';
  const root = document.documentElement;
  const sidebar = $('appSidebar');
  const handle = $('sidebarResize');
  const toggle = $('sidebarToggle');
  const theme = $('themeSelect');
  const layout = window.JeyvoLayout;
  let savedWidth = layout.clampWidth(Number.parseInt(root.style.getPropertyValue('--sidebar-width'), 10) || 220);
  const save = (key, value) => {try {localStorage.setItem(key,String(value));} catch(_) {}};
  const mobile = window.matchMedia('(max-width: 650px)');
  function setWidth(value, persist=true) {
    savedWidth = layout.clampWidth(value);
    root.style.setProperty('--sidebar-width', savedWidth+'px');
    handle.setAttribute('aria-valuenow', String(Math.round(savedWidth)));
    if (persist) save(keyWidth,Math.round(savedWidth));
  }
  function setCollapsed(value, persist=true) {
    root.dataset.sidebarCollapsed = value ? 'true':'false';
    sidebar.dataset.collapsed = value ? 'true':'false';
    toggle.setAttribute('aria-expanded',String(!value));
    toggle.setAttribute('aria-label', value ? 'Развернуть боковое меню':'Свернуть боковое меню');
    toggle.title=value?'Развернуть меню':'Свернуть меню';
    if (persist) window.dispatchEvent(new Event('resize'));
    if (persist) save(keyCollapsed, value?'true':'false');
  }
  function setTheme(value) {
    if (!window.JeyvoAppearance.themes.includes(value)) value='system';
    window.JeyvoAppearance.set(value);
  }
  setWidth(savedWidth,false);
  setCollapsed(root.dataset.sidebarCollapsed==='true',false);
  theme.value = window.JeyvoAppearance.current();
  theme.addEventListener('change',()=>setTheme(theme.value));
  toggle.addEventListener('click',()=>setCollapsed(sidebar.dataset.collapsed!=='true'));
  let dragStart = null;
  handle.addEventListener('pointerdown', e => {
    if (mobile.matches || sidebar.dataset.collapsed === 'true' || e.button !== 0) return;
    e.preventDefault();
    dragStart = {pointerID:e.pointerId, x:e.clientX, width:savedWidth};
    root.classList.add('sidebar-dragging');
    handle.setPointerCapture(e.pointerId);
  });
  handle.addEventListener('pointermove', e => {
    if (!dragStart || dragStart.pointerID !== e.pointerId) return;
    setWidth(layout.widthFromDrag(dragStart.width, dragStart.x, e.clientX), false);
  });
  function stopDrag(e) {
    if (!dragStart || dragStart.pointerID !== e.pointerId) return;
    save(keyWidth, Math.round(savedWidth));
    dragStart = null;
    root.classList.remove('sidebar-dragging');
  }
  handle.addEventListener('pointerup', stopDrag);
  handle.addEventListener('pointercancel', stopDrag);
  handle.addEventListener('lostpointercapture', stopDrag);
  handle.addEventListener('dblclick', () => setWidth(layout.DEFAULT_WIDTH));
  handle.addEventListener('keydown', e => {
    if (sidebar.dataset.collapsed === 'true') return;
    if (['ArrowLeft','ArrowRight','Home','End'].includes(e.key)) {
      e.preventDefault();
      setWidth(e.key === 'Home' ? layout.MIN_WIDTH : e.key === 'End' ? layout.MAX_WIDTH : savedWidth + (e.key === 'ArrowRight' ? 10 : -10));
    }
  });
})();

// Native <dialog> handles Escape by default. Explicitly close the topmost
// modal in browsers where focus lives in a nested scrollable custom control.
document.addEventListener('keydown',event=>{
  if(event.key!=='Escape'||event.defaultPrevented)return;
  const dialogs=[...document.querySelectorAll('dialog[open]')];
  const top=dialogs.at(-1);
  if(top && typeof top.close==='function'){event.preventDefault();top.close();}
});


// 4.24.0: remote administration never shares the unauthenticated listener.
let remoteKeySaved = false;
function updateRemoteControls() {
  const mode = $('remoteAccessMode').value;
  $('remoteAccessOptions').hidden = mode === 'local';
  $('remoteOriginField').hidden = mode !== 'proxy';
  $('remoteTailscaleField').hidden = mode !== 'tailscale';
  $('remoteAccessOrigin').required = mode === 'proxy';
  const localPanel = ['localhost','127.0.0.1','::1'].includes(window.location.hostname);
  for (const id of ['remoteAccessMode','remoteAccessPort','remoteAccessOrigin','remoteTailscaleIP']) $(id).disabled = !localPanel;
  $('remoteKeyStatus').textContent = !localPanel ? 'Изменение ключа и режима доступно только с компьютера Jeyvo.'
    : remoteKeySaved ? 'Ключ создан. Его значение не хранится в браузере.' : 'Ключ ещё не создан';
  $('remoteKeyRevoke').disabled = !remoteKeySaved || !localPanel;
  $('remoteKeyRotate').disabled = !localPanel;
  $('remoteKeyRotate').textContent = remoteKeySaved ? 'Заменить ключ' : 'Создать ключ';
  const port = Number($('remoteAccessPort').value) || 8766;
  $('remoteAccessInstructions').textContent = mode === 'proxy'
    ? `Укажи здесь HTTPS-домен. В Cloudflare Tunnel создай Published application с Service URL http://127.0.0.1:${port}; для Tailscale Serve используй: tailscale serve --bg http://127.0.0.1:${port}. Туннель запускается отдельно от Jeyvo.`
    : `Панель будет слушать только IP интерфейса Tailscale и порт ${port}, а не все интерфейсы. Установи Tailscale на обоих компьютерах. Вход обязателен по ключу.`;
}
function updateRemoteStatus(status) {
  if (!status) return;
  const active = status.active_mode || 'local';
  const requested = $('remoteAccessMode').value;
  $('remoteAccessBadge').textContent = active === 'local' ? 'Только локально' : active === 'proxy' ? 'Туннель активен' : 'Tailscale активен';
  $('remoteAccessBadge').classList.toggle('active', active !== 'local' && !status.restart_required);
  const label = active === 'local' ? 'Локальный доступ: 127.0.0.1:8765' : `Удалённый вход: ${status.listen_address || 'не запущен'}`;
  $('remoteAccessStatus').textContent = status.error ? `${label} · ${status.error}`
    : status.restart_required ? `${label} · выбран режим «${requested}». Перезапусти Jeyvo после сохранения.`
    : `${label} · ${active === 'local' ? 'внешний доступ закрыт' : 'защита ключом включена'}`;
}
// The audit viewer never displays Authorization headers, tokens or raw URLs.
async function refreshRemoteActivity() {
  const box = $('remoteActivityPanel');
  if (!box) return;
  const local = ['localhost','127.0.0.1','::1'].includes(window.location.hostname);
  if (!local) { box.hidden = true; return; }
  try {
    const data = await api('/api/access/activity');
    const success = Number(data.accepted) || 0, denied = Number(data.rejected) || 0, limited = Number(data.throttled) || 0;
    $('remoteActivitySummary').textContent = `Разрешено: ${success} · Отказано: ${denied} · Ограничено: ${limited}`;
    $('remoteActivityEvents').replaceChildren();
    for (const event of (data.events || []).slice(0,12)) {
      const line = document.createElement('div');
      line.className = 'remote-activity-event';
      const stamp = new Date(event.at);
      const when = Number.isFinite(stamp.getTime()) ? stamp.toLocaleString('ru-RU') : '—';
      const result = {allowed:'Вход разрешён', invalid_key:'Неверный ключ', blocked_policy:'Заблокирован политикой', rate_limited:'Слишком много попыток'}[event.result] || 'Отклонён';
      line.textContent = `${when} · ${result} · ${event.peer || '—'}`;
      $('remoteActivityEvents').append(line);
    }
  } catch (_) {
    $('remoteActivitySummary').textContent = 'Не удалось получить историю подключений';
  }
}
$('remoteActivityRefresh').addEventListener('click', refreshRemoteActivity);
$('remoteAccessMode').addEventListener('change', updateRemoteControls);
refreshRemoteActivity();
$('remoteAccessPort').addEventListener('input', updateRemoteControls);
$('remoteKeyRotate').addEventListener('click', async () => {
  if (remoteKeySaved && !confirm('Старый ключ удалённого доступа сразу перестанет работать. Создать новый?')) return;
  try {
    const response = await api('/api/access/key/rotate', 'POST', {});
    $('remoteKeyValue').value = response.key;
    $('remoteKeyReveal').hidden = false;
    remoteKeySaved = true;
    updateRemoteControls();
    toast('Новый ключ создан. Скопируй его сейчас.');
  } catch (err) { toast(err.message, true); }
});
$('remoteKeyCopy').addEventListener('click', async () => {
  try { await navigator.clipboard.writeText($('remoteKeyValue').value); toast('Ключ скопирован'); }
  catch (_) { $('remoteKeyValue').select(); toast('Скопируй выделенный ключ вручную'); }
});
$('remoteKeyRevoke').addEventListener('click', async () => {
  if (!confirm('Отключить удалённый доступ и отозвать ключ?')) return;
  try {
    const response = await api('/api/access/key/revoke', 'POST', {});
    $('remoteKeyReveal').hidden = true;
    $('remoteKeyValue').value = '';
    fillSettings(response.settings);
    updateRemoteStatus({active_mode: 'local', restart_required: false});
    toast('Ключ отозван; удалённые запросы заблокированы. Перезапусти Jeyvo, чтобы закрыть порт.');
    await refresh();
  } catch (err) { toast(err.message, true); }
});
