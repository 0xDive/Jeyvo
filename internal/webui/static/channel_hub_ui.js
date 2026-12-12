'use strict';
// All data is obtained from /api/state, mutations go to the existing local-only API.
// The view stores filters only; it never triggers background capture changes.
(() => {
  const byId = id => document.getElementById(id);
  const pageSize = 15;
  const selected = new Set();
  let folder = '';
  let page = 0;
  let visiblePage = [];
  let groups = [];
  let views = [];
  let activeSavedView = '';
  let layout = 'table';
  let lastRenderSignature = '';
  try {
    const savedLayout = window.localStorage?.getItem('jeyvo.channelLayout');
    if (savedLayout === 'cards' || savedLayout === 'table') layout = savedLayout;
    else if (window.matchMedia?.('(max-width:700px)').matches) layout = 'cards';
  } catch (_) {}
  const defaults = {query:'', state:'all', platform:'all', enabled:'all', sort:'name', group_id:''};
  const getFilters = () => ({
    query: byId('channelSearch').value.trim(), group_id:folder,
    state:byId('channelStateFilter').value, platform:byId('channelPlatformFilter').value,
    enabled:byId('channelEnabledFilter').value, sort:byId('channelSort').value
  });
  const platform = raw => {
    try {
      const host = new URL(raw).hostname.toLowerCase();
      if (['twitch.tv','www.twitch.tv','m.twitch.tv'].includes(host)) return 'twitch';
      if (host === 'kick.com' || host.endsWith('.kick.com')) return 'kick';
      if (host === 'youtube.com' || host.endsWith('.youtube.com') || host === 'youtu.be') return 'youtube';
      if (/\.m3u8(?:$|[?#])/i.test(new URL(raw).pathname)) return 'hls';
    } catch (_) { return 'other'; }
    return 'other';
  };
  const stateGroup = ch => {
    if (!ch.enabled) return 'paused';
    const state = ch.runtime?.state || 'waiting';
    if (['recording','ads','connecting','reconnecting','finalizing'].includes(state)) return 'recording';
    if (['error','cooldown'].includes(state)) return 'error';
    if (['waiting','queued','scheduled','checking'].includes(state)) return 'queued';
    if (['paused','stopped'].includes(state)) return 'paused';
    return 'offline';
  };
  const descendants = id => {
    const found = new Set([id]);
    for (let i=0;i<7;i++) for(const g of groups) if(found.has(g.parent_id)) found.add(g.id);
    return found;
  };
  const nameFor = id => groups.find(g=>g.id===id)?.name || 'Без папки';
  const tree = (nodes, parent='', level=0, ancestor=new Set()) => {
    return nodes.filter(g=> (g.parent_id||'')===parent && !ancestor.has(g.id))
      .sort((a,b)=>a.name.localeCompare(b.name,'ru')).map(g=>{
        const current = new Set([...ancestor,g.id]);
        const count = (window.JeyvoChannelHub.lastState?.channels||[]).filter(ch => descendants(g.id).has(ch.group_id)).length;
        return `<div class="channel-folder-row" data-indent="${Math.min(6,level)}"><button type="button" class="channel-folder ${folder===g.id?'active':''}" data-folder="${escapeHtml(g.id)}" aria-pressed="${folder===g.id}"><span class="hub-folder-icon" aria-hidden="true">▸</span><span>${escapeHtml(g.name)}</span><small>${count}</small></button><button type="button" class="icon-button hub-group-edit" data-edit-group="${escapeHtml(g.id)}" title="Изменить папку" aria-label="Изменить папку ${escapeHtml(g.name)}">⋯</button></div>`+tree(nodes,g.id,level+1,current);
      }).join('');
  };
  const groupOptions = (base, emptyLabel, exclude='', withUngrouped=false) => {
    const excluded = exclude ? descendants(exclude) : new Set();
    const walk = (parent='',depth=0) => groups.filter(g=>(g.parent_id||'')===parent && !excluded.has(g.id)).sort((a,b)=>a.name.localeCompare(b.name,'ru')).map(g =>
      `<option value="${escapeHtml(g.id)}">${'　'.repeat(depth)}${escapeHtml(g.name)}</option>` + walk(g.id,depth+1)
    ).join('');
    return `<option value="${escapeHtml(base)}">${emptyLabel}</option>` + (withUngrouped ? `<option value="ungrouped">Без папки</option>` : '') + walk();
  };
  const syncSelects = () => {
    const state = window.JeyvoChannelHub.lastState;
    if (!state) return;
    if(folder && folder!=='ungrouped' && !groups.some(g=>g.id===folder)) folder='';
    const count = id => id === '' ? state.channels.length : id==='ungrouped' ? state.channels.filter(ch=>!ch.group_id).length : state.channels.filter(ch=>descendants(id).has(ch.group_id)).length;
    byId('channelGroupTree').innerHTML = `<button type="button" class="channel-folder ${!folder?'active':''}" data-folder="" aria-pressed="${!folder}"><span class="hub-folder-icon">▦</span> Все каналы <small>${count('')}</small></button><button type="button" class="channel-folder ${folder==='ungrouped'?'active':''}" data-folder="ungrouped" aria-pressed="${folder==='ungrouped'}"><span class="hub-folder-icon">◌</span> Без папки <small>${count('ungrouped')}</small></button>` + tree(groups);
    const quick = byId('channelQuickFolder');
    // Updating the select on each 5-second refresh would close an opened list.
    const signature = JSON.stringify(groups.map(g => [g.id, g.name, g.parent_id]));
    if (quick.dataset.groupSignature !== signature) {
      quick.innerHTML = groupOptions('', 'Все папки', '', true);
      quick.dataset.groupSignature = signature;
    }
    quick.value = folder;
    const saved = byId('channelSavedViews');
    saved.innerHTML = `<option value="">Текущий фильтр</option>` + views.map(v=>`<option value="${escapeHtml(v.id)}">${escapeHtml(v.name)}</option>`).join('');
    if (!views.some(v=>v.id===activeSavedView)) activeSavedView='';
    saved.value = activeSavedView;
    byId('channelDeleteView').hidden=!activeSavedView;
    const target = byId('channelBulkTarget');
    const value = target.value;
    target.innerHTML = groupOptions('','Без папки');
    if (value && groups.some(g=>g.id===value)) target.value=value;
  };
  const applyFilters = (f) => {
    folder=f.group_id||'';
    byId('channelSearch').value=f.query||'';
    for (const [id,key,fallback] of [['channelStateFilter','state','all'],['channelPlatformFilter','platform','all'],['channelEnabledFilter','enabled','all'],['channelSort','sort','name']]) {
      const select=byId(id); select.value=f[key]||fallback; if (select.selectedIndex===-1) select.value=fallback;
    }
    selected.clear(); page=0;
    byId('channelQuickFolder').value=folder;
    const extra=byId('channelAdvancedFilters'), fields=byId('channelAdvancedFields');
    if (extra && fields) {
      // Saved views must reveal applied advanced filters; otherwise the visible
      // toolbar says "All" while a hidden sort/enable rule is still active.
      extra.open = byId('channelEnabledFilter').value!=='all' || byId('channelSort').value!=='name';
      fields.hidden=!extra.open;
    }
  };
  const filteredChannels = channels => {
    const f=getFilters();
    const nested = f.group_id && f.group_id!=='ungrouped' ? descendants(f.group_id):null;
    const q=f.query.toLocaleLowerCase('ru');
    const filtered=channels.filter(ch=>{
      if (q && !`${ch.name} ${ch.url}`.toLocaleLowerCase('ru').includes(q)) return false;
      if (f.group_id==='ungrouped' && ch.group_id) return false;
      if (nested && !nested.has(ch.group_id)) return false;
      if (f.state!=='all' && stateGroup(ch)!==f.state) return false;
      if (f.platform!=='all' && platform(ch.url)!==f.platform) return false;
      if (f.enabled==='enabled' && !ch.enabled || f.enabled==='disabled' && ch.enabled) return false;
      return true;
    });
    filtered.sort((a,b)=>{
      if(f.sort==='priority') { const n=(b.automation?.priority||0)-(a.automation?.priority||0); if(n) return n; }
      if(f.sort==='status') { const n=stateGroup(a).localeCompare(stateGroup(b)); if(n) return n; }
      if(f.sort==='platform') { const n=platform(a.url).localeCompare(platform(b.url)); if(n) return n; }
      return a.name.localeCompare(b.name,'ru') || a.id.localeCompare(b.id);
    });
    return filtered;
  };
  function statusHint(rt) {
    const detail = (rt.detail || '').trim();
    return detail === stateNames[rt.state] || (rt.state === 'paused' && detail === 'Канал отключён') ? '' : detail;
  }
  function updateLiveValues(state) {
    const byChannel = new Map((state?.channels||[]).map(ch=>[ch.id,ch]));
    for (const id of ['channelRows','channelCards']) {
      const panel = byId(id);
      for (const row of panel?.querySelectorAll?.('[data-runtime-id]') || []) {
        const ch=byChannel.get(row.dataset.runtimeId);
        if (!ch) continue;
        const rt=ch.runtime||{};
        const active=['recording','ads','connecting','reconnecting','finalizing'].includes(rt.state);
        const byteNode=row.querySelector('.record-bytes');
        if (byteNode) byteNode.textContent=bytes(rt.bytes);
        const ageNode=row.querySelector('.record-elapsed');
        if (ageNode) ageNode.textContent=rt.started_at?age(rt.started_at):'Ожидание данных';
        const cardBytes=row.querySelector('.hub-record-bytes');
        if (cardBytes) cardBytes.textContent=active?bytes(rt.bytes):'—';
        const hint=row.querySelector('.state-hint');
        if (hint) hint.textContent = hint.title = statusHint(rt);
      }
    }
  }
  function render(state) {
    if(!state) return;
    window.JeyvoChannelHub.lastState=state;
    groups=state.channel_groups||[]; views=state.channel_views||[];
    for(const id of selected) if(!state.channels.some(ch=>ch.id===id)) selected.delete(id);
    const signature = JSON.stringify({
      // The image-bearing table must not be rebuilt every 4s when bytes or
      // durations change; refresh those small fields without replacing <img>.
      channels:state.channels.map(ch=>({...ch, runtime:{state:ch.runtime?.state||''}})),groups,views,filters:getFilters(),
      folder,page,layout,activeSavedView,selected:[...selected].sort(),
      // A failed lookup eventually needs a new request to replace the fallback.
      // Two-minute rotation is independent of frequent state/byte updates.
      avatarRevision:Math.floor(Date.now()/120000)
    });
    if (signature === lastRenderSignature) { updateLiveValues(state); return; }
    lastRenderSignature = signature;
    syncSelects();
    const list=filteredChannels(state.channels), total=list.length;
    page=Math.min(page,Math.max(0,Math.ceil(total/pageSize)-1));
    visiblePage=list.slice(page*pageSize,(page+1)*pageSize);
    byId('channelCount').textContent=`${total} из ${state.channels.length} каналов`;
    const activeState = rt => ['recording','ads','connecting','reconnecting','finalizing'].includes(rt?.state);
    const avatar = ch => {
      const p = platform(ch.url);
      if (p === 'twitch' || p === 'kick') return `<span class="hub-avatar hub-avatar-platform"><img loading="lazy" decoding="async" src="/api/channels/${encodeURIComponent(ch.id)}/avatar?rev=${Math.floor(Date.now()/120000)}" alt="" width="40" height="40"></span>`;
      const glyph = {kick:'K',youtube:'▶',hls:'HLS',other:'•'}[p] || '•';
      return `<span class="hub-avatar hub-avatar-other" aria-hidden="true">${glyph}</span>`;
    };
    // Same 18px line icons for every action; font glyphs have uneven baselines.
    const actionIcon = (name) => ({
      check:'<path d="M20 6v5h-5M4 18v-5h5"/><path d="M5.5 9a7 7 0 0 1 12.2-2.5L20 11M4 13l2.3 4.5A7 7 0 0 0 18.5 15"/>',
      edit:'<path d="M12 20h9"/><path d="m16.6 3.6 3.8 3.8-11.1 11.1-4.5 1 1-4.5L16.6 3.6Z"/>',
      pause:'<rect x="5" y="4" width="5" height="16" rx="1"/><rect x="14" y="4" width="5" height="16" rx="1"/>',
      play:'<path d="m8 5 11 7-11 7V5Z"/>',
      delete:'<path d="M4 7h16M10 4h4M6 7l1 14h10l1-14M10 11v6M14 11v6"/>'
    })[name] || '';
    const icon = name => `<svg class="hub-action-glyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">${actionIcon(name)}</svg>`;
    const actions = ch => `<div class="action-buttons hub-actions">
      <button type="button" class="icon-button" title="Проверить сейчас" aria-label="Проверить ${escapeHtml(ch.name)} сейчас" data-action="check" data-id="${escapeHtml(ch.id)}">${icon('check')}</button>
      <button type="button" class="icon-button" title="Редактировать" aria-label="Редактировать ${escapeHtml(ch.name)}" data-action="edit" data-id="${escapeHtml(ch.id)}">${icon('edit')}</button>
      <button type="button" class="icon-button" title="${ch.enabled?'Отключить':'Включить'} отслеживание" aria-label="${ch.enabled?'Отключить':'Включить'} ${escapeHtml(ch.name)}" data-action="toggle" data-id="${escapeHtml(ch.id)}">${icon(ch.enabled?'pause':'play')}</button>
      <button type="button" class="icon-button danger" title="Удалить" aria-label="Удалить ${escapeHtml(ch.name)}" data-action="delete" data-id="${escapeHtml(ch.id)}">${icon('delete')}</button></div>`;
    const nameCell = ch => {
      const p = platform(ch.url);
      const link = /^https?:\/\//i.test(ch.url) ? `<a href="${escapeHtml(ch.url)}" target="_blank" rel="noopener noreferrer">${escapeHtml(ch.url)}</a>` : escapeHtml(ch.url);
      return `<div class="hub-identity"><button type="button" class="hub-avatar-action" data-action="edit" data-id="${escapeHtml(ch.id)}" aria-label="Редактировать ${escapeHtml(ch.name)}" title="Редактировать канал">${avatar(ch)}</button><div class="hub-identity-text"><button type="button" class="hub-channel-name" data-action="edit" data-id="${escapeHtml(ch.id)}" title="Изменить ${escapeHtml(ch.name)}">${escapeHtml(ch.name)}</button><div class="cell-secondary"><span class="platform-tag">${escapeHtml(p)}</span>${link}</div></div></div>`;
    };
    const statusCell = (rt,ch) => `<button type="button" class="hub-status-jump" data-action="monitor" data-id="${escapeHtml(ch.id)}" title="Диагностика канала в мониторинге" aria-label="Мониторинг: ${escapeHtml(ch.name)}"><span class="state-badge ${escapeHtml(rt.state||'waiting')}">${escapeHtml(stateNames[rt.state]||rt.state||'Ожидание')}</span><span class="state-hint" title="${escapeHtml(statusHint(rt))}">${escapeHtml(statusHint(rt))}</span><span class="hub-status-arrow" aria-hidden="true">→</span></button>`;
    byId('channelRows').innerHTML = layout === 'table' ? (visiblePage.length ? visiblePage.map(ch=>{
      const rt=ch.runtime||{};
      return `<tr data-runtime-id="${escapeHtml(ch.id)}" class="${selected.has(ch.id)?'hub-selected-row':''}">
        <td><div class="hub-channel-label"><input type="checkbox" data-select-id="${escapeHtml(ch.id)}" aria-label="Выбрать ${escapeHtml(ch.name)}" ${selected.has(ch.id)?'checked':''}>${nameCell(ch)}</div></td>
        <td>${statusCell(rt,ch)}</td><td><span class="quality">${escapeHtml(qualityLabels[ch.quality]||ch.quality||'—')}</span></td>
        <td>${activeState(rt)? `<div class="record-bytes">${bytes(rt.bytes)}</div><div class="record-elapsed">${rt.started_at ? age(rt.started_at) : 'Ожидание данных'}</div>`:'—'}</td>
        <td><span class="hub-channel-folder">${escapeHtml(ch.group_id?nameFor(ch.group_id):'Без папки')}</span></td>
        <td class="right">${actions(ch)}</td></tr>`;
    }).join('') : `<tr><td colspan="6" class="empty">${state.channels.length?'Нет каналов с такими фильтрами':'Добавьте канал, чтобы отслеживать трансляции.'}</td></tr>`) : '';
    byId('channelCards').innerHTML = layout === 'cards' ? (visiblePage.length ? visiblePage.map(ch=>{
      const rt=ch.runtime||{};
      return `<article data-runtime-id="${escapeHtml(ch.id)}" class="hub-card ${selected.has(ch.id)?'hub-selected-card':''}">
        <div class="hub-card-top"><input type="checkbox" data-select-id="${escapeHtml(ch.id)}" aria-label="Выбрать ${escapeHtml(ch.name)}" ${selected.has(ch.id)?'checked':''}>${nameCell(ch)}</div>
        <div class="hub-card-status">${statusCell(rt,ch)}</div>
        <dl class="hub-card-facts"><div><dt>Качество</dt><dd>${escapeHtml(qualityLabels[ch.quality]||ch.quality||'—')}</dd></div>
        <div><dt>Записано</dt><dd class="hub-record-bytes">${activeState(rt)?bytes(rt.bytes):'—'}</dd></div><div><dt>Папка</dt><dd>${escapeHtml(ch.group_id?nameFor(ch.group_id):'Без папки')}</dd></div></dl>
        <div class="hub-card-actions">${actions(ch)}</div>
      </article>`;
    }).join('') : '<div class="empty">Каналов нет</div>') : '';
    byId('channelTableSurface').hidden=layout!=='table';
    byId('channelCards').hidden=layout!=='cards';
    byId('channelViewTable').setAttribute?.('aria-pressed', String(layout==='table'));
    byId('channelViewCards').setAttribute?.('aria-pressed', String(layout==='cards'));
    byId('channelPagination').hidden = total <= pageSize;
    byId('channelPageInfo').textContent=total?`${page*pageSize+1}–${page*pageSize+visiblePage.length} из ${total}`:'Каналов нет';
    byId('channelPrev').disabled=page===0;
    byId('channelNext').disabled=(page+1)*pageSize>=total;
    updateLiveValues(state);
    const all=visiblePage.length>0 && visiblePage.every(ch=>selected.has(ch.id));
    const some=visiblePage.some(ch=>selected.has(ch.id));
    byId('channelSelectAll').checked=all;
    byId('channelSelectAll').indeterminate=!all&&some;
    byId('channelBulkBar').hidden=selected.size===0;
    byId('channelSelectedCount').textContent=`Выбрано: ${selected.size}`;
  }
  const rerender = (clear=true) => { if(clear) { selected.clear(); page=0; activeSavedView=''; } render(window.JeyvoChannelHub.lastState); };
  const reset = () => {applyFilters(defaults); activeSavedView=''; render(window.JeyvoChannelHub.lastState);};
  byId('channelGroupTree').addEventListener('click',e=>{
    const edit=e.target.closest('[data-edit-group]');
    if(edit) { openGroup(groups.find(g=>g.id===edit.dataset.editGroup)); return; }
    const btn=e.target.closest('[data-folder]'); if(!btn) return;
    folder=btn.dataset.folder; rerender();
  });
  byId('channelGroupAdd').addEventListener('click',()=>openGroup(null));
  byId('channelQuickFolder').addEventListener('change', e => { folder=e.target.value;rerender(); });
  for (const [id,mode] of [['channelViewTable','table'],['channelViewCards','cards']]) {
    byId(id).addEventListener('click',()=>{
      if (layout===mode) return;
      layout=mode;
      try {window.localStorage?.setItem('jeyvo.channelLayout',layout)} catch (_) {}
      render(window.JeyvoChannelHub.lastState);
    });
  }
  function openGroup(group) {
    const dialog=byId('channelGroupDialog');
    byId('channelGroupID').value=group?.id||'';
    byId('channelGroupDialogTitle').textContent=group?'Изменить папку':'Создать папку';
    byId('channelGroupName').value=group?.name||'';
    const parent=byId('channelGroupParent');
    parent.innerHTML=groupOptions('','Корень',group?.id||'');
    parent.value=group?.parent_id||'';
    byId('channelGroupDelete').hidden=!group;
    dialog.showModal();
    byId('channelGroupName').focus();
  }
  byId('channelGroupClose').addEventListener('click',()=>byId('channelGroupDialog').close());
  byId('channelGroupForm').addEventListener('submit',async e=>{
    e.preventDefault();
    const id=byId('channelGroupID').value;
    const body={name:byId('channelGroupName').value.trim(),parent_id:byId('channelGroupParent').value};
    const btn=byId('channelGroupForm').querySelector('[type=submit]');btn.disabled=true;
    try { await api(id?'/api/channel-groups/'+encodeURIComponent(id):'/api/channel-groups',id?'PATCH':'POST',body); byId('channelGroupDialog').close(); await refresh(); toast(id?'Папка изменена':'Папка создана'); }
    catch(err){toast(err.message,true);} finally {btn.disabled=false;}
  });
  byId('channelGroupDelete').addEventListener('click',async()=>{
    const id=byId('channelGroupID').value;
    if(!confirm('Удалить пустую папку? Записи и каналы не удаляются.'))return;
    try { await api('/api/channel-groups/'+encodeURIComponent(id),'DELETE'); byId('channelGroupDialog').close(); if(folder===id) folder=''; await refresh(); toast('Папка удалена'); }
    catch(err){toast(err.message,true);}
  });
  for(const id of ['channelSearch','channelStateFilter','channelPlatformFilter','channelEnabledFilter','channelSort']) {
    byId(id).addEventListener(id==='channelSearch'?'input':'change',()=>rerender());
  }
  byId('channelClearFilters').addEventListener('click',()=>{reset();byId('channelAdvancedFilters').open=false;byId('channelAdvancedFields').hidden=true;});
  byId('channelPrev').addEventListener('click',()=>{page=Math.max(0,page-1);render(window.JeyvoChannelHub.lastState);});
  byId('channelNext').addEventListener('click',()=>{page++;render(window.JeyvoChannelHub.lastState);});
  const onSelectionChange = e=>{
    const checkbox=e.target.closest('input[data-select-id]'); if(!checkbox) return;
    if(checkbox.checked) selected.add(checkbox.dataset.selectId);else selected.delete(checkbox.dataset.selectId);
    render(window.JeyvoChannelHub.lastState);
  };
  byId('channelRows').addEventListener('change',onSelectionChange);
  byId('channelCards').addEventListener('change',onSelectionChange);
  byId('channelSelectAll').addEventListener('change',e=>{for(const ch of visiblePage) if(e.target.checked) selected.add(ch.id);else selected.delete(ch.id); render(window.JeyvoChannelHub.lastState);});
  byId('channelClearSelection').addEventListener('click',()=>{selected.clear();render(window.JeyvoChannelHub.lastState);});
  byId('channelBulkBar').addEventListener('click',async e=>{
    const btn=e.target.closest('[data-bulk]'); if(!btn) return;
    const action=btn.dataset.bulk;
    if(action==='disable' && !confirm(`Отключить отслеживание ${selected.size} каналов? Текущие записи будут корректно остановлены.`))return;
    const body={action,ids:[...selected],group_id:byId('channelBulkTarget').value};
    btn.disabled=true;
    try {const result=await api('/api/channels/bulk','POST',body);selected.clear();await refresh();toast(action==='check'?`Запрошено проверок: ${result.queued} из ${result.requested}`:`Каналов обновлено: ${result.updated}`);}
    catch(err){toast(err.message,true);}finally{btn.disabled=false;}
  });
  byId('channelSavedViews').addEventListener('change',()=>{
    const id=byId('channelSavedViews').value;
    activeSavedView=id;
    const view=views.find(v=>v.id===id);
    applyFilters(view||defaults);
    render(window.JeyvoChannelHub.lastState);
  });
  byId('channelSaveViewForm').addEventListener('submit',async e=>{
    e.preventDefault();
    const name=byId('channelViewName').value.trim();
    if(!name) return;
    try {const result=await api('/api/channel-views','POST',{...getFilters(),name});
      activeSavedView=result.view.id;byId('channelViewName').value='';await refresh();toast('Представление сохранено');
    }catch(err){toast(err.message,true);}
  });
  byId('channelDeleteView').addEventListener('click',async()=>{
    if(!activeSavedView||!confirm('Удалить сохранённое представление? Настройки самих каналов не изменятся.'))return;
    try{await api('/api/channel-views/'+encodeURIComponent(activeSavedView),'DELETE');activeSavedView='';await refresh();toast('Представление удалено');}catch(err){toast(err.message,true);}
  });
  // Exactly the same stable-row disclosure model used in the record archive.
  const channelAdvanced = byId('channelAdvancedFilters');
  const channelAdvancedFields = byId('channelAdvancedFields');
  const updateAdvanced = () => {
    if (!channelAdvanced || !channelAdvancedFields) return;
    channelAdvancedFields.hidden = !channelAdvanced.open;
    channelAdvanced.querySelector?.('summary')?.setAttribute?.('aria-expanded',String(channelAdvanced.open));
  };
  channelAdvanced?.addEventListener('toggle',updateAdvanced);
  updateAdvanced();
  // Presentation-only disclosure state; the underlying filter controls retain their values.
  window.JeyvoChannelHub={lastState:null,render,updateDialogGroups(value){const node=byId('channelGroup');node.innerHTML=groupOptions('','Без папки');node.value=value||'';}};
})();
