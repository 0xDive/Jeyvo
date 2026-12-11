// Incremental media management. No passwords or encryption keys are ever sent
// to the browser; all dynamic data is assigned via textContent.
(() => {
  'use strict';
  const $ = id => document.getElementById(id);
  const url = '/api/backups/media';
  let initialized = false;
  let gcToken = null;
  const say = (msg, error = false) => {
    $('mediaBackupStatus').textContent = msg;
    $('mediaBackupStatus').classList.toggle('danger-text', error);
  };
  const errorFor = async response => {
    try { const json = await response.json(); return json.error || `HTTP ${response.status}`; }
    catch (_) { return `HTTP ${response.status}`; }
  };
  const number = value => Number(value || 0).toLocaleString();
  const bytes = value => `${(Number(value || 0) / 1073741824).toFixed(2)} ГиБ`;
  const cell = (tr, value) => {
    const td = document.createElement('td');
    td.textContent = String(value);
    tr.appendChild(td);
    return td;
  };
  async function post(endpoint, payload) {
    const result = await fetch(endpoint, {method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(payload)});
    if (!result.ok) throw new Error(await errorFor(result));
    return result.json();
  }
  function render(snapshots, running) {
    const tbody = $('mediaBackupRows');tbody.replaceChildren();
    if (!snapshots.length) {
      const tr = document.createElement('tr'); const td=cell(tr,'Снимков пока нет');td.colSpan=4;
      td.className='empty';tbody.appendChild(tr);return;
    }
    for (const item of snapshots.slice(0, 35)) {
      const tr=document.createElement('tr');
      cell(tr,new Date(item.created_at).toLocaleString());
      cell(tr,number(item.records) + (item.skipped ? ` · пропущено ${number(item.skipped)}` : ''));
      cell(tr,`${number(item.files)} / ${bytes(item.total_bytes)}`);
      const td=document.createElement('td');td.className='right';
      const verify=document.createElement('button');verify.type='button';verify.className='quiet-link';
      verify.textContent='Проверить';verify.disabled=running;
      verify.title=`Проверить снимок ${item.id}`;
      verify.addEventListener('click', async() => {
        try {await post(`${url}/verify`,{id:item.id});await refresh();}
        catch(error){say(error.message,true);}
      });
      td.appendChild(verify);tr.appendChild(td);tbody.appendChild(tr);
    }
  }
  async function refresh() {
    const response=await fetch(url,{cache:'no-store'});
    if (!response.ok) throw new Error(await errorFor(response));
    const state=await response.json();
    const p=state.policy||{};
    if (!initialized) {
      $('mediaBackupRepository').value=p.repository||'';
      $('mediaBackupEnabled').checked=!!p.enabled;
      $('mediaBackupEncrypt').checked=!!p.encrypt;
      $('mediaBackupFrequency').value=p.frequency||'daily';
      $('mediaBackupWeekday').value=String(p.weekday??1);
      $('mediaBackupHour').value=String(p.hour??3);
      $('mediaBackupMinute').value=String(p.minute??0);
      $('mediaBackupKeep').value=String(p.keep||7);
      $('mediaBackupWebDAV').value=p.webdav_url||'';
      initialized=true;
    }
    $('mediaBackupKeyStatus').textContent=state.key_ready ? 'Ключ резервного копирования доступен серверу.' : 'Ключ не настроен: для шифрования задайте JEYVO_BACKUP_PASSPHRASE_FILE.';
    $('mediaBackupRun').disabled=!!state.running;
    $('mediaBackupGCPreview').disabled=!!state.running;
    render(state.snapshots||[],!!state.running);
    if (state.running) say(`Идёт ${state.phase==='verify'?'проверка':'копирование'}: ${number(state.files_done)} файлов, ${bytes(state.bytes_done)}. Обновление каждые 5 сек.`);
    else if (state.last_error) say(`Ошибка: ${state.last_error}`,true);
    else if (state.last_snapshot) say(`Готово. Последний снимок: ${state.last_snapshot}.`);
    else say('Путь к хранилищу пока не настроен или снимков ещё нет.');
  }
  $('mediaBackupSave').addEventListener('click',async() => {
    const button=$('mediaBackupSave');button.disabled=true;
    try {
      const payload={
        repository:$('mediaBackupRepository').value.trim(),
        enabled:!!$('mediaBackupEnabled').checked,
        frequency:$('mediaBackupFrequency').value||'daily',
        weekday:Number($('mediaBackupWeekday').value||0),
        hour:Number($('mediaBackupHour').value||0),
        minute:Number($('mediaBackupMinute').value||0),
        keep:Number($('mediaBackupKeep').value||7),
        encrypt:!!$('mediaBackupEncrypt').checked,
        webdav_url:$('mediaBackupWebDAV').value.trim()
      };
      const response=await fetch(url,{method:'PUT',headers:{'Content-Type':'application/json'},body:JSON.stringify(payload)});
      if (!response.ok) throw new Error(await errorFor(response));
      gcToken=null;$('mediaBackupGCApply').disabled=true;
      say('Параметры медиакопий сохранены.');await refresh();
    }catch(error){say(error.message,true);}finally{button.disabled=false;}
  });
  $('mediaBackupRun').addEventListener('click',async()=>{
    try {await post(`${url}/run`,{});await refresh();}
    catch(error){say(error.message,true);}
  });
  $('mediaBackupGCPreview').addEventListener('click',async()=>{
    gcToken=null;$('mediaBackupGCApply').disabled=true;
    try {
      const result=await post(`${url}/gc/preview`,{});
      if(!result.files) {$('mediaBackupGCInfo').textContent='Неиспользуемых блоков нет.';return;}
      gcToken=result.token;
      $('mediaBackupGCInfo').textContent=`Найдено ${number(result.files)} блоков (${bytes(result.bytes)}). Проверьте цифры перед удалением: действие необратимо.`;
      $('mediaBackupGCApply').disabled=false;
    }catch(error){say(error.message,true);}
  });
  $('mediaBackupGCApply').addEventListener('click',async()=>{
    if (!gcToken) return;
    const token=gcToken;gcToken=null;$('mediaBackupGCApply').disabled=true;
    try {
      const result=await post(`${url}/gc/apply`,{token});
      $('mediaBackupGCInfo').textContent=`Удалено ${number(result.files)} неиспользуемых блоков (${bytes(result.bytes)}).`;
      await refresh();
    }catch(error){say(error.message,true);}
  });
  $('mediaBackupRefresh').addEventListener('click',()=>refresh().catch(error=>say(error.message,true)));
  refresh().catch(error=>say(error.message,true));
  if (typeof window.setInterval==='function') window.setInterval(()=>{
    const settings=$('view-settings');
    if (settings && !settings.hidden) refresh().catch(error=>say(error.message,true));
  },5000);
})();
