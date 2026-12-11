// Local-only backup UX: preview an archive before one-time settings import.
// The page never reads or exposes Twitch/Telegram credentials.
(() => {
  'use strict';
  const $ = id => document.getElementById(id);
  let token = null;
  function status(message, error = false) {
    $('backupStatus').textContent = message;
    $('backupStatus').classList.toggle('danger-text', error);
  }
  function reset() {
    token = null;
    $('backupConfirm').hidden = true;
    $('backupAcknowledged').checked = false;
    $('backupApply').disabled = true;
  }
  async function readError(response) {
    try {
      const payload = await response.json();
      return payload.error || 'Ошибка сервера';
    } catch (_) { return `HTTP ${response.status}`; }
  }
  $('backupFile').addEventListener('change', () => {
    reset();
    const file = $('backupFile').files?.[0];
    status(file ? `Выбран ${file.name} (${Math.round(file.size / 1024)} КиБ)` : 'Архив пока не выбран');
  });
  $('backupAcknowledged').addEventListener('change', () => {
    $('backupApply').disabled = !token || !$('backupAcknowledged').checked;
  });
  $('backupPreview').addEventListener('click', async () => {
    const file = $('backupFile').files?.[0];
    reset();
    if (!file) { status('Сначала выберите ZIP или .jvbak', true); return; }
    if (file.size > 80 * 1024 * 1024 + 64) { status('Архив превышает 80 МиБ', true); return; }
    const button = $('backupPreview'); button.disabled = true;
    status('Проверка формата и контрольной суммы…');
    try {
      const response = await fetch('/api/backups/preview', {
        method: 'POST', headers: {'Content-Type': file.name.toLowerCase().endsWith('.jvbak') ? 'application/octet-stream' : 'application/zip'}, body: file,
      });
      if (!response.ok) throw new Error(await readError(response));
      const result = await response.json();
      const m = result.manifest;
      token = result.token;
      $('backupSummary').textContent = `Архив ${new Date(m.created_at).toLocaleString()}. ` +
        `Каналы: ${m.channels}; папки: ${m.groups}; виды: ${m.views}; ` +
        `история: ${m.recordings} записей. Сейчас: ${result.current_channels} каналов.`;
      $('backupConfirm').hidden = false;
      status('Архив проверен. Можно импортировать настройки.');
    } catch (error) { status(error.message, true); }
    finally { button.disabled = false; }
  });
  $('backupApply').addEventListener('click', async () => {
    if (!token || !$('backupAcknowledged').checked) return;
    const button = $('backupApply'); button.disabled = true;
    try {
      const response = await fetch('/api/backups/apply', {
        method: 'POST', headers: {'Content-Type': 'application/json'},
        body: JSON.stringify({token}),
      });
      if (!response.ok) throw new Error(await readError(response));
      token = null;
      status('Настройки импортированы. Обновляю панель…');
      window.location.reload();
    } catch (error) {
      reset();
      status(error.message, true);
    }
  });
})();
