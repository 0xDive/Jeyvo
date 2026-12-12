'use strict';
// Jeyvo: one cohesive surface for the durable media, catalog, search and
// storage services. All untrusted Twitch/chat content is rendered as text.
(() => {
  const el = id => document.getElementById(id);
  const formatSize = amount => typeof bytes === 'function' ? bytes(amount) : Math.round((amount||0)/1048576)+' МБ';
  const timestamp = value => value ? new Date(value).toLocaleString('ru-RU',{dateStyle:'short',timeStyle:'short'}) : '—';
  const label = (tag, cls, text) => {const node=document.createElement(tag);if(cls)node.className=cls;node.textContent=String(text??'');return node;};
  const createButton=(text,fn,disabled=false)=>{const b=label('button','button secondary',text);b.type='button';b.disabled=disabled;b.addEventListener('click',fn);return b;};
  const error = (id,e) => {el(id).textContent='Ошибка: '+(e?.message||e);};
  const viewActive = name => document.getElementById('view-'+name)?.classList.contains('active');
  const openRecord=(id,at=0)=>{
    const url='#watch/'+encodeURIComponent(id)+(at>0?'?t='+Math.floor(at):'');
    if(location.hash===url && window.JeyvoPlayerUI)window.JeyvoPlayerUI.openById(id,at);
    else location.hash=url;
  };

  // Public Twitch VOD catalog. The shared job queue deduplicates race-free.
  let catalog=[],catalogRequest=0,catalogExpanded=false;
  function renderCatalog(){
    const root=el('vodCatalogList');root.replaceChildren();
    const selectable=catalog.filter(v=>!v.imported&&!v.queued);
    el('vodCatalogQueue').disabled=!selectable.some(v=>v.selected);
    if(!catalog.length){root.append(label('p','jv-next-note','Доступных публичных архивов не найдено.'));return;}
    const shown = catalogExpanded ? catalog : catalog.slice(0,6);
    const more = el('vodCatalogExpand');
    more.hidden = catalog.length<=6;
    more.setAttribute('aria-expanded', catalogExpanded?'true':'false');
    more.textContent = catalogExpanded?'Свернуть каталог':'Показать все ('+catalog.length+')';
    for(const vod of shown){
      const item=label('article','jv-next-vod-card','');
      if(vod.thumbnail){const img=label('img','jv-next-vod-thumb','');img.alt='Обложка VOD';img.loading='lazy';img.referrerPolicy='no-referrer';img.src=vod.thumbnail;item.append(img);}
      else item.append(label('div','jv-next-vod-placeholder','VOD'));
      const details=label('div','jv-next-vod-meta','');details.append(label('strong','',vod.title||'Без названия'));
      details.append(label('small','',timestamp(vod.created_at)+' · '+(typeof duration==='function'?duration(vod.duration_seconds):Math.round(vod.duration_seconds/60)+' мин')+' · ID '+vod.id));
      const badge=label('span',vod.imported?'jv-next-vod-done':'jv-next-vod-pending',vod.imported?'Загружено':vod.queued?'В очереди':'Доступно');details.append(badge);item.append(details);
      if(vod.imported&&vod.record_id)item.append(createButton('Смотреть',()=>openRecord(vod.record_id)));
      else {const selection=label('label','jv-next-select','');const check=document.createElement('input');check.type='checkbox';check.checked=Boolean(vod.selected);check.disabled=Boolean(vod.queued||vod.imported);check.addEventListener('change',()=>{vod.selected=check.checked;el('vodCatalogQueue').disabled=!catalog.some(v=>v.selected&&!v.imported&&!v.queued);});selection.append(check,label('span','',vod.queued?'Уже в очереди':(vod.imported?'Загружено':vod.queued?'В очереди':'Скачать')));item.append(selection);}
      root.append(item);
    }
  }
  async function findCatalog(){
    const login=el('vodImportURL').value.trim().toLowerCase();
    el('vodCatalogSection').hidden=false;
    if(!/^[a-z0-9_]{3,25}$/.test(login)){el('vodCatalogStatus').textContent='Ник должен содержать латинские буквы, цифры или подчёркивания.';return;}
    const serial=++catalogRequest;
    catalogExpanded=false;
    el('vodCatalogStatus').textContent='Получаем публичные VOD '+login+'…';el('vodCatalogList').replaceChildren();
    try{
      const result=await api('/api/vod-catalog?login='+encodeURIComponent(login));
      if(serial!==catalogRequest)return;
      catalog=(result.vods||[]).map(v=>({...v,selected:false}));
      el('vodCatalogStatus').textContent=`Найдено ${catalog.length} архивов. Доступно для загрузки ${catalog.filter(v=>!v.queued&&!v.imported).length}. Качество выбрано в общей форме выше.`;
      renderCatalog();
    }catch(e){if(serial===catalogRequest)error('vodCatalogStatus',e);}
  }
  window.JeyvoCatalogUI={find:findCatalog, hide:()=>{catalogRequest++;catalogExpanded=false;el('vodCatalogSection').hidden=true;catalog=[];}};
  el('vodCatalogExpand').addEventListener('click',()=>{catalogExpanded=!catalogExpanded;renderCatalog();});
  el('vodCatalogSelect').addEventListener('click',()=>{const all=catalog.filter(v=>!v.imported&&!v.queued);const every=all.every(v=>v.selected);for(const v of all)v.selected=!every;renderCatalog();});
  el('vodCatalogQueue').addEventListener('click',async()=>{
    const ids=catalog.filter(v=>v.selected&&!v.imported&&!v.queued).map(v=>v.id);
    if(!ids.length)return;
    el('vodCatalogQueue').disabled=true;
    try{
      const result=await api('/api/vod-catalog/queue','POST',{ids,quality:el('vodImportQuality').value});
      el('vodCatalogStatus').textContent=`Добавлено в очередь ${result.queued} VOD, уже загруженных или ожидающих: ${(result.skipped||[]).length}.`;
      for(const v of catalog)if(ids.includes(v.id)){v.selected=false;v.queued=true;}
      renderCatalog();window.JeyvoVODImports?.refresh();
    }catch(e){error('vodCatalogStatus',e);el('vodCatalogQueue').disabled=false;}
  });

  // Offline inverted-index search; query paging never rescans JSONL.
  let searchOffset=0,searchTotal=0,searchSerial=0,indexPoll=null,autoIndexAttempted=false;
  const searchParams=()=>new URLSearchParams({q:el('globalSearchText').value.trim(),streamer:el('globalSearchStreamer').value.trim(),user:el('globalSearchUser').value.trim(),days:(el('globalSearchFrom').value||el('globalSearchTo').value)?'0':el('globalSearchDays').value,from:el('globalSearchFrom').value,to:el('globalSearchTo').value,exact:el('globalSearchExact').checked?'1':'',offset:String(searchOffset),limit:'50'});
  async function indexStatus(){
    try{
      const result=await api('/api/search/status');
      const progress=result.progress||{};
      const ready=Number(result.ready??progress.indexed??0),stale=Number(result.stale??0),messages=Number(result.messages??progress.message_count??0);
      el('globalSearchStatus').textContent=progress.running?
        `Готово ${ready} архивов · ${messages} сообщений. Обновляем ${progress.current||'остальные архивы'} (${progress.indexed||0} в этом проходе)…`:
        `Индекс: ${ready} архивов · ${messages} сообщений.${stale?' Требуют обновления: '+stale+'.':''} ${progress.error||''}`;
      el('globalSearchIndex').disabled=Boolean(progress.running);
      clearTimeout(indexPoll);if(progress.running)indexPoll=setTimeout(indexStatus,1750);
      if(viewActive('search') && stale>0 && !progress.running && !autoIndexAttempted){
        autoIndexAttempted=true;
        try{await api('/api/search/index','POST',{});void indexStatus();}catch(e){
          // A concurrent indexing request is legitimate; the next poll reads it.
          if(!String(e?.message||e).includes('409'))el('globalSearchStatus').textContent+=' Автообновление: '+(e.message||e);
        }
      }
    }catch(e){error('globalSearchStatus',e);}
  }
  async function runSearch(more=false){
    if(!more)searchOffset=0;
    if(el('globalSearchFrom').value && el('globalSearchTo').value && el('globalSearchFrom').value>el('globalSearchTo').value){
      el('globalSearchStatus').textContent='Дата окончания не может быть раньше даты начала.';return;
    }
    if(!el('globalSearchText').value.trim()&&!el('globalSearchStreamer').value.trim()&&!el('globalSearchUser').value.trim()){
      el('globalSearchStatus').textContent='Введите фразу, стримера или имя автора.';return;
    }
    const serial=++searchSerial;
    el('globalSearchMore').disabled=true;
    try{
      const response=await api('/api/search?'+searchParams());
      if(serial!==searchSerial)return;
      searchTotal=Number(response.total)||0;
      const rows=response.results||[];
      if(!more)el('globalSearchResults').replaceChildren();
      for(const hit of rows){
        const row=label('article','surface jv-next-search-hit','');
        const title=createButton((hit.streamer||'Канал')+' · '+(hit.title||'Запись'),()=>openRecord(hit.record_id,hit.at_seconds));title.className='jv-next-search-link';row.append(title);
        row.append(label('div','jv-next-note',timestamp(hit.started_at)+' · '+(typeof duration==='function'?duration(hit.at_seconds):Math.round(hit.at_seconds)+' сек')));
        if(hit.text)row.append(label('p','jv-next-hit-message',(hit.user?hit.user+': ':'')+hit.text));
        row.append(createButton('Открыть момент →',()=>openRecord(hit.record_id,hit.at_seconds)));el('globalSearchResults').append(row);
      }
      searchOffset+=rows.length;
      el('globalSearchMore').hidden=searchOffset>=searchTotal;
      el('globalSearchMore').disabled=false;
      el('globalSearchStatus').textContent=`Найдено ${searchTotal} совпадений; показано ${searchOffset}. Архивов с индексом: ${response.indexed_archives||0}. Без актуального индекса: ${response.unindexed_archives||0}.`;
      if(!searchTotal)el('globalSearchResults').append(label('p','jv-next-note','Ничего не найдено. Попробуйте обновить локальный индекс или уточнить условия.'));
    }catch(e){if(serial===searchSerial)error('globalSearchStatus',e);el('globalSearchMore').disabled=false;}
  }
  el('globalSearchForm').addEventListener('submit',event=>{event.preventDefault();void runSearch();});
  el('globalSearchMore').addEventListener('click',()=>{void runSearch(true);});
  el('globalSearchIndex').addEventListener('click',async()=>{
    try{await api('/api/search/index','POST',{});void indexStatus();}catch(e){error('globalSearchStatus',e);}
  });

  // Cross-video quality map. A green segment means only its FFmpeg interval
  // passed; only a separate full decode can authorize original-source deletion.
  let qualityID='';
  async function loadQuality(id){
    id=(id||el('qualityRecordID').value).trim();
    if(!/^[a-z0-9_-]{1,128}$/i.test(id)){el('qualityStatus').textContent='Выберите корректный ID записи.';return;}
    qualityID=id;el('qualityRecordID').value=id;
    try{
      const response=await api('/api/integrity/map/'+encodeURIComponent(id));
      const regions=response.regions||[];
      const bar=el('qualityMapBar');bar.replaceChildren();
      if(regions.length){
        const end=Math.max(...regions.map(v=>v.to_seconds),1);
        for(const region of regions){
          const seg=label('span','jv-next-region '+(region.state==='ok'?'okay':'damaged'),'');
          seg.style.width=(100*Math.max(0,region.to_seconds-region.from_seconds)/end)+'%';
          seg.title=(typeof duration==='function'?duration(region.from_seconds):Math.round(region.from_seconds)+' сек')+' — '+(region.state==='ok'?'интервал прочитан':'повреждение');
          bar.append(seg);
        }
      }
      const gaps=response.capture?.gaps||[];
      const detail=el('qualityMapDetail');detail.replaceChildren();
      el('qualityStatus').textContent=regions.length?
        `${regions.length} интервалов FFmpeg; повреждено: ${response.damaged||0}; пропусков HLS: ${gaps.length}. Проверено ${timestamp(response.checked_at)}.`:
        `Карта для ${id} ещё не строилась. Пропусков HLS: ${gaps.length}. Поставьте проверку интервалов в очередь.`;
      for(const region of regions.filter(v=>v.state!=='ok').slice(0,30))detail.append(label('div','jv-next-damage','Повреждено '+(typeof duration==='function'?duration(region.from_seconds):region.from_seconds)+' — '+(typeof duration==='function'?duration(region.to_seconds):region.to_seconds)+': '+(region.error||'ошибка декодирования')));
      if(gaps.length)detail.append(label('p','jv-next-note','Из карты захвата: '+gaps.length+' пропусков. Недостающие кадры нельзя восстановить, если не сохранились исходные части.'));
    }catch(e){error('qualityStatus',e);}
  }
  el('qualityLoad').addEventListener('click',()=>loadQuality());
  el('integrityRows').addEventListener('click',event=>{
    const button=event.target.closest('[data-quality-integrity]');if(button)void loadQuality(button.dataset.qualityIntegrity);
  });
  el('qualityStart').addEventListener('click',async()=>{
    const id=el('qualityRecordID').value.trim();
    if(!id){el('qualityStatus').textContent='Сначала выберите запись.';return;}
    try{const out=await api('/api/integrity/map/'+encodeURIComponent(id),'POST',{});
      el('qualityStatus').textContent='Проверка интервалов добавлена в очередь обработки. '+(out.job_id||'');
    }catch(e){error('qualityStatus',e);}
  });
  el('qualityRepairBatch').addEventListener('click',async()=>{
    if(!confirm('Поставить до 20 проблемных записей на восстановление из сохранившихся исходных частей? Оригиналы не перезаписываются.'))return;
    try{const result=await api('/api/integrity/repair-batch','POST',{limit:20});
      el('qualityStatus').textContent=`В очередь восстановления: ${result.queued||0}; пропущено: ${result.skipped||0}.`;
    }catch(e){error('qualityStatus',e);}
  });

  // An expiring server-generated deletion plan is necessary for every cleanup.
  let cleanupToken='',cleanupExpires=0;
  const consent=el('sourceCleanupConsent');
  consent.addEventListener('change',()=>{el('sourceCleanupGo').disabled=!cleanupToken||!consent.checked||Date.now()>cleanupExpires;});
  el('sourceCleanupPreview').addEventListener('click',async()=>{
    cleanupToken='';cleanupExpires=0;consent.checked=false;el('sourceCleanupGo').disabled=true;
    try{
      const ignoreRetention=el('sourceCleanupIgnoreRetention').checked;
      const result=await api('/api/integrity/sources/preview','POST',{ignore_retention:ignoreRetention});
      const rows=result.items||[];cleanupToken=rows.length?result.token:'';cleanupExpires=Date.parse(result.expires_at)||0;
      const b=result.breakdown||{};
      const reasons=[['Неполные или проблемные',b.incomplete],['Без зарегистрированных исходных частей',b.without_sources],['Без полного декодирования FFmpeg',b.not_fully_verified],['Ожидают срок хранения',b.retention],['Отклонены защитой файлов',b.unsafe],['За пределом плана на 100 записей',b.limit_reached]].filter(([,n])=>Number(n)>0).map(([reason,n])=>`${reason}: ${n}`).join('; ');
      el('sourceCleanupStatus').textContent=`Кандидатов: ${rows.length}, файлов: ${rows.reduce((n,v)=>n+v.files,0)}, объём: ${formatSize(result.bytes)}. ${reasons?'Почему остальные не включены: '+reasons+'. ':''}${rows.length?'Просмотрите перечень и подтвердите удаление до истечения токена.':'Нечего безопасно удалять. Исходники неполных записей и файлы без полной проверки остаются на месте.'}`;
      el('sourceCleanupList').replaceChildren(...rows.map(item=>label('div','jv-next-cleanup-row',(item.streamer||item.record_id)+' · '+item.files+' частей · '+formatSize(item.bytes))));
    }catch(e){error('sourceCleanupStatus',e);}
  });
  el('sourceCleanupIgnoreRetention').addEventListener('change',()=>{cleanupToken='';cleanupExpires=0;consent.checked=false;el('sourceCleanupGo').disabled=true;el('sourceCleanupStatus').textContent='Режим изменён. Составьте новый план; прежнее подтверждение больше не действует.';el('sourceCleanupList').replaceChildren();});
  el('sourceCleanupGo').addEventListener('click',async()=>{
    if(!cleanupToken||!consent.checked||Date.now()>cleanupExpires)return;
    if(!confirm('Окончательно удалить только перечисленные исходники? Возврат видеоданных после удаления невозможен. Готовые MP4 останутся.'))return;
    const token=cleanupToken;cleanupToken='';el('sourceCleanupGo').disabled=true;
    try{
      const result=await api('/api/integrity/sources/cleanup','POST',{token,confirm:true});
      void window.JeyvoStorageUI?.refresh();
      el('sourceCleanupStatus').textContent=`Удалено файлов: ${result.removed_files||0}; освобождено ${formatSize(result.freed_bytes)}. ${result.errors?.length?'Не удалось: '+result.errors.join('; '):''}`;
    }catch(e){error('sourceCleanupStatus',e);}
  });

  // Explicit policies and disk projection, independent of background polling.
  let policies={default_days:30,by_streamer:{}};
  function renderPolicies(){
    el('storageDefaultDays').value=policies.default_days;
    const list=el('storagePolicyList');list.replaceChildren();
    const keys=Object.keys(policies.by_streamer||{}).sort();
    if(!keys.length)list.append(label('p','jv-next-note','Для всех каналов действует срок по умолчанию. 0 дней означает «никогда не предлагать к удалению».' ));
    for(const key of keys){const row=label('div','jv-next-policy-row','');row.append(label('span','',key+' · '+policies.by_streamer[key]+' дней'));row.append(createButton('Удалить правило',()=>{delete policies.by_streamer[key];renderPolicies();el('storagePolicyStatus').textContent='Правило убрано из формы. Сохраните изменения.';}));list.append(row);}
  }
  async function refreshStorage(){
    try{policies=await api('/api/storage/policies');renderPolicies();}catch(e){error('storagePolicyStatus',e);}
    try{
      const result=await api('/api/storage/forecast');
      const root=el('storageForecastStats');root.replaceChildren();
      const cards=[['Образцов',result.recent_recordings||0],['Средняя скорость',formatSize((result.average_bytes_per_second||0)*60)+'/мин'],['Свободно',result.free_available?formatSize(result.free_bytes):'Нет данных'],['Если писать постоянно',result.continuous_capture_hours>0?Math.floor(result.continuous_capture_hours)+' ч':'Нет данных'],['Кэш DVR',(result.dvr_cache_files||0)+' файлов · '+formatSize(result.dvr_cache_bytes||0)]];
      for(const [key,value]of cards){const box=label('div','','');box.append(label('span','',key),label('strong','',value));root.append(box);}
    }catch(e){el('storageForecastStats').textContent=e.message;}
  }
  el('storageForecastRefresh').addEventListener('click',()=>{void refreshStorage();});
  el('storageDVRPrune').addEventListener('click',async()=>{
    if(!confirm('Удалить только осиротевшие DVR-снимки старше двух часов? Активные снимки и все оригинальные записи останутся.'))return;
    const button=el('storageDVRPrune');button.disabled=true;
    try{
      const result=await api('/api/storage/dvr-cache/prune','POST',{});
      el('storageDVRPruneStatus').textContent=`Убрано старых DVR-снимков: ${result.removed_files||0}. Осталось ${result.remaining_files||0} файлов.`;
      void refreshStorage();
    }catch(e){error('storageDVRPruneStatus',e);}finally{button.disabled=false;}
  });
  el('storageAddPolicy').addEventListener('click',()=>{
    const key=el('storageStreamerPolicy').value.trim().toLowerCase(),days=Number(el('storagePolicyDays').value);
    if(!/^[a-z0-9_-]+:[a-z0-9_\-]{1,80}$/.test(key)||!Number.isInteger(days)||days<0||days>3650){el('storagePolicyStatus').textContent='Ключ вида twitch:stintik и срок от 0 до 3650 дней.';return;}
    policies.by_streamer[key]=days;renderPolicies();el('storagePolicyStatus').textContent='Правило добавлено в форму. Нажмите «Сохранить».';
  });
  el('storageSavePolicy').addEventListener('click',async()=>{
    const days=Number(el('storageDefaultDays').value);
    if(!Number.isInteger(days)||days<0||days>3650){el('storagePolicyStatus').textContent='Некорректный срок хранения';return;}
    policies.default_days=days;
    try{policies=await api('/api/storage/policies','PUT',policies);renderPolicies();el('storagePolicyStatus').textContent='Политики сохранены. Автоматическое удаление не включается.';}
    catch(e){error('storagePolicyStatus',e);}
  });
  // Personal organization has server-side filtering across the whole archive;
  // no pagination page is silently omitted from favorites/folder results.
  let metaSnapshot={items:{},favorites:[],folders:{}};
  let metaPlayerRecord='',metaRequest=0;
  const libraryFilters=()=>({favorite:el('libraryOnlyFavorites').checked?'1':'',folder:el('libraryFolderFilter').value,tag:el('libraryTagFilter').value.trim()});
  async function refreshLibrary(){
    try{
      metaSnapshot=await api('/api/library-meta');
      const picker=el('libraryFolderFilter');const previous=picker.value;
      picker.replaceChildren(new Option('Все папки',''));
      for(const [folder,count] of Object.entries(metaSnapshot.folders||{}).sort((a,b)=>a[0].localeCompare(b[0],'ru')))
        picker.append(new Option(folder+' · '+count,folder));
      if(Array.from(picker.options).some(option=>option.value===previous))picker.value=previous;
      const shelf=el('libraryFavoriteShelf');shelf.replaceChildren();
      const favorites=metaSnapshot.recent_favorites||[];
      const quick=el('libraryFavoritesQuick');
      quick.hidden=!favorites.length;
      if(!favorites.length)quick.open=false;
      for(const item of favorites){
        const b=createButton('★ '+(item.name||'Запись')+' · '+(item.title||item.id),()=>openRecord(item.id));
        b.title=(item.name||'Запись')+' · '+(item.title||item.id);shelf.append(b);
      }
      // The empty state is represented by the ordinary favorite checkbox.
      // Avoid two permanent explanatory rows above every recording.
      el('libraryMetaStatus').hidden=true;
      el('libraryMetaStatus').textContent='';
    }catch(e){el('libraryMetaStatus').hidden=false;error('libraryMetaStatus',e);}
  }
  function setPlayerRecord(id){
    metaPlayerRecord=id;const seq=++metaRequest;
    el('playerMetaFavorite').checked=false;el('playerMetaFolder').value='';el('playerMetaTags').value='';
    el('playerMetaStatus').textContent='Загружаем метки…';
    void api('/api/library-meta').then(result=>{
      if(seq!==metaRequest||metaPlayerRecord!==id)return;
      metaSnapshot=result;
      const item=result.items?.[id]||{};
      el('playerMetaFavorite').checked=Boolean(item.favorite);
      el('playerMetaFolder').value=item.folder||'';
      el('playerMetaTags').value=(item.tags||[]).join(', ');
      el('playerMetaStatus').textContent='';
    }).catch(e=>{if(seq===metaRequest)el('playerMetaStatus').textContent=e.message;});
  }
  function clearPlayerRecord(){metaPlayerRecord='';metaRequest++;el('playerMetaStatus').textContent='';}
  el('playerMetaSave').addEventListener('click',async()=>{
    const id=metaPlayerRecord;if(!id)return;
    const tags=el('playerMetaTags').value.split(',').map(t=>t.trim()).filter(Boolean);
    if(tags.length>10 || tags.some(t=>t.length>24)){el('playerMetaStatus').textContent='Не более 10 меток, каждая до 24 символов.';return;}
    const item={favorite:el('playerMetaFavorite').checked,folder:el('playerMetaFolder').value.trim(),tags};
    el('playerMetaSave').disabled=true;
    try{
      await api('/api/library-meta/'+encodeURIComponent(id),'PUT',item);
      if(metaPlayerRecord===id)el('playerMetaStatus').textContent='Сохранено';
      void refreshLibrary();
    }catch(e){if(metaPlayerRecord===id)el('playerMetaStatus').textContent=e.message;}
    finally{el('playerMetaSave').disabled=false;}
  });
  const refreshArchive=()=>{if(typeof loadArchive==='function')void loadArchive(true);};
  el('libraryOnlyFavorites').addEventListener('change',refreshArchive);
  el('libraryFolderFilter').addEventListener('change',refreshArchive);
  let tagFilterTimeout;
  el('libraryTagFilter').addEventListener('input',()=>{clearTimeout(tagFilterTimeout);tagFilterTimeout=setTimeout(refreshArchive,250);});
  el('libraryMetaRefresh').addEventListener('click',()=>{void refreshLibrary();refreshArchive();});
  window.JeyvoOneShot={refreshSearch:indexStatus,refreshStorage,refreshLibrary,libraryFilters,setPlayerRecord,clearPlayerRecord};
  if(viewActive('library'))void refreshLibrary();
  if(viewActive('search'))void indexStatus();
  if(viewActive('storage'))void refreshStorage();
})();
