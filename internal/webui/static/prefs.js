'use strict';
// Loaded synchronously before CSS to avoid flashing a different theme.
(function () {
  const themePairs = Object.freeze({
    graphite: 'graphite-light', 'graphite-light': 'graphite',
    dark: 'light', light: 'dark',
    'everforest-dark': 'everforest-light', 'everforest-light': 'everforest-dark',
    'gruvbox-dark': 'gruvbox-light', 'gruvbox-light': 'gruvbox-dark',
    nord: 'nord-light', 'nord-light': 'nord',
    catppuccin: 'catppuccin-light', 'catppuccin-light': 'catppuccin',
    'tokyo-night': 'tokyo-night-light', 'tokyo-night-light': 'tokyo-night'
  });
  const themes = ['system', ...Object.keys(themePairs)];
  const root = document.documentElement;
  const get = (key) => {try {return localStorage.getItem(key)} catch(_) {return null}};
  const systemIsLight = () => window.matchMedia('(prefers-color-scheme: light)').matches;
  function apply(value) {
    if (!themes.includes(value)) value = 'system';
    root.dataset.theme = value;
    const light = value === 'light' || value.endsWith('-light') || (value === 'system' && systemIsLight());
    root.style.colorScheme = light ? 'light' : 'dark';
    const meta = document.querySelector('meta[name="theme-color"]');
    if(meta) meta.content = light ? '#f4f7f8' : '#0b0e12';
  }
  const initial=get('jeyvo.theme') || 'graphite';
  const width = Number(get('jeyvo.sidebarWidth'));
  root.style.setProperty('--sidebar-width', window.JeyvoLayout.clampWidth(width || 252)+'px');
  root.dataset.sidebarCollapsed=get('jeyvo.sidebarCollapsed') === 'false' ? 'false':'true';
  apply(initial);
  function set(value, persist=true) {
    apply(value);
    if (persist) { try { localStorage.setItem('jeyvo.theme', root.dataset.theme); } catch (_) {} }
    const select = document.getElementById?.('themeSelect');
    if (select) select.value = root.dataset.theme;
    const toggle = document.getElementById?.('workspaceThemeToggle');
    if (toggle) {
      const light = root.dataset.theme === 'light' || root.dataset.theme.endsWith('-light') || (root.dataset.theme === 'system' && systemIsLight());
      toggle.setAttribute('aria-label', `Переключить на ${light ? 'тёмную' : 'светлую'} тему`);
      toggle.setAttribute('title', `Переключить на ${light ? 'тёмную' : 'светлую'} тему`);
      toggle.setAttribute('aria-pressed', String(light));
    }
    window.JeyvoSettingsUI?.syncAppearance?.();
  }
  function toggle() {
    const current = root.dataset.theme;
    // 'system' has no fixed palette: use the neutral counterpart for the current OS mode.
    const next = current === 'system' ? (systemIsLight() ? 'dark' : 'light') : themePairs[current];
    set(next || current);
    return root.dataset.theme;
  }
  const densityKey = 'jeyvo.density';
  const savedDensity = get(densityKey) === 'compact' ? 'compact' : 'normal';
  root.dataset.density = savedDensity; // before CSS, without a flash of wrong spacing
  function setDensity(value, persist=true) {
    const next = value === 'compact' ? 'compact' : 'normal';
    root.dataset.density = next;
    if (persist) { try { localStorage.setItem(densityKey, next); } catch (_) {} }
    const select = document.getElementById?.('densitySelect');
    if (select) select.value = next;
    const toggle = document.getElementById?.('workspaceDensityToggle');
    if (toggle) {
      const compact = next === 'compact';
      toggle.setAttribute('aria-pressed', String(compact));
      toggle.setAttribute('aria-label', compact ? 'Включить обычную плотность' : 'Включить компактную плотность');
      toggle.setAttribute('title', compact ? 'Обычная плотность' : 'Компактная плотность');
    }
    window.JeyvoSettingsUI?.syncAppearance?.();
    return next;
  }
  window.JeyvoDensity = {set:setDensity, toggle:()=>setDensity(root.dataset.density === 'compact' ? 'normal':'compact'), current:()=>root.dataset.density};
  window.JeyvoAppearance = { themes, apply, set, toggle, pairs:themePairs, current: () => root.dataset.theme };
  window.matchMedia('(prefers-color-scheme: light)').addEventListener?.('change',()=>{
    if(root.dataset.theme==='system') set('system', false);
  });
})();
