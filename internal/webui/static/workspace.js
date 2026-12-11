'use strict';
// Global navigation and theme switch. This is deliberately local and does not
// require an external search service or transmit channel names anywhere.
(function () {
  const root = document.documentElement;
  const dialog = document.getElementById('workspaceCommand');
  const trigger = document.getElementById('workspaceSearch');
  const input = document.getElementById('workspaceCommandInput');
  const results = document.getElementById('workspaceCommandResults');
  const close = document.getElementById('workspaceCommandClose');
  const title = document.getElementById('workspacePageName');
  const toggle = document.getElementById('workspaceThemeToggle');
  const densityButton = document.getElementById('workspaceDensityToggle');
  const densitySelect = document.getElementById('densitySelect');
  const pages = [...document.querySelectorAll('.nav-link[data-view]')].map(el => ({
    label: el.getAttribute('aria-label') || el.title || el.textContent.trim(),
    target: el,
    keywords: el.dataset?.keywords || ''
  }));
  if (!dialog || !trigger || !input || !results || !toggle || !title) return;
  const open = () => {
    input.value = '';
    populate('');
    if (!dialog.open) dialog.showModal();
    input.focus();
  };
  const navigate = target => {
    dialog.close();
    // Use the same listener as the normal sidebar. Avoid a second router.
    target.click();
  };
  const resultItems = () => [...results.children].filter(item => item.className === 'workspace-command-item');
  function selectResult(index, scroll = false) {
    const items = resultItems();
    if (!items.length) {
      input.removeAttribute?.('aria-activedescendant');
      return;
    }
    const chosen = (index + items.length) % items.length;
    items.forEach((item, i) => item.setAttribute('aria-selected', String(i === chosen)));
    input.setAttribute('aria-activedescendant', items[chosen].id);
    if (scroll) items[chosen].scrollIntoView?.({block: 'nearest'});
  }
  function populate(query) {
    const normalized = query.trim().toLocaleLowerCase('ru');
    results.replaceChildren();
    const found = pages.filter(page => (page.label + ' ' + page.keywords).toLocaleLowerCase('ru').includes(normalized));
    for (const [i, {label, target}] of found.entries()) {
      const item = document.createElement('button');
      item.type = 'button';
      item.className = 'workspace-command-item';
      item.id = `workspaceCommandResult${i}`;
      item.textContent = label;
      item.setAttribute('role', 'option');
      item.addEventListener('click', () => navigate(target));
      results.append(item);
    }
    if (!found.length) {
      const noResults = document.createElement('p');
      noResults.className = 'workspace-command-empty';
      noResults.textContent = 'Разделы не найдены';
      results.append(noResults);
    }
    selectResult(0);
  }
  function syncPage() {
    // Playback is a child of the media library, but has its own page title.
    if (document.getElementById('view-watch')?.classList?.contains?.('active')) {
      title.textContent = 'Просмотр записи';
      return;
    }
    const active = document.querySelector('.nav-link[data-view].active');
    if (active) title.textContent = active.getAttribute('aria-label') || active.title;
  }
  const nav = document.getElementById('appSidebar');
  if (nav) new MutationObserver(syncPage).observe(nav, {attributes:true,attributeFilter:['class'],subtree:true});
  syncPage();
  trigger.addEventListener('click', open);
  close.addEventListener('click', () => dialog.close());
  input.addEventListener('input', () => populate(input.value));
  input.addEventListener('keydown', event => {
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      const items = resultItems();
      if (!items.length) return;
      event.preventDefault();
      const current = items.findIndex(item => item.getAttribute('aria-selected') === 'true');
      selectResult(event.key === 'ArrowDown' ? current + 1 : (current < 0 ? 0 : current) - 1, true);
    } else if (event.key === 'Enter') {
      const items = resultItems();
      const selected = items.find(item => item.getAttribute('aria-selected') === 'true') || items[0];
      if (selected) { event.preventDefault(); selected.click(); }
    }
  });
  let closeMobileOnEscape = null;
  document.addEventListener('keydown', event => {
    if (event.key === 'Escape' && closeMobileOnEscape) closeMobileOnEscape(event);
    if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'k') {
      event.preventDefault();
      if (dialog.open) dialog.close(); else open();
    }
  });
  // Light dismiss: click directly on the dark backdrop to close a dialog.
  // Clicking inside its box or dragging out of the box must not close it.
  // Keep native light-dismiss disabled so Chromium/Firefox and older browsers
  // have the same behavior. Escape and the existing close buttons still work.
  for (const modal of document.querySelectorAll('dialog')) {
    modal.setAttribute('closedby', 'closerequest');
    const onBackdrop = event => {
      if (event.target !== modal) return false;
      const rect = modal.getBoundingClientRect();
      return event.clientX < rect.left || event.clientX > rect.right ||
        event.clientY < rect.top || event.clientY > rect.bottom;
    };
    let backdropPointerDown = false;
    modal.addEventListener('pointerdown', event => {
      backdropPointerDown = event.button === 0 && onBackdrop(event);
    });
    modal.addEventListener('pointercancel', () => { backdropPointerDown = false; });
    modal.addEventListener('click', event => {
      const closeFromBackdrop = backdropPointerDown && event.button === 0 && onBackdrop(event);
      backdropPointerDown = false;
      if (closeFromBackdrop && modal.open) modal.close();
    });
  }
  toggle.addEventListener('click', () => {
    // All palettes preserve their family when switching between day and night.
    window.JeyvoAppearance?.toggle?.();
  });
  if (densityButton && densitySelect && window.JeyvoDensity) {
    window.JeyvoDensity.set(window.JeyvoDensity.current(), false);
    densityButton.addEventListener('click', () => window.JeyvoDensity.toggle());
    densitySelect.addEventListener('change', () => window.JeyvoDensity.set(densitySelect.value));
  }

  // Small screens use one accessible navigation drawer, not two horizontal
  // navigation strips which require swiping past every section.
  const mobileToggle = document.getElementById('mobileNavToggle');
  const backdrop = document.getElementById('mobileNavBackdrop');
  const sidebar = document.getElementById('appSidebar');
  if (mobileToggle && backdrop && sidebar) {
    const narrow = window.matchMedia('(max-width: 900px)');
    const setOpen = (value, returnFocus = false) => {
      const open = !!value && narrow.matches;
      root.dataset.mobileNav = open ? 'open' : 'closed';
      mobileToggle.setAttribute('aria-expanded', String(open));
      mobileToggle.setAttribute('aria-label', open ? 'Закрыть навигацию' : 'Открыть навигацию');
      backdrop.hidden = !open;
      sidebar.inert = !open && narrow.matches;
      if (open) sidebar.querySelector('.nav-link.active')?.focus();
      else if (returnFocus) mobileToggle.focus();
    };
    mobileToggle.addEventListener('click', () => setOpen(root.dataset.mobileNav !== 'open', true));
    backdrop.addEventListener('click', () => setOpen(false, true));
    sidebar.addEventListener('click', event => {
      if (event.target.closest('.nav-link[data-view], .brand-home')) setOpen(false);
    });
    closeMobileOnEscape = event => {
      if (root.dataset.mobileNav === 'open') {
        event.preventDefault();
        setOpen(false, true);
      }
    };
    sidebar.addEventListener('keydown', event => {
      if (event.key !== 'Tab' || root.dataset.mobileNav !== 'open') return;
      const nodes = [...sidebar.querySelectorAll('button:not([disabled]), a[href], input:not([disabled])')];
      const elements = nodes.filter(el => el.getClientRects().length);
      if (!elements.length) return;
      if (event.shiftKey && document.activeElement === elements[0]) { event.preventDefault(); elements[elements.length - 1].focus(); }
      else if (!event.shiftKey && document.activeElement === elements[elements.length - 1]) { event.preventDefault(); elements[0].focus(); }
    });
    narrow.addEventListener?.('change', () => setOpen(false));
    setOpen(false);
  }
})();
