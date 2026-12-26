// Updates use the local Jeyvo API only. This module never renders release-body
// Markdown or downloaded text as HTML and cannot execute an arbitrary URL.
(() => {
  'use strict';
  const $ = id => document.getElementById(id);
  const status = $('updateStatus');
  if (!status) return;
  let last = null;
  let actionPending = false;
  let seenVersion = '';
  let deferred = '';
  const readable = n => {
    if (!Number.isFinite(n) || n < 0) return '—';
    return n > 1024 * 1024 ? (n / (1024 * 1024)).toFixed(1) + ' МБ' : (n / 1024).toFixed(0) + ' КБ';
  };
  async function request(path, method='GET', expected='') {
    const response = await fetch(path, {
      method, cache:'no-store', credentials:'same-origin',
      headers:method==='POST'?{'Content-Type':'application/json', ...(expected ? {'X-Jeyvo-Package':expected} : {})}:{},
      ...(method==='POST'?{body:'{}'}:{})
    });
    const payload = await response.json().catch(() => ({}));
    if (!response.ok) throw new Error(payload.error || `HTTP ${response.status}`);
    return payload;
  }
  function render(data) {
    const u = data?.update;
    if (!u) return;
    last = data;
    $('updateCurrent').textContent = u.current || '—';
    $('updateLatest').textContent = u.latest || 'Нет сведений';
    $('updateEdition').textContent = u.edition === 'bundled' ? 'С FFmpeg' : 'Без FFmpeg';
    $('updateAutoDownload').checked = Boolean(u.auto_download);
    const stateText = {
      idle:'Проверка начнётся автоматически. Можно проверить прямо сейчас.',
      checking:'Проверяем официальный GitHub Release…',
      current:'Установлена актуальная версия Jeyvo.',
      available:'Новая версия ' + u.latest + ' доступна для загрузки.',
      downloading:'Скачиваем и проверяем пакет: ' + readable(u.downloaded) + ' из ' + readable(u.total),
      ready:'Пакет скачан и проверен по SHA-256. Готов к установке.',
      installing:'Установщик запущен. Приложение может перезапуститься.',
      installer_opened:'Открыт установщик macOS. Закройте Jeyvo и подтвердите установку в Installer.',
      error:'Ошибка проверки или загрузки: ' + (u.error || 'неизвестная ошибка')
    };
    status.textContent = stateText[u.state] || 'Состояние обновления неизвестно.';
    const releaseBuild = /^[0-9]+\.[0-9]+\.[0-9]+$/.test(u.current || '');
    if (!releaseBuild && u.state === 'idle') status.textContent = 'Версия из исходников: для автоматического обновления нужна официальная релизная сборка.';
    status.classList.toggle('is-error', u.state === 'error');
    $('updateProgress').hidden = u.state !== 'downloading';
    $('updateProgress').value = u.total > 0 ? Math.min(100, 100 * u.downloaded / u.total) : 0;
    const busy = ['checking','downloading','installing','installer_opened'].includes(u.state) || actionPending;
    $('updateCheck').disabled = busy || !releaseBuild;
    $('updateAutoDownload').disabled = busy || !releaseBuild;
    $('updateDownload').hidden = !['available','error'].includes(u.state) || !u.asset;
    $('updateDownload').disabled = busy;
    $('updateInstall').hidden = u.state !== 'ready' || u.install_method === 'manual';
    $('updateInstall').disabled = busy || !data.install_safe;
    $('updateSaveArchive').hidden = u.state !== 'ready' || u.install_method !== 'manual';
    if (!data.install_safe && u.state === 'ready')
      status.textContent += ' Дождитесь завершения всех записей и заданий обработки.';
    const key=u.latest+'|'+u.asset;
    if(deferred && (deferred!==key || u.state!=='ready')) deferred='';
    $('updateLater').hidden = $('updateInstall').hidden || (data.install_safe && !deferred);
    $('updateLater').textContent=deferred?'Отменить отложенную установку':'После завершения задач';
    if(deferred){
      status.textContent='Установка '+u.latest+' начнётся после завершения задач. Оставьте вкладку открытой.';
      if(data.install_safe && !busy){
        deferred='';
        void action('install');
      }
    }
    $('updateChanges').hidden=!u.changes;
    $('updateChangesText').textContent=u.changes||'';
    const link = $('updateReleaseLink');
    const good = /^https:\/\/github\.com\/0xDive\/[Jj]eyvo\/releases\/tag\/v[0-9]+\.[0-9]+\.[0-9]+$/.test(u.release_url || '');
    link.href = good ? u.release_url : 'https://github.com/0xDive/jeyvo/releases';
    const available = ['available','downloading','ready'].includes(u.state);
    $('updateNotice').hidden = !available;
    if (available && seenVersion !== u.latest) {
      seenVersion = u.latest;
      $('updateNotice').title = `Jeyvo ${u.latest}: обновление доступно`;
    }
    const hint = $('updateInstallHint');
    if (u.install_method === 'manual')
      hint.textContent = 'Вы используете portable-сборку. Сохраните проверенный ZIP кнопкой выше, остановите Jeyvo и замените файлы приложения вручную. Настройки и записи не удаляются.';
  }
  async function refresh() {
    try { render(await request('/api/updates')); }
    catch (e) { status.textContent = `Не удалось получить статус обновления: ${e.message}`; }
  }
  async function action(endpoint) {
    if (actionPending) return;
    actionPending = true;
    const expected = endpoint === 'install' ? last.update.latest+'|'+last.update.asset : '';
    let failure;
    try { await request('/api/updates/' + endpoint, 'POST', expected); }
    catch(e) { failure = e.message; }
    finally { actionPending = false; await refresh(); }
    if (failure) { status.textContent = failure; status.classList.add('is-error'); }
  }
  $('updateAutoDownload').addEventListener('change', async event => {
    const checkbox = event.target;
    checkbox.disabled = true;
    try {
      const res = await fetch('/api/updates/preferences', {
        method:'POST', cache:'no-store', credentials:'same-origin',
        headers:{'Content-Type':'application/json'},
        body: JSON.stringify({auto_download: checkbox.checked})
      });
      const payload = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(payload.error || `HTTP ${res.status}`);
    } catch (err) {
      status.textContent = `Не удалось сохранить настройку обновлений: ${err.message}`;
      status.classList.add('is-error');
    } finally { await refresh(); }
  });
  $('updateCheck').addEventListener('click', () => action('check'));
  $('updateDownload').addEventListener('click', () => action('download'));
  $('updateLater').addEventListener('click',()=>{
    if(deferred) deferred='';
    else if(last?.update?.state==='ready' && window.confirm('Установить Jeyvo '+last.update.latest+' после завершения всех записей и задач? Для ожидания оставьте эту вкладку открытой.')) deferred=last.update.latest+'|'+last.update.asset;
    if(last) render(last);
  });
  $('updateInstall').addEventListener('click', () => {
    const onMac = last?.update?.install_method === 'macos-installer';
    const message = onMac ? 'Открыть установщик PKG? Перед установкой закройте Jeyvo.'
      : 'Установить проверенное обновление? Приложение будет перезапущено. Все записи и фоновые операции должны завершиться.';
    if (window.confirm(message)) action('install');
  });
  $('updateNotice').addEventListener('click', () => {
    const nav = document.querySelector('.nav-link[data-view="settings"]');
    nav?.click();
    document.querySelector('[data-settings-target="settings-updates"]')?.click();
  });
  refresh();
  setInterval(() => {
    if (deferred || (!document.hidden && (last?.update?.state === 'downloading' || last?.update?.state === 'checking' ||
      !last || !$('view-settings').hidden))) refresh();
  }, 2500);
  // The notification also updates when the user stays on another page.
  setInterval(() => { if (!document.hidden) refresh(); }, 30000);
})();
