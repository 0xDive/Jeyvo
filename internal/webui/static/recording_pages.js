'use strict';
// Jeyvo UI 4.21 — production integration of the approved 2.4 layout.
// No demo rows: processing and journal only render data from local Go APIs.
(function initJeyvo24() {
  const el = id => document.getElementById(id);
  const html = value => String(value ?? '').replace(/[&<>"']/g, char=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[char]));
  const time = value => {const d=new Date(value);return Number.isFinite(d.getTime())?d.toLocaleString('ru-RU',{day:'2-digit',month:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit'}):'—';};
  const kinds = {finalize:'Сборка видео',verify:'Проверка видео',repair:'Восстановление',prepare_sources:'Подготовка исходников',transcode:'H.265 · версии качества',import_vod:'Импорт VOD'};
  const stageNames={start:'Запуск',decision:'Выбор способа',progress:'Обработка',finish:'Завершено',failure:'Ошибка FFmpeg',output:'Вывод FFmpeg'};
  const hardwareNames={nvenc:'NVIDIA NVENC',videotoolbox:'Apple VideoToolbox',qsv:'Intel QSV',amf:'AMD AMF',vaapi:'VAAPI',vulkan:'Vulkan'};
  const engineNames={ffmpeg:'FFmpeg',ffprobe:'FFprobe'};
  function mediaMode(info={}) {
    if(info.mode==='native')return 'Собственная подготовка исходника Go';
    if(info.mode==='copy')return 'Без перекодирования · копирование потоков';
    if(info.mode==='gpu')return `GPU · ${hardwareNames[info.backend]||info.backend||'аппаратный энкодер'}${info.video_codec||info.encoder||info.video_encoder?' · '+(info.video_codec||info.encoder||info.video_encoder):''}`;
    if(info.mode==='cpu')return `CPU · ${info.video_codec||info.encoder||info.video_encoder||'программный энкодер'}`;
    if(info.mode==='decode')return 'Декодирование/проверка · без кодирования';
    if(info.mode==='probe')return 'Анализ FFprobe · без кодирования';
    return 'Режим FFmpeg не определён';
  }
  function progressInfo(p) {
    if(!p)return '';
    const parts=[];
    if(p.stage)parts.push(p.stage);
    if(p.mode)parts.push(mediaMode(p));
    if(p.hw_decode)parts.push('Декодирование: '+p.hw_decode);
    if(p.speed)parts.push('Скорость '+p.speed);
    if(Number(p.eta_seconds)>0 && Number(p.duration_seconds)>0){
      const remain=Math.ceil(Number(p.eta_seconds));
      if(remain<604800)parts.push('Осталось ≈ '+(remain>=3600?`${Math.floor(remain/3600)} ч `:'')+`${Math.floor((remain%3600)/60)} мин`);
    }
    if(Number(p.fps)>0)parts.push(`${Number(p.fps).toFixed(1)} FPS`);
    if(Number(p.frames)>0)parts.push(`${Math.trunc(Number(p.frames)).toLocaleString('ru-RU')} кадров`);
    if(Number(p.pid)>0)parts.push('PID '+p.pid);
    return parts.join(' · ');
  }
  function safeDetailNumber(value, decimals=1){const n=Number(value);return Number.isFinite(n)?n.toLocaleString('ru-RU',{maximumFractionDigits:decimals}):String(value);}
  function detailBytes(value){const n=Number(value);if(!Number.isFinite(n)||n<0)return String(value);return n>=1073741824?`${(n/1073741824).toFixed(2)} ГиБ`:n>=1048576?`${(n/1048576).toFixed(2)} МиБ`:n>=1024?`${(n/1024).toFixed(1)} КиБ`:`${n} Б`;}
  const detailLabels={operation:'Тип операции',engine:'Инструмент',mode:'Способ обработки',backend:'Движок',video_encoder:'Видеоэнкодер',video_codec:'Видеокодек',audio_encoder:'Аудиокодек',hw_decode:'Аппаратное декодирование',decode_format:'Формат декодирования',pid:'PID процесса',container:'Контейнер',input_format:'Формат источника',inputs:'Число входов',preset:'Пресет',pixel_format:'Формат пикселей',crf:'CRF',cq:'CQ',qp:'QP',video_quality:'Качество видео',video_bitrate:'Битрейт видео',audio_bitrate:'Битрейт звука',max_bitrate:'Максимальный битрейт',output_fps:'Целевая FPS',resolution:'Разрешение',threads:'Потоки CPU',fps_mode:'Режим кадров',allow_software:'Программный fallback',movflags:'Параметры MP4',loglevel:'Подробность FFmpeg',video_filters:'Видео фильтры',audio_filters:'Аудио фильтры',media_time:'Обработано видео',frames:'Кадров',fps:'Текущая FPS',speed:'Скорость',bitrate:'Текущий битрейт',output_bytes:'Записано в файл',duplicate_frames:'Повторено кадров',dropped_frames:'Пропущено кадров',elapsed_seconds:'Работает',total_seconds:'Полная длительность (оценка)',percent:'Выполнено (оценка)',eta_seconds:'Осталось (оценка)',progress_state:'Отчёт FFmpeg',state:'Результат',exit_code:'Код выхода',elapsed_ms:'Затрачено времени'};
  function detailValue(key,value) {
    if(key==='mode')return mediaMode({mode:value});
    if(key==='backend')return hardwareNames[value]||({none:'Не используется',software:'Программный энкодер',unknown:'Неизвестен'}[value]||value);
    if(key==='operation')return kinds[value]||value;
    if(key==='output_bytes')return detailBytes(value);
    if(key==='elapsed_ms')return `${safeDetailNumber(Number(value)/1000,2)} с`;
    if(key==='elapsed_seconds')return `${safeDetailNumber(value,0)} с`;
    if(key==='out_time_us')return `${safeDetailNumber(Number(value)/1e6,2)} с`;
    if(key==='fps')return safeDetailNumber(value,2);
    if(key==='percent')return safeDetailNumber(value,1)+'%';
    if(key==='total_seconds'||key==='eta_seconds'){
      const n=Math.ceil(Number(value));
      if(!Number.isFinite(n)||n<0)return '—';
      return `${Math.floor(n/3600).toString().padStart(2,'0')}:${Math.floor(n%3600/60).toString().padStart(2,'0')}:${(n%60).toString().padStart(2,'0')}`;
    }
    if(key==='frames'||key==='inputs'||key==='duplicate_frames'||key==='dropped_frames')return safeDetailNumber(value,0);
    if(key==='progress_state')return value==='end'?'Последний отчёт':'Обрабатывается';
    if(key==='state')return value==='success'?'Успешно':value==='failure'?'Ошибка':value;
    if(key==='allow_software')return value==='0'?'Запрещён':value==='1'?'Разрешён':value;
    if(key==='video_filters'||key==='audio_filters')return value==='yes'?'Применяются':value;
    return String(value);
  }
  const detailGroups=[['Исполнение',['operation','engine','mode','backend','video_encoder','video_codec','audio_encoder','hw_decode','decode_format','pid']],['Настройки обработки',['inputs','container','input_format','resolution','pixel_format','preset','crf','cq','qp','video_quality','video_bitrate','audio_bitrate','max_bitrate','output_fps','threads','fps_mode','allow_software','video_filters','audio_filters','movflags','loglevel']],['Прогресс',['media_time','frames','fps','speed','bitrate','output_bytes','duplicate_frames','dropped_frames','elapsed_seconds','total_seconds','percent','eta_seconds','progress_state']],['Результат',['state','exit_code','elapsed_ms']]];
  function eventDetailsHTML(ev) {
    const details=ev.details||{};
    const groups=detailGroups.map(([title,keys])=>{
      const available=keys.filter(key=>details[key]!==undefined&&details[key]!==null&&details[key]!=='');
      if(!available.length)return '';
      return `<section class="sw24-media-group"><h3>${html(title)}</h3><dl class="sw24-event-properties">${available.map(key=>`<div><dt>${html(detailLabels[key]||key)}</dt><dd>${html(detailValue(key,details[key]))}</dd></div>`).join('')}</dl></section>`;
    }).join('');
    const mode=details.mode;
    const note=mode==='gpu'?`<p class="sw24-technical-note">Указан энкодер, выбранный в команде FFmpeg. Прогресс подтверждает работу процесса, но не измеряет процент загрузки GPU или модель видеокарты. Аппаратное декодирование — отдельная настройка.</p>`:mode==='copy'?`<p class="sw24-technical-note">FFmpeg только собирает контейнер или копирует дорожки. Это не рендер с перекодированием и не задача для GPU-энкодера.</p>`:mode==='cpu'?`<p class="sw24-technical-note">Выбран программный видеоэнкодер. Декодирование может использовать отдельное аппаратное ускорение, если указано.</p>`:'';
    return groups?`<div class="sw24-media-heading"><strong>${html(mediaMode(details))}</strong><span>${html(stageNames[ev.code]||ev.code||'')}</span></div>${groups}${note}`:'';
  }
  const states = {pending:'Ожидает',paused:'На паузе',running:'Выполняется',cancelling:'Останавливается',cancelled:'Остановлена',failed:'Ошибка',resolved:'Ошибка закрыта',done:'Завершено'};
  const safeId = value => encodeURIComponent(String(value||''));
  const jobsUI = {view:'active',group:'operation',offset:0,q:'',serial:0,expanded:new Map(),timer:null};
  const journal = {scope:{type:'',id:'',label:''},channel:{id:'',label:''},suggestSerial:0,activeEvent:null,lastEvents:[]};
  const btn = (label, action, props='')=>`<button type="button" class="button secondary sw24-action" data-jv-action="${action}" ${props}>${label}</button>`;
  function removeJobButton(j) {
    if (j.record_exists !== false || !j.record_id || !['failed','done','cancelled','resolved'].includes(j.state)) return '';
    return btn('Удалить задачу', 'remove-job', `data-job-id="${html(j.id)}"`);
  }
  function jobActions(j) {
    const result=[];
    if (j.record_exists && j.record_id) result.push(btn('Запись','record',`data-record-id="${html(j.record_id)}"`));
    result.push(btn('Лог операции','job-log',`data-job-id="${html(j.id)}" data-record-id="${html(j.record_id||'')}"`));
    if (j.state==='failed') {
      if (j.record_exists || j.kind === 'import_vod') result.push(`<button type="button" class="button secondary sw24-action" data-job="${html(j.id)}" data-op="retry" data-job-state="failed">Повторить</button>`);
      result.push(btn('Отметить решённым','resolve',`data-job-id="${html(j.id)}"`));
    }
    if (j.state==='pending') result.push(`<button type="button" class="button secondary sw24-action" data-job="${html(j.id)}" data-op="pause" data-job-state="pending">Пауза</button>`);
    if (j.state==='paused') result.push(`<button type="button" class="button secondary sw24-action" data-job="${html(j.id)}" data-op="resume" data-job-state="paused">Продолжить</button>`);
    if (j.state==='pending'||j.state==='paused'||j.state==='running') {
      result.push(`<button type="button" class="button secondary sw24-action" data-job="${html(j.id)}" data-job-state="${html(j.state)}" data-op="cancel">${j.state==='pending'||j.state==='paused'?'Отменить':'Остановить'}</button>`);
    }
    return result.join('') + removeJobButton(j);
  }
  function playbackClock(seconds) {
    const n = Math.max(0, Math.floor(Number(seconds)||0));
    return [Math.floor(n/3600),Math.floor((n%3600)/60),n%60].map(v=>String(v).padStart(2,'0')).join(':');
  }
  // Values are supplied by the server's active job and FFmpeg reports. Never
  // advance a progress bar with an artificial timer between backend updates.
  function liveStatus(job) {
    const p=job?.progress;
    if (job.state==='paused') return {text:'Приостановлено пользователем',metrics:'Работающий FFmpeg не запускался',percent:null};
    if (job.state==='pending') return {text:'Ожидает свободного места в очереди',metrics:'FFmpeg ещё не запущен',percent:null};
    if (job.state==='cancelling') return {text:'Остановка запрошена',metrics:'Ожидаем завершения процесса',percent:null};
    if (job.kind==='prepare_sources' && p && p.updated_at) {
      const total=Number(p.total_bytes)||0,done=Number(p.bytes)||0;
      const age=Math.max(0,Math.floor((Date.now()-Date.parse(p.updated_at))/1000));
      return {text:p.stage||'Подготовка подтверждённых источников',metrics:`Скопировано ${detailBytes(done)}${total?' из '+detailBytes(total):''}${p.speed?' · '+p.speed:''}${age>45?' · Отчёт устарел':''}`,mode:'Нативное копирование Go',percent:total>0?100*done/total:null,stale:age>45};
    }
    if (!p || !p.updated_at) return {text:'Подготовка / ожидание отчёта',metrics:'Данные о ходе FFmpeg пока не поступили. Проверьте журнал, если ожидание затянулось.',percent:null};
    const age=Math.max(0,Math.floor((Date.now()-Date.parse(p.updated_at))/1000));
    const stale=Number.isFinite(age)&&age>=45;
    const parts=[];
    if(Number(p.duration_seconds)>0)parts.push('Видео '+playbackClock(p.seconds)+' / '+playbackClock(p.duration_seconds));
    else if(Number(p.seconds)>0)parts.push('Видео '+playbackClock(p.seconds));
    if(p.speed)parts.push('Скорость '+p.speed);
    if(Number(p.bytes)>0)parts.push('Выход '+detailBytes(p.bytes));
    if(Number(p.fps)>0)parts.push(Number(p.fps).toFixed(1)+' FPS');
    if(Number(p.frames)>0)parts.push(Math.trunc(Number(p.frames)).toLocaleString('ru-RU')+' кадров');
    if(Number(p.eta_seconds)>0 && Number(p.duration_seconds)>0)parts.push('Осталось ≈ '+playbackClock(p.eta_seconds));
    if(Number(p.pid)>0)parts.push('PID '+p.pid);
    if(stale)parts.push('Последний отчёт '+age+' с назад — данные могли устареть');
    const percent=Number(p.duration_seconds)>0 && Number.isFinite(Number(p.percent))?Math.max(0,Math.min(100,Number(p.percent))):null;
    return {text:p.stage||p.variant||'Работает FFmpeg',metrics:parts.join(' · ')||'Пока нет измеримых данных',percent,mode:mediaMode(p),stale};
  }
  function rowLabel(j) {return html(j.record_name || (j.record_id?'Запись недоступна':'Фоновая операция'));}
  function isTroubled(j) {return j.state==='failed'||(j.state!=='resolved'&&j.record_verification==='failed');}
  function renderJob(j,inside=false){
    const state = isTroubled(j)?'Проблема записи':(states[j.state]||j.state);
    const label = j.record_id?rowLabel(j):html(kinds[j.kind]||j.kind);
    const kind = html(kinds[j.kind]||j.kind);
    const sub = inside ? `Попыток: ${Number(j.attempts)||0} · ${time(j.updated_at)}` : `${kind} · ${time(j.updated_at)}`;
    const note = String(j.last_error||'').slice(0,360);
    const current = ['running','pending','paused','cancelling'].includes(j.state)?liveStatus(j):null;
    const progress = current ? `<div class="sw24-job-progress ${current.stale?'sw24-job-stale':''}"><div class="sw24-job-progress-head"><strong>${html(current.text)}</strong><span>${current.percent===null?'Нет оценки':`≈ ${current.percent.toFixed(1)}%`}</span></div><small class="sw24-job-engine">${html(current.mode||'')}${current.metrics?' · '+html(current.metrics):''}</small><progress max="100" ${current.percent!==null?`value="${current.percent}"`:''} aria-label="Фактический ход операции"></progress></div>` : '';
    return `<div class="sw24-job-row ${isTroubled(j)?'sw24-problem':''}">
       <div class="sw24-job-text"><strong>${inside?kind:label}</strong><small>${sub}</small>${note?`<small class="sw24-error-detail" title="${html(note)}">${html(note)}</small>`:''}${progress}</div>
       <span class="sw24-pill ${isTroubled(j)?'bad':j.state==='done'?'good':''}">${html(state)}</span>
       <div class="sw24-job-actions">${jobActions(j)}</div></div>`;
  }
  function renderGroup(j){
    const key=j.record_id||'job:'+j.id;
    const expanded=jobsUI.expanded.get(key);
    const count=Number(j.jobs_count)||1;
    const desc=(count>1?`${count} операций · `:'') + (kinds[j.kind]||j.kind) + ' · ' + time(j.updated_at);
    const state=isTroubled(j)?'Проблема записи':(states[j.state]||j.state);
    const record=j.record_id&&j.record_exists?btn('Запись','record',`data-record-id="${html(j.record_id)}"`):'';
    const journalBtn=j.record_id && (j.record_exists || count > 1) ? btn('Журнал','record-log',`data-record-id="${html(j.record_id)}"`):btn('Лог','job-log',`data-job-id="${html(j.id)}"`);
    const expand=count>1?btn(expanded?'Свернуть':`Операции: ${count}`,'expand',`data-key="${html(key)}" data-record-id="${html(j.record_id)}" aria-expanded="${!!expanded}"`):'';
    const resolve=jobsUI.view==='failed'?btn('Отметить решённым','resolve',j.record_id?`data-record-id="${html(j.record_id)}"`:`data-job-id="${html(j.id)}"`):'';
    return `<div class="sw24-group"><div class="sw24-job-row ${isTroubled(j)?'sw24-problem':''}">
      <div class="sw24-job-text"><strong>${rowLabel(j)}</strong><small>${html(desc)}</small>${j.last_error?`<small class="sw24-error-detail">${html(String(j.last_error).slice(0,260))}</small>`:''}</div>
      <span class="sw24-pill ${isTroubled(j)?'bad':j.state==='done'?'good':''}">${html(state)}</span>
      <div class="sw24-job-actions">${record}${journalBtn}${resolve}${count===1 ? removeJobButton(j) : expand}</div></div>
      ${expanded?`<div class="sw24-operations" data-operation-group="${html(key)}">${expanded.loading?'<p class="empty">Загрузка операций…</p>':expanded.jobs.map(item=>renderJob(item,true)).join('')}${expanded.total>expanded.jobs.length?btn(`Далее (${expanded.jobs.length} из ${expanded.total})`,'more',`data-key="${html(key)}" data-record-id="${html(j.record_id)}"`):''}</div>`:''}</div>`;
  }
  async function loadJobs(){
    const serial=++jobsUI.serial;
    const params=new URLSearchParams({view:jobsUI.view,group:jobsUI.group,q:jobsUI.q,offset:jobsUI.offset,limit:20});
    try{
      const data=await api('/api/jobs/page?'+params);
      if(serial!==jobsUI.serial)return;
      const counts=data.counts||{};
      for(const name of ['active','failed','history'])el('sw24Count'+name[0].toUpperCase()+name.slice(1)).textContent=Number(counts[name])||0;
      const failures=Number(counts.failed)||0;
      el('navFailedJobs').textContent=failures;el('navFailedJobs').hidden=failures===0;
      const entries=Array.isArray(data.items)?data.items:[];
      if (!entries.length && jobsUI.offset > 0 && data.total <= jobsUI.offset) {
        jobsUI.offset = Math.max(0, Math.ceil(data.total / 20) - 1) * 20;
        return loadJobs();
      }
      el('processingJobs').innerHTML=entries.map(j=>jobsUI.group==='record'?renderGroup(j):renderJob(j)).join('')||'<div class="empty">Нет задач с такими параметрами</div>';
      const total=Number(data.total)||0;
      el('sw24JobsPager').hidden=total<=20;
      el('sw24JobsPrev').disabled=jobsUI.offset===0;
      el('sw24JobsNext').disabled=jobsUI.offset+20>=total;
      el('sw24JobsPageInfo').textContent=total?`${jobsUI.offset+1}–${Math.min(total,jobsUI.offset+20)} из ${total}`:'Нет задач';
    }catch(err){if(serial!==jobsUI.serial)return;el('processingJobs').innerHTML=`<div class="empty">${html(err.message)}</div>`;}
  }
  async function loadGroup(key, recordID, more=false){
    if(!recordID)return;
    const old=jobsUI.expanded.get(key);
    const offset=more?(old?.jobs.length||0):0;
    jobsUI.expanded.set(key,{loading:true,jobs:old?.jobs||[],total:old?.total||0});
    const target=el('processingJobs').querySelector('[data-operation-group="'+CSS.escape(key)+'"]');
    if(target)target.setAttribute('aria-busy','true');
    try{
      const data=await api('/api/jobs/page?'+new URLSearchParams({view:jobsUI.view,group:'operation',record_id:recordID,offset,limit:8}));
      if(!jobsUI.expanded.has(key))return;
      jobsUI.expanded.set(key,{jobs:more?[...(old?.jobs||[]),...(data.items||[])]:data.items||[],total:data.total,loading:false});
      await loadJobs();
    }catch(err){jobsUI.expanded.delete(key);toast(err.message,true);await loadJobs();}
  }
  function setProcessingView(view){
    jobsUI.view=view;
    jobsUI.group=view==='active'?'operation':'record';
    jobsUI.offset=0;jobsUI.expanded.clear();
    document.querySelectorAll('[data-processing-view]').forEach(b=>{const selected=b.dataset.processingView===view;b.classList.toggle('active',selected);b.setAttribute('aria-selected',String(selected));});
    syncGroup();loadJobs();
  }
  function syncGroup(){
    el('sw24GroupSwitch').hidden=jobsUI.view==='active';
    document.querySelectorAll('[data-processing-group]').forEach(b=>{const sel=b.dataset.processingGroup===jobsUI.group;b.classList.toggle('active',sel);b.setAttribute('aria-pressed',String(sel));});
  }
  document.querySelectorAll('[data-processing-view]').forEach(b=>b.addEventListener('click',()=>setProcessingView(b.dataset.processingView)));
  document.querySelectorAll('[data-processing-group]').forEach(b=>b.addEventListener('click',()=>{jobsUI.group=b.dataset.processingGroup;jobsUI.offset=0;jobsUI.expanded.clear();syncGroup();loadJobs();}));
  el('sw24JobsSearch').addEventListener('input',event=>{clearTimeout(jobsUI.timer);jobsUI.q=event.target.value.trim();el('sw24JobsClear').hidden=!jobsUI.q;jobsUI.timer=setTimeout(()=>{jobsUI.offset=0;jobsUI.expanded.clear();loadJobs();},250);});
  el('sw24JobsClear').addEventListener('click',()=>{el('sw24JobsSearch').value='';jobsUI.q='';jobsUI.offset=0;el('sw24JobsClear').hidden=true;loadJobs();el('sw24JobsSearch').focus();});
  el('sw24JobsPrev').addEventListener('click',()=>{jobsUI.offset=Math.max(0,jobsUI.offset-20);jobsUI.expanded.clear();loadJobs();});
  el('sw24JobsNext').addEventListener('click',()=>{jobsUI.offset+=20;jobsUI.expanded.clear();loadJobs();});
  el('processingJobs').addEventListener('click',async event=>{
    const b=event.target.closest('[data-jv-action]');if(!b)return;
    const action=b.dataset.jvAction;
    if (action === 'remove-job') {
      const label = b.closest('.sw24-job-row').querySelector('.sw24-job-text strong').textContent;
      if (!confirm('Удалить задачу «' + label + '» из базы? Связанной записи в медиатеке нет. Файлы останутся на диске.')) return;
      b.disabled = true;
      try {
        await api('/api/jobs/' + safeId(b.dataset.jobId), 'DELETE', {});
        toast('Задача удалена');
      } catch (error) {
        toast(error.status === 404 ? 'Задача уже удалена' : error.message, error.status !== 404);
      } finally {
        jobsUI.expanded.clear();
        await loadJobs();
        if (typeof loadSystemStats === 'function') void loadSystemStats(true);
      }
      return;
    }
    if(action==='resolve'){
      if(!confirm('Убрать старую ошибку из списка проблем? Видео не будет изменено. События сохранятся в журнале и истории.'))return;
      b.disabled=true;
      try{
        const body=b.dataset.recordId?{record_id:b.dataset.recordId}:{job_id:b.dataset.jobId};
        const result=await api('/api/jobs/resolve','POST',body);
        toast(result.resolved?'Ошибка отмечена решённой. История сохранена.':'Новых ошибок для закрытия нет.');
        jobsUI.expanded.clear();await loadJobs();
        // Sidebar/system status should update without a page reload.
        if(typeof loadSystemStats==='function')void loadSystemStats(true);
      }catch(err){toast(err.message,true);b.disabled=false;}
      return;
    }
    if (action === 'record' && b.dataset.recordId) {
      openRecordDetail(b.dataset.recordId, () => {
        jobsUI.expanded.clear();
        void loadJobs();
        toast('Записи уже нет в медиатеке. Список задач обновлён.');
      });
    }
    if(action==='record-log')openJournal({type:'record',id:b.dataset.recordId,label:'Запись · '+b.closest('.sw24-group,.sw24-job-row')?.querySelector('.sw24-job-text strong')?.textContent});
    if(action==='job-log')openJournal({type:'job',id:b.dataset.jobId,label:'Операция · '+(b.dataset.jobId||'')});
    if(action==='expand'){
      const key=b.dataset.key;
      if(jobsUI.expanded.has(key)){jobsUI.expanded.delete(key);loadJobs();} else {jobsUI.expanded.set(key,{loading:true,jobs:[],total:0});loadJobs().then(()=>loadGroup(key,b.dataset.recordId));}
    }
    if(action==='more')loadGroup(b.dataset.key,b.dataset.recordId,true);
  });
  // JOURNAL. State is stored once; the inspector never modifies filters.
  function scopeParams(){return journal.scope.type==='job'?{job_id:journal.scope.id}:journal.scope.type==='record'?{record_id:journal.scope.id}:{};}
  function syncScope(){
    const input=el('sw24ScopeInput');
    if(journal.scope.id)input.value=journal.scope.label;
    el('sw24ScopeClear').hidden=!journal.scope.id;
    if(journal.scope.id)el('sw24ScopeOptions').hidden=true;
  }
  function notifyFilters(){window.JeyvoMonitorUI?.resetEvents?.();window.JeyvoMonitorUI?.refreshEvents?.(true);}
  function selectScope(scope,refresh=true){journal.scope=scope;syncScope();el('sw24ScopeInput').setAttribute('aria-expanded','false');if(refresh)notifyFilters();}
  function openJournal(scope){
    if(!scope?.id)return;
    selectScope({type:scope.type,id:scope.id,label:scope.label||`${scope.type==='job'?'Операция':'Запись'} · ${scope.id}`},false);
    switchView('activity');notifyFilters();
  }
  function setupSelector({inputID,clearID,optionsID,mode}){
    const input=el(inputID),clear=el(clearID),list=el(optionsID);
    let serial=0,timer,options=[],selected=0;
    const hide=()=>{list.hidden=true;input.setAttribute('aria-expanded','false');};
    const choose=index=>{
      const item=options[index];if(!item)return;
      if(mode==='scope')selectScope(item);
      else {journal.channel={id:item.id,label:item.label};input.value=item.label;clear.hidden=false;notifyFilters();}
      hide();
    };
    const render=()=>{
      list.innerHTML=options.map((item,i)=>`<button class="sw24-option ${i===selected?'selected':''}" role="option" aria-selected="${i===selected}" type="button" data-option="${i}"><span>${html(item.label)}</span><small>${html(item.type==='job'?'Операция':item.type==='record'?'Запись':'Канал')}</small></button>`).join('') || '<div class="sw24-no-options">Ничего не найдено</div>';
      list.hidden=false;input.setAttribute('aria-expanded','true');
    };
    async function suggest(){
      const q=input.value.trim();if(!q){hide();return;}
      const seq=++serial;
      if(mode==='channel'){
        options=(appState?.channels||[]).filter(c=>`${c.name} ${c.slug||''}`.toLowerCase().includes(q.toLowerCase())).slice(0,8).map(c=>({type:'channel',id:c.id,label:c.name}));
      }else{
        try{
          const [records,done,failed] = await Promise.all([
            api('/api/recordings?'+new URLSearchParams({q,limit:8,offset:0})),
            api('/api/jobs/page?'+new URLSearchParams({view:'history',group:'operation',q,limit:8,offset:0})),
            api('/api/jobs/page?'+new URLSearchParams({view:'failed',group:'operation',q,limit:8,offset:0})),
          ]);
          if(seq!==serial)return;
          const recordMatches=(records.records||[]).slice(0,8).map(r=>({type:'record',id:r.id,label:r.name+' · '+(r.title||time(r.started_at))}));
          const jobMatches=[...(done.items||[]),...(failed.items||[])].slice(0,8).map(j=>({type:'job',id:j.id,label:(kinds[j.kind]||j.kind)+' · '+(j.record_name||j.id)}));
          // The entire popup contains at most 8 choices, not 8 of each kind.
          // Reserve space for both records and operations when both exist.
          options=[...recordMatches.slice(0,4),...jobMatches.slice(0,4),...recordMatches.slice(4),...jobMatches.slice(4)].slice(0,8);
        }catch(_){if(seq!==serial)return;options=[];}
      }
      if(seq!==serial)return;selected=0;render();
    }
    input.addEventListener('input',()=>{
      clearTimeout(timer);
      if(mode==='scope' && journal.scope.id){journal.scope={type:'',id:'',label:''};clear.hidden=true;notifyFilters();}
      if(mode==='channel' && journal.channel.id){journal.channel={id:'',label:''};clear.hidden=true;notifyFilters();}
      timer=setTimeout(suggest,210);
    });
    input.addEventListener('focus',()=>{if(input.value.trim() && !(mode==='scope'?journal.scope.id:journal.channel.id))suggest();});
    input.addEventListener('keydown',e=>{
      if(e.key==='Escape'){hide();return;}
      if(list.hidden)return;
      if(['ArrowDown','ArrowUp'].includes(e.key)){e.preventDefault();selected=(selected+(e.key==='ArrowDown'?1:-1)+options.length)%Math.max(1,options.length);render();}
      if(e.key==='Enter'){e.preventDefault();choose(selected);}
    });
    list.addEventListener('click',e=>{const b=e.target.closest('[data-option]');if(b)choose(Number(b.dataset.option));});
    document.addEventListener('click',e=>{if(!list.parentElement.contains(e.target))hide();});
    clear.addEventListener('click',()=>{
      input.value='';hide();if(mode==='scope')selectScope({type:'',id:'',label:''});
      else{journal.channel={id:'',label:''};clear.hidden=true;notifyFilters();}
      input.focus();
    });
  }
  setupSelector({inputID:'sw24ScopeInput',clearID:'sw24ScopeClear',optionsID:'sw24ScopeOptions',mode:'scope'});
  setupSelector({inputID:'sw24ChannelInput',clearID:'sw24ChannelClear',optionsID:'sw24ChannelOptions',mode:'channel'});
  el('sw24EventClear').addEventListener('click',()=>{el('eventsSearch').value='';el('sw24EventClear').hidden=true;el('eventsSearch').dispatchEvent(new Event('input',{bubbles:true}));el('eventsSearch').focus();});
  el('eventsSearch').addEventListener('input',()=>{el('sw24EventClear').hidden=!el('eventsSearch').value;});
  function renderEventPage(page,offset,limit){
    journal.lastEvents=page.events||[];
    const selected=journal.lastEvents;
    const active=journal.activeEvent;
    const eventKey=ev=>[ev.at,ev.job_id,ev.record_id,ev.code,ev.message].join('|');
    el('eventList').innerHTML=selected.length?selected.map((ev,i)=>{
      const label={info:'INFO',warning:'WARN',error:'ERROR'}[ev.level]||'INFO';
      return `<button type="button" data-jv-event="${i}" class="sw24-event-row ${active&&eventKey(active)===eventKey(ev)?'selected':''}" aria-label="Подробности события ${html(time(ev.at))}">
       <time title="${html(ev.at)}">${html(time(ev.at))}</time><span class="sw24-level ${html(ev.level)}">${label}</span><span class="sw24-source">${html(ev.kind)}</span>
       <span class="sw24-message">${html(ev.message)}${Number(ev.repeat_count)>1?` <strong class="sw24-event-repeat">×${Number(ev.repeat_count)} одинаковых событий</strong>`:''}${ev.code?`<small class="sw24-event-stage">${html(stageNames[ev.code]||ev.code)}</small>`:''}</span></button>`;
    }).join(''):'<div class="empty">Событий по выбранным фильтрам нет</div>';
    void refreshLiveProcesses();
  }
  let liveRequest=0;
  async function refreshLiveProcesses(){
    const holder=el('sw24LiveFFmpeg');
    if(!holder||document.hidden||currentView!=='activity')return;
    const serial=++liveRequest;
    try{
      const data=await api('/api/jobs/page?view=active&group=operation&offset=0&limit=40');
      if(serial!==liveRequest||currentView!=='activity')return;
      const jobs=(data.items||[]).filter(j=>j.state==='running'||j.state==='cancelling');
      holder.hidden=!jobs.length;
      if(!jobs.length){holder.replaceChildren();return;}
      holder.innerHTML=`<div class="sw24-live-head"><strong>Выполняется сейчас</strong><span>Текущий этап и прогресс задачи · обновляются с журналом</span></div>${jobs.map(j=>{
        const p=j.progress||{};
        const line=progressInfo(p)||'Задача запущена · получение данных о прогрессе';
        const fragments=[];
        if(Number(p.percent)>0&&Number(p.duration_seconds)>0)fragments.push(`≈ ${Number(p.percent).toFixed(1)}%`);
        if(Number(p.seconds)>0)fragments.push(`${safeDetailNumber(p.seconds,1)} с видео`);
        const scope=j.record_name||j.record_id||j.id;
        return `<button class="sw24-live-entry" type="button" data-jv-live-job="${html(j.id)}"><span><strong>${html(kinds[j.kind]||j.kind)}</strong> · ${html(scope)}</span><small>${html(line)}${fragments.length?' · '+html(fragments.join(' · ')):''}</small></button>`;
      }).join('')}`;
    }catch(_){if(serial===liveRequest){holder.hidden=true;holder.replaceChildren();}}
  }
  el('sw24LiveFFmpeg')?.addEventListener('click',e=>{
    const b=e.target.closest('[data-jv-live-job]');if(!b)return;
    openJournal({type:'job',id:b.dataset.jvLiveJob,label:'Лог операции · '+b.dataset.jvLiveJob});
  });
  el('eventList').addEventListener('click',e=>{const b=e.target.closest('[data-jv-event]');if(b)selectEvent(Number(b.dataset.jvEvent));});
  function selectEvent(i){
    const ev=journal.lastEvents[i];if(!ev)return;journal.activeEvent=ev;
    el('eventList').querySelectorAll('[data-jv-event]').forEach(b=>b.classList.toggle('selected',Number(b.dataset.jvEvent)===i));
    const rows=[['Время',time(ev.at)],['Уровень',ev.level],['Источник',ev.kind],['Код',ev.code],['Всего одинаковых',Number(ev.repeat_count)>1?String(ev.repeat_count):''],['Начало серии',ev.first_at?time(ev.first_at):''],['ID записи',ev.record_id],['ID операции',ev.job_id],['Канал',ev.channel_id]].filter(([,value])=>value);
    el('sw24EventDetails').innerHTML=`<dl class="sw24-event-properties sw24-event-basic">${rows.map(([key,value])=>`<div><dt>${html(key)}</dt><dd>${html(value)}</dd></div>`).join('')}</dl>${eventDetailsHTML(ev)}<strong>Сообщение</strong><pre class="sw24-raw">${html(ev.message)}</pre>`;
    el('sw24EventRecord').hidden=!ev.record_id;
    el('sw24EventJob').hidden=!ev.job_id;
    el('sw24EventInspector').hidden=false;
  }
  el('sw24CloseEvent').addEventListener('click',()=>{el('sw24EventInspector').hidden=true;journal.activeEvent=null;});
  el('sw24EventRecord').addEventListener('click',()=>{if(journal.activeEvent?.record_id)openRecordDetail(journal.activeEvent.record_id);});
  el('sw24EventJob').addEventListener('click',()=>{if(journal.activeEvent?.job_id)openJournal({type:'job',id:journal.activeEvent.job_id,label:'Операция · '+journal.activeEvent.job_id});});
  el('sw24CopyEvent').addEventListener('click',async()=>{
    if(!journal.activeEvent)return;
    const text=JSON.stringify(journal.activeEvent,null,2);
    try{await navigator.clipboard.writeText(text);toast('Событие скопировано');}catch(_){toast('Не удалось скопировать',true);}
  });
  const dialog = el('recordDetailDialog');
  const recovery=el('recordRecoveryFold');
  const tabs = dialog.querySelector('.record-tabs');
  const folds = [
    ['recordFilesFold','Файлы'], ['recordDiagnosticFold','Диагностика'],
    ['recordRecoveryFold','Восстановление'], ['recordEncodingFold','Обработка'],
    ['recordMarkersFold','Маркеры'], ['recordChatFold','Чат']
  ];
  for (const [id,label] of folds) {
    const button = document.createElement('button');
    button.type = 'button';
    button.id = id + 'Tab';
    button.dataset.recordTab = id;
    button.setAttribute('role','tab');
    button.setAttribute('aria-controls',id);
    button.textContent = label;
    tabs.append(button);
    const panel = el(id);
    panel.setAttribute('role','tabpanel');
    panel.setAttribute('aria-labelledby',button.id);
    panel.tabIndex = 0;
  }
  function setRecordTab(id) {
    if (el(id).hidden) id = 'recordFilesFold';
    for (const button of tabs.children) {
      const panel = el(button.dataset.recordTab);
      const active = panel.id === id;
      button.hidden = panel.hidden;
      button.tabIndex = active ? 0 : -1;
      button.setAttribute('aria-selected',String(active));
      panel.classList.toggle('sw24-active',active);
      if (active) panel.open = true;
    }
    if (dialog.open) {
      // A sticky tab can be clicked far down a long chat or a diagnostics report.
      dialog.scrollTop = Math.min(dialog.scrollTop, dialog.querySelector('.record-intro').offsetHeight);
      const active = tabs.querySelector('[aria-selected="true"]');
      active.scrollIntoView({block:'nearest',inline:'nearest'});
    }
  }
  tabs.addEventListener('click',event => {
    const button = event.target.closest('[data-record-tab]');
    if (button) setRecordTab(button.dataset.recordTab);
  });
  tabs.addEventListener('keydown',event => {
    const buttons = Array.from(tabs.children).filter(button => !button.hidden);
    const index = buttons.indexOf(event.target);
    const next = {ArrowLeft:index-1, ArrowRight:index+1, Home:0, End:buttons.length-1}[event.key];
    if (next === undefined) return;
    event.preventDefault();
    const button = buttons[(next + buttons.length) % buttons.length];
    setRecordTab(button.dataset.recordTab);
    button.focus();
  });
  const compare=document.createElement('div');compare.id='sw24RecordCompare';compare.className='sw24-compare';
  const recoveryBody=recovery.querySelector('.record-fold-body');recoveryBody.prepend(compare);
  function updateRecord(r,{timelineWrong,mediaLength,captureLength,recoverable,requiresRepair,repairedHealthy,repairedPartial}){
    setRecordTab(!recovery.hidden ? 'recordRecoveryFold' : 'recordFilesFold');
    if(recoverable){
      compare.innerHTML=`<div><small>Время захвата</small><strong>${html(duration(captureLength))}</strong></div>${mediaLength?`<div class="${requiresRepair?'bad':repairedPartial?'sw24-partial':''}"><small>Длительность MP4</small><strong>${html(duration(mediaLength))}</strong></div>`:''}`;
    } else compare.replaceChildren();
    recovery.classList.toggle('sw24-recovery-error',!!requiresRepair);
    recovery.classList.toggle('sw24-recovery-complete',!!(repairedHealthy || repairedPartial));
    recovery.classList.toggle('sw24-recovery-partial',!!repairedPartial);
  }
  el('sw24RecordLog').addEventListener('click',()=>{const id=focusedRecordId;if(!id)return;const name=el('recordDetailTitle').textContent;el('recordDetailDialog').close();openJournal({type:'record',id,label:'Запись · '+name});});
  function setChannelScope(id,label){
    journal.channel={id:id||'',label:label||''};
    el('sw24ChannelInput').value=journal.channel.label;
    el('sw24ChannelClear').hidden=!journal.channel.id;
    notifyFilters();
  }
  window.JeyvoRecordingPages={selectRecordTab:setRecordTab,loadJobs,selectProcessingView:setProcessingView,renderEventPage,scopeParams,openJournal,updateRecord,liveStatus,channelID:()=>journal.channel.id,setChannelScope};
  // app.js may restore the processing section before this final deferred file.
  if(typeof currentView!=='undefined'&&currentView==='processing')loadJobs();
})();
