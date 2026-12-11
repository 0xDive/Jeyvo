/* Shared, dependency-free parsing for timeline navigation and marker editing. */
'use strict';
(function () {
  const max = 7 * 24 * 3600;
  function parseTimecode(value) {
    const raw = String(value ?? '').trim().replace(',', '.');
    if (!raw) return null;
    const parts = raw.split(':');
    if (parts.length > 3 || !parts.every(p => /^\d+(?:\.\d+)?$/.test(p))) return null;
    const chunks = parts.map(Number);
    if (chunks.some(n => !Number.isFinite(n) || n < 0)) return null;
    if (chunks.length > 1 && (chunks[chunks.length - 1] >= 60 || chunks[chunks.length - 2] >= 60 && chunks.length === 3)) return null;
    if (chunks.slice(0, -1).some(n => !Number.isInteger(n))) return null;
    const seconds = chunks.reduce((sum, n) => sum * 60 + n, 0);
    return Number.isFinite(seconds) && seconds >= 0 && seconds <= max ? seconds : null;
  }
  function formatTimecode(value) {
    const n = Number(value);
    if (!Number.isFinite(n) || n < 0) return '00:00:00';
    const secs = Math.floor(n);
    const pad = x => String(x).padStart(2, '0');
    return `${pad(Math.floor(secs / 3600))}:${pad(Math.floor(secs / 60) % 60)}:${pad(secs % 60)}`;
  }
  window.JeyvoTimecodes = Object.freeze({parseTimecode, formatTimecode});
})();
