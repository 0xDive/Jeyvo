'use strict';
// Read-only preflight. Repair is a separate opt-in with an explicit confirmation.
(() => {
  const el=id=>document.getElementById(id);
  if(!el('recoveryRows'))return;
  const text=(value)=>String(value??'');
  const fmt=(n)=>Number.isFinite(Number(n))?Number(n).toLocaleString('ru-RU'):'—';
  const since=(date)=>date?new Date(date).toLocaleString('ru-RU',{day:'numeric',month:'short',year:'numeric',hour:'2-digit',minute:'2-digit'}):'—';
  const labels={ready:'Можно восстановить',healthy:'Не требуется',blocked:'Нужна диагностика',pending_seal:'Нужно завершить .part',busy:'Идёт запись или обработка'};
  const sourceNames={present:'Файл доступен',missing:'Не найден',unsafe:'Небезопасный путь/тип',checkpoint_ok:'Сегмент подтверждён',checkpoint_bad:'Контрольная точка не подтверждена'};
  const pageSize=12;
  let offset=0,request=0,rows=[],total=0;
  function mark(tag,cls,content){const node=document.createElement(tag);if(cls)node.className=cls;node.textContent=text(content);return node;}
  function button(label,fn){const b=mark('button','button secondary',label);b.type='button';b.addEventListener('click',fn);return b;}
  function stats(root,key,value){const block=mark('div','', '');block.append(mark('small','',key),mark('strong','',value));root.append(block);}
  // An accessible, explicit confirmation. The server still requires confirm:true;
  // this UI never bypasses server-side checks and never changes originals.
  async function confirm(row,kind){
    const dialog=el('recoveryConfirmDialog');
    const prepare=kind==='prepare';
    if(!dialog||typeof dialog.showModal!=='function'){
      return window.confirm(prepare?'Подготовить проверенные TS в отдельной папке и поставить сборку в очередь?':'Отправить запись на повторную сборку MP4?');
    }
    if(dialog.open)return false;
    dialog.returnValue='cancel';
    el('uxRecoveryConfirmTitle').textContent=(prepare?'Подготовить исходники: ':'Повторно собрать: ')+(row.name||row.id);
    el('uxRecoveryConfirmDescription').textContent=prepare
      ?'Скопируются только подтверждённые участки TS. После этого задача сборки появится в очереди.'
      :'Создастся задача объединения пригодных исходников в MP4 без перекодирования.';
    const notes=prepare
      ?['Оригинальные .part и контрольные точки останутся без изменений','На диске потребуется место для копий подтверждённых TS и результата','Операция будет выполняться в очереди; результат проверяется отдельно']
      :['Оригинальные файлы не удаляются и не перезаписываются','Повреждённые участки не будут искусственно восстановлены','Прогресс и возможная ошибка будут доступны в разделе «Обработка»'];
    const list=el('uxRecoveryConsequences');list.replaceChildren();
    for(const note of notes)list.append(mark('li','',note));
    el('uxRecoveryApprove').textContent=prepare?'Подготовить исходники':'Поставить на сборку';
    return new Promise(resolve=>{
      dialog.addEventListener('close',()=>resolve(dialog.returnValue==='approve'),{once:true});
      dialog.showModal();
    });
  }
  function renderNetworkError(error){
    const list=el('recoveryRows');
    if(!list||rows.length)return;
    list.replaceChildren();
    const box=mark('div','ux-recovery-message','');
    box.append(mark('strong','', 'Не удалось проверить записи'),mark('p','',error.message||'Ошибка соединения'));
    box.append(button('Повторить проверку',()=>{void refresh();}));
    list.append(box);
  }
  function render(){
    const list=el('recoveryRows');list.replaceChildren();
    rows.forEach(row=>{
      const article=mark('article','jv-recovery-row','');
      article.dataset.state=row.state||'unknown';
      const title=mark('div','jv-recovery-row-main','');
      title.append(mark('strong','',row.name||'Неизвестный канал'),mark('small','',text(row.title||'')+' · '+since(row.started_at)));
      const state=mark('div','jv-recovery-row-state','');
      state.append(mark('strong','',labels[row.state]||row.state),mark('small','',row.explanation||''));
      const sources=(row.parts||[]).map(p=>`№${p.index} ${p.format}: ${sourceNames[p.state]||p.state}${p.committed_bytes?' · '+fmt(p.committed_bytes)+' Б подтверждено':''}`).join('; ');
      if(sources)state.append(mark('small','',sources));
      const actions=mark('div','jv-recovery-row-actions','');
      if(row.can_prepare){const act=button('Подготовить TS',()=>{void queuePrepare(row);});act.classList.add('ux-recovery-primary');actions.append(act);}
      else if(row.can_repair){const act=button('Собрать MP4',()=>{void queueRepair(row);});act.classList.add('ux-recovery-primary');actions.append(act);}
      else if(row.state==='blocked' || row.state==='pending_seal')actions.append(button('Диагностика',()=>{if(typeof openRecordDetail==='function')openRecordDetail(row.id);}));
      const more=mark('details','jv-recovery-more','');
      const summary=mark('summary','','···');summary.setAttribute('aria-label','Дополнительные действия с записью');
      const items=mark('div','jv-recovery-more-items','');
      items.append(button('Информация о записи',()=>{if(typeof openRecordDetail==='function')openRecordDetail(row.id);}));
      items.append(button('Паспорт целостности',()=>{more.open=false;void loadPassport(row.id);}));
      if(row.state!=='busy'){
        if(row.dismissed)state.append(mark('small','','Предупреждение скрыто'));
        items.append(button(row.dismissed?'Вернуть предупреждение':'Скрыть предупреждение',async()=>{
          more.open=false;
          await setIssueDismissed(row.id,!row.dismissed);
        }));
        const remove=button('Удалить запись',()=>{more.open=false;openDeleteRecord(row.id);});
        if(row.state==='blocked')actions.prepend(remove);else items.append(remove);
      }
      more.append(summary,items);actions.append(more);
      article.append(title,state,actions);list.append(article);
    });
    if(!rows.length){
      const empty=mark('div','ux-recovery-message','');
      empty.append(mark('strong','', 'Проблемных записей не найдено'),mark('p','', 'Сканирование не выявило записей, требующих вмешательства, в выбранном списке.'));
      if(el('recoveryScope').value==='problems')empty.append(button('Показать все записи',()=>{el('recoveryScope').value='all';void refresh(true);}));
      list.append(empty);
    }
    el('recoveryPage').textContent=total?`${offset+1}–${Math.min(total,offset+pageSize)} из ${total}`:'Нет записей';
    el('recoveryPrev').disabled=offset===0;el('recoveryNext').disabled=offset+pageSize>=total;
  }
  async function refresh(reset=false){
    if(reset)offset=0;
    const id=++request;const b=el('recoveryRefresh');b.disabled=true;
    const list=el('recoveryRows');list.setAttribute('aria-busy','true');
    if(!rows.length)list.replaceChildren(mark('div','ux-recovery-loading','Проверяем исходные файлы и контрольные точки…'));
    try{
      const data=await api('/api/recovery/records?'+new URLSearchParams({scope:el('recoveryScope').value,offset:String(offset),limit:String(pageSize)}));
      if(id!==request)return;
      rows=Array.isArray(data.items)?data.items:[];total=Number(data.total)||0;
      render();el('recoveryStatus').textContent='Проверено записей на странице: '+rows.length+'. Сканирование ничего не изменяет.';
    }catch(err){if(id===request){el('recoveryStatus').textContent='Ошибка проверки: '+err.message;renderNetworkError(err);}}
    finally{if(id===request){b.disabled=false;list.setAttribute('aria-busy','false');}}
  }
  async function queuePrepare(row){
    if(!row.can_prepare)return;
    if(!await confirm(row,'prepare'))return;
    try{
      await api('/api/recovery/prepare','POST',{record_id:row.id,confirm:true});
      el('recoveryStatus').textContent='Подготовка подтверждённых TS поставлена в очередь. Проверьте реальный прогресс во вкладке «Обработка».';
      await refresh();
    }catch(err){el('recoveryStatus').textContent='Не удалось подготовить: '+err.message;}
  }
  async function queueRepair(row){
    if(!row.can_repair)return;
    if(!await confirm(row,'repair'))return;
    try{
      await api('/api/recovery/queue','POST',{record_id:row.id,encoder:'copy',confirm:true});
      el('recoveryStatus').textContent='Восстановление добавлено в очередь. Смотрите фактический прогресс в разделе «Обработка».';
      await refresh();
    }catch(err){el('recoveryStatus').textContent='Не удалось добавить: '+err.message;}
  }
  async function loadPassport(id){
    const root=el('recoveryPassport'),container=el('recoveryPassportStats'),gaps=el('recoveryPassportGaps');
    root.hidden=false;container.replaceChildren();gaps.replaceChildren();
    el('recoveryPassportNote').textContent='Получаем подтверждённые сведения…';
    try{
      const data=await api('/api/recovery/passport?record_id='+encodeURIComponent(id));
      stats(container,'Сохранённое видео',Number.isFinite(Number(data.recorded_seconds))?Math.round(data.recorded_seconds)+' сек':'—');
      stats(container,'Пропущено сегментов',fmt(data.missing_segments));
      stats(container,'Переподключения',fmt(data.reconnects));
      stats(container,'Повторные запросы',fmt(data.segment_retries));
      stats(container,'Потеряно времени',data.lost_duration_known?`${Number(data.known_lost_seconds||0).toFixed(1)} сек`:'Неизвестно');
      stats(container,'HLS-сегментов в индексе',data.hls_index_available?fmt(data.hls_indexed_segments):'Нет индекса');
      stats(container,'Проверка FFmpeg',data.quality_map_available?`${fmt(data.damaged_intervals)} плохих интервалов`:'Не проводилась');
      stats(container,'Задачи обработки',fmt((data.processing||[]).length));
      el('recoveryPassportNote').textContent=data.caveat||'Неизвестная полнота записи';
      for(const gap of (data.gaps||[]).slice(0,100)){
        const seconds=Number(gap.at_seconds);if(!Number.isFinite(seconds)||seconds<0)continue;
        const label=`${Math.floor(seconds/3600)}:${String(Math.floor(seconds%3600/60)).padStart(2,'0')}:${String(Math.floor(seconds%60)).padStart(2,'0')} · ${gap.reason} · ${gap.seconds?'≈ '+gap.seconds+' сек':'длительность неизвестна'}`;
        gaps.append(button(label,()=>window.JeyvoPlayerUI?.openById?.(id,seconds)));
      }
      if(!gaps.childElementCount)gaps.append(mark('p','jv-next-note',data.hls_index_available?'Разрывы HLS не отмечены в сохранившемся индексе':'Для старой записи карта HLS не сохранилась'));
      root.scrollIntoView({block:'nearest',behavior:'smooth'});
    }catch(error){el('recoveryPassportNote').textContent='Паспорт не удалось загрузить: '+error.message;}
  }
  el('recoveryRefresh').addEventListener('click',()=>{void refresh();});
  el('recoveryScope').addEventListener('change',()=>{void refresh(true);});
  el('recoveryPrev').addEventListener('click',()=>{offset=Math.max(0,offset-pageSize);void refresh();});
  el('recoveryNext').addEventListener('click',()=>{offset+=40;void refresh();});
  window.JeyvoRecovery4640={refresh,loadPassport};
  if(el('view-integrity').classList.contains('active'))void refresh();
})();
