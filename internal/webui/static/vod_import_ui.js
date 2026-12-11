'use strict';
// No remote scripts: all imports are first-party same-origin Go API requests.
(() => {
  const el = id => document.getElementById(id);
  if (!el('vodImportForm')) return;
  let pollBusy = false;
  const historyPageSize = 12;
  let historyPage = 0;
  let knownJobs = [];
  const safe = value => String(value ?? '').replace(/[&<>"']/g, ch => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[ch]));
  const statuses = {pending:'В очереди',running:'Загружается',cancelling:'Отмена…',failed:'Ошибка',done:'Готово'};
  const remaining = seconds => {
    const n = Math.ceil(Number(seconds));
    if(!Number.isFinite(n) || n<=0 || n>604800)return '';
    return 'Осталось ≈ '+(n>=3600?Math.floor(n/3600)+' ч ':'')+Math.floor((n%3600)/60)+' мин '+(n%60)+' с';
  };
  // Importing a VOD never queues historical chat requests.
  function render(items) {
    knownJobs = Array.isArray(items) ? items : [];
    historyPage = Math.min(historyPage, Math.max(0, Math.ceil(knownJobs.length/historyPageSize)-1));
    const shown = knownJobs.slice(historyPage*historyPageSize, (historyPage+1)*historyPageSize);
    el('vodImportCount').textContent = knownJobs.length + ' задач';
    el('vodImportPager').hidden = knownJobs.length <= historyPageSize;
    el('vodImportPrev').disabled = historyPage === 0;
    el('vodImportNext').disabled = (historyPage+1)*historyPageSize >= knownJobs.length;
    el('vodImportPage').textContent = knownJobs.length ? `${historyPage*historyPageSize+1}–${historyPage*historyPageSize+shown.length} из ${knownJobs.length}` : 'Нет задач';
    el('vodImportList').innerHTML = shown.length ? shown.map(job => {
      const state = job.state || 'pending';
      const progress = job.progress || {};
      const percent = Math.min(99.9,Math.max(0,Number(progress.percent) || 0));
      const measurable = Number(progress.duration_seconds)>0 && Number(progress.percent)>0;
      const estimate = remaining(progress.eta_seconds);
      const telemetry = [progress.stage, progress.speed ? 'Скорость '+progress.speed : '', estimate].filter(Boolean).map(safe).join(' · ');
      const status = statuses[state] || state;
      const source = job.source || {};
      const sourceMB = Number(source.bytes) || 0;
      const sourceLabel = source.present ? ' · Исходник: '+(sourceMB/(1024*1024*1024)).toFixed(2)+' ГиБ' : '';
      const sourceNote = source.present && !source.allowed && source.reason ?
        `<div class="jv-vod-item-meta">${safe(source.reason)}</div>` : '';
      const sourceActions = source.present && job.record_ready && state === 'done' ?
        (source.allowed ? `<button type="button" class="button secondary" data-import-action="cleanup-source" data-id="${safe(job.id)}" data-source-bytes="${sourceMB}" title="Удалить исходник после полной проверки">Удалить исходник</button>` :
          `<button type="button" class="button secondary" data-import-action="verify-source" data-record="${safe(job.record_id)}" title="Полная проверка необходима перед удалением исходника">Полная проверка</button>`) : '';
      const actions = [job.record_ready ? `<button type="button" class="button secondary" data-import-action="open" data-record="${safe(job.record_id)}">Открыть запись</button>`:'',
        ['pending','running'].includes(state) ? `<button type="button" class="button secondary" data-import-action="cancel" data-id="${safe(job.id)}">Отменить</button>`:'',
        state==='failed' ? `<button type="button" class="button secondary" data-import-action="retry" data-id="${safe(job.id)}">Повторить</button>`:'',sourceActions].join('');
      return `<article class="jv-vod-item"><div class="jv-vod-item-main"><div class="jv-vod-item-title" title="${safe(job.url)}">${safe(job.name || job.url)}</div><div class="jv-vod-item-meta"><span class="jv-vod-status" data-state="${safe(state)}">${safe(status)}</span> · Видео${sourceLabel}${telemetry?' · '+telemetry:''}${state==='running' && measurable?' · '+percent.toFixed(1)+'%':''}</div>${state==='running'?`<progress class="jv-vod-item-bar" max="100" ${measurable?`value="${percent}"`:''} aria-label="Прогресс загрузки"></progress>`:''}${job.error?`<div class="jv-vod-item-meta" role="alert">${safe(job.error)}</div>`:''}${sourceNote}</div><div class="jv-vod-item-actions">${actions}</div></article>`;
    }).join('') : '<p class="field-note">Импортов пока нет. Вставьте ссылку на запись выше.</p>';
  }
  async function refresh() {
    if (pollBusy || document.hidden) return;
    pollBusy = true;
    try { const res = await api('/api/vod-imports'); render(res.imports || []); }
    catch (e) { el('vodImportList').textContent = 'Не удалось получить очередь: '+e.message; }
    finally { pollBusy = false; }
  }
  const address=el('vodImportURL');
  const submit=el('vodImportSubmit');
  const nick=/^[a-zA-Z0-9_]{3,25}$/;
  const acceptedURL=value=>{
    try {
      const u=new URL(value);
      if(u.protocol!=='https:')return null;
      const host=u.hostname.toLowerCase().replace(/^www\./,'');
      if(host==='twitch.tv'||host==='m.twitch.tv'){
        const parts=u.pathname.split('/').filter(Boolean);
        if(parts.length===1 && nick.test(parts[0]) && parts[0]!=='videos')return {login:parts[0].toLowerCase()};
      }
      return ['twitch.tv','m.twitch.tv','player.twitch.tv','kick.com'].includes(host)?{url:u.href}:null;
    }catch{return null;}
  };
  function resolvedInput(){
    const value=address.value.trim();
    return nick.test(value)?{login:value.toLowerCase()}:acceptedURL(value);
  }
  function updateMode(){
    const input=resolvedInput();
    submit.textContent=input?.url?'Начать загрузку':'Найти архивы';
    if(input?.url)window.JeyvoCatalogUI?.hide();
  }
  address.addEventListener('input',()=>{window.JeyvoCatalogUI?.hide();updateMode();});
  el('vodImportForm').addEventListener('submit', async event => {
    event.preventDefault();
    const input=resolvedInput();
    if(!input){el('vodImportFormStatus').textContent='Введите ник Twitch или корректную HTTPS-ссылку Twitch/Kick.';return;}
    el('vodImportFormStatus').textContent='';
    if(input.login){
      address.value=input.login;
      window.JeyvoCatalogUI?.find();
      return;
    }
    window.JeyvoCatalogUI?.hide();
    const payload = {url:input.url,quality:el('vodImportQuality').value,video:true,chat:false};
    submit.disabled=true;
    el('vodImportFormStatus').textContent='Создаём задачу…';
    try {await api('/api/vod-imports','POST',payload);el('vodImportFormStatus').textContent='Импорт добавлен в очередь';await refresh();}
    catch(e){el('vodImportFormStatus').textContent=e.message;}
    finally{submit.disabled=false;}
  });
  el('vodImportList').addEventListener('click',async event=>{
    const b=event.target.closest('[data-import-action]');if(!b)return;
    if (b.dataset.importAction==='open') {const id=b.dataset.record;if (id) window.location.hash='watch/'+encodeURIComponent(id);return;}
    if (b.dataset.importAction==='verify-source') {
      b.disabled=true;
      try {await api('/api/recordings/'+encodeURIComponent(b.dataset.record)+'/verify','POST',{mode:'full'});el('vodImportFormStatus').textContent='Полная проверка поставлена в очередь. Исходник сохранится до её завершения.';await refresh();}
      catch(e){el('vodImportFormStatus').textContent=e.message;}
      finally{b.disabled=false;}
      return;
    }
    if (b.dataset.importAction==='cleanup-source') {
      const amount=(Number(b.dataset.sourceBytes||0)/(1024*1024*1024)).toFixed(2);
      if (!window.confirm('Удалить исходный поток VOD ('+amount+' ГиБ)? Готовый MP4 останется, но восстановление из исходных сегментов станет невозможным.')) return;
      b.disabled=true;
      try {const result=await api('/api/vod-imports/'+encodeURIComponent(b.dataset.id)+'/cleanup-source','POST',{confirm:true});el('vodImportFormStatus').textContent='Исходник удалён, размер файла '+(Number(result.removed_bytes||0)/(1024*1024*1024)).toFixed(2)+' ГиБ';await refresh();}
      catch(e){el('vodImportFormStatus').textContent=e.message;}
      finally{b.disabled=false;}
      return;
    }
    b.disabled=true;
    try {await api('/api/vod-imports/'+encodeURIComponent(b.dataset.id)+'/'+b.dataset.importAction,'POST',{});await refresh();}
    catch(e){el('vodImportFormStatus').textContent=e.message;}
    finally{b.disabled=false;}
  });
  el('vodImportPrev').addEventListener('click',()=>{historyPage=Math.max(0,historyPage-1);render(knownJobs);});
  el('vodImportNext').addEventListener('click',()=>{historyPage++;render(knownJobs);});
  el('vodImportRefresh').addEventListener('click',()=>{void refresh();});
  setInterval(()=>{if(typeof currentView!=='undefined' && currentView==='import')void refresh();},3500);
  window.JeyvoVODImports={refresh};
})();
