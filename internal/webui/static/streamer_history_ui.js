'use strict';
// Read-only chronological streamer history. Capture and imported VOD copies
// share sessions only when server-side evidence supports a link.
(() => {
  const el=id=>document.getElementById(id);
  if(!el('streamerHistoryRows'))return;
  const pageSize=12;
  let offset=0,serial=0,searchTimer=0;
  const n=value=>Number(value)||0;
  const date=value=>{const d=new Date(value);return Number.isFinite(d.getTime())?d.toLocaleString('ru-RU',{dateStyle:'medium',timeStyle:'short'}):'Дата неизвестна';};
  const duration=value=>{const seconds=Math.max(0,Math.floor(n(value)));return `${Math.floor(seconds/3600)}:${String(Math.floor(seconds%3600/60)).padStart(2,'0')}:${String(seconds%60).padStart(2,'0')}`;};
  const copyKind={captured:'Локальный эфир',vod:'VOD'};
  const matchLabel={independent:'Отдельный эфир',exact_file:'Совпадение SHA-256',same_vod:'Один VOD',possible_overlap:'Возможное совпадение по времени'};
  function node(tag,className,content){const item=document.createElement(tag);if(className)item.className=className;if(content!==undefined)item.textContent=String(content);return item;}
  function action(text,cb){const b=node('button','button secondary',text);b.type='button';b.addEventListener('click',cb);return b;}
  function showSession(session){
    const article=node('article','jv-history-session');
    const heading=node('div','jv-history-session-heading');
    const left=node('div','jv-history-session-title');
    left.append(node('h3','',session.streamer||'Стример'),node('p','',`${session.title||'Без названия'} · ${date(session.started_at)}`));
    heading.append(left,node('span','jv-history-match',matchLabel[session.match]||'Отдельный эфир'));
    article.append(heading);
    const copies=node('div','jv-history-copies');
    for(const copy of session.copies||[]){
      const row=node('div','jv-history-copy');
      const info=node('div','jv-history-copy-info');
      info.append(node('strong','',copyKind[copy.kind]||copy.kind||'Копия'));
      const flags=[duration(copy.duration_seconds),copy.verification||'Без полной проверки'];
      if(copy.has_chat)flags.push('Чат');
      if(n(copy.missing_segments))flags.push(`Потеряно сегментов: ${n(copy.missing_segments)}`);
      if(copy.exact_match)flags.push('Файл идентичен');
      if(copy.approximate_time)flags.push('Дата VOD приблизительная');
      info.append(node('small','',flags.join(' · ')));
      const buttons=node('div','jv-history-copy-buttons');
      if(copy.can_play)buttons.append(action('Смотреть',()=>window.JeyvoPlayerUI?.openById?.(copy.record_id,0)));
      else buttons.append(action('Открыть',()=>typeof openRecordDetail==='function'&&openRecordDetail(copy.record_id)));
      row.append(info,buttons);copies.append(row);
    }
    article.append(copies);
    return article;
  }
  async function refresh(reset=false){
    if(reset)offset=0;
    const id=++serial;const button=el('streamerHistoryRefresh');button.disabled=true;
    try{
      const params=new URLSearchParams({q:el('streamerHistorySearch').value.trim(),source:el('streamerHistorySource').value,match:el('streamerHistoryMatch').value,days:el('streamerHistoryDays').value,offset:String(offset),limit:String(pageSize)});
      const data=await api('/api/streamer-history?'+params);
      if(id!==serial)return;
      const root=el('streamerHistoryRows');root.replaceChildren();
      const sessions=Array.isArray(data.sessions)?data.sessions:[];
      for(const session of sessions)root.append(showSession(session));
      if(!sessions.length)root.append(node('p','jv-next-note','Эфиров по выбранным фильтрам нет'));
      const total=n(data.total_sessions);
      el('streamerHistoryPage').textContent=total?`${offset+1}–${Math.min(total,offset+pageSize)} из ${total}`:'Нет эфиров';
      el('streamerHistoryPrev').disabled=offset===0;
      el('streamerHistoryNext').disabled=offset+pageSize>=total;
      el('streamerHistoryStatus').textContent=`${n(data.total_copies)} сохранённых копий · ${n(data.total_sessions)} эфиров · точных совпадений ${n(data.exact_sessions)} · возможных ${n(data.possible_sessions)}. Дубликаты не удаляются автоматически.`;
    }catch(error){if(id===serial)el('streamerHistoryStatus').textContent='Не удалось загрузить историю: '+error.message;}
    finally{if(id===serial)button.disabled=false;}
  }
  el('streamerHistoryRefresh').addEventListener('click',()=>{void refresh();});
  el('streamerHistorySearch').addEventListener('input',()=>{clearTimeout(searchTimer);searchTimer=setTimeout(()=>{void refresh(true);},250);});
  for(const id of ['streamerHistorySource','streamerHistoryMatch','streamerHistoryDays'])el(id).addEventListener('change',()=>{void refresh(true);});
  el('streamerHistoryPrev').addEventListener('click',()=>{offset=Math.max(0,offset-pageSize);void refresh();});
  el('streamerHistoryNext').addEventListener('click',()=>{offset+=pageSize;void refresh();});
  window.JeyvoHistory4640={refresh};
})();
