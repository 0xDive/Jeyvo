// Metadata backup schedule and verified local archives. No inline HTML or
// user-supplied archive paths are ever injected into the document.
(() => {
  'use strict';
  const $ = id => document.getElementById(id);
  const url = '/api/backups/automation';
  let initialized = false;
  let busy = false;
  const stamp = value => value ? new Date(value).toLocaleString() : '—';
  const message = (text, isError=false) => {
    $('backupAutomationStatus').textContent = text;
    $('backupAutomationStatus').classList.toggle('danger-text', isError);
  };
  const errorText = async response => {
    try { const data = await response.json(); return data.error || `HTTP ${response.status}`; }
    catch (_) { return `HTTP ${response.status}`; }
  };
  const showWeekday = () => { $('backupWeeklyField').hidden = $('backupFrequency').value !== 'weekly'; };
  $('backupFrequency').addEventListener('change', showWeekday);
  function values() {
    const int = id => Number($(`backup${id}`).value);
    return {enabled: $('backupAutoEnabled').checked, frequency: $('backupFrequency').value,
      hour: int('Hour'), minute: int('Minute'), weekday: int('Weekday'), keep: int('Keep'),
      notify_failure: $('backupNotifyFailure').checked, encrypt: $('backupEncrypt').checked,
      mirror_directory: $('backupMirrorDirectory').value.trim(), webdav_url: $('backupWebDAVURL').value.trim()};
  }
  function valid(p) {
    return ['daily','weekly'].includes(p.frequency) &&
      Number.isInteger(p.hour) && p.hour >= 0 && p.hour <= 23 &&
      Number.isInteger(p.minute) && p.minute >= 0 && p.minute <= 59 &&
      Number.isInteger(p.weekday) && p.weekday >= 0 && p.weekday <= 6 &&
      Number.isInteger(p.keep) && p.keep >= 2 && p.keep <= 30 &&
      (!p.webdav_url || (p.encrypt && p.webdav_url.startsWith('https://'))) &&
      (!p.mirror_directory || p.mirror_directory.length <= 4096);
  }
  function fill(p) {
    $('backupAutoEnabled').checked = !!p.enabled;
    $('backupFrequency').value = p.frequency;
    $('backupHour').value = p.hour;
    $('backupMinute').value = p.minute;
    $('backupWeekday').value = p.weekday;
    $('backupKeep').value = p.keep;
    $('backupNotifyFailure').checked = !!p.notify_failure;
    $('backupEncrypt').checked = !!p.encrypt;
    $('backupMirrorDirectory').value = p.mirror_directory || '';
    $('backupWebDAVURL').value = p.webdav_url || '';
    showWeekday();
  }
  function cell(row, value) {
    const td = document.createElement('td');
    td.textContent = String(value);
    row.appendChild(td);
    return td;
  }
  function emptyRow(target, columns, text) {
    const row = document.createElement('tr');
    const td = cell(row,text);
    td.colSpan = columns;
    td.className = 'empty';
    target.appendChild(row);
  }
  function archives(items) {
    const rows = $('backupArchiveRows'); rows.replaceChildren();
    $('backupArchiveCount').textContent = `${items.length} архивов`;
    if (!items.length) {emptyRow(rows,4,'Локальных архивов пока нет');return;}
    for (const item of items.slice(0,40)) {
      const tr = document.createElement('tr');
      cell(tr,(item.kind === 'auto' ? 'По расписанию' : 'Вручную') + (item.encrypted ? ' · шифр.' : ' · ZIP'));
      cell(tr,stamp(item.at));
      cell(tr,`${(item.size/1048576).toFixed(2)} МиБ`);
      const action = document.createElement('td'); action.className = 'right';
      const link = document.createElement('a');
      link.className = 'quiet-link'; link.textContent = 'Скачать';
      link.href = `${url}/download?name=${encodeURIComponent(item.name)}`;
      link.download = item.name; action.appendChild(link);
      const verify = document.createElement('button');
      verify.type = 'button'; verify.className = 'quiet-link'; verify.textContent = 'Проверить';
      verify.disabled = busy;
      verify.addEventListener('click', async () => {
        try { await post(`${url}/verify`,{name:item.name}); await refresh(); }
        catch (error) {message(error.message,true);}
      });
      action.appendChild(verify);tr.appendChild(action);rows.appendChild(tr);
    }
  }
  function attempts(items) {
    const rows = $('backupAttemptRows'); rows.replaceChildren();
    if (!items.length) {emptyRow(rows,3,'Нет операций');return;}
    const actions = {scheduled:'По расписанию',manual:'Ручное создание',verify:'Проверка восстановления'};
    for (const item of items.slice(0,12)) {
      const tr = document.createElement('tr');
      cell(tr,stamp(item.at));cell(tr,actions[item.action]||item.action);
      const outcome = cell(tr,(item.success ? 'Проверено' : `Ошибка: ${item.error||'неизвестно'}`) + (item.replicas ? ` · ${item.replicas}` : ''));
      if (!item.success) outcome.className = 'danger-text';
      rows.appendChild(tr);
    }
  }
  async function refresh() {
    const response = await fetch(url, {cache:'no-store'});
    if (!response.ok) throw new Error(await errorText(response));
    const state = await response.json();
    if (!initialized) {fill(state.policy);initialized=true;}
    busy=!!state.busy;
    $('backupRunNow').disabled = busy;
    $('backupTimezone').textContent = state.timezone || 'Локальное время сервера';
    $('backupKeyStatus').textContent = state.key_ready ? 'Ключ шифрования доступен на сервере.' : 'Ключ шифрования не настроен; создание и расшифровка .jvbak недоступны.';
    $('backupWebDAVStatus').textContent = state.webdav_credentials_ready ? 'Учётные данные WebDAV доступны на сервере.' : 'Учётные данные WebDAV на сервере не настроены.';
    $('backupDownloadSealed').hidden = !state.key_ready;
    archives(state.archives || []);
    attempts(state.recent || []);
    const action = ({manual:'ручное создание',scheduled:'автоматическое создание',verify:'проверка архива'})[state.action] || 'операция';
    if (busy) message(`Выполняется ${action}. Состояние обновится автоматически.`);
    else if (state.last_error) message(`Последняя операция завершилась ошибкой: ${state.last_error}`,true);
    else message(`Ожидание. Последняя успешная операция: ${stamp(state.last_success)}.`);
  }
  async function post(endpoint,payload) {
    const response = await fetch(endpoint,{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(payload)});
    if (!response.ok) throw new Error(await errorText(response));
    return response.json();
  }
  $('backupAutoSave').addEventListener('click',async () => {
    const p = values();
    if (!valid(p)) {message('Проверьте расписание (2–30 поколений), URL HTTPS и необходимость шифрования для WebDAV',true);return;}
    const button=$('backupAutoSave');button.disabled=true;
    try {
      const response = await fetch(url,{method:'PUT',headers:{'Content-Type':'application/json'},body:JSON.stringify(p)});
      if (!response.ok) throw new Error(await errorText(response));
      message('Расписание сохранено.');
      await refresh();
    } catch (error) {message(error.message,true);}
    finally {button.disabled=false;}
  });
  $('backupRunNow').addEventListener('click',async () => {
    try {await post(`${url}/run`,{});await refresh();}
    catch(error){message(error.message,true);}
  });
  $('backupAutoRefresh').addEventListener('click',async () => {
    try{await refresh();}catch(error){message(error.message,true);}
  });
  refresh().catch(error=>message(error.message,true));
  // Avoid keeping a tab's manual edits from being replaced on every poll.
  if (typeof window.setInterval === 'function') {
    window.setInterval(() => {
      const settings=$('view-settings');
      if (settings && !settings.hidden) refresh().catch(error=>message(error.message,true));
    },10000);
  }
})();
