'use strict';
// Pure piecewise video/chat time mapping for a captured HLS clock. A time jump
// does NOT create imaginary video frames. Chat events inside a missing interval
// seek to the first surviving media position after that interval.
(() => {
  const safe = n => Number.isFinite(n) ? n : 0;
  function offsetAt(points, mediaTime) {
    if (!Array.isArray(points) || !points.length) return 0;
    let low = 0, high = points.length;
    while (low < high) {
      const mid = (low + high) >>> 1;
      if (points[mid].at_seconds <= mediaTime) low = mid + 1;
      else high = mid;
    }
    const point = points[Math.max(0, low - 1)];
    return safe(point.chat_seconds - point.at_seconds);
  }
  function videoAtChat(points, chatTime) {
    if (!Array.isArray(points) || !points.length) return Math.max(0, chatTime);
    const first = points[0];
    let offset = safe(first.chat_seconds - first.at_seconds);
    for (let i = 1; i < points.length; i++) {
      const next = points[i];
      const at = safe(next.at_seconds);
      const nextOffset = safe(next.chat_seconds - at);
      if (chatTime < at + Math.min(offset, nextOffset)) break;
      // The gap exists on the stream clock, not on the file timeline.
      // Seeking into that interval lands on the next preserved frame.
      if (nextOffset > offset && chatTime < at + nextOffset) return at;
      offset = nextOffset;
    }
    return Math.max(0, chatTime - offset);
  }
  window.JeyvoTimelineMath = {offsetAt, videoAtChat};
})();
