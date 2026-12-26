'use strict';
// 4.8 monitoring screens. The API remains the only authority for rates,
// missing segments, reconnect attempts and service health.
(function initMonitorUI() {
  const helpers = window.JeyvoMonitor;
  const healthLabel = helpers.indicator;
  let snapshot = null, history = [], systemStats = null;
  let historyWindow = null, historyInterval = 10, historySeq = 0;
  let selectedID = '';
  let busyMonitor = false, lastMonitor = 0, lastHistory = 0, historyRange = '';
  let eventPage = null, eventOffset = 0, lastEvents = 0, busyEvents = false, eventRequestSerial = 0;
  let searchTimer;
  const eventLimit = 20;
  const monitorChannelPageSize = 15;
  let monitorChannelPage = 0;
  const kindNames = {recording:'Запись', connection:'Соединение', recovery:'Восстановление', processing:'Обработка', ffmpeg:'FFmpeg', ffprobe:'FFprobe', system:'Система', general:'Приложение'};
  const levelNames = {info:'Информация',warning:'Внимание',error:'Ошибка'};
  const emptyRow = '<tr><td colspan="7" class="empty">Каналов нет. Добавьте канал, чтобы начать мониторинг.</td></tr>';
  const currentChannel = () => snapshot?.channels?.find(c => c.id === selectedID);
  function setText(id,v){ const el=$(id);if (el) el.textContent = v; }
  function timeStamp(s) {
    if (!s) return '—';
    const d = new Date(s);
    return Number.isFinite(d.getTime()) ? d.toLocaleString('ru-RU',{day:'2-digit',month:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit'}) : '—';
  }
  function ageLabel(s) {
    if (s === null || s === undefined) return '—';
    const n = Math.max(0, Math.floor(Number(s) || 0));
    return n < 60 ? n + ' сек.' : n < 3600 ? Math.floor(n/60) + ' мин.' : duration(n);
  }
  function renderNumbers() {
    if (snapshot) {
      setText('monLive', snapshot.summary?.recording ?? '0');
      const issues = Number(snapshot.summary?.warning||0)+Number(snapshot.summary?.critical||0);
      setText('monIssues', issues);
      $('navMonitorIssues').textContent=issues;
      $('navMonitorIssues').hidden=issues===0;
    }
    if (systemStats) {
      setText('monRate',bytes(systemStats.recording_bps)+'/с');
      setText('monCPU',systemStats.cpu_sampled ? (Number(systemStats.cpu_percent)||0).toFixed(1)+'%' : 'Измерение…');
      setText('monDisk',systemStats.disk_available?bytes(systemStats.disk_free_bytes):'Нет данных');
      const available = systemStats.disk_free_bytes - (systemStats.disk_reserve_bytes || 0);
      const remaining = available <= 0 ? 'Достигнут резерв диска'
        : systemStats.recording_bps > 0 ? 'До резерва ≈ ' + ageLabel(available / systemStats.recording_bps)
        : 'Резерв ' + bytes(systemStats.disk_reserve_bytes || 0);
      setText('monDiskEstimate', systemStats.disk_available ? remaining : '');
    }
  }
  function renderSnapshot() {
    if (!snapshot) return;
    renderNumbers();
    const query = $('monitorChannelSearch').value.trim().toLowerCase();
    const category = $('monitorChannelFilter').value;
    let channels = snapshot.channels.filter(c => {
      if(query && !(`${c.name} ${c.platform}`.toLowerCase().includes(query))) return false;
      if(category === 'recording' && !['recording','ads'].includes(c.runtime.state)) return false;
      if(category === 'issues' && !['warning','critical'].includes(c.health)) return false;
      if(category === 'offline' && c.runtime.state !== 'offline') return false;
      return true;
    });
    channels = channels.sort((a,b) => {
      const pr = {critical:0, warning:1, ok:2, waiting:3, idle:4};
      return (pr[a.health]??5)-(pr[b.health]??5) || a.name.localeCompare(b.name,'ru');
    });
    monitorChannelPage = Math.min(monitorChannelPage, Math.max(0,Math.ceil(channels.length/monitorChannelPageSize)-1));
    const visible = channels.slice(monitorChannelPage*monitorChannelPageSize,(monitorChannelPage+1)*monitorChannelPageSize);
    $('monitorChannelPager').hidden = channels.length <= monitorChannelPageSize;
    $('monitorChannelPrev').disabled = monitorChannelPage === 0;
    $('monitorChannelNext').disabled = (monitorChannelPage+1)*monitorChannelPageSize >= channels.length;
    $('monitorChannelPage').textContent = channels.length ? `${monitorChannelPage*monitorChannelPageSize+1}–${monitorChannelPage*monitorChannelPageSize+visible.length} из ${channels.length}` : 'Нет каналов';
    $('monitorRows').innerHTML = visible.length ? visible.map(c => {
      const r = c.runtime;
      const last = r.last_segment_at ? ageLabel(c.segment_age_seconds) : 'Нет сегментов';
      return `<tr class="${c.id===selectedID?'selected':''}" data-monitor-channel="${escapeHtml(c.id)}" tabindex="0">
        <td><div class="cell-primary">${escapeHtml(c.name)}</div><div class="cell-secondary">${escapeHtml(c.platform)}</div></td>
        <td><span class="monitor-health ${escapeHtml(c.health)}">${escapeHtml(healthLabel(c.health))}</span><div class="cell-secondary" title="${escapeHtml(r.detail)}">${escapeHtml(stateNames[r.state]||r.state)}</div></td>
        <td class="date-primary">${['recording','ads'].includes(r.state)?bytes(r.speed_bps)+'/с':'—'}</td>
        <td class="date-primary">${['recording','ads','reconnecting'].includes(r.state)?last:'—'}</td>
        <td>${Number(r.missing_segments)||0}</td><td>${Number(r.reconnects)||0}</td>
        <td class="right"><button type="button" class="quiet-link" data-monitor-channel="${escapeHtml(c.id)}">Подробнее →</button></td></tr>`;
    }).join('') : (snapshot.channels.length?'<tr><td colspan="7" class="empty">Нет каналов с такими параметрами</td></tr>':emptyRow);
    const attention = snapshot.channels.filter(c => ['warning','critical'].includes(c.health));
    $('monitorAlerts').innerHTML = attention.slice(0,4).map(c => {
      const details = c.runtime.last_error || c.runtime.detail || 'Проверьте запись';
      return `<div class="monitor-alert ${escapeHtml(c.health)}"><strong>${escapeHtml(c.name)}</strong><span>${escapeHtml(details)}${Number(c.runtime.missing_segments)>0?' · Пропуски HLS: '+Number(c.runtime.missing_segments):''}</span><button type="button" class="quiet-link" data-monitor-channel="${escapeHtml(c.id)}">Подробнее</button></div>`;
    }).join('') + (attention.length>4?`<div class="monitor-alert">И ещё ${attention.length-4} проблемных каналов</div>`:'');
    renderInspector();
  }
  function renderInspector() {
    const c = currentChannel();
    if(!c){setText('monitorSelectedName','Выберите канал');setText('monitorSelectedNote','Нажмите «Подробнее» в таблице, чтобы увидеть причину ошибок.');$('monitorSelectedDetails').innerHTML='';$('monitorSelectedRecord').disabled=true;$('monitorSelectedEvents').disabled=true;return;}
    const r=c.runtime;
    setText('monitorSelectedName',c.name);
    const stalled = r.state === 'recording' && c.health === 'critical' && r.last_segment_at;
    setText('monitorSelectedNote',stalled ? 'Нет новых сегментов уже '+ageLabel(c.segment_age_seconds)+' — проверьте состояние HLS' : (r.last_error || r.detail || 'Состояние обновляется автоматически'));
    const rows = [['Проверка',healthLabel(c.health)],['Последний сегмент',r.last_segment_at ? timeStamp(r.last_segment_at)+' · '+ageLabel(c.segment_age_seconds)+' назад' : 'Ещё не получен'],['Сегментов получено',String(r.segments??0)],['Пропущено HLS',String(r.missing_segments??0)],['Переподключений',String(r.reconnects??0)],['Повторных запросов HLS',String(r.segment_retries??0)],['Восстановлено сегментов',String(r.recovered_segments??0)],['Серия неудач',String(r.retry_streak??0)],['Следующая попытка',timeStamp(r.next_retry_at)],['Код ошибки',r.error_code||'—']];
    $('monitorSelectedDetails').innerHTML=rows.map(([key,value])=>`<div><span>${escapeHtml(key)}</span><strong>${escapeHtml(value)}</strong></div>`).join('');
    $('monitorSelectedEvents').disabled=false;
    $('monitorSelectedRecord').disabled=!r.recording_id || !Number(r.segments);
  }
  function canvasChart(canvas, samples, key, format, scale=1) {
    if (!canvas || currentView !== 'monitor') return;
    const width=Math.max(220,Math.floor(canvas.getBoundingClientRect().width));
    const height=170, dpr=Math.min(2,window.devicePixelRatio||1);
    canvas.width=Math.round(width*dpr);canvas.height=Math.round(height*dpr);
    const ctx=canvas.getContext('2d');if(!ctx)return;
    ctx.setTransform(dpr,0,0,dpr,0,0);
    const css=getComputedStyle(document.documentElement);
    const line=css.getPropertyValue('--line').trim()||'#363d46';
    const fg=css.getPropertyValue('--muted').trim()||'#9ba4ad';
    const accent=css.getPropertyValue('--accent').trim()||'#78a68d';
    const left=50,top=12,bottom=28,right=10,w=width-left-right,h=height-top-bottom;
    const s=helpers.chartSeries(samples,key);
    const values=s.filter(p=>p.y!==null).map(p=>p.y/scale);
    ctx.font='10px ui-monospace,monospace';ctx.lineWidth=1;
    if(!values.length){
      ctx.fillStyle=fg;ctx.fillText('Нет измерений за выбранный период',left+12,top+h/2);
      const window=historyWindow||helpers.chartWindow($('monitorRange').value);
      const label=ts=>new Date(ts).toLocaleString('ru-RU',{day:'2-digit',month:'2-digit',hour:'2-digit',minute:'2-digit'});
      ctx.textAlign='left';ctx.fillText(label(window.start),left,height-7);
      ctx.textAlign='right';ctx.fillText(label(window.end),width-right,height-7);
      return;
    }
    const max=Math.max(key==='cpu_percent'?10:0.1,...values)*1.12;
    for(let i=0;i<=3;i++){
      const y=top+(h*i/3);
      ctx.strokeStyle=line;ctx.beginPath();ctx.moveTo(left,y);ctx.lineTo(left+w,y);ctx.stroke();
      ctx.fillStyle=fg;ctx.textAlign='right';ctx.fillText(format(max*(1-i/3)),left-7,y+4);
    }
    // Always use the SELECTED window, not the first/last sample. A freshly
    // started server might have 20 minutes of metrics in a 24-hour period.
    const start=historyWindow?.start ?? s[0].x;
    const end=historyWindow?.end ?? s[s.length-1].x;
    const elapsed=Math.max(1,end-start);
    const gapLimit=Math.max(30000,historyInterval*4000,elapsed/180);
    ctx.strokeStyle=accent;ctx.lineWidth=1.8;ctx.lineJoin='round';
    let inPath=false;
    ctx.beginPath();
    let prevX=null;
    for(const p of s){
      if(p.x<start || p.x>end) continue;
      if(p.y===null || (prevX!==null && p.x-prevX>gapLimit)){inPath=false;}
      if(p.y===null){prevX=p.x;continue;}
      const x=left+(p.x-start)/elapsed*w;
      prevX=p.x;
      const y=top+h-(p.y/scale)/max*h;
      if(!inPath){ctx.moveTo(x,y);inPath=true}else ctx.lineTo(x,y);
    }
    ctx.stroke();
    if(s.length===1 && s[0].y!==null){
      const x=left+(s[0].x-start)/elapsed*w;
      ctx.fillStyle=accent;ctx.fillRect(x-2,top+h-s[0].y/scale/max*h-2,4,4);
    }
    const axisTime=ts=>new Date(ts).toLocaleString('ru-RU',{day:'2-digit',month:'2-digit',hour:'2-digit',minute:'2-digit'});
    ctx.fillStyle=fg;ctx.textAlign='left';ctx.fillText(axisTime(start),left, height-7);
    ctx.textAlign='right';ctx.fillText(axisTime(end),width-right,height-7);
  }
  function drawCharts() {
    canvasChart($('monitorSpeedChart'),history,'recording_bps',n=>bytes(n)+'/с');
    canvasChart($('monitorCPUChart'),history,'cpu_percent',n=>n.toFixed(0)+'%');
    const last=history.at(-1);
    setText('monChartRate',last?bytes(last.recording_bps)+'/с':'Нет данных');
    setText('monChartCPU',last&&last.cpu_sampled?Number(last.cpu_percent).toFixed(1)+'%':'Нет данных');
  }
  // History uses independent requests. A slow snapshot must not swallow a
  // user changing the period; out-of-order history responses are ignored.
  async function refreshHistory(force=false) {
    if(document.hidden || currentView!=='monitor') return;
    const range=$('monitorRange').value;
    if(!force && range===historyRange && Date.now()-lastHistory<15000) return;
    const seq=++historySeq;
    try {
      const res=await api('/api/monitor/history?range='+encodeURIComponent(range));
      if(seq!==historySeq || range!==$('monitorRange').value || currentView!=='monitor')return;
      history=res.points||[];
      historyInterval=Number(res.interval_seconds)||10;
      const calculated=helpers.chartWindow(range,Date.parse(res.window_end)||Date.now());
      const serverStart=Date.parse(res.window_start);
      historyWindow={start:Number.isFinite(serverStart)?serverStart:calculated.start,end:calculated.end};
      historyRange=range;lastHistory=Date.now();
      const first=history[0]&&Date.parse(history[0].at);
      const uncovered=first && first-historyWindow.start>historyInterval*3000;
      setText('monitorSampleNote',`Показан период ${$('monitorRange').selectedOptions[0].textContent.toLowerCase()}. `+
        (uncovered?'Измерения начались позже начала периода; пустая часть графика означает отсутствие данных. ':'')+
        `История хранится до ${res.retention_hours||24} часов · измерение раз в ${historyInterval} секунд · CPU только процесса Jeyvo.`);
      drawCharts();
    } catch(err) {
      if(seq===historySeq)setText('monitorSampleNote','Не удалось загрузить историю: '+err.message);
    }
  }
  let monitorJobsBusy=false,monitorJobsFetch=0;
  async function refreshMonitorJobs(force=false) {
    if(document.hidden || currentView!=='monitor' || monitorJobsBusy || (!force && Date.now()-monitorJobsFetch<4000)) return;
    monitorJobsBusy=true;monitorJobsFetch=Date.now();
    try {
      const result=await api('/api/jobs/page?view=active&group=operation&limit=20&offset=0');
      if(currentView!=='monitor')return;
      const count=Number(result.counts?.active)||0;
      setText('monitorJobSummary',count?`${count} в очереди или выполняется · свежие данные FFmpeg появляются при их поступлении`:'Сейчас нет выполняющихся или ожидающих задач обработки.');
      const rows=Array.isArray(result.items)?result.items:[];
      $('monitorJobs').innerHTML=rows.slice(0,8).map(job=>{
        const report=window.JeyvoRecordingPages?.liveStatus?.(job)||{text:'Получаем ход операции',metrics:'',percent:null};
        const label=job.record_name||job.kind||job.id;
        const state=job.state==='pending'?'В очереди':job.state==='cancelling'?'Останавливается':'Выполняется';
        return `<article class="jeyvo-monitor-job"><div class="jeyvo-monitor-job-heading"><div><strong>${escapeHtml(label)}</strong><small>${escapeHtml(job.kind||'')} · ${escapeHtml(state)}</small></div><span>${report.percent===null?'Без оценки':`≈ ${report.percent.toFixed(1)}%`}</span></div><div class="jeyvo-monitor-job-stage">${escapeHtml(report.text)}</div><div class="jeyvo-monitor-job-metrics">${escapeHtml(report.metrics||'')}</div><progress max="100" ${report.percent!==null?`value="${report.percent}"`:''} aria-label="Прогресс обработки"></progress></article>`;
      }).join('')+(rows.length>8?'<p class="monitor-footnote">Остальные задачи доступны в разделе «Обработка».</p>':'');
    } catch(err) {
      setText('monitorJobSummary','Не удалось прочитать очередь: '+err.message);
      monitorJobsFetch=0;
    } finally {monitorJobsBusy=false;}
  }
  async function refreshMonitor(force=false) {
    if(document.hidden || currentView!=='monitor') return;
    // Do this before checking busyMonitor, so every selector change is served.
    void refreshHistory(force);
    void refreshMonitorJobs(force);
    if(busyMonitor || (!force && Date.now()-lastMonitor<5000)) return;
    busyMonitor=true;lastMonitor=Date.now();
    try {
      snapshot=await api('/api/monitor/snapshot');
      setText('monitorUpdated','Обновлено '+new Date(snapshot.at).toLocaleTimeString('ru-RU')+' · опрос раз в 5 секунд');
      renderSnapshot();
    } catch(err) {
      setText('monitorUpdated','Не удалось обновить мониторинг: '+err.message);
      lastMonitor=0;
    } finally {busyMonitor=false;}
  }
  function filterValues() {
    return {level:$('eventsLevel').value,kind:$('eventsKind').value,channel:window.JeyvoRecordingPages?.channelID?.()||$('eventsChannel').value,search:$('eventsSearch').value.trim()};
  }
  function buildEventURL(path,offset) {
    const params = new URLSearchParams(helpers.eventParams(filterValues(),offset,eventLimit));
    if(path === '/api/monitor/events' && $('eventsCollapseEventSub')?.checked) params.set('collapse_eventsub_repeats','1');
    const scoped=window.JeyvoRecordingPages?.scopeParams?.()||{};
    for(const [key,value] of Object.entries(scoped))if(value)params.set(key,value);
    return path+'?'+params.toString();
  }
  function renderEventPage() {
    if(!eventPage)return;
    if(window.JeyvoRecordingPages) {
      const count=Number(eventPage.total)||0;
      setText('eventCount',countLabel(count,'событие','события','событий'));
      setText('eventsPageInfo',count?`${eventOffset+1}–${Math.min(count,eventOffset+(eventPage.events||[]).length)} из ${count}`:'Нет событий');
      $('eventsPrev').disabled=eventOffset<=0;
      $('eventsNext').disabled=eventOffset+eventLimit>=count;
      $('eventsExport').href=buildEventURL('/api/monitor/events/export',0);
      window.JeyvoRecordingPages.renderEventPage(eventPage,eventOffset,eventLimit);
      return;
    }
    const count=Number(eventPage.total)||0;
    setText('eventCount',countLabel(count,'событие','события','событий'));
    setText('eventsPageInfo',count?`${eventOffset+1}–${Math.min(count,eventOffset+(eventPage.events||[]).length)} из ${count}`:'Нет событий');
    $('eventsPrev').disabled=eventOffset<=0;
    $('eventsNext').disabled=eventOffset+eventLimit>=count;
    $('eventsExport').href=buildEventURL('/api/monitor/events/export',0);
    $('eventList').innerHTML=eventPage.events?.length?eventPage.events.map(ev=>{
      const cname=appState?.channels?.find(c=>c.id===ev.channel_id)?.name || (ev.channel_id?'Канал удалён':'');
      return `<div class="monitor-logrow"><time class="monitor-logdate" title="${escapeHtml(ev.at)}">${escapeHtml(timeStamp(ev.at))}</time><span class="monitor-loglevel ${escapeHtml(ev.level)}">${escapeHtml(levelNames[ev.level]||ev.level)}</span><span class="monitor-logkind">${escapeHtml(kindNames[ev.kind]||ev.kind)}</span><div class="monitor-logmessage">${escapeHtml(ev.message)}${cname||ev.code?`<small>${escapeHtml([cname,ev.code].filter(Boolean).join(' · '))}</small>`:''}</div></div>`;
    }).join(''):'<p class="empty">Событий не найдено. Измените фильтр.</p>';
  }
  async function refreshEvents(force=false) {
    if(document.hidden || currentView!=='activity') return;
    if(!force && Date.now()-lastEvents<8000) return;
    busyEvents=true;lastEvents=Date.now();
    const serial=++eventRequestSerial;
    try {
      const result=await api(buildEventURL('/api/monitor/events',eventOffset));
      if(serial!==eventRequestSerial)return;
      eventPage=result;
      apiMonitor.eventsLoaded=true;
      renderEventPage();
    } catch(err) {
      if(serial===eventRequestSerial) {$('eventList').textContent='Журнал недоступен: '+err.message;lastEvents=0;}
    } finally {if(serial===eventRequestSerial)busyEvents=false}
  }
  // Channel names are searched in JeyvoRecordingPages instead of materializing
  // thousands of <option> nodes whenever the state refreshes.
  function updateChannels(channels) {
    if (window.JeyvoRecordingPages) return;
    const node=$('eventsChannel');
    node.innerHTML='<option value="">Все каналы</option>'+channels.map(ch=>`<option value="${escapeHtml(ch.id)}">${escapeHtml(ch.name)}</option>`).join('');
  }
  const apiMonitor={eventsLoaded:false,refresh:refreshMonitor,refreshEvents,resetEvents(){eventOffset=0;lastEvents=0;eventRequestSerial++;},updateChannels,system(stats){systemStats=stats;renderNumbers();}};
  apiMonitor.selectChannel = id => {
    selectedID=String(id||'');
    if (snapshot) {
      $('monitorChannelSearch').value='';
      $('monitorChannelFilter').value='';
      renderSnapshot();
      $('monitorSelectedName').scrollIntoView?.({block:'nearest'});
    } else refreshMonitor(true);
  };
  window.JeyvoMonitorUI=apiMonitor;
  $('monitorRefresh').addEventListener('click',()=>{loadSystemStats(true);refreshMonitor(true);});
  $('monitorJobsOpen').addEventListener('click',()=>{switchView('processing');window.JeyvoRecordingPages?.selectProcessingView('active');});
  $('monitorRange').addEventListener('change',()=>refreshHistory(true));
  $('monitorChannelSearch').addEventListener('input',()=>{monitorChannelPage=0;renderSnapshot();});
  $('monitorChannelFilter').addEventListener('change',()=>{monitorChannelPage=0;renderSnapshot();});
  $('monitorChannelPrev').addEventListener('click',()=>{monitorChannelPage=Math.max(0,monitorChannelPage-1);renderSnapshot();});
  $('monitorChannelNext').addEventListener('click',()=>{monitorChannelPage++;renderSnapshot();});
  $('monitorRows').addEventListener('click',e=>{const btn=e.target.closest('[data-monitor-channel]');if(btn){selectedID=btn.dataset.monitorChannel;renderSnapshot();}});
  $('monitorRows').addEventListener('keydown',e=>{if((e.key==='Enter'||e.key===' ')&&e.target.matches('tr[data-monitor-channel]')){e.preventDefault();selectedID=e.target.dataset.monitorChannel;renderSnapshot();}});
  $('monitorAlerts').addEventListener('click',e=>{const btn=e.target.closest('[data-monitor-channel]');if(btn){selectedID=btn.dataset.monitorChannel;renderSnapshot();$('monitorSelectedName').scrollIntoView({block:'center',behavior:'smooth'});}});
  $('monitorSelectedEvents').addEventListener('click',()=>{
    if(!selectedID)return;
    if(window.JeyvoRecordingPages) {
      const label=currentChannel()?.name||selectedID;
      window.JeyvoRecordingPages.setChannelScope(selectedID,label);
    } else $('eventsChannel').value=selectedID;
    eventOffset=0;lastEvents=0;switchView('activity');refreshEvents(true);
  });
  $('monitorSelectedRecord').addEventListener('click',()=>{const id=currentChannel()?.runtime?.recording_id;if(id)openRecordDetail(id);});
  $('eventsRefresh').addEventListener('click',()=>refreshEvents(true));
  $('eventsCollapseEventSub')?.addEventListener('change',()=>{eventOffset=0;lastEvents=0;refreshEvents(true);});
  for(const id of ['eventsLevel','eventsKind','eventsChannel']) {
    $(id).addEventListener('change',()=>{eventOffset=0;lastEvents=0;refreshEvents(true);});
  }
  $('eventsSearch').addEventListener('input',()=>{clearTimeout(searchTimer);searchTimer=setTimeout(()=>{eventOffset=0;lastEvents=0;refreshEvents(true)},320);});
  $('eventsPrev').addEventListener('click',()=>{eventOffset=Math.max(0,eventOffset-eventLimit);refreshEvents(true);});
  $('eventsNext').addEventListener('click',()=>{eventOffset+=eventLimit;refreshEvents(true);});
  window.addEventListener('resize',()=>{if(currentView==='monitor')drawCharts();});
  if (window.ResizeObserver) new ResizeObserver(()=>{if(currentView==='monitor')drawCharts();}).observe($('monitorSpeedChart').parentElement);
  // app.js may restore #monitor/#activity before this deferred script runs.
  if(currentView==='monitor') {loadSystemStats(true);refreshMonitor(true);}
  if(currentView==='activity')refreshEvents(true);
})();
