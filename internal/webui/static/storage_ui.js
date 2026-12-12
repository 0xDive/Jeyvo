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
    el('storageLegend').innerHTML = categories.filter(([,value]) => value > 0).map(([key,value]) =>
      `<span><i class="${key}"></i>${meterNames[key]} <b>${asText(formatBytes(value))}</b></span>`).join('');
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
  const selected = new Set();
  let page = [];
  function groupedRows(data) {
    const groups = new Map();
    for (const f of data.findings || []) {
      const key = f.removal_id || f;
      if (!groups.has(key)) groups.set(key, {first:f, paths:[], size:0});
      const group = groups.get(key);
      group.paths.push(f.path);
      group.size += f.bytes || 0;
    }
    return Array.from(groups.values()).sort((a,b) => b.size-a.size);
  }
  function updateSelection() {
    const available = page.map(row => row.first.removal_id).filter(Boolean);
    const count = available.filter(id => selected.has(id)).length;
    el('storageSelectPage').checked = count > 0 && count === available.length;
    el('storageSelectPage').disabled = !available.length;
    el('storageSelectPage').indeterminate = count > 0 && count < available.length;
    el('storageRemove').disabled = !selected.size;
    el('storageRemove').textContent = selected.size ? 'Проверить и удалить ('+selected.size+')…' : 'Удалить выбранное…';
  }
  function render() {
    const d = inventory;
    if (!d) return;
    el('storageRoot').textContent = d.root || '';
    el('storageTotal').textContent = formatBytes(d.total_bytes);
    el('storageFree').textContent = d.free_available ? 'Свободно на диске ' + formatBytes(d.free_bytes) : '';
    renderMeter(d);
    el('storageScanStatus').textContent = fmtDate(d.scanned_at) + ' · Файлов ' + d.files_scanned +
      ' · Размер по файлам, с учётом возможных жёстких ссылок';
    const warnings = [...(d.warnings || [])];
    if (d.outside_root_records) warnings.push('Записей в других папках — ' + d.outside_root_records);
    if (d.findings?.length >= 600) warnings.push('Показаны первые 600 файлов. После очистки повторите сканирование.');
    el('storageWarnings').textContent = warnings.join(' · ');
    const kind = el('storageKind').value;
    const query = (el('storageSearch').value || '').trim().toLowerCase();
    const rows = groupedRows(d).filter(({first:f, paths}) =>
      (!kind || kind === f.kind || (kind === 'loose' && f.removal_id) ||
        (kind === 'other' && ['scratch','unsafe'].includes(f.kind))) &&
      (!query || paths.some(p => p.toLowerCase().includes(query))));
    if (storageOffset >= rows.length) storageOffset = 0;
    page = rows.slice(storageOffset,storageOffset+storagePageSize);
    el('storagePagePrev').disabled = !storageOffset;
    el('storagePageNext').disabled = storageOffset + page.length >= rows.length;
    el('storagePageLabel').textContent = rows.length ? `${storageOffset+1}–${storageOffset+page.length} из ${rows.length}` : '';
    el('storageFoundCount').textContent = 'Групп и файлов — ' + rows.length + ' · ' + formatBytes(rows.reduce((sum,row)=>sum+row.size,0));
    el('storageRows').innerHTML = page.map(({first:f,paths,size})=>{
      const i = d.findings.indexOf(f);
      const group = paths.length > 1;
      const path = group ? f.path.replace(/[\\/][^\\/]+$/, '') : f.path;
      const description = group ? 'Файлов в группе — ' + paths.length : f.detail;
      const check = f.removal_id ?
        `<input type="checkbox" data-select="${i}" aria-label="Выбрать ${asText(path)}" ${selected.has(f.removal_id)?'checked':''}>` : '<span></span>';
      const button = (action,label) => `<button type="button" class="button secondary" data-${action}-index="${i}">${label}</button>`;
      const action = f.removal_id ? button('remove','Удалить…') :
        f.record_id ? button('record',f.kind==='missing'?'Убрать запись…':'Открыть запись') :
        f.kind==='failed_output' && f.can_discard ? button('discard','Убрать копию…') : button('copy','Копировать путь');
      return `<article class="disk-row">${check}<div><strong>${asText(path)}</strong>
        <small>${asText(kinds[f.kind] || f.kind)} · ${asText(description)}</small></div>
        <span>${size?asText(formatBytes(size)):'—'}</span>${action}</article>`;
    }).join('') || '<p class="empty">Нет файлов по выбранным условиям</p>';
    updateSelection();
    el('storageExport').disabled = false;
  }
  el('storageSelectPage').addEventListener('change', event => {
    for (const {first:f} of page) if (f.removal_id) {
      if (event.target.checked) selected.add(f.removal_id); else selected.delete(f.removal_id);
    }
    render();
  });
  el('storageRows').addEventListener('change', event => {
    const id = inventory?.findings[event.target.dataset.select]?.removal_id;
    if (!id) return;
    if (event.target.checked) selected.add(id); else selected.delete(id);
    updateSelection();
  });
  el('storageRemove').addEventListener('click', () => {
    if (selected.size) openDeleteRecord(null, {ids:[...selected]});
  });
  async function refresh() {
    if (isLoading) return;
    isLoading = true;
    el('storageRefresh').disabled = true;
    el('storageScanStatus').textContent = 'Сканирование папки…';
    setPlan(null); // Any old preview must be explicitly recomputed.
    try {
      inventory = await api('/api/storage/scan');
      selected.clear();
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
  el('storageRefresh').addEventListener('click', refresh);
  el('storagePreview').addEventListener('click', preview);
  el('storageExecute').addEventListener('click', execute);
  el('storageConsent').addEventListener('change', () => { el('storageExecute').disabled = !el('storageConsent').checked || !plan; });
  el('storageSearch').addEventListener('input',()=>{selected.clear();storageOffset=0;render();});
  el('storageKind').addEventListener('change',()=>{selected.clear();storageOffset=0;render();});
  el('storagePagePrev').addEventListener('click',()=>{storageOffset=Math.max(0,storageOffset-storagePageSize);render();});
  el('storagePageNext').addEventListener('click',()=>{storageOffset+=storagePageSize;render();});
  el('storageRows').addEventListener('click', async e => {
    const btn = e.target.closest('button[data-remove-index],button[data-record-index],button[data-copy-index],button[data-discard-index]');
    if (!btn || !inventory) return;
    const idx = Number(btn.dataset.removeIndex ?? btn.dataset.recordIndex ?? btn.dataset.copyIndex ?? btn.dataset.discardIndex);
    const finding = inventory.findings[idx];
    if (!finding) return;
    if (btn.hasAttribute('data-remove-index')) return openDeleteRecord(null,{ids:[finding.removal_id]});
    if (btn.hasAttribute('data-record-index')) {
      if (finding.kind==='missing') return openDeleteRecord(finding.record_id);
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
