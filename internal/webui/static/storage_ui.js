'use strict';
// Storage scanning is explicit, not part of the 4-second live-state polling.
// Neither this page nor its API accepts a path to delete from the browser.
(() => {
  const el = id => document.getElementById(id);
  const kinds = {
    missing: 'Нет файла', size_mismatch: 'Размер изменён',
    untracked: 'Неучтённое видео', failed_output: 'Неудачная сборка', recoverable: 'Части записи',
    scratch: 'Служебный список', unsafe: 'Ссылка'
  };
  let inventory = null, plan = null, isLoading = false;
  let storageOffset=0;const storagePageSize=12;
  const formatBytes = (n) => bytes(n);
  const asText = (s) => escapeHtml(s ?? '');
  const fmtDate = date => new Date(date).toLocaleString('ru-RU', {dateStyle:'short', timeStyle:'short'});
  const state = () => inventory;
  const meterNames = {
    managed: 'В каталоге', untracked: 'Неучтённые',
    recoverable: 'Незавершённые части', trash: 'Корзина', other: 'Прочее'
  };
  function renderMeter(data) {
    const meter = el('storageMeter');
    const total = Math.max(0, Number(data.total_bytes) || 0);
    const categories = [
      ['managed',data.managed_bytes], ['untracked',data.untracked_bytes],
      ['recoverable',data.recoverable_bytes], ['trash',data.trash_bytes],
      ['other',Number(data.other_bytes || 0)+Number(data.deleting_bytes || 0)+Number(data.scratch_bytes || 0)]
    ];
    const pieces = [];
    for (const [kind, value] of categories) {
      const amount = Math.max(0, Number(value) || 0);
      if (!total || !amount) continue;
      const span = document.createElement('span');
      span.className = kind;
      const percent = Math.min(100, amount / total * 100);
      // The server intentionally sends CSP style-src 'self'. An HTML style=""
      // attribute is blocked by that policy; CSSOM property assignment is not.
      span.style.width = percent.toFixed(4) + '%';
      span.title = `${meterNames[kind]}: ${formatBytes(amount)} (${percent.toFixed(1)}%)`;
      pieces.push(span);
    }
    meter.replaceChildren(...pieces);
    meter.setAttribute('aria-label', total ? categories.filter(([,value]) => Number(value)>0)
      .map(([kind,value]) => `${meterNames[kind]}: ${formatBytes(value)}`).join('; ') : 'Файлов пока нет');
    meter.classList.toggle('empty', !pieces.length);
  }

  function setPlan(next) {
    plan = next;
    el('storageConfirmRow').hidden = !next || next.scratch_count + next.trash_count === 0;
    el('storageConsent').checked = false;
    el('storageExecute').disabled = true;
  }
  function render() {
    if (!inventory) return;
    const d = inventory;
    el('storageTotal').textContent = formatBytes(d.total_bytes);
    el('storageManaged').textContent = formatBytes(d.managed_bytes);
    el('storageUntracked').textContent = formatBytes(d.untracked_bytes);
    el('storageRecoverable').textContent = formatBytes(d.recoverable_bytes);
    el('storageFree').textContent = d.free_available ? formatBytes(d.free_bytes) : 'Нет данных';
    el('storageVerified').textContent = d.verification_verified ?? 0;
    el('storageBasic').textContent = d.verification_basic ?? 0;
    el('storageFailed').textContent = d.verification_failed ?? 0;
    el('storageUnchecked').textContent = d.verification_unchecked ?? 0;
    el('storageMeterSummary').textContent = d.files_scanned.toLocaleString('ru-RU') + ' файлов · ' + fmtDate(d.scanned_at);
    el('storageScanStatus').textContent = `Найдено проблем: ${(d.findings || []).length} · Отсутствуют: ${d.missing_count} · Неверный размер: ${d.mismatch_count}`;
    renderMeter(d);
    const warnings = [...(d.warnings || [])];
    if (d.free_available && Number(d.reserve_bytes)>0 && Number(d.free_bytes)<Number(d.reserve_bytes)) {
      warnings.unshift('Свободное место ниже заданного резерва. Новые записи могут останавливаться.');
    }
    if (d.trash_bytes) warnings.push('В корзине: ' + formatBytes(d.trash_bytes) + ' (файлы всё ещё занимают место)');
    if (d.deleting_bytes) warnings.push('Остались промежуточные файлы удаления: ' + formatBytes(d.deleting_bytes));
    el('storageWarnings').innerHTML = warnings.map(s=>`<p class="storage-disk-warning">${asText(s)}</p>`).join('');
    const filter = el('storageKind').value;
    const query = el('storageSearch').value.trim().toLocaleLowerCase();
    const rows = (d.findings || []).filter(f=>(!filter || f.kind===filter) &&
      (!query || (f.path + ' ' + f.detail).toLocaleLowerCase().includes(query)));
    const safeOffset=Math.min(storageOffset,Math.max(0,Math.ceil(rows.length/storagePageSize)-1)*storagePageSize);
    storageOffset=safeOffset;
    const page=rows.slice(storageOffset,storageOffset+storagePageSize);
    el('storagePagePrev').disabled=storageOffset===0;
    el('storagePageNext').disabled=storageOffset+storagePageSize>=rows.length;
    el('storagePageLabel').textContent=rows.length?`${storageOffset+1}–${Math.min(rows.length,storageOffset+storagePageSize)} из ${rows.length}`:'Нет находок';
    el('storageRows').innerHTML = page.length ? page.map(f => {
      const i = d.findings.indexOf(f);
      const action = f.record_id && (f.kind==='missing' || f.kind==='size_mismatch') ?
        `<button type="button" class="button secondary storage-action" data-record-index="${i}">Открыть запись</button>` :
        f.kind === 'failed_output' && f.can_discard ?
          `<button type="button" class="button secondary storage-action" data-discard-index="${i}">Убрать копию…</button>` :
          `<button type="button" class="button secondary storage-action" data-copy-index="${i}">Копировать путь</button>`;
      return `<tr><td><span class="storage-kind ${asText(f.kind)}">${asText(kinds[f.kind] || f.kind)}</span></td>
        <td><span class="storage-path">${asText(f.path)}</span></td>
        <td>${f.bytes ? asText(formatBytes(f.bytes)) : '—'}</td>
        <td class="cell-secondary">${asText(f.detail)}</td><td class="right">${action}</td></tr>`;
    }).join('') : '<tr><td colspan="5" class="empty">По выбранному фильтру ничего нет</td></tr>';
    el('storageFoundCount').textContent = `${rows.length} из ${d.findings.length} находок; большие каталоги могут быть ограничены 600 строками. Объём файлов не равен занятому месту на диске при наличии жёстких ссылок.`;
    el('storageExport').disabled = false;
  }
  async function refresh() {
    if (isLoading) return;
    isLoading = true;
    el('storageRefresh').disabled = true;
    el('storageScanStatus').textContent = 'Сканирование папки…';
    setPlan(null); // Any old preview must be explicitly recomputed.
    try {
      inventory = await api('/api/storage/scan');
      render();
    } catch (err) {
      el('storageScanStatus').textContent = 'Ошибка сканирования';
      toast(err.message, true);
    } finally { el('storageRefresh').disabled = false; isLoading = false; }
  }
  async function preview() {
    el('storagePreview').disabled = true;
    setPlan(null);
    try {
      const result = await api('/api/storage/cleanup/preview', 'POST', {});
      plan = result;
      el('storageCleanupDetails').textContent =
        `Просрочено: ${result.trash_count} элементов корзины, ${result.scratch_count} служебных списков. ` +
        `Возможное освобождение: около ${formatBytes(result.approx_bytes)}. ` +
        (result.trash_count+result.scratch_count === 0 ? 'Нечего очищать: проверьте сроки в настройках.' :
          'План действует 5 минут. В корзине файлы будут удалены безвозвратно.');
      setPlan(result);
    } catch (err) { toast(err.message, true); }
    finally { el('storagePreview').disabled = false; }
  }
  async function execute() {
    if (!plan || !el('storageConsent').checked || plan.scratch_count+plan.trash_count===0) return;
    if (!confirm(`Безвозвратно удалить ${plan.trash_count} записей из корзины и ${plan.scratch_count} служебных списков?`)) return;
    const token = plan.token;
    setPlan(null);
    el('storageExecute').disabled = true;
    try {
      const res = await api('/api/storage/cleanup','POST',{token});
      el('storageCleanupDetails').textContent = `Очищено: ${res.trash_removed} элементов корзины, ${res.scratch_removed} служебных списков.` +
        (res.errors?.length ? ` Не удалось: ${res.errors.length}.` : '');
      if (res.errors?.length) toast(res.errors.slice(0,2).join('; '), true);
      else toast('Очистка завершена');
      await refresh();
    } catch(err) { toast(err.message, true); }
  }
  el('storageVerifyBatch').addEventListener('click', async () => {
    const amount = inventory?.verification_unchecked || 0;
    if (!amount) { toast('Непроверенных готовых видео нет'); return; }
    const count = Math.min(amount, 20);
    const mode = el('storageVerifyMode').value;
    if (!confirm(`Добавить до ${count} видео в очередь ${mode==='full'?'полной':'быстрой'} проверки?`)) return;
    const btn = el('storageVerifyBatch');btn.disabled=true;
    try {
      const result=await api('/api/storage/verify','POST',{mode,limit:count});
      toast(`В очередь добавлено: ${result.queued}${result.skipped ? '. Пропущено: '+result.skipped : ''}`);
      if (result.queued) switchView('processing');
    } catch(err) { toast(err.message,true); }
    finally { btn.disabled=false; }
  });
  el('storageRefresh').addEventListener('click', refresh);
  el('storagePreview').addEventListener('click', preview);
  el('storageExecute').addEventListener('click', execute);
  el('storageConsent').addEventListener('change', () => { el('storageExecute').disabled = !el('storageConsent').checked || !plan; });
  el('storageSearch').addEventListener('input',()=>{storageOffset=0;render();});
  el('storageKind').addEventListener('change',()=>{storageOffset=0;render();});
  el('storagePagePrev').addEventListener('click',()=>{storageOffset=Math.max(0,storageOffset-storagePageSize);render();});
  el('storagePageNext').addEventListener('click',()=>{storageOffset+=storagePageSize;render();});
  el('storageRows').addEventListener('click', async e => {
    const btn = e.target.closest('button[data-record-index],button[data-copy-index],button[data-discard-index]');
    if (!btn || !inventory) return;
    const idx = Number(btn.dataset.recordIndex ?? btn.dataset.copyIndex ?? btn.dataset.discardIndex);
    const finding = inventory.findings[idx];
    if (!finding) return;
    if (btn.hasAttribute('data-record-index')) {
      if (finding.record_id) { switchView('library'); openRecordDetail(finding.record_id).catch(e => toast(e.message, true)); }
      return;
    }
    if (btn.hasAttribute('data-copy-index')) {
      const root = inventory.root || '';
      const sep = root.includes('\\') ? '\\' : '/';
      const full = root.replace(/[\\/]+$/, '') + sep + finding.path;
      try { await navigator.clipboard.writeText(full); toast('Путь скопирован'); }
      catch { prompt('Скопируйте путь к файлу:', full); }
      return;
    }
    // Always request a fresh server-side validation before allowing deletion.
    // No arbitrary file paths may be deleted through this UI.
    if (finding.kind !== 'failed_output' || !finding.can_discard) return;
    btn.disabled = true;
    try {
      const preview = await api('/api/storage/unverified/preview','POST',{path: finding.path});
      const question = `Файл: ${preview.path}\nОбъём: ${formatBytes(preview.bytes)}\n` +
        `Подтверждённых частей: ${preview.source_count} (${formatBytes(preview.source_bytes)}).\n\n` +
        `${preview.warning}\n\nУдалить только этот непроверенный файл НАВСЕГДА?`;
      if (!confirm(question)) return;
      await api('/api/storage/unverified/discard','POST',{token:preview.token});
      toast('Непроверенная копия удалена. Исходные части сохранены.');
      await refresh();
    } catch(err) { toast(err.message, true); }
    finally { btn.disabled = false; }
  });
  el('storageExport').addEventListener('click', () => {
    if (!inventory) return;
    const blob = new Blob([JSON.stringify(inventory,null,2)],{type:'application/json'});
    const url = URL.createObjectURL(blob);
    const link = document.createElement('a'); link.href=url; link.download='jeyvo-storage-report.json';
    link.click(); setTimeout(()=>URL.revokeObjectURL(url),1000);
  });
  window.JeyvoStorageUI = {refresh,state};
  if (window.location.hash === '#storage') refresh();
})();
