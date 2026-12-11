'use strict';
// Analytics 4.25.2. Operational read-only report, intentionally without charts.
// Capture states come from the server's durable recording metadata, not FFprobe.
(() => {
  const el = id => document.getElementById(id);
  const n = value => Math.max(0, Number(value) || 0);
  const count = value => n(value).toLocaleString('ru-RU');
  const fmtHours = seconds => {
    const h = n(seconds) / 3600;
    return h < 10 ? h.toLocaleString('ru-RU', {maximumFractionDigits:1})+' ч' : Math.round(h).toLocaleString('ru-RU')+' ч';
  };
  const when = value => {
    const date = new Date(value);
    return Number.isFinite(date.valueOf()) ? date.toLocaleString('ru-RU', {dateStyle:'short',timeStyle:'short'}) : '—';
  };
  let report=null, calendar=null, busyCalendar=false, lastLoaded=0, lastCalendar=0, page=0, fetchSerial=0;
  const pageSize=10;

  function renderChannels() {
    if (!report) return;
    const search = el('analyticsChannelSearch').value.trim().toLocaleLowerCase('ru-RU');
    const key = el('analyticsChannelSort').value;
    const channels=(report.channels||[]).filter(ch => !search || String(ch.name||'').toLocaleLowerCase('ru-RU').includes(search));
    const score=ch=>key==='incomplete'?n(ch.incomplete)+n(ch.interrupted):n(ch[key]);
    channels.sort((a,b) => score(b)-score(a) || String(a.name).localeCompare(String(b.name),'ru'));
    page=Math.min(page, Math.max(0,Math.ceil(channels.length/pageSize)-1));
    const current=channels.slice(page*pageSize,(page+1)*pageSize);
    el('analyticsChannelRows').innerHTML = current.length ? current.map(ch => {
      const incomplete=n(ch.incomplete)+n(ch.interrupted);
      return `<tr><td><button type="button" class="sw26-analytics-channel-link" data-analytics-channel="${escapeHtml(ch.id)}" title="Открыть мониторинг канала">${escapeHtml(ch.name)}</button>${!ch.enabled?'<small class="sw26-analytics-muted"> · неактивен</small>':''}</td><td>${count(ch.recordings)}</td><td>${fmtHours(ch.duration_seconds)}</td><td>${bytes(ch.bytes)}</td><td class="${incomplete?'sw26-analytics-problem':''}">${count(incomplete)}</td></tr>`;
    }).join('') : '<tr><td colspan="5" class="empty">Каналы не найдены</td></tr>';
    el('analyticsChannelPager').hidden=channels.length<=pageSize;
    el('analyticsChannelPrev').disabled=page===0;
    el('analyticsChannelNext').disabled=(page+1)*pageSize>=channels.length;
    el('analyticsChannelPage').textContent=channels.length?`${page*pageSize+1}–${Math.min(channels.length,(page+1)*pageSize)} из ${channels.length}`:'0';
  }

  function renderAttention() {
    const items=(report?.attention||[]).slice(0,8);
    const root=el('analyticsAttention');
    if (!items.length) {
      root.innerHTML='<p class="sw26-analytics-empty">Неполных и прерванных захватов за выбранный период не найдено.</p>';
      return;
    }
    root.innerHTML=items.map(rec => {
      const status=rec.status==='interrupted'?'Прервана':'Неполная';
      const details=[when(rec.started_at),fmtHours(rec.duration_seconds),bytes(rec.bytes)].join(' · ');
      return `<button type="button" class="sw26-analytics-record" data-analytics-record="${escapeHtml(rec.id)}" title="Открыть запись"><span class="sw26-analytics-record-info"><span class="sw26-analytics-record-title">${escapeHtml(rec.name||'Запись')}</span><span class="sw26-analytics-record-sub">${escapeHtml(details)}</span></span><span class="sw26-analytics-record-status">${status} →</span></button>`;
    }).join('');
    const total=n(report?.totals?.incomplete)+n(report?.totals?.interrupted);
    if (total>items.length) root.innerHTML+=`<div class="sw26-analytics-empty">Последние ${items.length} из ${count(total)}. Остальные — в медиатеке.</div>`;
  }

  function renderIssues() {
    const totals=report?.totals||{};
    const events=report?.incidents||{};
    const metrics=[
      ['Пропуски сегментов',totals.missing_segments],
      ['Переподключения',totals.reconnects],
      ['Повторные запросы',totals.segment_retries],
      ['Восстановленные сегменты',totals.recovered_segments],
    ];
    const root=el('analyticsIssues');
    root.innerHTML=metrics.some(([,value])=>n(value)>0)
      ? metrics.map(([label,value])=>`<div><span>${escapeHtml(label)}</span><strong>${count(value)}</strong></div>`).join('')
      : '<div class="sw26-analytics-empty">В метаданных записей нет зарегистрированных пропусков, переподключений или повторных запросов.</div>';
    el('analyticsMethodology').textContent=events.events_available
      ? 'Показатели HLS берутся из метаданных записей. Старые события журнала могли быть удалены при ротации.'
      : 'Показатели HLS берутся из метаданных записей. Полная история событий журнала недоступна.';
  }

  function render() {
    if (!report) return;
    const t=report.totals||{};
    el('analyticsRecords').textContent=count(t.recordings);
    el('analyticsDuration').textContent=fmtHours(t.duration_seconds);
    el('analyticsBytes').textContent=bytes(t.bytes);
    el('analyticsIncomplete').textContent=count(n(t.incomplete)+n(t.interrupted));
    el('analyticsExport').href='/api/analytics/export?days='+encodeURIComponent(el('analyticsDays').value);
    el('analyticsUpdated').textContent=`Записи за ${report.days||el('analyticsDays').value} дней · даты по UTC`;
    renderChannels();renderAttention();renderIssues();
  }

  async function refresh(force=false) {
    if (document.hidden || currentView!=='analytics') return;
    if (!force && Date.now()-lastLoaded<30000) return;
    const serial=++fetchSerial;
    const days=el('analyticsDays').value;
    try {
      const fresh=await api('/api/analytics/summary?days='+encodeURIComponent(days));
      if (serial!==fetchSerial || days!==el('analyticsDays').value) return;
      report=fresh;lastLoaded=Date.now();render();
    } catch (error) {
      if (serial!==fetchSerial) return;
      lastLoaded=0;
      el('analyticsUpdated').textContent='Не удалось загрузить аналитику: '+error.message;
    }
    if (el('analyticsScheduleFold').open) void refreshCalendar(force);
  }

  async function refreshCalendar(force=false) {
    if (document.hidden || currentView!=='analytics'|| !el('analyticsScheduleFold').open || busyCalendar) return;
    if (!force && Date.now()-lastCalendar<60000) return;
    busyCalendar=true;
    try {
      calendar=await api('/api/analytics/calendar?days='+encodeURIComponent(el('analyticsCalendarDays').value));
      lastCalendar=Date.now();
      const slots=calendar.slots||[];
      el('analyticsCalendarHint').textContent=slots.length?`${slots.length} окон`:'Ближайшие окна';
      const always=calendar.always||[];
      el('analyticsCalendarInfo').textContent=slots.length
        ? `${slots.length} разрешённых окон · местное время${calendar.truncated?' · вывод ограничен сервером':''}`
        : (always.length?'Нет запланированных окон. Каналы без расписания работают постоянно.':'Ближайших окон нет.');
      el('analyticsCalendarRows').innerHTML=slots.length
        ? slots.map(slot=>`<tr><td>${escapeHtml(when(slot.start))}</td><td>${escapeHtml(when(slot.end))}</td><td>${escapeHtml(slot.name)}</td></tr>`).join('')
        : '<tr><td colspan="3" class="empty">Окон нет</td></tr>';
    } catch(error) {
      lastCalendar=0;
      el('analyticsCalendarInfo').textContent='Не удалось загрузить расписание: '+error.message;
    } finally {busyCalendar=false;}
  }

  el('analyticsDays').addEventListener('change',()=>{lastLoaded=0;page=0;refresh(true);});
  el('analyticsRefresh').addEventListener('click',()=>refresh(true));
  el('analyticsChannelSearch').addEventListener('input',()=>{page=0;renderChannels();});
  el('analyticsChannelSort').addEventListener('change',()=>{page=0;renderChannels();});
  el('analyticsChannelPrev').addEventListener('click',()=>{page=Math.max(0,page-1);renderChannels();});
  el('analyticsChannelNext').addEventListener('click',()=>{page++;renderChannels();});
  el('analyticsChannelRows').addEventListener('click',event=>{
    const button=event.target.closest('button[data-analytics-channel]');
    if (!button) return;
    switchView('monitor');
    window.JeyvoMonitorUI?.selectChannel?.(button.dataset.analyticsChannel);
  });
  el('analyticsAttention').addEventListener('click',event=>{
    const button=event.target.closest('button[data-analytics-record]');
    if (button) void openRecordDetail(button.dataset.analyticsRecord);
  });
  el('analyticsOpenLibrary').addEventListener('click',()=>switchView('library'));
  el('analyticsOpenJournal').addEventListener('click',()=>{switchView('activity');window.JeyvoMonitorUI?.refreshEvents?.(true);});
  el('analyticsScheduleFold').addEventListener('toggle',()=>{if(el('analyticsScheduleFold').open)refreshCalendar();});
  el('analyticsCalendarDays').addEventListener('change',()=>{lastCalendar=0;refreshCalendar(true);});
  el('analyticsCalendarRefresh').addEventListener('click',()=>refreshCalendar(true));
  window.JeyvoAnalyticsUI={refresh,refreshCalendar};
  if(currentView==='analytics') refresh(true);
})();
