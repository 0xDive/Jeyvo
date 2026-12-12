'use strict';
// Library views built on server-owned immutable record IDs. The UI never
// supplies file paths or performs storage cleanup.
(() => {
  const el = id => document.getElementById(id);
  if (!el('integrityRows')) return;
  const esc = value => escapeHtml(value ?? '');
  const showDate = value => value ? new Date(value).toLocaleString('ru-RU', {dateStyle:'short',timeStyle:'short'}) : 'Не проверена';
  const STATES = {
    active:['Записывается','neutral'], pending:['Не проверено','neutral'], basic:['Только контейнер','warning'],
    metadata:['Только FFprobe','warning'], seek:['Проверена перемотка','neutral'], full:['Полное декодирование','success'],
    failed:['Ошибка проверки','danger'], missing:['Файл отсутствует','danger'], changed:['Файл изменён','danger'], partial:['Частично спасено','warning']
  };
  const pageSize=12;
  let pageOffset=0, pageData=null, loading=false, searchTimer=0;
  const notices = el('integrityNote');
  function renderIntegrity(data) {
    const counts = data.counts || {};
    const blocks = [
      ['Все записи', Object.values(counts).reduce((s,n)=>s+n,0)],
      ['Требуют внимания',data.needs_attention ?? 0],
      ['Без полной проверки',data.not_fully_checked ?? 0],
      ['Полностью проверены',counts.full||0],
      ['Сейчас записываются',counts.active||0]
    ];
    el('integrityKPIs').innerHTML=blocks.map(([key,value]) => `<div><small>${esc(key)}</small><strong>${Number(value)||0}</strong></div>`).join('');
    el('integrityRows').innerHTML = (data.items||[]).map(row=>{
      const [label,tone] = STATES[row.state] || [row.state,'neutral'];
      const isActive = row.state==='active';
      const removable = ['missing'].includes(row.state);
      return `<tr><td><strong>${esc(row.name||'Без названия')}</strong><div class="jv-record-health-secondary">${esc(row.title||'')} · ${esc(showDate(row.started_at))} · ${row.is_vod?'Импорт VOD':'Запись эфира'}${row.capture_gaps?' · пропуски HLS: '+Number(row.capture_gaps):''}</div></td>
       <td><span class="jv-health-status jv-health-${tone}">${esc(label)}</span><p class="jv-record-health-secondary">${esc(row.note||'')}</p></td>
       <td class="date-primary">${esc(showDate(row.checked_at))}</td>
       <td class="date-primary">${bytes(row.bytes)}${Number(row.source_count)>0?`<div class="jv-record-health-secondary">Исходных частей: ${Number(row.source_count)}</div>`:''}</td>
       <td><div class="jv-record-health-actions"><button type="button" class="button secondary" data-open-integrity="${esc(row.id)}">Подробнее</button>${removable?`<button type="button" class="button secondary" data-remove-integrity="${esc(row.id)}">Убрать запись…</button>`:`<button type="button" class="button secondary" data-verify-integrity="${esc(row.id)}" ${isActive?'disabled':''}>Проверить</button>`}</div></td></tr>`;
    }).join('') || '<tr><td colspan="5" class="empty">Записи по выбранным условиям не найдены</td></tr>';
    const total=Number(data.total)||0, limit=Number(data.limit)||50;
    el('integrityPage').textContent=total?`${pageOffset+1}–${Math.min(total,pageOffset+limit)} из ${total}`:'Нет записей';
    el('integrityPrev').disabled=pageOffset<=0;
    el('integrityNext').disabled=pageOffset+limit>=total;
    notices.textContent=`В базе ${Object.values(counts).reduce((s,n)=>s+n,0)} записей. Состояния проверены по сохранённым результатам и наличию файлов; полного декодирования при открытии страницы нет.`;
  }
  async function loadIntegrity(reset=false){
    if (reset) pageOffset=0;
    if (loading) return;
    loading=true;
    el('integrityRefresh').disabled=true;
    try {
      const query = new URLSearchParams({limit:String(pageSize),offset:String(pageOffset),q:el('integritySearch').value.trim(),state:el('integrityFilter').value});
      pageData=await api('/api/integrity?'+query);
      renderIntegrity(pageData);
    } catch(error){notices.textContent='Не удалось загрузить состояние записей: '+error.message;}
    finally{loading=false;el('integrityRefresh').disabled=false;}
  }
  async function queueBatch(){
    const scope=el('integrityVerifyScope').value,mode=el('integrityVerifyMode').value;
    if (!confirm(`Добавить в очередь до 20 записей? Режим: ${mode==='full'?'полное декодирование':'быстрая проверка'}. Исходники не удаляются.`))return;
    const button=el('integrityVerifyBatch');button.disabled=true;
    try {
      const result=await api('/api/integrity/verify','POST',{mode,scope,limit:20});
      toast(`В очереди: ${result.queued}. Пропущено: ${result.skipped}.`);
      await loadIntegrity();
      if(result.queued) switchView('processing');
    } catch(error){toast(error.message,true);}
    finally{button.disabled=false;}
  }
  el('integrityRows').addEventListener('click',async event=>{
    const open=event.target.closest('[data-open-integrity]');
    if(open){openRecordDetail(open.dataset.openIntegrity);return;}
    const remove=event.target.closest('[data-remove-integrity]');
    if(remove)return openDeleteRecord(remove.dataset.removeIntegrity);
    const button=event.target.closest('[data-verify-integrity]');
    if(!button)return;
    const mode=el('integrityVerifyMode').value;
    button.disabled=true;
    try{await api('/api/recordings/'+encodeURIComponent(button.dataset.verifyIntegrity)+'/verify','POST',{mode});toast('Проверка добавлена в очередь');await loadIntegrity();}
    catch(error){toast(error.message,true);button.disabled=false;}
  });
  el('integrityRefresh').addEventListener('click',()=>loadIntegrity());
  el('integrityPrev').addEventListener('click',()=>{pageOffset=Math.max(0,pageOffset-pageSize);loadIntegrity();});
  el('integrityNext').addEventListener('click',()=>{pageOffset+=pageSize;loadIntegrity();});
  el('integrityFilter').addEventListener('change',()=>loadIntegrity(true));
  el('integritySearch').addEventListener('input',()=>{clearTimeout(searchTimer);searchTimer=setTimeout(()=>loadIntegrity(true),250);});
  el('integrityVerifyBatch').addEventListener('click',queueBatch);

  window.JeyvoIntegrityUI={refresh:()=>loadIntegrity()};
  if (el('view-integrity').classList.contains('active')) void loadIntegrity();
})();
