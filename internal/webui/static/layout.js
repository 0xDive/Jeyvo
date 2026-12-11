// Stateless layout rules, shared between first paint and interactive controls.
// Keep drag sizing separate from the explicit collapsed / expanded state.
(function (target) {
  'use strict';
  const MIN_WIDTH = 180;
  const MAX_WIDTH = 420;
  const DEFAULT_WIDTH = 220;
  function clampWidth(value) {
    const number = Number(value);
    return Number.isFinite(number)
      ? Math.min(MAX_WIDTH, Math.max(MIN_WIDTH, number))
      : DEFAULT_WIDTH;
  }
  function widthFromDrag(startWidth, startX, currentX) {
    return clampWidth(startWidth + (currentX - startX));
  }
  function activeSettingsSection(sections, referenceY, atBottom) {
    if (!sections.length) return null;
    if (atBottom) return sections[sections.length - 1].id;
    let result = sections[0].id;
    for (const section of sections) {
      if (section.top <= referenceY) result = section.id;
    }
    return result;
  }
  target.JeyvoLayout = {MIN_WIDTH, MAX_WIDTH, DEFAULT_WIDTH, clampWidth, widthFromDrag, activeSettingsSection};
})(window);
