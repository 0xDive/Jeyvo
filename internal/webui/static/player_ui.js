'use strict';
// Jeyvo full-page VOD viewer. Existing same-origin video/chat/markers APIs;
// no unsafe HTML from archived chat messages. Only live DVR may load pinned Hls.js.
(() => {
  const el = id => document.getElementById(id);
  const video = el('videoPlayer');
  const seekScale = 100000; // ~0.43-second precision even for 12-hour VODs
  const page = el('videoDialog');
  if (!video || !page) return;
  let routeRequest = 0;
  let currentRecord = null;
  let dvrMode = false;
  let dvrOffset = 0;
  let dvrRevision = 0;
  let dvrFollowLive = false;
  let dvrPollTimer = null;
  let dvrPolling = false;
  let dvrContinuous = false;
  let dvrStreamingPlayer = null;
  let dvrMediaRecoveries = 0;
  let dvrStreamingUnavailable = false;
  let dvrStreamingLoading = false;
  let dvrHLSLoad = null;
  let dvrLiveWindowEnd = 0;
  let resumeLastSaved = 0;
  let session = 0;
  let markers = [];
  let chat = [];
  let chatTime = -1;
  let lastRequestedTime = -Infinity;
  let lastRenderedSecond = -1;
  let requestSerial = 0;
  let lastWindow = null;
  let followChat = true;
  let summary = null;
  let chatVisibilityChosen = false;
  let activeURL = '';
  let pendingSeek = 0;
  let seekIntent = null;
  let playbackInfo = null;
  let captureTimeline = null;
  let capturePassport = null;
  let autoSyncPreference = true;
  let lastAutoSyncReady = false;
  let browserDurationBefore = 0;
  let playbackFault = false;
  let playbackIssueReported = false;
  let selectedQuality = 'original';
  let continueAfterSwitch = false;
  let searchText = '';
  let searchOffset = 0;
  let searchHasMore = false;
  let searchMessages = [];
  let searchSerial = 0;
  let searchTimer = null;
  let chatOffset = 0;
  let syncChanges = 0;
  let syncSaveTimer = null;
  let queuedSyncSave = null;
  let syncSaveChain = Promise.resolve();
  let seekingPreview = false;
  let stageClickTimer = null;
  let thumbnailTimer = null;
  let thumbnailSheetTimer = null;
  let thumbnailSheet = null;
  let thumbnailSheetImage = null;
  let thumbnailSlot = '';
  const thumbnailUnavailable = new Set();
  let emoteRevision = 0;
  let renderedRevision = -1;
  const emotes = new Map();
  const badgeArtwork = new Map();
  let badgeImageFailures = 0;
  const toggles = { '7tv': el('playerEmote7TV'), bttv: el('playerEmoteBTTV'), ffz: el('playerEmoteFFZ') };
  const chatPrefsKey = 'jeyvo.chat.preferences.v1';
  const defaultChatPrefs = Object.freeze({badges:true, colors:true, timestamps:true, timeMode:'wall', fontSize:13, providers:{'7tv':true,bttv:true,ffz:true}});
  function readChatPrefs() {
    try {
      const saved = JSON.parse(localStorage.getItem(chatPrefsKey) || '{}');
      const options = saved && typeof saved === 'object' ? saved : {};
      return {
        badges: options.badges !== false,
        colors: options.colors !== false,
        timestamps: options.timestamps !== false,
        timeMode: options.timeMode === 'video' ? 'video' : 'wall',
        fontSize: [12,13,14,15].includes(options.fontSize) ? options.fontSize : 13,
        providers: Object.fromEntries(['7tv','bttv','ffz'].map(key => [key, options.providers?.[key] !== false]))
      };
    } catch (_) { return {...defaultChatPrefs, providers:{...defaultChatPrefs.providers}}; }
  }
  let chatPrefs = readChatPrefs();
  function applyChatPrefs(redraw = true) {
    el('playerChatShowBadges').checked = chatPrefs.badges;
    el('playerChatShowColors').checked = chatPrefs.colors;
    el('playerChatShowTimestamps').checked = chatPrefs.timestamps;
    el('playerChatTimeMode').value = chatPrefs.timeMode;
    el('playerChatTimeMode').disabled = !chatPrefs.timestamps;
    el('playerChatFontSize').value = String(chatPrefs.fontSize);
    for (const [name, box] of Object.entries(toggles)) box.checked = chatPrefs.providers[name];
    el('playerChatMessages').style.setProperty('--jv-chat-font-size', chatPrefs.fontSize + 'px');
    el('playerChatMessages').classList.toggle('no-timestamps', !chatPrefs.timestamps);
    if (!redraw) return;
    ++emoteRevision;
    if (searchText) renderSearchRows();
    else if (chat.length) renderChat(true);
  }
  function saveChatPrefs() {
    try { localStorage.setItem(chatPrefsKey, JSON.stringify(chatPrefs)); } catch (_) { /* Read-only browsers still render the selected settings. */ }
    applyChatPrefs();
  }
  function setChatSettingsOpen(open, restoreFocus = false) {
    el('playerChatSettingsMenu').hidden = !open;
    el('playerChatSettingsToggle').setAttribute('aria-expanded', String(open));
    if (open) {
      setChatSearchOpen(false);
      el('playerChatSettingsClose').focus({preventScroll:true});
    } else if (restoreFocus) el('playerChatSettingsToggle').focus({preventScroll:true});
  }
  function setChatSearchOpen(open) {
    el('playerChatSearchPanel').hidden = !open;
    el('playerChatSearchToggle').setAttribute('aria-expanded', String(open));
    if (open) {
      el('playerChatSettingsMenu').hidden = true;
      el('playerChatSettingsToggle').setAttribute('aria-expanded', 'false');
      el('playerChatSearch').focus({preventScroll:true});
    } else if (el('playerChatSearch').value) {
      el('playerChatSearch').value = '';
      el('playerChatSearch').dispatchEvent(new Event('input'));
    }
  }
  function chatDisplayTime(message) {
    if (chatPrefs.timeMode === 'wall' && message.timestamp) {
      const at = new Date(message.timestamp);
      if (Number.isFinite(at.getTime()) && at.getFullYear() >= 2020) {
        return at.toLocaleTimeString('ru-RU', {hour:'2-digit', minute:'2-digit', second:'2-digit'});
      }
    }
    return clock(videoAtChatTime(message.at_seconds));
  }
  const enabled = provider => provider === 'twitch' || (toggles[provider] && toggles[provider].checked);
  const n = value => Number.isFinite(Number(value)) ? Math.max(0, Number(value)) : 0;
  const clock = seconds => {
    seconds = Math.floor(n(seconds));
    const h = Math.floor(seconds / 3600), m = Math.floor(seconds % 3600 / 60), s = seconds % 60;
    return (h ? String(h) + ':' : '') + String(m).padStart(h ? 2 : 1, '0') + ':' + String(s).padStart(2, '0');
  };
  function recordURL(id) { return '/api/recordings/' + encodeURIComponent(id); }
  function recordLooksRecovered(rec) {
    const mainPath = String(rec?.files?.[0]?.path || '');
    return /(?: - repaired|_repaired)\.(mp4|mov)$/i.test(mainPath) || (Array.isArray(rec?.source_files) && rec.source_files.length > 0);
  }
  function reportPlaybackIssue(kind) {
    if (!currentRecord || playbackIssueReported || selectedQuality !== 'original') return;
    playbackIssueReported = true;
    // The server stores a diagnostic and queues actual random-seek decoding;
    // browser errors alone must not mark an MP4 as irreparably corrupt.
    void api(recordURL(currentRecord.id)+'/playback-issue','POST',{kind}).catch(()=>{});
  }
  function validImage(provider, id) {
    if (provider === '7tv') return /^(?:[0-9a-f]{24}|[0-9a-hjkmnp-tv-z]{26})$/i.test(id);
    if (provider === 'bttv') return /^[0-9a-f]{24}$/i.test(id);
    return ['ffz', 'twitch'].includes(provider) && /^[0-9]{1,16}$/.test(id);
  }
  // Chat event timestamps are measured from capture start, which can differ
  // from the timestamp of the first surviving frame of the local video.
  const chatAtVideoTime = () => n(video.currentTime) + (typeof dvrOffset === 'number' ? dvrOffset : 0) + chatOffset + (typeof autoChatShift === 'function' ? autoChatShift(n(video.currentTime)) : 0);
  const videoAtChatTime = second => Math.max(0, n(second) - (typeof dvrOffset === 'number' ? dvrOffset : 0) - chatOffset - (typeof autoVideoShift === 'function' ? autoVideoShift(n(second) - chatOffset) : 0));
  function autoSyncEligible() {
    if (!captureTimeline?.auto_sync || selectedQuality !== 'original' || !window.JeyvoTimelineMath) return false;
    if (dvrMode) return dvrContinuous && Array.isArray(captureTimeline.anchors) && captureTimeline.anchors.length > 0;
    if (playbackInfo?.metadata_disagreement) return false;
    const file = fileLength(), captured = n(captureTimeline.duration_seconds);
    // A repaired/remuxed timeline can differ from the captured segment clock.
    // Never use the index as evidence of where frames are until duration is
    // known and it actually agrees with the segment timeline.
    return file > 0 && captured > 0 && Math.abs(file - captured) <= Math.max(6, captured * .03);
  }
  function autoSyncReady() { return autoSyncPreference && autoSyncEligible(); }
  function refreshAutoSyncState() {
    const now = autoSyncReady();
    if (now === lastAutoSyncReady) return;
    lastAutoSyncReady = now;
    updateSyncUI();
    renderPeaks();drawActivity();
    lastRequestedTime = -Infinity;
    void refreshWindow(true);
  }
  function autoChatShift(seconds) {
    return autoSyncReady() ? window.JeyvoTimelineMath.offsetAt(captureTimeline.anchors, seconds+dvrOffset) : 0;
  }
  function autoVideoShift(chatSeconds) {
    return autoSyncReady() ? chatSeconds - window.JeyvoTimelineMath.videoAtChat(captureTimeline.anchors, chatSeconds) : 0;
  }
  function updateAutoSyncUI() {
    const checkbox = el('playerAutoSync');
    const supported = Boolean(captureTimeline?.auto_sync && captureTimeline?.anchors?.length);
    checkbox.disabled = !autoSyncEligible();
    checkbox.checked = autoSyncEligible() && autoSyncPreference;
    const coverage = Math.round(100 * n(captureTimeline?.program_date_coverage));
    const status = el('playerAutoSyncStatus');
    if (!captureTimeline?.available) status.textContent = 'Нет карты HLS: работает ручная поправка (старые записи поддерживаются).';
    else if (!supported) status.textContent = captureTimeline.note || 'Нет надёжных временных меток HLS. Автоматика отключена.';
    else if (selectedQuality !== 'original') status.textContent = 'Для перекодированных версий синхронизация HLS отключена: их таймлайн может отличаться.';
    else if (!autoSyncReady() && autoSyncPreference) status.textContent = !fileLength() ? 'Ожидаем метаданные видео для проверки карты HLS.' : 'Длительность файла отличается от захвата или MP4 имеет ошибочные метаданные. Автоматика отключена.';
    else status.textContent = 'Временные метки: ' + coverage + '% · ' + (autoSyncPreference ? 'автоматическая поправка активна' : 'выбрана ручная синхронизация');
  }
  const browserLength = () => Number.isFinite(video.duration) && video.duration > 0 ? video.duration : 0;
  // Sliding HLS live windows have a moving earliest seekable point. Using
  // a fixed zero-based slider would make rewinding into evicted buffers fail.
  function dvrSeekBounds(){
    if(!dvrContinuous || !video.seekable?.length)return null;
    try{return {start:video.seekable.start(0),end:video.seekable.end(video.seekable.length-1)};}
    catch(_){return null;}
  }
  const dvrRangeStart=()=>dvrSeekBounds()?.start||0;
  function fileLength() {
    if(dvrContinuous)return dvrSeekBounds()?.end||dvrLiveWindowEnd||0;
    // The browser's own media timeline is the only timeline it can seek.
    // FFprobe is independent diagnostic data, not an override that can make
    // the seek slider longer than the playable video after a few seeks.
    const native = browserLength();
    if (native > 0) return native;
    if (selectedQuality === 'original') return n(playbackInfo?.metadata_seconds) ||
      (currentRecord?.verification?.status === 'verified' ? n(currentRecord.verification.duration_seconds) : 0);
    return 0;
  }
  function preferredLength() {
    if(dvrContinuous){const range=dvrSeekBounds();return range?.end||dvrLiveWindowEnd||0;}
    return dvrMode ? fileLength() || browserLength() : fileLength() || browserLength() || n(currentRecord?.duration_seconds);
  }
  function significantDifference(a, b) {
    return a > 0 && b > 0 && Math.abs(a - b) > Math.max(15, Math.max(a,b)*0.05);
  }
  function knownPlayableDuration() {
    // Unlike capture/chat duration this always refers to the local media.
    return fileLength();
  }
  function chatMomentPlayable(second) {
    const media = knownPlayableDuration();
    const at = videoAtChatTime(second);
    return media > 0 && Number.isFinite(at) && at >= dvrRangeStart() && at <= media + 0.5;
  }
  function seekToChatMoment(second) {
    if (!chatMomentPlayable(second)) {
      const status = el('playerPageStatus');
      status.textContent = 'Этот таймкод чата пока нельзя сопоставить с доступным видео. Открой синхронизацию чата и настрой смещение вручную.';
      status.hidden = false;
      el('playerChatSync').open = true;
      return;
    }
    el('playerPageStatus').hidden = true;
    seek(videoAtChatTime(second));
  }
  function updateChatCoverage() {
    const notice = el('playerChatCoverage');
    const align = el('playerAlignChat');
    const first = Number(summary?.first_message_seconds);
    const file = knownPlayableDuration();
    const count = Number(summary?.total_messages) || 0;
    align.disabled = !currentRecord || !count || !Number.isFinite(first) || first < 0;
    if (dvrMode || !count || !file || autoSyncReady() || chatMomentPlayable(first)) {
      notice.hidden = true;
      return;
    }
    notice.hidden = false;
    notice.textContent = 'Первое сообщение архива: ' + clock(first) + ' от начала захвата. Видео: ' + clock(file) + '. Временные шкалы не совпадают; требуется ручная привязка, автоматическая перемотка к этим сообщениям отключена.';
  }
  function updateMediaStatus(extra = '') {
    if (!currentRecord) return;
    const file = fileLength(), browser = browserLength();
    const captured = n(playbackInfo?.captured_seconds) || n(currentRecord.duration_seconds);
    const chatLast = summary?.available ? n(summary.last_message_seconds) : 0;
    const repaired = recordLooksRecovered(currentRecord) && currentRecord?.verification?.status === 'verified';
    const hardError = playbackFault || currentRecord?.verification?.status === 'failed';
    const parts = [file ? 'Файл: '+clock(file) + (n(playbackInfo?.metadata_seconds) && selectedQuality==='original' && !significantDifference(file,n(playbackInfo.metadata_seconds)) ? ' (FFprobe)' : ' (браузер)') : browser ? 'Браузер: '+clock(browser) : 'Длительность файла уточняется'];
    if (captured) parts.push((repaired ? 'Исходный захват' : 'Захват') + ': ' + clock(captured));
    if (chatLast) parts.push('Последнее сообщение: '+clock(chatLast));
    el('playerMediaLengths').textContent = parts.join(' · ');
    const warnings = [];
    if (playbackInfo?.metadata_disagreement && selectedQuality==='original') warnings.push('В MP4 расходятся длительности контейнера и видеодорожки.');
    if (!dvrMode && file && significantDifference(file,captured) && selectedQuality==='original') warnings.push('Длительность MP4 отличается от времени захвата. Это может быть пропущенный фрагмент эфира, а не повреждение файла.');
    if (!dvrMode && file && chatLast && chatLast > file+Math.max(30,file*.05) && selectedQuality==='original') warnings.push(repaired ? 'Архив чата длиннее восстановленного видеофайла. Это не означает, что текущий MP4 повреждён, но часть сообщений может относиться к утраченному фрагменту.' : 'Архив чата длиннее доступной временной шкалы файла. Это не доказывает, что видео сохранилось полностью.');
    if (selectedQuality==='original' && n(playbackInfo?.metadata_seconds) && browser && significantDifference(n(playbackInfo.metadata_seconds),browser)) warnings.push('Длительность браузера '+clock(browser)+' отличается от FFprobe '+clock(n(playbackInfo.metadata_seconds))+'. Метаданные MP4 нестабильны; перемотка может работать неправильно.');
    if (captureTimeline?.gap_count) warnings.push('Карта HLS: ' + captureTimeline.gap_count + ' разрывов или рекламных пауз. Потерянные кадры не восстанавливаются.');
    if (n(capturePassport?.missing_segments)>0) warnings.push('Журнал записи: потеряно сегментов HLS — '+n(capturePassport.missing_segments)+'.');
    if (n(capturePassport?.damaged_intervals)>0) warnings.push('Карта качества: обнаружено повреждённых интервалов — '+n(capturePassport.damaged_intervals)+'.');
    if (playbackFault) warnings.push('Браузер не смог прочитать кадры этой записи. Проверь файл и открой способы восстановления.');
    if (extra) warnings.push(extra);
    const message = warnings.join(' ');
    const warning = el('playerTimelineWarning');
    el('playerTimelineWarningText').textContent = message;
    warning.hidden = !message;
    const diagnostics = el('playerDiagnostics');
    const wasError = diagnostics.classList.contains('has-error');
    const hasIndexedGaps = n(captureTimeline?.gap_count) > 0 || n(capturePassport?.missing_segments) > 0 || n(capturePassport?.damaged_intervals)>0;
    // A healthy recording must not display a big diagnostic row below the
    // title. The HLS map remains accessible only if there are real gaps.
    diagnostics.hidden = !(hardError || playbackInfo?.metadata_disagreement || hasIndexedGaps);
    diagnostics.classList.toggle('has-error', Boolean(hardError));
    diagnostics.classList.toggle('has-issue', Boolean(message && !hardError));
    el('playerDiagnosticSummary').textContent = hardError ? 'Проблема воспроизведения — открыть диагностику' : hasIndexedGaps ? 'Разрывы HLS — подробности' : 'Данные файла и захвата';
    if (hardError && !wasError) diagnostics.open = true;
    const canRepair = Boolean(hardError && selectedQuality === 'original' && ['done','incomplete','stopped'].includes(currentRecord.status));
    el('playerRepairCopy').hidden = !canRepair;
    el('playerRepairCopy').textContent = 'Открыть диагностику записи';
    updateChatCoverage();
    // Warnings about capture/chat clocks are not evidence of a broken MP4.
  }
  function updateControls() {
    const length = preferredLength();
    const at = n(video.currentTime);
    const first = dvrRangeStart();
    if (!seekingPreview) el('playerSeek').value = length > first ? String(Math.round(Math.min(1, Math.max(0,(at-first)/(length-first))) * seekScale)) : '0';
    el('playerClock').textContent = clock(at+dvrOffset) + ' / ' + (length ? clock(length+dvrOffset) : '—');
    el('playerPlay').dataset.playing = String(!video.paused);
    el('playerPlay').setAttribute('aria-label', video.paused ? 'Воспроизвести' : 'Пауза');
    el('playerBigPlay').hidden = !video.paused;
    const muted = video.muted || video.volume === 0;
    el('playerMute').dataset.muted = String(muted);
    el('playerMute').setAttribute('aria-label', muted ? 'Включить звук' : 'Выключить звук');
    el('playerVolume').value = String(video.volume);
  }
  function syncOffsetText(seconds) {
    return (seconds > 0 ? '+' : seconds < 0 ? '−' : '') + clock(Math.abs(seconds));
  }
  function updateSyncUI() {
    el('playerSyncOffset').value = String(chatOffset);
    el('playerSyncOffsetLabel').textContent = chatOffset ? syncOffsetText(chatOffset) : '0 сек';
    el('playerChatMode').textContent = (autoSyncReady() ? 'HLS авто' : 'Ручная синхронизация') + (chatOffset ? ' · ' + syncOffsetText(chatOffset) : '');
    updateAutoSyncUI();
    el('playerSyncNotice').textContent = n(currentRecord?.missing_segments) > 0
      ? 'Есть пропущенные HLS-сегменты. Смещение чата можно корректировать, но одним числом нельзя устранить скачки времени внутри видео.'
      : chatOffset ? 'Смещение чата вручную: ' + syncOffsetText(chatOffset) + '. Оригинальные таймкоды JSONL не изменены.'
        : 'Архив чата привязан ко времени начала захвата. При расхождении с видео настрой поправку в панели чата.';
  }
  function flushChatSyncSave() {
    if (!queuedSyncSave) return;
    const next = queuedSyncSave;
    queuedSyncSave = null;
    clearTimeout(syncSaveTimer);
    syncSaveTimer = null;
    // Serialize writes, so network reordering cannot overwrite a later value.
    syncSaveChain = syncSaveChain.catch(() => {}).then(async () => {
      try {
        await api(recordURL(next.id) + '/chat/sync', 'POST', {offset_seconds: next.offset});
        if (currentRecord?.id === next.id && chatOffset === next.offset)
          el('playerSyncSaveStatus').textContent = 'Поправка сохранена для этой записи';
      } catch (error) {
        if (currentRecord?.id === next.id && chatOffset === next.offset)
          el('playerSyncSaveStatus').textContent = 'Не удалось сохранить: ' + String(error.message || error);
      }
    });
  }
  function setChatOffset(seconds, persist = true) {
    if (!currentRecord || !Number.isInteger(seconds) || Math.abs(seconds) > 21600) return;
    ++syncChanges;
    chatOffset = seconds;
    emoteRevision++;
    updateSyncUI();
    if (persist) {
      el('playerSyncSaveStatus').textContent = 'Сохраняем поправку…';
      queuedSyncSave = {id: currentRecord.id, offset: seconds};
      clearTimeout(syncSaveTimer);
      syncSaveTimer = setTimeout(flushChatSyncSave, 350);
    }
    lastRequestedTime = -Infinity;
    lastRenderedSecond = -1;
    void refreshWindow(true);
    renderPeaks();
    drawActivity();
    updateChatCoverage();
  }
  async function loadChatSync(id, run) {
    const changeSerial = syncChanges;
    try {
      const response = await api(recordURL(id) + '/chat/sync');
      if (run !== session || currentRecord?.id !== id || changeSerial !== syncChanges) return;
      if (Number.isInteger(response.offset_seconds) && Math.abs(response.offset_seconds) <= 21600) {
        chatOffset = response.offset_seconds;
        emoteRevision++;
        updateSyncUI();
        renderPeaks();
        drawActivity();
        el('playerSyncSaveStatus').textContent = chatOffset ? 'Сохранённая поправка для этой записи' : 'Исходные таймкоды захвата';
      }
    } catch (error) {
      if (run === session && currentRecord?.id === id && changeSerial === syncChanges)
        el('playerSyncSaveStatus').textContent = 'Поправка недоступна: ' + String(error.message || error);
    }
    if (run === session && currentRecord?.id === id) void refreshWindow(true);
  }
  function seek(seconds) {
    seconds = n(seconds);
    if (dvrMode && seconds < browserLength()-12) dvrFollowLive = false;
    if (!currentRecord) return;
    const length = preferredLength();
    seconds = Math.max(dvrRangeStart(), seconds);
    if (length) seconds = Math.min(seconds, Math.max(dvrRangeStart(), length - 0.05));
    if (video.readyState < 1) { pendingSeek = seconds; return; }
    seekIntent = seconds;
    try { video.currentTime = seconds; } catch (_) { pendingSeek = seconds; }
    lastRequestedTime = -Infinity;
    if (searchText) {
      searchText = '';
      ++searchSerial;
      searchMessages=[];
      el('playerChatSearch').value='';
      el('playerChatSearchClear').hidden=true;
      el('playerChatSearchMore').hidden=true;
    }
    // Chat seeks use the time that the browser actually accepted, not the
    // requested position (which may be clamped by an invalid MP4 timeline).
    void refreshWindow(true);
    updateControls();
  }
  function showVideoError(text) {
    el('playerVideoError').textContent = text;
    el('playerVideoError').hidden = !text;
  }
  function resetChat() {
    closeAuthor();
    chatOffset = 0;
    captureTimeline = null;
    autoSyncPreference = true;
    lastAutoSyncReady = false;
    capturePassport = null;
    el('playerGapPanel').hidden = true;
    el('playerGapTicks').hidden = true;
    el('playerGapTicks').replaceChildren();
    el('playerGapList').replaceChildren();
    ++syncChanges;
    updateSyncUI();
    el('playerSyncSaveStatus').textContent = 'Загружаем сохранённую поправку…';
    chat = [];
    summary = null;
    playbackInfo = null;
    chatTime = -1;
    lastRequestedTime = -Infinity;
    lastWindow = null;
    lastRenderedSecond = -1;
    emotes.clear();
    badgeArtwork.clear();
    badgeImageFailures = 0;
    el('playerChatBadgeStatus').textContent='Загружаем официальные значки Twitch…';
    emoteRevision++;
    renderedRevision = -1;
    el('playerChatMessages').replaceChildren();
    clearTimeout(searchTimer);
    searchSerial++;
    searchText = '';
    searchMessages = [];
    searchOffset = 0;
    searchHasMore = false;
    el('playerChatSearch').value = '';
    el('playerChatSearchPanel').hidden = true;
    el('playerChatSearchToggle').setAttribute('aria-expanded','false');
    el('playerChatSettingsMenu').hidden = true;
    el('playerChatSettingsToggle').setAttribute('aria-expanded','false');
    el('playerChatSearchClear').hidden = true;
    el('playerChatSearchMore').hidden = true;
    el('playerChatCount').textContent = 'Нет сообщений';
    el('playerActivityChart').hidden = true;
    el('playerActivityTotal').textContent = '—';
    el('playerEmoteStatus').textContent = 'Загрузка…';
    el('playerActivityPeaks').replaceChildren();
    el('playerActivityNote').textContent = 'Сообщения в минуту';
    drawActivity();
  }
  function textPlaceholder(value) {
    const row = document.createElement('p');
    row.className = 'jv-player-chat-placeholder';
    row.textContent = value;
    el('playerChatMessages').replaceChildren(row);
  }
  // Follow is a viewport state, not a permanent toggle. Reading older
  // messages suspends following; returning to the last rendered message
  // resumes it automatically (including scrollbar, touch and keyboard).
  const chatBottomTolerance = 28;
  function chatIsAtBottom(list = el('playerChatMessages')) {
    return list.scrollHeight - list.clientHeight - list.scrollTop <= chatBottomTolerance;
  }
  function activateChatFollow(next) {
    if (followChat === next) return;
    followChat = next;
    el('playerChatFollow').setAttribute('aria-pressed', String(next));
    el('playerChatFollow').setAttribute('aria-label', next ? 'Автопрокрутка включена' : 'Автопрокрутка выключена — перейти к текущему сообщению');
    el('playerChatFollow').title = next ? 'Автопрокрутка включена' : 'Перейти к текущему сообщению';
    if (next) { renderChat(true); followLatest(); }
  }
  function followLatest() {
    const list = el('playerChatMessages');
    list.scrollTop = list.scrollHeight;
  }
  function createEmoteImage(entry, code) {
    if (!entry || !enabled(entry.provider) || !validImage(entry.provider, entry.id)) return null;
    const img = document.createElement('img');
    img.className = 'jv-player-emote';
    img.src = '/api/emotes/' + entry.provider + '/' + entry.id;
    img.alt = code;
    img.title = code + ' · ' + entry.provider.toUpperCase();
    img.loading = 'lazy';
    img.decoding = 'async';
    img.addEventListener('error', () => { img.replaceWith(document.createTextNode(code)); }, {once: true});
    return img;
  }
  function messageTextNode(message) {
    const box = document.createElement('span');
    box.className = 'jv-player-chat-text';
    const native = new Map();
    for (const item of Array.isArray(message.twitch_emotes) ? message.twitch_emotes : []) {
      if (typeof item.code === 'string' && typeof item.id === 'string' && validImage('twitch', item.id)) {
        native.set(item.code, {provider: 'twitch', id: item.id});
      }
    }
    const text = String(message.text || '');
    // Preserve original spacing and punctuation. We only replace entire
    // tokens, not substrings of names, URLs or untrusted markup.
    for (const token of text.split(/(\s+)/u)) {
      if (!token) continue;
      const exact = native.get(token) || emotes.get(token);
      let item = exact ? createEmoteImage(exact, token) : null;
      if (!item && token.length > 1 && !token.includes('://')) {
        // Emotes may be wrapped in brackets, quotes, or punctuation; require
        // an exact known code after trimming, never match a word fragment.
        const prefix = token.match(/^[\(\[\{"'«“]+/u)?.[0] || '';
        const suffix = token.match(/[\)\]\}"'»”.,!?;:]+$/u)?.[0] || '';
        const code = token.slice(prefix.length, token.length - suffix.length);
        if (code && code !== token) {
          item = createEmoteImage(native.get(code) || emotes.get(code), code);
          if (item) { box.append(document.createTextNode(prefix), item, document.createTextNode(suffix)); continue; }
        }
      }
      box.append(item || document.createTextNode(token));
    }
    return box;
  }
  // Keep the replay (and any search results) intact behind the author panel.
  let authorView = null;
  function closeAuthor(restoreFocus = false) {
    if (!authorView) return;
    const source = authorView.source;
    authorView = null;
    el('chatAuthor').hidden = true;
    el('chatAuthorRows').replaceChildren();
    for (const node of el('playerChatPanel').children) node.inert = false;
    if (restoreFocus) (source.isConnected ? source : el('playerChatMessages')).focus({preventScroll:true});
  }
  async function loadAuthor(view, pageIndex) {
    const offset = view.offsets[pageIndex];
    const list = el('chatAuthorRows');
    const status = el('chatAuthorStatus');
    const prev = el('chatAuthorPrev'), next = el('chatAuthorNext');
    prev.disabled = next.disabled = true;
    status.textContent = 'Загрузка…';
    try {
      const url = recordURL(view.id) + '/chat?author=' + encodeURIComponent(view.name) + '&offset=' + offset + '&limit=80';
      const page = await api(url);
      if (authorView !== view) return;
      const messages = page.messages || [];
      view.index = pageIndex;
      view.offsets.length = pageIndex + 1;
      if (page.has_more && Number.isSafeInteger(page.next_offset) && page.next_offset > offset)
        view.offsets.push(page.next_offset);
      list.replaceChildren(...messages.map(m => makeChatRow(m, null, true)));
      list.scrollTop = 0;
      prev.disabled = pageIndex === 0;
      next.disabled = view.offsets.length === pageIndex + 1;
      status.textContent = view.offsets.length === 1 ? 'Сообщений: ' + messages.length : 'Страница ' + (pageIndex + 1);
      if (!messages.length) list.textContent = next.disabled ? 'Сообщений нет' : 'На этом участке сообщений нет. Перейдите дальше.';
    } catch (err) {
      if (authorView !== view) return;
      status.textContent = 'Ошибка загрузки';
      prev.disabled = view.index < 1;
      next.disabled = view.index + 1 >= view.offsets.length;
      if (view.index < 0) list.textContent = String(err.message || err);
    }
  }
  function showAuthor(name, source) {
    if (!currentRecord || !name) return;
    authorView = {name, source, id:currentRecord.id, offsets:[0], index:-1};
    const panel = el('chatAuthor');
    el('chatAuthorName').textContent = name;
    el('chatAuthorRows').style.setProperty('--jv-chat-font-size', chatPrefs.fontSize + 'px');
    panel.hidden = false;
    for (const node of el('playerChatPanel').children) node.inert = node !== panel;
    el('chatAuthorBack').focus({preventScroll:true});
    void loadAuthor(authorView, 0);
  }
  el('chatAuthorBack').addEventListener('click', () => closeAuthor(true));
  el('chatAuthorPrev').addEventListener('click', () => loadAuthor(authorView, authorView.index - 1));
  el('chatAuthorNext').addEventListener('click', () => loadAuthor(authorView, authorView.index + 1));

  function makeChatRow(m, currentSecond, inHistory = false) {
    const row = document.createElement('div');
    row.className = 'jv-player-chat-row';
    row.classList.toggle('no-timestamp', !inHistory && !chatPrefs.timestamps);
    if (currentSecond != null && n(m.at_seconds) >= currentSecond - 5) row.classList.add('is-current');
    const timestamp = document.createElement('button');
    timestamp.type = 'button';
    timestamp.className = 'jv-player-chat-timestamp';
    timestamp.textContent = chatDisplayTime(m);
    timestamp.title = 'Перейти к сообщению · оригинальный таймкод чата ' + clock(m.at_seconds);
    timestamp.addEventListener('click', () => {
      if (inHistory) {
        closeAuthor();
        if (chatMomentPlayable(m.at_seconds)) {
          setChatSearchOpen(false);
          activateChatFollow(true);
        }
      }
      seekToChatMoment(m.at_seconds);
    });
    const body = document.createElement('span');
    body.className = 'jv-player-chat-body';
    // The reply preview belongs above the *whole* message header. Badges
    // must sit immediately next to the actual author's nickname, never at
    // the start of the reply preview.
    const messageLine = document.createElement('span');
    messageLine.className = 'jv-player-chat-message-line';
    const badgeNames = {
      broadcaster:['СТРИМЕР','Владелец канала'], moderator:['MOD','Модератор'],
      vip:['VIP','VIP зритель'], subscriber:['SUB','Подписчик'], founder:['1ST','Основатель'],
      staff:['STAFF','Сотрудник Twitch'], admin:['ADMIN','Администратор Twitch'],
      global_mod:['GMOD','Глобальный модератор'], partner:['✓','Партнёр Twitch'],
      turbo:['TURBO','Twitch Turbo'], premium:['PRIME','Prime Gaming'],
      bits:['BITS','Поддержка Bits'], 'artist-badge':['ART','Художник смайликов'],
      'sub-gifter':['GIFT','Подаренные подписки'], 'sub-gift-leader':['GIFT','Лидер подаренных подписок'],
      'bits-leader':['BITS','Лидер по Bits'], 'bits-charity':['CHARITY','Поддержка благотворительности'],
      moments:['MOM','Моменты Twitch'], predictions:['PRED','Прогнозы Twitch'],
      'hype-train':['HYPE','Hype Train'], glitchcon2020:['GLITCH','GlitchCon'], 'clip-champ':['CLIP','Чемпион клипов']
    };
    const badges = chatPrefs.badges && Array.isArray(m.badges) ? m.badges.slice(0,12) : [];
    const shown = new Set();
    for (const badge of badges) {
      const name = typeof badge?.name === 'string' ? badge.name : '';
      const version = typeof badge?.version === 'string' ? badge.version : '';
      if (!/^[a-z0-9_-]{1,32}$/.test(name) || !/^[a-zA-Z0-9_-]{1,24}$/.test(version) || shown.has(name)) continue;
      shown.add(name);
      const display = badgeNames[name] || [name.toUpperCase().slice(0,8), name.replaceAll('-', ' ')];
      const artwork = badgeArtwork.get(name + '/' + version);
      if (!artwork || !/^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/.test(artwork.image_id)) {
        // Do not invent a Twitch image or draw a misleading role glyph.
        // Legacy messages remain accessible by name to screen readers.
        const spoken = document.createElement('span');
        spoken.className = 'sr-only';
        spoken.textContent = display[1] + '. ';
        messageLine.append(spoken);
        continue;
      }
      const img = document.createElement('img');
      img.className = 'jv-player-chat-badge-image';
      img.alt = display[1];
      img.title = artwork.title || display[1];
      img.width = 18;
      img.height = 18;
      img.loading = 'eager';
      img.decoding = 'async';
      img.src = '/api/badges/' + artwork.image_id;
      img.addEventListener('error', () => {
        img.remove();
        if (++badgeImageFailures === 1) {
          el('playerChatBadgeStatus').textContent = 'Изображения бейджей Twitch не загрузились. Проверь подключение Twitch и доступность CDN; поддельные значки не показываются.';
        }
      }, {once:true});
      messageLine.append(img);
    }
    const user = document.createElement(inHistory || !m.user ? 'strong' : 'button');
    user.className = 'jv-player-chat-user';
    if (user.tagName === 'BUTTON') {
      user.type = 'button';
      user.title = 'Все сообщения ' + m.user;
      user.setAttribute('aria-label', user.title);
      user.addEventListener('click', () => showAuthor(m.user, user));
    }
    user.textContent = String(m.user || 'Viewer') + ':';
    if (chatPrefs.colors && typeof m.color === 'string' && /^#[0-9a-fA-F]{6}$/.test(m.color)) user.style.color = m.color;
    if (typeof m.reply_to_user === 'string' && m.reply_to_user.length <= 80 && m.reply_to_user) {
      const reply = document.createElement('span');
      reply.className = 'jv-player-chat-reply';
      const target = document.createElement('strong');
      target.textContent = '↳ ' + m.reply_to_user;
      reply.append(target);
      if (typeof m.reply_to_text === 'string' && m.reply_to_text) {
        const fragment = document.createElement('span');
        fragment.textContent = ' · ' + m.reply_to_text.slice(0,160);
        reply.append(fragment);
      }
      body.append(reply);
    }
    messageLine.append(user, messageTextNode(m));
    body.append(messageLine);
    row.append(timestamp, body);
    return row;
  }
  function renderSearchRows() {
    if (!searchText) return renderChat();
    const list = el('playerChatMessages');
    const frag = document.createDocumentFragment();
    for (const msg of searchMessages.slice(-120)) frag.append(makeChatRow(msg, null));
    if (!searchMessages.length) {
      textPlaceholder('Совпадений нет на просмотренном участке архива.');
    } else list.replaceChildren(frag);
    el('playerChatCount').textContent = 'Поиск: ' + searchMessages.length + ' сообщений';
    el('playerChatSearchMore').hidden = !searchHasMore;
  }
  async function loadSearchPage(reset = false) {
    if (!currentRecord || !searchText) return;
    const id=currentRecord.id, run=session, serial=++searchSerial;
    if (reset) {searchOffset=0;searchHasMore=false;searchMessages=[];textPlaceholder('Ищем сообщения…');}
    try {
      const page = await api(recordURL(id) + '/chat?offset=' + searchOffset + '&limit=80&q=' + encodeURIComponent(searchText));
      if (run!==session || currentRecord?.id!==id || serial!==searchSerial) return;
      searchMessages.push(...(Array.isArray(page.messages)?page.messages:[]));
      searchOffset = Number.isSafeInteger(page.next_offset) ? page.next_offset : searchOffset + 80;
      searchHasMore = Boolean(page.has_more);
      renderSearchRows();
    } catch (err) {
      if (run===session && serial===searchSerial) textPlaceholder('Поиск чата недоступен: ' + String(err.message||err));
    }
  }
  function renderChat(keepScroll = false) {
    if (searchText || (!followChat && !keepScroll)) return;
    const container = el('playerChatMessages');
    const previousScroll = container.scrollTop;
    if (!chat.length) {
      if (!summary && container.querySelector('.jv-player-chat-placeholder')) return;
      textPlaceholder(!summary ? 'Загрузка чата…' : summary.available
        ? 'В этом фрагменте эфира сообщений нет.' : 'Чат этой записи не сохранён.');
      return;
    }
    const currentSecond = chatAtVideoTime();
    const list = chat.filter(m => n(m.at_seconds) <= currentSecond + 0.3).slice(-85);
    if (!list.length) {
      textPlaceholder('Ожидаем первые сообщения…');
      return;
    }
    // Reuse existing rows while the video clock advances. Destroying all DOM
    // nodes once a second cancels lazy emote loads and makes the chat jump.
    const previous = new Map();
    if (renderedRevision === emoteRevision) {
      for (const node of container.children) {
        if (node.classList.contains('jv-player-chat-row')) previous.set(node.dataset.messageKey, node);
      }
    }
    const collisions = new Map();
    const desired = list.map(m => {
      const base = m.id ? 'id:' + m.id : JSON.stringify([m.at_seconds,m.timestamp,m.user,m.text]);
      const sequence = (collisions.get(base) || 0) + 1;
      collisions.set(base,sequence);
      const key = base + ':' + sequence;
      const row = previous.get(key) || makeChatRow(m, currentSecond);
      row.dataset.messageKey = key;
      row.classList.toggle('is-current', n(m.at_seconds) >= currentSecond - 5);
      return row;
    });
    for (let i=0;i<desired.length;i++) {
      if (container.children[i] !== desired[i]) container.insertBefore(desired[i],container.children[i] || null);
    }
    while (container.children.length > desired.length) container.lastElementChild.remove();
    renderedRevision = emoteRevision;
    if (followChat) followLatest();
    else if (keepScroll) container.scrollTop = previousScroll;
  }
  async function refreshWindow(force = false) {
    if (!currentRecord) return;
    const at = Math.max(0, chatAtVideoTime());
    if (!force && Math.abs(at - lastRequestedTime) < 17) return;
    const id = currentRecord.id, run = session;
    const serial = ++requestSerial;
    lastRequestedTime = at;
    try {
      const page = await api(recordURL(id) + '/chat/window?at=' + encodeURIComponent(at.toFixed(2)));
      if (run !== session || !currentRecord || currentRecord.id !== id || serial !== requestSerial) return;
      chat = Array.isArray(page.messages) ? page.messages : [];
      if (chat.length && !chatVisibilityChosen) setChatVisible(true);
      lastWindow = at;
      if (!searchText) el('playerChatCount').textContent = summary?.total_messages != null ? summary.total_messages.toLocaleString('ru-RU') + ' сообщений в архиве' : '';
      renderChat();
    } catch (err) {
      if (run === session && serial === requestSerial) textPlaceholder('Чат недоступен: ' + String(err.message || err));
    }
  }
  async function loadActivity(id, run) {
    try {
      const response = await api(recordURL(id) + '/chat/summary');
      if (run !== session) return;
      summary = response;
      updateMediaStatus();
      const total = Number(response.total_messages || 0);
      el('playerActivityChart').hidden = !total;
      el('playerActivityTotal').textContent = total ? total.toLocaleString('ru-RU') + ' сообщений' : 'Нет данных чата';
      el('playerActivityNote').textContent = response.bucket_seconds > 60 ? 'Сообщения за ' + Math.round(response.bucket_seconds/60) + ' мин' : 'Сообщения в минуту';
      drawActivity();
      renderPeaks();
      updateChatCoverage();
      if (!total && !chat.length && !searchText) {
        textPlaceholder('Чат этой записи не сохранён.');
        if (response.available === false && !dvrMode && !chatVisibilityChosen &&
            el('playerChatSettingsMenu').hidden && el('playerChatSearchPanel').hidden) {
          setChatVisible(false);
        }
      }
    } catch (_) {
      if (run === session) {
        el('playerActivityTotal').textContent = 'Нет данных';
        if (!chat.length && !searchText) textPlaceholder('Не удалось загрузить данные чата.');
        drawActivity();
      }
    }
  }
  async function loadPlaybackInfo(id, run) {
    try {
      const info = await api(recordURL(id) + '/playback-info');
      if (run !== session || currentRecord?.id !== id) return;
      playbackInfo = info;
      updateMediaStatus();
      updateControls();
      drawActivity();renderPeaks();
      updateSyncUI();renderCaptureTimeline();refreshAutoSyncState();
    } catch (_) {
      if (run === session) updateMediaStatus('FFprobe недоступен; длительность может уточняться при чтении файла.');
    }
  }
  async function loadEmotes(id, run, refresh = false) {
    try {
      const response = await api(recordURL(id) + '/emotes' + (refresh ? '?refresh=1' : ''));
      if (run !== session) return;
      const codes = new Map();
      // Global emotes are listed before channel emotes by the backend.
      for (const emote of Array.isArray(response.emotes) ? response.emotes : []) {
        if (validImage(emote.provider, String(emote.id)) && typeof emote.code === 'string' && emote.code.length < 101) {
          codes.set(emote.code, {provider: emote.provider, id: String(emote.id)});
        }
      }
      emotes.clear(); for (const [key, entry] of codes) emotes.set(key, entry);
      emoteRevision++;
      const states = {loaded:'канал', snapshot:'архив', empty:'канал пуст', none:'нет набора', unresolved:'ID не найден', unavailable:'ошибка загрузки'};
      const sources = ['7tv','bttv','ffz'].map(p => {
        const state = response.channel_status?.[p] || 'unavailable';
        const count = Number(response.channel_counts?.[p]) || 0;
        const global = Number(response.global_counts?.[p]) || 0;
        const channel = state === 'loaded' || state === 'snapshot' ? states[state] + ' ' + count : states[state];
        return p.toUpperCase() + ': ' + channel + (global ? ' + ' + global + ' общих' : '');
      });
      const username = typeof response.twitch_login === 'string' && response.twitch_login ? '@' + response.twitch_login + ' · ' : '';
      el('playerEmoteStatus').textContent = username + sources.join(' · ') + (response.snapshot ? ' · сохранённый набор' : '');
      el('playerEmoteStatus').title = typeof response.note === 'string' ? response.note : '';
      if (searchText) renderSearchRows();
      else if (chat.length) renderChat(true);
    } catch (_) { if (run === session) el('playerEmoteStatus').textContent = 'Не удалось получить смайлики для этого канала'; }
  }
  async function loadBadges(id, run) {
    try {
      const response = await api(recordURL(id) + '/badges');
      if (run !== session || currentRecord?.id !== id) return;
      badgeArtwork.clear();
      badgeImageFailures = 0;
      for (const entry of Array.isArray(response.badges) ? response.badges : []) {
        if (typeof entry?.name === 'string' && typeof entry.version === 'string' &&
            /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/.test(entry.image_id || '')) {
          badgeArtwork.set(entry.name + '/' + entry.version, entry);
        }
      }
      el('playerChatBadgeStatus').textContent = response.note || (badgeArtwork.size
        ? 'Twitch: загружен каталог ' + badgeArtwork.size + ' официальных бейджей.'
        : 'Каталог бейджей Twitch недоступен. Подключи Twitch EventSub или проверь сеть; поддельные значки не показываются.');
      emoteRevision++;
      if (searchText) renderSearchRows();
      else if (chat.length) renderChat(true);
    } catch (_) {
      if (run === session) el('playerChatBadgeStatus').textContent = 'Каталог Twitch недоступен: проверь сеть или Twitch EventSub. Неофициальные значки не используются.';
    }
  }
  async function loadVariants(id, run) {
    const select = el('playerQuality');
    select.replaceChildren(new Option('Исходное', 'original'));
    try {
      const response = await api(recordURL(id) + '/variants');
      if (run !== session) return;
      for (const item of Array.isArray(response.variants) ? response.variants : []) {
        if (!/^(source|1080|720|480|360)$/.test(item.quality)) continue;
        const title = item.quality === 'source' ? 'H.265 · исходное' : String(item.quality) + 'p';
        select.add(new Option(title, String(item.quality)));
      }
    } catch (_) { /* The original file remains playable. */ }
  }
  function renderPeaks() {
    const root = el('playerActivityPeaks');
    root.replaceChildren();
    const points = [...(summary?.activity || [])].filter(p => Number(p.messages)>0);
    const playable = points.filter(p => chatMomentPlayable(n(p.at_seconds)))
      .sort((a,b)=>Number(b.messages)-Number(a.messages)).slice(0,4);
    if (!playable.length) {
      if (points.length) {
        const caption = document.createElement('span');
        caption.className = 'jv-player-secondary';
        caption.textContent = 'Пики чата за пределами видеозаписи: уточни синхронизацию.';
        root.append(caption);
      }
      return;
    }
    const caption = document.createElement('span');
    caption.className = 'jv-player-secondary';
    caption.textContent = 'Пики в доступном видео:';
    root.append(caption);
    for (const p of playable) {
      const b = document.createElement('button');
      b.type = 'button';
      b.textContent = clock(videoAtChatTime(p.at_seconds)) + ' · ' + Number(p.messages).toLocaleString('ru-RU');
      b.title = 'Перейти к всплеску чата · таймкод захвата ' + clock(p.at_seconds);
      b.addEventListener('click', () => seekToChatMoment(p.at_seconds));
      root.append(b);
    }
  }
  function drawActivity() {
    const canvas = el('playerActivityChart');
    const parent = canvas.parentElement;
    if (!parent) return;
    const cssWidth = Math.max(1, parent.clientWidth || 400);
    const cssHeight = Math.max(1, parent.clientHeight || 115);
    const dpr = Math.min(2, window.devicePixelRatio || 1);
    canvas.width = Math.round(cssWidth*dpr);
    canvas.height = Math.round(cssHeight*dpr);
    const context = canvas.getContext('2d');
    if (!context) return;
    context.scale(dpr,dpr);
    context.clearRect(0,0,cssWidth,cssHeight);
    const activity = Array.isArray(summary?.activity) ? summary.activity : [];
    // Chart and seek bar share the media clock, not a longer chat archive.
    const length = Math.max(preferredLength(), 1);
    const maximum = Math.max(1,...activity.map(p=>n(p.messages)));
    const base = cssHeight - 14;
    const accent = getComputedStyle(canvas).getPropertyValue('--accent').trim() || '#9981de';
    context.fillStyle = accent;
    const bucket = Math.max(60, Number(summary?.bucket_seconds) || 60);
    for (const point of activity) {
      const at = n(point.at_seconds) - chatOffset;
      const mediaAt = videoAtChatTime(n(point.at_seconds));
      const mediaEnd = videoAtChatTime(n(point.at_seconds) + bucket);
      if (mediaEnd <= 0 || mediaAt >= length) continue;
      const x = Math.max(0, (mediaAt / length) * cssWidth);
      const right = Math.min(cssWidth, (mediaEnd / length) * cssWidth);
      const width = Math.max(0, right - x - 1);
      const height = n(point.messages)/maximum*(base-15);
      if (width > 0) context.fillRect(x,base-height,width,height);
    }
    // Advertisements and missing HLS sections are distinguishable from
    // ordinary low chat activity; mark their surviving frame positions.
    if (captureTimeline?.gaps?.length) {
      context.strokeStyle = '#d7a15e';
      context.lineWidth = 1;
      for (const gap of captureTimeline.gaps) {
        const x = n(gap.at_seconds) / length * cssWidth;
        if (x < 0 || x > cssWidth) continue;
        context.beginPath();context.moveTo(x,0);context.lineTo(x,base);context.stroke();
      }
    }
    context.fillStyle = getComputedStyle(canvas).getPropertyValue('--muted').trim() || '#999';
    context.font = '10px system-ui,sans-serif';
    context.fillText('0',5,cssHeight-2);
    context.textAlign = 'right';
    context.fillText(clock(length),cssWidth-5,cssHeight-2);
    const progress = Math.min(1,n(video.currentTime)/length)*cssWidth;
    context.strokeStyle = '#f1f1f1';
    context.lineWidth=1;
    context.beginPath(); context.moveTo(progress,0);context.lineTo(progress,base);context.stroke();
  }
  function gapLabel(gap) {
    const missing = n(gap.missing_segments);
    const ads = n(gap.filtered_ads);
    const name = gap.reason === 'advertisement' ? 'Реклама' : gap.reason === 'missing_segments' ? 'Потеря сегментов' : gap.reason === 'discontinuity' ? 'Смена дорожки HLS' : 'Скачок времени HLS';
    const details = [missing ? missing + ' сегм.' : '', ads ? ads + ' рекламн. сегм.' : '', n(gap.seconds) ? 'пауза ' + clock(gap.seconds) : 'длительность неизвестна'].filter(Boolean);
    return name + ' · ' + details.join(' · ');
  }
  function renderCaptureTimeline() {
    const panel=el('playerGapPanel');
    const ticks=el('playerGapTicks');
    const list=el('playerGapList');
    ticks.replaceChildren();list.replaceChildren();
    const gaps=Array.isArray(captureTimeline?.gaps) ? captureTimeline.gaps : [];
    panel.hidden = !captureTimeline?.available && !capturePassport;
    ticks.hidden = !gaps.length;
    const status=el('playerIntegrityStatus');
    if(capturePassport){
      const lost=Number(capturePassport.missing_segments)||0;
      const verdict=String(capturePassport.verification||'не проверено');
      status.textContent=lost?`Недостающих сегментов: ${lost} · Проверка: ${verdict}`:`Сегментов HLS не потеряно по журналу · Проверка: ${verdict}`;
    } else status.textContent='Данные о целостности пока недоступны';
    if (!captureTimeline?.available) {
      el('playerGapSummary').textContent='Карта HLS недоступна';
      el('playerGapNote').textContent=capturePassport?.caveat||'Без сохранённого индекса невозможно определить расположение разрывов';
      updateAutoSyncUI();return;
    }
    el('playerGapSummary').textContent = captureTimeline.segments + ' сегментов · ' + captureTimeline.gap_count + ' разрывов';
    const coverage = Math.round(n(captureTimeline.program_date_coverage)*100);
    el('playerGapNote').textContent = gaps.length ? 'Оранжевые отметки указывают на первый сохранённый кадр после разрыва или рекламы. Время отсутствующего видео не создаётся. Метки HLS: ' + coverage + '%.' : 'Разрывов в сохранённом индексе не обнаружено. Метки HLS: ' + coverage + '%. Это не заменяет проверку исходного видео.';
    const length = Math.max(1,preferredLength());
    for (const gap of gaps.slice(0,100)) {
      const at=n(gap.at_seconds), label=clock(at)+' · '+gapLabel(gap);
      const button=document.createElement('button');button.type='button';button.textContent=label;
      button.addEventListener('click',()=>seek(at));list.append(button);
    }
    for (const gap of gaps.filter((_,i)=>i%Math.max(1,Math.ceil(gaps.length/100))===0)) {
      const at=n(gap.at_seconds);
      if (at >= length) continue;
      const button=document.createElement('button');button.type='button';button.style.left = (100*at/length)+'%';
      button.title=clock(at)+' · '+gapLabel(gap);
      button.setAttribute('aria-label','Перейти после разрыва: '+button.title);
      button.addEventListener('click',()=>seek(at));ticks.append(button);
    }
    updateAutoSyncUI();
  }
  async function loadCaptureTimeline(id, run) {
    try {
      const result=await api(recordURL(id) + '/capture-timeline');
      if (run!==session || currentRecord?.id!==id) return;
      captureTimeline = result;
    } catch (_) {
      if (run!==session || currentRecord?.id!==id) return;
      captureTimeline = {available:false,auto_sync:false,note:'Карта HLS недоступна'};
    }
    try{
      const passport=await api('/api/recovery/passport?record_id='+encodeURIComponent(id));
      if(run===session && currentRecord?.id===id)capturePassport=passport;
    }catch(_){if(run===session && currentRecord?.id===id)capturePassport=null;}
    updateSyncUI();renderCaptureTimeline();updateMediaStatus();renderPeaks();drawActivity();
    refreshAutoSyncState();
    lastRequestedTime=-Infinity;
    void refreshWindow(true);
  }
  function setMarkers(list = []) {
    markers = list.slice().filter(m=>Number.isFinite(Number(m.at_seconds)) && Number(m.at_seconds)>=0).sort((a,b)=>Number(a.at_seconds)-Number(b.at_seconds)).slice(0,500);
    const select = el('videoMarkers');
    select.hidden = !markers.length;
    select.replaceChildren(new Option('Перейти к маркеру…', ''));
    const root=el('playerMarkerList');root.replaceChildren();
    el('playerMarkersStatus').textContent = String(markers.length);
    if (!markers.length) return;
    for (const marker of markers) {
      select.add(new Option(clock(marker.at_seconds) + ' · ' + String(marker.label||''), String(Number(marker.at_seconds))));
      const b=document.createElement('button'); b.type='button';b.textContent=clock(marker.at_seconds) + ' · ' + String(marker.label||'Момент');
      b.addEventListener('click',()=>seek(marker.at_seconds));root.append(b);
    }
  }
  async function loadMarkers(id, run) {
    try {
      const response=await api(recordURL(id)+'/markers');
      if(run===session)setMarkers((response.markers||[]).map(m=>({...m,at_seconds:n(m.at_seconds)-dvrOffset})).filter(m=>m.at_seconds>=0 && (!dvrMode || m.at_seconds <= preferredLength())));
    } catch (_) {if(run===session)setMarkers([]);}
  }
  function stopDVRStreaming(){
    dvrMediaRecoveries=0;
    if(dvrStreamingPlayer){try{dvrStreamingPlayer.destroy();}catch(_){}dvrStreamingPlayer=null;}
    dvrContinuous=false;
    dvrStreamingLoading=false;
  }
  function setVideoSource(url, atSeconds, resume) {
    stopDVRStreaming();
    video.pause();
    pendingSeek = n(atSeconds);
    seekIntent = null;
    browserDurationBefore=0;
    continueAfterSwitch=Boolean(resume);
    showVideoError('');
    el('videoDialog').style.removeProperty('--jv-player-ratio');
    video.src=url;
    video.load();
    updateControls();
  }
  function resetSeekPreview() {
    clearTimeout(thumbnailTimer);
    clearTimeout(thumbnailSheetTimer);
    thumbnailTimer = null;
    thumbnailSheetTimer = null;
    thumbnailSlot = '';
    thumbnailSheet = null;
    thumbnailSheetImage = null;
    thumbnailUnavailable.clear();
    const img = el('playerSeekThumb');
    img.hidden = true;
    img.removeAttribute('src');
    const sprite = el('playerSeekSprite');
    sprite.hidden = true;
    sprite.style.removeProperty('background-image');
    el('playerSeekPreview').hidden = true;
    seekingPreview = false;
  }
  // Prepare a compact contact sheet when a VOD opens. Once fetched, hovering
  // only updates CSS background-position: no network request or FFmpeg wait.
  async function preloadThumbnailSheet(id, run) {
    try {
      const response = await api(recordURL(id) + '/thumbnail-sheet');
      if (run !== session || currentRecord?.id !== id) return;
      if (response.status === 'preparing') {
        thumbnailSheetTimer = setTimeout(() => { void preloadThumbnailSheet(id,run); }, 1500);
        return;
      }
      if (response.status !== 'ready' || !Number.isFinite(response.step_seconds) ||
          response.step_seconds < 1 || response.count < 1 || response.count > 120 ||
          response.columns !== 10 || response.rows !== 12 ||
          !String(response.image_url).startsWith(recordURL(id)+'/thumbnail-sheet.jpg?rev=')) return;
      const image = new Image();
      thumbnailSheetImage = image;
      image.onload = () => {
        if (run !== session || currentRecord?.id !== id || thumbnailSheetImage !== image) return;
        thumbnailSheet = response;
        const sprite = el('playerSeekSprite');
        sprite.style.backgroundImage = 'url("' + response.image_url + '")';
        if (!el('playerSeekPreview').hidden) {
          const fraction = Number(el('playerSeekPreview').dataset.fraction) || 0;
          showSeekPreview(fraction*preferredLength(),fraction);
        }
      };
      image.onerror = () => { if (thumbnailSheetImage === image) thumbnailSheetImage = null; };
      image.src = response.image_url;
    } catch (_) { /* On-demand thumbnails stay available during preparation. */ }
  }
  // Hls.js is loaded only when Chromium/Firefox actually open a live recording.
  // Version is pinned; browsers with native HLS never load the extra script.
  // If external networking is unavailable, the existing local MP4 fallback
  // remains usable instead of showing a broken video element.
  async function dvrHLSRuntime(){
    if(video.canPlayType('application/vnd.apple.mpegurl'))return 'native';
    if(window.Hls?.isSupported?.())return 'mse';
    if(!window.MediaSource)return '';
    if(!dvrHLSLoad){
      dvrHLSLoad=new Promise(resolve=>{
        const script=document.createElement('script');
        script.src='https://cdn.jsdelivr.net/npm/hls.js@1.7.3/dist/hls.light.min.js';
        script.referrerPolicy='no-referrer';script.crossOrigin='anonymous';
        let done=false;
        const finish=()=>{if(done)return;done=true;clearTimeout(timer);resolve(window.Hls?.isSupported?.()?'mse':'');};
        const timer=setTimeout(()=>{script.remove();finish();},4500);
        script.onload=finish;script.onerror=finish;
        document.head.append(script);
      });
    }
    return dvrHLSLoad;
  }
  function dvrGoLive(){
    const bounds=dvrSeekBounds();
    const edge=bounds?.end || (dvrContinuous?preferredLength():browserLength());
    if(edge>0)seek(Math.max(bounds?.start||0,edge-4));
    dvrFollowLive=true;
    if(video.paused)void video.play().catch(()=>{});
  }
  async function connectContinuousDVR(state, id, run, requestedAt=0){
    const mode=await dvrHLSRuntime();
    if(run!==session || currentRecord?.id!==id || !dvrMode)return true;
    if(!mode)return false;
    const next=state.latest||{};
    if(!String(state.playlist_url).startsWith('/api/dvr/'+encodeURIComponent(id)+'/hls/index.m3u8'))return false;
    video.pause();stopDVRStreaming();
    video.removeAttribute('src');video.load();
    dvrContinuous=true;dvrOffset=n(next.start_seconds);dvrRevision=n(next.revision);
    dvrLiveWindowEnd=n(next.duration_seconds);
    dvrFollowLive=requestedAt<=0;
    pendingSeek=requestedAt>0 ? Math.max(0,requestedAt-dvrOffset) : 0;
    continueAfterSwitch=true;
    showVideoError('');
    if(mode==='native'){
      video.src=state.playlist_url;video.load();
    }else{
      const Hls=window.Hls;
      const hls=new Hls({enableWorker:false,maxBufferLength:60,backBufferLength:1200,liveSyncDurationCount:3});
      dvrStreamingPlayer=hls;
      hls.attachMedia(video);
      hls.on(Hls.Events.MEDIA_ATTACHED,()=>{if(hls===dvrStreamingPlayer)hls.loadSource(state.playlist_url);});
      hls.on(Hls.Events.ERROR,(_event,data)=>{
        if(!data?.fatal || hls!==dvrStreamingPlayer)return;
        if(data.type===Hls.ErrorTypes.MEDIA_ERROR && dvrMediaRecoveries++ < 2){try{hls.recoverMediaError();return;}catch(_){}}
        el('playerDVRState').textContent='Ошибка HLS, переключаемся на совместимый MP4…';
        dvrStreamingUnavailable=true;stopDVRStreaming();
        void pollDVR(id,run,'refresh');
      });
    }
    el('playerPageStatus').hidden=true;
    void loadMarkers(id,run);
    lastRequestedTime=-Infinity;
    void refreshWindow(true);drawActivity();renderPeaks();updateControls();updateSyncUI();
    return true;
  }
  // MP4 snapshots remain a compatibility fallback only. HLS stays attached
  // while its manifest grows, so neither rewinding nor ordinary polling
  // interrupts playback and the archived chat retains its video offset.
  async function pollDVR(id, run, mode='poll', requestedAt=0) {
    if (!dvrMode || run!==session || dvrPolling || currentRecord?.id!==id) return;
    dvrPolling=true;
    try {
      let state=await api('/api/dvr/'+encodeURIComponent(id));
      if(run!==session || currentRecord?.id!==id || !dvrMode)return;
      const note=el('playerDVRState');
      if(state.mode==='hls_continuous' && !dvrStreamingUnavailable){
        if(!dvrContinuous && !dvrStreamingLoading){
          dvrStreamingLoading=true;
          const ready=await connectContinuousDVR(state,id,run,requestedAt);
          dvrStreamingLoading=false;
          if(run!==session || currentRecord?.id!==id)return;
          if(!ready)dvrStreamingUnavailable=true;
        }
        if(dvrContinuous){
          dvrRevision=n(state.latest?.revision);
          note.textContent=(state.live?'● Запись · ':'Завершено · ')+
            'HLS без пересборки · сохранено до '+clock(n(state.latest?.start_seconds)+n(state.latest?.duration_seconds));
          if(mode==='live')dvrGoLive();
          if(!state.live)note.textContent+=' · полная запись будет доступна после обработки';
          updateControls();return;
        }
      }
      if(state.mode==='hls_continuous'){
        state=await api('/api/dvr/'+encodeURIComponent(id)+'?fallback=mp4');
        if(run!==session || currentRecord?.id!==id)return;
      }
      const head=state.ready ? 'Сохранено до '+clock(n(state.latest?.start_seconds)+n(state.latest?.duration_seconds)) : 'Ожидаем первый снимок…';
      note.textContent=(state.live?'● Запись продолжается · ':'Эфир завершён · ')+head+(state.building?' · обновляется…':'')+(state.error?' · '+state.error:'');
      const next=state.latest||{};
      if(state.ready && next.revision>0 && Number.isFinite(next.start_seconds) && Number.isFinite(next.duration_seconds) && next.duration_seconds>0){
        const changed=next.revision!==dvrRevision;
        const playhead=dvrOffset+n(video.currentTime);
        const at=mode==='live'?next.start_seconds+Math.max(0,next.duration_seconds-4):
          mode==='initial'? (requestedAt>0?requestedAt:next.start_seconds+Math.max(0,next.duration_seconds-6)) : playhead;
        const nearLive= dvrFollowLive && (video.ended || n(video.currentTime)>Math.max(0,browserLength()-15));
        const shouldSwitch=changed && (mode!=='poll' || dvrRevision===0 || nearLive);
        if(shouldSwitch && String(state.video_url).startsWith('/api/dvr/'+encodeURIComponent(id)+'/video?rev=')){
          const wasPlaying=mode!=='initial' && !video.paused;
          dvrOffset=next.start_seconds;
          dvrRevision=next.revision;
          dvrFollowLive=mode==='live'||(mode==='initial'&&requestedAt<=0)||nearLive;
          const local=Math.max(0,Math.min(next.duration_seconds-0.2,at-dvrOffset));
          setVideoSource(state.video_url,local,wasPlaying||mode==='live');
          el('playerPageStatus').hidden=true;
          void loadMarkers(id,run);
          lastRequestedTime=-Infinity;
          void refreshWindow(true);
          drawActivity();renderPeaks();updateControls();updateSyncUI();
        } else if(mode==='live' && !changed && dvrRevision>0){
          dvrFollowLive=true;seek(Math.max(0,Math.min(browserLength()-0.2,next.duration_seconds-4)));
        } else if(changed) {
          note.textContent+=' · есть более свежая версия (кнопка «Обновить запись»)';
        }
      }
      if(!state.ready && mode==='initial'){
        const status=el('playerPageStatus');
        status.textContent=state.error?'DVR: '+state.error:'Создаём первую перематываемую версию записи. Исходный эфир продолжает записываться.';
        status.hidden=false;
      }
      if(!state.live){
        note.textContent+=' · Когда обработка завершится, откройте полную запись из медиатеки.';
      }
    }catch(e){
      if(run===session)el('playerDVRState').textContent='DVR недоступен: '+(e.message||e);
    }finally{dvrPolling=false;}
  }
  function planDVR(id,run){
    clearInterval(dvrPollTimer);
    dvrPollTimer=setInterval(()=>{if(run===session && currentView==='watch' && !document.hidden)void pollDVR(id,run,'poll');},6500);
  }
  function saveResume(force=false){
    if(!currentRecord || video.readyState<1)return;
    if(!force && Date.now()-resumeLastSaved<4000)return;
    resumeLastSaved=Date.now();
    try{
      const seconds=Math.max(0,n(video.currentTime)+dvrOffset);
      localStorage.setItem('jeyvo.resume.'+currentRecord.id,JSON.stringify({at:seconds,saved:Date.now()}));
    }catch(_){}
  }
  function playbackProgress(record) {
    if (record.status === 'recording') return null;
    try {
      const saved = JSON.parse(localStorage.getItem('jeyvo.resume.' + record.id) || 'null');
      if (saved && Number.isFinite(saved.at) && saved.at > 10 && record.duration_seconds > saved.at + 15 &&
          Number.isFinite(saved.saved) && Date.now() - saved.saved < 365 * 86400000) return saved;
    } catch (_) {}
    return null;
  }
  function resumePosition(record) {
    return playbackProgress(record)?.at || 0;
  }
  let clipRefreshTimer, clipRequestSerial = 0;
  async function loadClips(id, run) {
    clearTimeout(clipRefreshTimer);
    const serial = ++clipRequestSerial;
    const root = el('playerClipList');
    const endpoint = '/api/clips/' + encodeURIComponent(id);
    try {
      const response = await api(endpoint);
      if (run !== session || currentRecord?.id !== id || serial !== clipRequestSerial) return;
      const clips = response.clips || [];
      const fragment = document.createDocumentFragment();
      for (const item of clips) {
        const ready = item.state === 'done' && String(item.video_url).startsWith(endpoint + '/file/');
        const node = document.createElement(ready ? 'a' : 'span');
        const range = clock(item.at_seconds - item.before_seconds) + ' – ' + clock(item.at_seconds + item.after_seconds);
        node.textContent = 'Клип ' + range;
        if (ready) {
          node.className = 'button secondary';
          node.href = item.video_url;
          node.target = '_blank';
          node.rel = 'noopener noreferrer';
        } else {
          const state = {running:'создаётся', paused:'приостановлен', cancelling:'отменяется', failed:'ошибка: ' + item.error};
          node.className = 'jv-next-note';
          node.textContent += ' · ' + (state[item.state] || 'в очереди');
        }
        fragment.append(node);
      }
      root.replaceChildren(fragment);
      if (clips.some(c => ['pending','running','cancelling'].includes(c.state)))
        clipRefreshTimer = setTimeout(() => loadClips(id, run), 3000);
    } catch (e) {
      if (run === session && serial === clipRequestSerial) root.textContent = 'Список клипов недоступен: ' + e.message;
    }
  }
  function createClipAt(at) {
    if (!currentRecord || dvrMode) return;
    const id = currentRecord.id, run = session;
    window.JeyvoClipEditor.open({
      at, src:recordURL(id) + '/video',
      async save(request) {
        await api('/api/clips/' + encodeURIComponent(id), 'POST', request);
        if (run !== session || currentRecord?.id !== id) return;
        toast('Клип добавлен в очередь обработки');
        void loadClips(id, run);
      }
    });
  }
  async function loadMoments(id,run){
    const root=el('playerMomentList');root.replaceChildren();
    try{
      const response=await api('/api/moments/'+encodeURIComponent(id));
      if(run!==session || currentRecord?.id!==id)return;
      const items=response.moments||[];
      if(!items.length)return;
      for(const item of items){
        const globalAt=n(item.at_seconds);
        const row=document.createElement('div');row.className='jv-next-moment-row';
        const b=document.createElement('button');b.type='button';b.className='button secondary';b.textContent=clock(globalAt)+' · '+(item.label||'Момент');
        b.addEventListener('click',()=>{
          const relative=globalAt-dvrOffset;
          if(dvrMode&&(relative<0||relative>preferredLength())){
            el('playerResumeStatus').textContent='Момент за пределами DVR-снимка. Он будет доступен после окончания записи.';
          } else seek(relative);
        });row.append(b);
        const mark=document.createElement('button');mark.type='button';mark.className='button secondary jv-next-moment-clip';mark.textContent='Закладка';
        mark.addEventListener('click',async()=>{
          try{await api(recordURL(id)+'/markers','POST',{label:item.label||'Пик чата',at_seconds:globalAt});
            el('playerResumeStatus').textContent='Момент сохранён в закладках.';void loadMarkers(id,run);
          }catch(e){el('playerResumeStatus').textContent=e.message;}
        });row.append(mark);
        if(!el('playerClip').disabled){const clip=document.createElement('button');clip.type='button';clip.className='button secondary jv-next-moment-clip';clip.textContent='Создать клип';clip.addEventListener('click',()=>createClipAt(globalAt));row.append(clip);}
        root.append(row);
      }
    }catch(e){if(run===session)root.textContent='Не удалось рассчитать моменты: '+e.message;}
  }
  function open(record, seconds = 0, fromRoute = false) {
    if (!record || !record.id) return;
    if (currentRecord?.id === record.id && currentView === 'watch') {
      if (seconds > 0) seek(seconds-dvrOffset);
      return;
    }
    clearTimeout(clipRefreshTimer);
    window.JeyvoClipEditor?.close();
    page.querySelector('.jv-player-main').scrollTop = 0;
    const run = ++session;
    clearInterval(dvrPollTimer);dvrPollTimer=null;
    stopDVRStreaming();dvrStreamingUnavailable=false;dvrHLSLoad=null;dvrLiveWindowEnd=0;
    dvrMode=record.status==='recording';dvrOffset=0;dvrRevision=0;dvrFollowLive=dvrMode;
    const persisted = seconds ? 0 : resumePosition(record);
    if (persisted) seconds = persisted;
    clearTimeout(stageClickTimer);
    stageClickTimer = null;
    resetSeekPreview();
    currentRecord=record;
    window.JeyvoOneShot?.setPlayerRecord(record.id);
    playbackFault=false; playbackIssueReported=false;
    flushChatSyncSave();
    requestSerial++;
    resetChat();
    chatVisibilityChosen = false;
    setChatVisible(true);
    setMarkers([]);
    el('playerPageStatus').hidden=true;
    el('playerDiagnostics').open=false;
    el('playerDiagnostics').classList.remove('has-issue','has-error');
    el('playerChatCoverage').hidden=true;
    el('videoDialogTitle').textContent=record.title || record.name || 'Запись';
    const platform = {twitch: 'Twitch', kick: 'Kick', youtube: 'YouTube'}[record.platform] || record.platform;
    const date = record.started_at ? new Date(record.started_at).toLocaleDateString('ru-RU') : '';
    el('playerRecordMeta').textContent = [record.title && record.name, platform, date].filter(Boolean).join(' · ');
    updateSyncUI();
    el('playerChatExport').disabled=!record.chat_file;
    selectedQuality = 'original';
    playbackInfo = null;
    seekIntent = null;
    updateMediaStatus();
    if (!fromRoute) {
      switchView('watch',{preserveHash:true});
      window.location.hash = 'watch/' + encodeURIComponent(record.id) + (seconds > 0 ? '?t=' + Math.floor(n(seconds)) : '');
    } else {
      if (currentView !== 'watch') switchView('watch',{preserveHash:true});
    }
    activateChatFollow(true);
    // Keyboard focus would otherwise stay on the sidebar that opened the VOD.
    window.requestAnimationFrame?.(() => { if (run === session && currentRecord?.id === record.id) el('playerStage').focus({preventScroll:true}); });
    const id=record.id;
    el('playerDVRPanel').hidden=!dvrMode;
    el('playerResumeStatus').textContent='';
    el('playerClip').disabled = dvrMode || record.status === 'finalizing' || record.files?.length !== 1;
    el('playerClip').title = el('playerClip').disabled ? 'Нужна завершённая запись в одном файле' : 'Выбрать фрагмент записи';
    if(dvrMode){
      video.pause();video.removeAttribute('src');video.load();
      el('playerDVRState').textContent='Ожидаем первые HLS-сегменты активной записи…';
      void pollDVR(id,run,'initial',seconds);
      planDVR(id,run);
    }else{
      setVideoSource(recordURL(id)+'/video',seconds,false);
      void loadPlaybackInfo(id,run);
    }
    void loadCaptureTimeline(id,run);
    void loadChatSync(id,run);
    void loadMarkers(id,run);
    void loadActivity(id,run);
    void loadEmotes(id,run);
    void loadBadges(id,run);
    if(!dvrMode){void preloadThumbnailSheet(id,run);void loadVariants(id,run);}
    void loadMoments(id,run);
    el('playerClipList').replaceChildren();
    if (!dvrMode) void loadClips(id, run);
    // First chat window is loaded after the saved per-record offset arrives.
    // Charts depend on actual available page width, not a hidden modal.
    window.requestAnimationFrame?.(()=>{if(run===session)drawActivity();});
  }
  async function openById(id, seconds = 0) {
    if (currentRecord?.id === id && currentView === 'watch') {
      if (seconds > 0 && Math.abs(n(video.currentTime)+dvrOffset-seconds)>1) seek(seconds-dvrOffset);
      return;
    }
    const run = ++routeRequest;
    const status=el('playerPageStatus');
    status.textContent='Загружаем запись…';
    status.hidden=false;
    try {
      const response=await api(recordURL(id));
      if (run !== routeRequest || readWatchRoute()?.id !== id) return;
      if (!response.record?.id) throw new Error('Запись не найдена');
      open(response.record, seconds, true);
    } catch (error) {
      if (run !== routeRequest || readWatchRoute()?.id !== id) return;
      status.textContent='Не удалось открыть запись: ' + error.message;
      status.hidden=false;
      el('videoDialogTitle').textContent='Запись недоступна';
      el('playerRecordMeta').textContent='Вернись в медиатеку и выбери другую запись';
    }
  }
  function close() {
    closeAuthor();
    clearTimeout(clipRefreshTimer);
    window.JeyvoClipEditor?.close();
    saveResume(true);
    clearInterval(dvrPollTimer);dvrPollTimer=null;stopDVRStreaming();dvrMode=false;dvrOffset=0;dvrRevision=0;
    el('playerDVRPanel').hidden=true;
    flushChatSyncSave();
    ++routeRequest;
    ++session;
    requestSerial++;
    searchSerial++;
    clearTimeout(searchTimer);
    clearTimeout(stageClickTimer);
    stageClickTimer = null;
    resetSeekPreview();
    currentRecord=null;
    window.JeyvoOneShot?.clearPlayerRecord();
    video.pause();
    video.removeAttribute('src');
    video.load();
    chat=[];summary=null;markers=[];playbackInfo=null;captureTimeline=null;seekIntent=null;playbackFault=false;playbackIssueReported=false;
    emotes.clear();
    badgeArtwork.clear();
    el('playerChatSettingsMenu').hidden = true;
    el('playerChatSettingsToggle').setAttribute('aria-expanded','false');
    el('playerChatSearchPanel').hidden = true;
    el('playerChatSearchToggle').setAttribute('aria-expanded','false');
    setMarkers([]);
    el('playerChatMessages').replaceChildren();
    showVideoError('');
  }
  function back() {
    // This breadcrumb always leads to the media library. Native browser Back
    // and Forward still follow the normal #watch/<id> history entries.
    switchView('library');
  }
  video.addEventListener('error', () => {
    if(!currentRecord)return;
    // An active HLS fragment is not evidence that the finished MP4 is bad.
    // Try the existing MP4 snapshot if the native/MSE engine cannot decode it.
    if(dvrMode){
      if(dvrContinuous&&!dvrStreamingUnavailable){
        const id=currentRecord.id, run=session;
        dvrStreamingUnavailable=true;stopDVRStreaming();
        void pollDVR(id,run,'refresh');
      }
      return;
    }
    playbackFault=true; updateMediaStatus(); reportPlaybackIssue('media_error');
  });
  video.addEventListener('loadedmetadata', () => {
    // The video determines the container ratio: never cap height separately
    // from width, which previously left an unfilled black strip on the right.
    if (video.videoWidth > 0 && video.videoHeight > 0) {
      const ratio = video.videoWidth / video.videoHeight;
      if (ratio >= 0.5 && ratio <= 3) el('videoDialog').style.setProperty('--jv-player-ratio',video.videoWidth + ' / ' + video.videoHeight);
    }
    if (pendingSeek > 0) {
      const requested = pendingSeek;
      pendingSeek = 0;
      seek(requested);
    }
    if (continueAfterSwitch) {continueAfterSwitch=false;void video.play().catch(()=>{});}
    updateMediaStatus();updateControls();drawActivity();renderPeaks();updateSyncUI();renderCaptureTimeline();refreshAutoSyncState();
  });
  video.addEventListener('durationchange', () => {
    const previous = browserDurationBefore;
    browserDurationBefore = browserLength();
    updateControls();updateMediaStatus();drawActivity();renderPeaks();updateSyncUI();renderCaptureTimeline();refreshAutoSyncState();
    // If a browser found later MP4 metadata, retry only the outstanding user
    // seek, never auto-seek playback based on the last chat timestamp.
    if (seekIntent != null && previous > 0 && browserLength() > previous+1 && seekIntent < browserLength()) {
      const target = seekIntent;
      seekIntent = null;
      seek(target);
    }
  });
  video.addEventListener('seeked',()=>{
    if (seekIntent != null) {
      const target=seekIntent;
      seekIntent=null;
      if (Math.abs(n(video.currentTime)-target)>5) {
        playbackFault=true;
        reportPlaybackIssue('seek_mismatch');
        updateMediaStatus('Браузер не смог перейти к '+clock(target)+'. Открой варианты восстановления.');
      } else updateMediaStatus();
    }
    void refreshWindow(true);
    updateControls();
  });
  video.addEventListener('timeupdate', () => {
    updateControls();saveResume();
    const now = Math.floor(n(video.currentTime));
    if (now !== lastRenderedSecond) {
      lastRenderedSecond = now;
      // Advancing playback must not replace messages while a viewer reads
      // older chat. The scroll-to-bottom listener resumes following later.
      if (chat.length && followChat) renderChat();
      if (summary) drawActivity();
      if (now !== chatTime && Math.abs(Math.max(0,chatAtVideoTime())-lastRequestedTime)>17) void refreshWindow();
      chatTime=now;
    }
  });
  video.addEventListener('play',updateControls);video.addEventListener('pause',()=>{saveResume(true);updateControls();});
  video.addEventListener('ended',()=>{if(dvrMode && currentRecord){if(dvrContinuous)dvrGoLive();else void pollDVR(currentRecord.id,session,'live');}});
  el('playerDVRRefresh').addEventListener('click',()=>{if(currentRecord&&dvrMode)void pollDVR(currentRecord.id,session,'refresh');});
  el('playerDVRLive').addEventListener('click',()=>{if(currentRecord&&dvrMode){dvrFollowLive=true;void pollDVR(currentRecord.id,session,'live');}});
  el('playerClip').addEventListener('click',()=>createClipAt(n(video.currentTime)));
  el('playerBookmark').addEventListener('click',async()=>{
    if(!currentRecord)return;
    const at=n(video.currentTime)+dvrOffset;
    const name=window.prompt('Название закладки','Момент '+clock(at));
    if(!name)return;
    try{await api(recordURL(currentRecord.id)+'/markers','POST',{label:name.trim().slice(0,120),at_seconds:at});
      el('playerResumeStatus').textContent='Закладка сохранена: '+clock(at);
      void loadMarkers(currentRecord.id,session);
    }catch(e){el('playerResumeStatus').textContent=e.message;}
  });
  video.addEventListener('error',()=>{if(currentRecord)showVideoError('Этот файл не воспроизводится в текущем браузере. Проверь кодек или подготовь совместимую версию в H.265/MP4.');});
  function togglePlayback() {
    if (!currentRecord) return;
    if (video.paused) void video.play().catch(() => {});
    else video.pause();
  }
  // One click toggles playback, two clicks toggle fullscreen, without firing
  // two play/pause operations on the two click events of a double click.
  function stageIsControl(target) {
    return Boolean(target?.closest?.('button,input,select,textarea,a,summary,.jv-player-controls,.jv-player-video-error'));
  }
  el('playerPlay').addEventListener('click',togglePlayback);
  el('playerBigPlay').addEventListener('click',togglePlayback);
  el('playerStage').addEventListener('click', e => {
    if (!currentRecord || e.button !== 0 || stageIsControl(e.target)) return;
    el('playerStage').focus({preventScroll:true});
    clearTimeout(stageClickTimer);
    if (e.detail >= 2) return;
    const run = session;
    stageClickTimer = setTimeout(() => {
      stageClickTimer = null;
      if (run === session && currentRecord) togglePlayback();
    }, 230);
  });
  el('playerStage').addEventListener('dblclick', e => {
    if (!currentRecord || stageIsControl(e.target)) return;
    clearTimeout(stageClickTimer);
    stageClickTimer = null;
    toggleFullscreen();
  });
  function showSeekPreview(at, fraction) {
    const length = preferredLength();
    if (!currentRecord || !length) return;
    at = Math.max(dvrRangeStart(), Math.min(length, at));
    const track = el('playerSeek').parentElement;
    const bounds = track.getBoundingClientRect();
    const bubble = el('playerSeekPreview');
    const inset = Math.min(116, Math.max(0, bounds.width / 2 - 4));
    bubble.style.left = Math.max(inset, Math.min(bounds.width - inset, fraction * bounds.width)) + 'px';
    el('playerSeekPreviewTime').textContent = clock(at+dvrOffset);
    bubble.dataset.fraction = String(fraction);
    bubble.hidden = false;
    const img = el('playerSeekThumb');
    const sprite = el('playerSeekSprite');
    // Never mix a source thumbnail with a re-encoded timeline variant.
    if (dvrMode || selectedQuality !== 'original') { img.hidden = true; sprite.hidden = true; return; }
    // Once the contact sheet is ready this branch is synchronous and remains
    // fast even if the pointer crosses dozens of slots in one second.
    const sheet = thumbnailSheet;
    if (sheet && Math.abs(length - sheet.count * sheet.step_seconds) <= Math.max(12, sheet.step_seconds * 1.1)) {
      const index = Math.min(sheet.count - 1, Math.max(0, Math.floor(at / sheet.step_seconds)));
      const column = index % sheet.columns;
      const row = Math.floor(index / sheet.columns);
      sprite.style.backgroundSize = (sheet.columns * 100) + '% ' + (sheet.rows * 100) + '%';
      sprite.style.backgroundPosition = (column / (sheet.columns - 1) * 100) + '% ' + (row / (sheet.rows - 1) * 100) + '%';
      sprite.hidden = false;
      img.hidden = true;
      clearTimeout(thumbnailTimer);
      thumbnailTimer = null;
      return;
    }
    sprite.hidden = true;
    const step = Math.max(10, Math.ceil(length / 120));
    const slot = Math.floor(Math.min(Math.max(0, length - .001), at) / step);
    const key = currentRecord.id + ':' + slot + ':' + step;
    if (thumbnailSlot === key && img.getAttribute('src')) {
      img.hidden = !(img.complete && img.naturalWidth && !thumbnailUnavailable.has(key));
      return;
    }
    if (thumbnailUnavailable.has(key)) {
      thumbnailSlot = key;
      clearTimeout(thumbnailTimer);
      img.hidden = true;
      return;
    }
    thumbnailSlot = key;
    // Clear the previous slot immediately: an image for an earlier timestamp
    // must not flash inside the new preview while its frame is being loaded.
    img.removeAttribute('src');
    img.hidden = true;
    clearTimeout(thumbnailTimer);
    // Hover and drag can move dozens of times per second. Coalesce requests;
    // ffmpeg is invoked only for the final, stable location on the timeline.
    const id = currentRecord.id, run = session;
    thumbnailTimer = setTimeout(() => {
      if (session !== run || currentRecord?.id !== id || thumbnailSlot !== key || bubble.hidden) return;
      img.src = recordURL(id) + '/thumbnail?at=' + Math.floor(Math.max(0, Math.min(at, length - .1)));
    }, 65);
  }
  const thumbImage = el('playerSeekThumb');
  thumbImage.addEventListener('load', () => { if (currentRecord && !thumbnailSheet && !el('playerSeekPreview').hidden && selectedQuality === 'original') thumbImage.hidden = false; });
  thumbImage.addEventListener('error', () => { if (thumbnailSlot) thumbnailUnavailable.add(thumbnailSlot); thumbImage.hidden = true; });
  function previewSeek() {
    const length = preferredLength();
    if (!length) return;
    seekingPreview = true;
    const fraction = Number(el('playerSeek').value) / seekScale;
    showSeekPreview(dvrRangeStart()+(length-dvrRangeStart())*fraction, fraction);
  }
  function commitSeek() {
    const length = preferredLength();
    if (!seekingPreview) return;
    const at = dvrRangeStart() + (length-dvrRangeStart()) * Number(el('playerSeek').value) / seekScale;
    seekingPreview = false;
    el('playerSeekPreview').hidden = true;
    clearTimeout(thumbnailTimer);
    if (length) seek(at);
  }
  const seekTrack = el('playerSeek').parentElement;
  seekTrack.addEventListener('pointermove', e => {
    if (e.pointerType === 'touch' || seekingPreview || !currentRecord) return;
    const bounds = seekTrack.getBoundingClientRect();
    if (!bounds.width) return;
    const fraction = Math.max(0, Math.min(1, (e.clientX - bounds.left) / bounds.width));
    showSeekPreview(dvrRangeStart()+(preferredLength()-dvrRangeStart())*fraction, fraction);
  });
  seekTrack.addEventListener('pointerleave', () => {
    if (!seekingPreview) { clearTimeout(thumbnailTimer); el('playerSeekPreview').hidden = true; }
  });
  seekTrack.addEventListener('pointercancel', () => {
    seekingPreview = false;
    clearTimeout(thumbnailTimer);
    el('playerSeekPreview').hidden = true;
  });
  el('playerSeek').addEventListener('input',previewSeek);
  el('playerSeek').addEventListener('change',commitSeek);
  el('playerSeek').addEventListener('keyup',e=>{if(e.key==='ArrowLeft'||e.key==='ArrowRight'||e.key==='Home'||e.key==='End')commitSeek()});
  el('playerMute').addEventListener('click',()=>{video.muted=!video.muted;updateControls();});
  el('playerVolume').addEventListener('input',e=>{video.volume=Number(e.target.value);video.muted=video.volume===0;updateControls();});
  el('playerSpeed').addEventListener('change',e=>{video.playbackRate=Number(e.target.value)||1;});
  el('playerQuality').addEventListener('change',e=>{
    if(!currentRecord)return;
    const at=n(video.currentTime),playing=!video.paused;
    const quality=e.target.value;
    selectedQuality = quality;
    resetSeekPreview();
    updateMediaStatus();updateSyncUI();renderCaptureTimeline();renderPeaks();drawActivity();
    refreshAutoSyncState();
    lastRequestedTime=-Infinity;
    if(dvrMode)return;
    const source=quality==='original'? recordURL(currentRecord.id)+'/video' : recordURL(currentRecord.id)+'/variants/'+encodeURIComponent(quality)+'?play=1';
    setVideoSource(source,at,playing);
  });
  el('playerRepairCopy').addEventListener('click',async()=>{
    if (!currentRecord) return;
    // Never queue a CPU/copy operation behind the user's back. The record
    // details show the GPU options and original-preservation guarantees.
    if (typeof window.JeyvoOpenRecordDetail === 'function') {
      await window.JeyvoOpenRecordDetail(currentRecord.id, true);
    } else {
      updateMediaStatus('Открой подробности записи и запусти проверку. Исправление выбирается отдельно, без замены исходника.');
    }
  });
  el('playerPiP').addEventListener('click',()=>{if(document.pictureInPictureElement)void document.exitPictureInPicture?.();else void video.requestPictureInPicture?.().catch(()=>{});});
  function toggleFullscreen() {
    if (document.fullscreenElement) void document.exitFullscreen();
    else void el('playerStage').requestFullscreen?.();
  }
  el('playerFullscreen').addEventListener('click',toggleFullscreen);
  el('playerStage').addEventListener('fullscreenchange',()=>{
    const active = document.fullscreenElement === el('playerStage');
    el('playerFullscreen').setAttribute('aria-label',active?'Выйти из полного экрана':'Полный экран');
  });
  function setViewAction(id, label) {
    const button = el(id);
    button.querySelector('span').textContent = label;
    button.title = label;
  }
  el('playerTheater').addEventListener('click',()=>{
    const enabled = el('view-watch').classList.toggle('jv-player-theater');
    el('playerTheater').setAttribute('aria-pressed',String(enabled));
    setViewAction('playerTheater', enabled ? 'Обычный экран' : 'Широкий экран');
    window.requestAnimationFrame?.(drawActivity);
  });
  function setChatVisible(visible) {
    if (!visible) closeAuthor();
    el('view-watch').classList.toggle('jv-player-chat-collapsed', !visible);
    el('playerChatToggle').setAttribute('aria-pressed', String(visible));
    setViewAction('playerChatToggle', visible ? 'Скрыть чат' : 'Показать чат');
  }
  el('playerChatToggle').addEventListener('click',()=>{
    chatVisibilityChosen = true;
    setChatVisible(el('view-watch').classList.contains('jv-player-chat-collapsed'));
    window.requestAnimationFrame?.(drawActivity);
  });
  el('videoMarkers').addEventListener('change',e=>{if(e.target.value)seek(Number(e.target.value));e.target.value='';});
  el('playerChatFollow').addEventListener('click',()=>activateChatFollow(!followChat));
  applyChatPrefs(false);
  el('playerChatSettingsToggle').addEventListener('click',()=>setChatSettingsOpen(el('playerChatSettingsMenu').hidden));
  el('playerChatSettingsClose').addEventListener('click',()=>setChatSettingsOpen(false,true));
  el('playerChatSearchToggle').addEventListener('click',()=>setChatSearchOpen(el('playerChatSearchPanel').hidden));
  document.addEventListener('pointerdown', event => {
    if (el('playerChatSettingsMenu').hidden) return;
    if (el('playerChatSettingsMenu').contains(event.target) || el('playerChatSettingsToggle').contains(event.target)) return;
    setChatSettingsOpen(false);
  });
  for (const [id,key] of [['playerChatShowBadges','badges'],['playerChatShowColors','colors'],['playerChatShowTimestamps','timestamps']]) {
    el(id).addEventListener('change', e => {chatPrefs[key] = e.target.checked; saveChatPrefs();});
  }
  el('playerChatTimeMode').addEventListener('change', e => {chatPrefs.timeMode = e.target.value === 'video' ? 'video' : 'wall';saveChatPrefs();});
  el('playerChatFontSize').addEventListener('change', e => {const size = Number(e.target.value);chatPrefs.fontSize = [12,13,14,15].includes(size) ? size : 13;saveChatPrefs();});
  const chatScroll = el('playerChatMessages');
  // An upward wheel gesture may arrive before the browser updates scrollTop.
  // Do not suspend follow for a downward gesture at the bottom of the chat.
  chatScroll.addEventListener('wheel',e=>{
    if (!searchText && e.deltaY < 0 && followChat && chatScroll.scrollHeight > chatScroll.clientHeight + chatBottomTolerance)
      activateChatFollow(false);
  },{passive:true});
  // Scroll events also cover dragging the scrollbar, touch swipes and PageDown.
  // When the user returns to the latest rendered message, resume updates.
  chatScroll.addEventListener('scroll',()=>{
    if (!currentRecord || searchText) return;
    const atBottom = chatIsAtBottom(chatScroll);
    if (atBottom && !followChat) activateChatFollow(true);
    else if (!atBottom && followChat) activateChatFollow(false);
  },{passive:true});
  chatScroll.addEventListener('keydown',e=>{
    if (!searchText && ['PageUp','ArrowUp','Home'].includes(e.key) && followChat && chatScroll.scrollHeight > chatScroll.clientHeight + chatBottomTolerance)
      activateChatFollow(false);
  });
  el('playerAutoSync').addEventListener('change', e=>{
    autoSyncPreference=Boolean(e.target.checked);
    updateSyncUI();renderPeaks();drawActivity();refreshAutoSyncState();
    lastRequestedTime=-Infinity;
    void refreshWindow(true);
  });
  el('playerSyncMinus10').addEventListener('click',()=>setChatOffset(Math.max(-21600,chatOffset-10)));
  el('playerSyncMinus1').addEventListener('click',()=>setChatOffset(Math.max(-21600,chatOffset-1)));
  el('playerSyncPlus1').addEventListener('click',()=>setChatOffset(Math.min(21600,chatOffset+1)));
  el('playerSyncPlus10').addEventListener('click',()=>setChatOffset(Math.min(21600,chatOffset+10)));
  el('playerSyncReset').addEventListener('click',()=>setChatOffset(0));
  el('playerAlignChat').addEventListener('click',()=>{
    const first = Number(summary?.first_message_seconds);
    if (!summary?.total_messages || !Number.isFinite(first) || first < 0) return;
    const base = n(video.currentTime) + (autoSyncReady() ? autoChatShift(n(video.currentTime)) : 0);
    const offset = Math.round(first-base);
    if (Math.abs(offset) > 21600) {
      el('playerSyncSaveStatus').textContent = 'Для этой разницы времени ручной диапазон ±6 часов недостаточен.';
      return;
    }
    setChatOffset(offset);
    el('playerChatSync').open = false;
    el('playerPageStatus').hidden = true;
  });
  el('playerSyncOffset').addEventListener('change',e=>{
    if (e.target.value.trim() !== '' && Number.isInteger(Number(e.target.value)) && Math.abs(Number(e.target.value)) <= 21600) setChatOffset(Number(e.target.value));
    else updateSyncUI();
  });
  for (const [name, checkbox] of Object.entries(toggles)) checkbox.addEventListener('change',()=>{chatPrefs.providers[name] = checkbox.checked;saveChatPrefs();});
  el('playerEmoteReload').addEventListener('click',()=>{
    if (!currentRecord) return;
    el('playerEmoteStatus').textContent='Обновляем канальные наборы…';
    void loadEmotes(currentRecord.id,session,true);
  });
  el('playerChatSearch').addEventListener('input', e=>{
    clearTimeout(searchTimer);
    ++searchSerial;
    searchText=String(e.target.value||'').trim().slice(0,100);
    el('playerChatSearchClear').hidden=!searchText;
    if (!searchText) {
      el('playerChatSearchMore').hidden=true;
      renderChat(true);
      return;
    }
    searchTimer=setTimeout(()=>{void loadSearchPage(true);},250);
  });
  el('playerChatSearchClear').addEventListener('click',()=>{
    el('playerChatSearch').value='';
    el('playerChatSearch').dispatchEvent(new Event('input'));
    el('playerChatSearch').focus();
  });
  el('playerChatSearchMore').addEventListener('click',()=>{if(searchHasMore)void loadSearchPage(false)});
  el('playerChatExport').addEventListener('click',()=>{if(!currentRecord)return;const a=document.createElement('a');a.href=recordURL(currentRecord.id)+'/chat/export';a.download='jeyvo-chat.jsonl';a.click();});
  el('playerActivityChart').addEventListener('click',e=>{if(!currentRecord)return;const rect=e.target.getBoundingClientRect();const proportion=Math.max(0,Math.min(1,(e.clientX-rect.left)/Math.max(1,rect.width)));seek(proportion * preferredLength());});
  // Hotkeys belong to the watch page, not the inner div: after navigating
  // via the sidebar, focus may still be outside #videoDialog.
  document.addEventListener('keydown', e => {
    const watch = el('view-watch');
    if (!currentRecord || !watch || watch.hidden || !watch.classList.contains('active')) return;
    if (document.querySelector('dialog[open]')) return;
    if (e.key === 'Escape' && authorView) {
      e.preventDefault(); closeAuthor(true); return;
    }
    if (e.key === 'Escape' && !el('playerChatSettingsMenu').hidden) {
      e.preventDefault(); setChatSettingsOpen(false,true); return;
    }
    if (e.key === 'Escape' && !el('playerChatSearchPanel').hidden) {
      e.preventDefault(); setChatSearchOpen(false); el('playerChatSearchToggle').focus({preventScroll:true}); return;
    }
    if (e.altKey || e.ctrlKey || e.metaKey) return;
    const target = e.target;
    if (target?.closest?.('input,select,textarea,[contenteditable="true"],[contenteditable=""],[role="textbox"],[role="combobox"],.jv-player-chat-messages')) return;
    // Space / Enter on a focused button or link must retain native activation.
    if ((e.code === 'Space' || e.code === 'Enter') && target?.closest?.('button,a,summary,[role="button"]')) return;
    let handled = true;
    switch (e.code) {
      case 'Space': case 'KeyK':
        if (!e.repeat) togglePlayback();
        break;
      case 'ArrowLeft': seek(n(video.currentTime) - (e.shiftKey ? 60 : 5)); break;
      case 'ArrowRight': seek(n(video.currentTime) + (e.shiftKey ? 60 : 5)); break;
      case 'KeyJ': seek(n(video.currentTime) - (e.shiftKey ? 300 : 10)); break;
      case 'KeyL': seek(n(video.currentTime) + (e.shiftKey ? 300 : 10)); break;
      case 'Home': seek(0); break;
      case 'End': seek(preferredLength()); break;
      case 'KeyM': video.muted = !video.muted; updateControls(); break;
      case 'KeyF': if (!e.repeat) toggleFullscreen(); break;
      case 'Escape':
        if (document.fullscreenElement === el('playerStage')) void document.exitFullscreen();
        else handled = false;
        break;
      case 'ArrowUp':
      case 'ArrowDown': {
        const delta = e.code === 'ArrowUp' ? 0.05 : -0.05;
        video.volume = Math.min(1, Math.max(0, Math.round((video.volume + delta) * 20) / 20));
        video.muted = video.volume === 0;
        updateControls();
        break;
      }
      default:
        if (e.code.startsWith('Digit') && e.code.length === 6 && e.code[5] >= '0' && e.code[5] <= '9' && !e.shiftKey) {
          seek(dvrRangeStart()+(preferredLength()-dvrRangeStart())*Number(e.code[5])/10);
        } else handled = false;
    }
    if (handled) e.preventDefault();
  });
  window.addEventListener('resize',()=>{if(currentView === 'watch')drawActivity()});
  if (typeof ResizeObserver !== 'undefined') {
    new ResizeObserver(() => {
      if (currentRecord && followChat && !searchText) followLatest();
    }).observe(chatScroll);
  }
  el('playerCopyLink').addEventListener('click',async()=>{
    if(!currentRecord) return;
    const url=new URL(window.location.href);
    url.hash='watch/'+encodeURIComponent(currentRecord.id)+(n(video.currentTime)+dvrOffset>=1?'?t='+Math.floor(n(video.currentTime)+dvrOffset):'');
    try {await navigator.clipboard.writeText(url.href);toast('Ссылка на запись скопирована');}
    catch (_) {window.prompt('Скопируйте ссылку на запись',url.href);}
  });
  window.JeyvoPlayerUI={open,openById,back,close,seek,setMarkers,drawActivity,resumePosition};
  // A refresh or pasted URL must load the recording without opening any dialog.
  const initial = typeof readWatchRoute === 'function' ? readWatchRoute() : null;
  if (initial) void openById(initial.id,initial.seconds);
})();
