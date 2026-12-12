'use strict';
// A separate video element keeps preview seeks out of playback history and chat.
(() => {
  const el = id => document.getElementById(id);
  const dialog = el('clipEditor'), preview = el('clipPreview'), player = el('videoPlayer');
  const start = el('clipStart'), end = el('clipEnd'), timeline = el('clipTimeline');
  const left = el('clipLeft'), right = el('clipRight'), save = el('clipSave');
  const minLength = 0.5, maxLength = 600;
  let draft = null, drag = null;
  const clamp = (x, lo, hi) => Math.min(hi, Math.max(lo, x));
  const round = x => Math.round(x * 10) / 10;
  function time(t) {
    const ticks = Math.round(t * 10);
    const pad = x => String(x).padStart(2, '0');
    return [Math.floor(ticks / 36000), Math.floor(ticks / 600) % 60, Math.floor(ticks / 10) % 60].map(pad).join(':') + '.' + ticks % 10;
  }
  function parse(value) {
    const text = value.trim().replace(',', '.');
    if (!/^(?:\d+:){0,2}\d+(?:\.\d)?$/.test(text)) return NaN;
    const parts = text.split(':').map(Number);
    if (parts.slice(1).some(x => x >= 60)) return NaN;
    return round(parts.reduce((seconds, x) => seconds * 60 + x, 0));
  }
  function error(message) {
    el('clipError').textContent = message;
    el('clipError').hidden = !message;
  }
  function valid(a, b) {
    if (!Number.isFinite(a) || !Number.isFinite(b)) return 'Введите время в формате чч:мм:сс.д или в секундах.';
    if (a < 0 || b > draft.duration) return 'Интервал должен помещаться в запись.';
    if (round(b - a) < minLength || round(b - a) > maxLength) return 'Длительность клипа от 0,5 секунды до 10 минут.';
    return '';
  }
  function releaseSampler() {
    const sampler = draft?.sampler;
    if (!sampler) return;
    sampler.onloadedmetadata = sampler.onseeked = sampler.onerror = null;
    sampler.removeAttribute('src');
    sampler.load();
    draft.sampler = null;
  }
  function frameStrip() {
    // The full-recording thumbnail sheet can span several minutes per cell.
    // Decode just eight local frames, one at a time, around this selection.
    releaseSampler();
    const {lo, hi, src} = draft;
    el('clipMin').textContent = time(lo);
    el('clipMax').textContent = time(hi);
    const frames = Array.from({length:8}, () => {
      const canvas = document.createElement('canvas');
      canvas.width = 192;
      canvas.height = 108;
      return canvas;
    });
    el('clipFrames').replaceChildren(...frames);
    const sampler = draft.sampler = document.createElement('video');
    sampler.muted = true;
    sampler.playsInline = true;
    let i = 0;
    function next() {
      if (i === frames.length) { releaseSampler(); return; }
      sampler.currentTime = lo + (i + 0.5) * (hi - lo) / frames.length;
    }
    sampler.onloadedmetadata = next;
    sampler.onseeked = () => {
      if (draft?.sampler !== sampler) return;
      frames[i++].getContext('2d').drawImage(sampler, 0, 0, 192, 108);
      next();
    };
    sampler.onerror = releaseSampler;
    sampler.src = src;
  }
  function fraction(t) { return 100 * (t - draft.lo) / (draft.hi - draft.lo) + '%'; }
  function cursor() {
    if (!draft) return;
    const pos = clamp(preview.currentTime, draft.a, draft.b);
    el('clipCursor').style.left = fraction(pos);
    el('clipPosition').textContent = time(pos);
  }
  function setRange(a, b, edge = left) {
    const d = draft;
    d.a = a; d.b = b; d.pausedAt = null;
    if (d.lo == null || a < d.lo || b > d.hi) {
      const span = Math.min(d.duration, Math.max(120, (b - a) * 1.25));
      d.lo = clamp((a + b - span) / 2, 0, d.duration - span);
      d.hi = d.lo + span;
      frameStrip();
    }
    timeline.style.setProperty('--start', fraction(a));
    timeline.style.setProperty('--end', fraction(b));
    start.value = time(a);
    end.value = time(b);
    el('clipLength').textContent = time(b - a);
    el('clipSelection').style.left = fraction(a);
    el('clipSelection').style.right = 'calc(100% - ' + fraction(b) + ')';
    for (const [handle, value, min, max] of [[left,a,Math.max(0,b-maxLength),b-minLength],[right,b,a+minLength,Math.min(d.duration,a+maxLength)]]) {
      handle.setAttribute('aria-valuemin', round(min));
      handle.setAttribute('aria-valuemax', round(max));
      handle.setAttribute('aria-valuenow', value);
      handle.setAttribute('aria-valuetext', time(value));
    }
    for (const btn of el('clipPresets').children) {
      btn.disabled = Number(btn.dataset.seconds) > d.duration;
      btn.setAttribute('aria-pressed', String(Number(btn.dataset.seconds) === round(b - a)));
    }
    preview.pause();
    preview.currentTime = edge === right ? b - 0.05 : a;
    cursor();
    error('');
  }
  function preset(seconds, center) {
    const span = Math.min(seconds, draft.duration);
    const a = round(clamp(center - span / 2, 0, draft.duration - span));
    setRange(a, round(a + span));
  }
  function adjust(handle, value) {
    const next = round(clamp(value, Number(handle.getAttribute('aria-valuemin')), Number(handle.getAttribute('aria-valuemax'))));
    if (handle === left) setRange(next, draft.b);
    else setRange(draft.a, next, right);
  }
  for (const handle of [left, right]) {
    handle.addEventListener('keydown', e => {
      if (draft?.lo == null) return;
      const sign = {ArrowLeft:-1, ArrowDown:-1, ArrowRight:1, ArrowUp:1}[e.key];
      if (!sign) return;
      e.preventDefault();
      adjust(handle, (handle === left ? draft.a : draft.b) + sign * (e.shiftKey ? 1 : 0.1));
    });
  }
  timeline.addEventListener('pointerdown', e => {
    if (e.button !== 0 || draft?.lo == null || drag) return;
    const rect = timeline.getBoundingClientRect();
    const t = draft.lo + (e.clientX - rect.left) / rect.width * (draft.hi - draft.lo);
    const handle = e.target === left || e.target === right ? e.target : t < draft.a ? left : t > draft.b ? right : null;
    if (handle && handle !== e.target) adjust(handle, t);
    drag = {id:e.pointerId, x:e.clientX, width:rect.width, a:draft.a, b:draft.b, handle};
    timeline.setPointerCapture(e.pointerId);
  });
  timeline.addEventListener('pointermove', e => {
    if (!drag || drag.id !== e.pointerId || !draft) return;
    const delta = (e.clientX - drag.x) / drag.width * (draft.hi - draft.lo);
    if (drag.handle) adjust(drag.handle, (drag.handle === left ? drag.a : drag.b) + delta);
    else {
      const shift = clamp(delta, draft.lo - drag.a, draft.hi - drag.b);
      setRange(round(drag.a + shift), round(drag.b + shift));
    }
  });
  timeline.addEventListener('lostpointercapture', () => { drag = null; });
  function readFields() {
    if (draft?.lo == null) return false;
    const a = parse(start.value), b = parse(end.value);
    const message = valid(a, b);
    if (message) { error(message); return false; }
    if (a !== draft.a || b !== draft.b) setRange(a, b, b !== draft.b ? right : left);
    return true;
  }
  for (const field of [start, end]) {
    // Clear a corrected range before blur so the dialog cannot recenter
    // between pointer-down and pointer-up on the preview button.
    field.addEventListener('input', () => {
      if (draft && !el('clipError').hidden && !valid(parse(start.value), parse(end.value))) error('');
    });
    field.addEventListener('change', readFields);
  }
  el('clipPresets').addEventListener('click', e => {
    if (draft?.lo != null && e.target.dataset.seconds) preset(Number(e.target.dataset.seconds), (draft.a + draft.b) / 2);
  });
  function toggle() {
    if (!draft || draft.lo == null || !readFields()) return;
    if (!preview.paused) { draft.pausedAt = preview.currentTime; preview.pause(); return; }
    const current = draft;
    if (!current.pausedAt || preview.currentTime >= current.b) preview.currentTime = current.a;
    preview.play().catch(err => {
      if (draft === current && err.name !== 'AbortError') error('Не удалось воспроизвести фрагмент.');
    });
  }
  el('clipPlay').addEventListener('click', toggle);
  preview.addEventListener('click', toggle);
  preview.addEventListener('play', () => {
    el('clipPlay').textContent = 'Пауза';
    const tick = () => {
      if (!draft || preview.paused) return;
      if (preview.currentTime >= draft.b) preview.pause();
      cursor();
      if (!preview.paused) requestAnimationFrame(tick);
    };
    requestAnimationFrame(tick);
  });
  preview.addEventListener('pause', () => { el('clipPlay').textContent = 'Смотреть'; });
  preview.addEventListener('error', () => { if (draft) error('Исходное видео недоступно.'); });
  preview.addEventListener('loadedmetadata', () => {
    if (!draft || !Number.isFinite(preview.duration)) return;
    draft.duration = Math.floor(preview.duration * 10) / 10;
    if (draft.duration < minLength) { error('Запись слишком короткая.'); return; }
    preset(30, draft.at);
    el('clipForm').removeAttribute('aria-busy');
    save.disabled = false;
  });
  function close(resume = false) {
    if (!draft) return;
    const restart = resume && draft.wasPlaying;
    releaseSampler();
    draft = drag = null;
    preview.pause();
    preview.removeAttribute('src');
    preview.load();
    el('clipFrames').replaceChildren();
    dialog.close();
    if (restart) player.play().catch(() => {});
  }
  for (const id of ['clipCancel','clipClose']) el(id).addEventListener('click', () => close(true));
  dialog.addEventListener('close', () => { if (!dialog.open) close(true); });
  el('clipForm').addEventListener('submit', async e => {
    e.preventDefault();
    if (!draft || save.disabled || !readFields()) return;
    const current = draft;
    const half = round(current.b - current.a) / 2;
    save.disabled = true;
    preview.pause();
    try {
      await current.save({at_seconds:current.a + half, before_seconds:half, after_seconds:half, exact:true});
      if (draft === current) close(true);
    } catch (err) {
      if (draft === current) { error(err.message); save.disabled = false; }
    }
  });
  function open({at, src, save:submit}) {
    if (draft) return;
    draft = {at, src, save:submit, wasPlaying:!player.paused};
    player.pause();
    save.disabled = true;
    preview.volume = player.volume;
    preview.muted = player.muted;
    dialog.showModal();
    error('');
    start.value = end.value = '';
    for (const id of ['clipPosition','clipLength','clipMin','clipMax']) el(id).textContent = '';
    el('clipForm').setAttribute('aria-busy', 'true');
    preview.src = src;
    preview.load();
  }
  window.JeyvoClipEditor = {open, close};
})();
