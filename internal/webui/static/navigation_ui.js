'use strict';
// Navigation discovery, keyboard flow and progressive disclosure.
(() => {
  const el = id => document.getElementById(id);
  const sidebarMore = el('sidebarMore');
  if (sidebarMore) {
    const horizontal = () => window.matchMedia('(min-width: 901px)').matches &&
      document.documentElement.dataset.sidebarCollapsed === 'true';
    const sync = () => {
      if (horizontal()) sidebarMore.open = false;
      else if (sidebarMore.querySelector('.nav-link.active')) sidebarMore.open = true;
    };
    const nav = el('appSidebar');
    const observer = new MutationObserver(sync);
    observer.observe(nav, {attributes:true, attributeFilter:['class'], subtree:true});
    observer.observe(document.documentElement, {attributes:true, attributeFilter:['data-sidebar-collapsed']});
    window.matchMedia('(min-width: 901px)').addEventListener?.('change', sync);
    sync();
    document.addEventListener('click', event => {
      if (horizontal() && (!sidebarMore.contains(event.target) || event.target.closest('.nav-link'))) sidebarMore.open = false;
    });
    document.addEventListener('keydown', event => {
      if (event.key === 'Escape' && horizontal() && sidebarMore.open) {
        sidebarMore.open = false;
        sidebarMore.querySelector('summary').focus();
      }
    });
  }

  const advanced = el('libraryAdvancedFilters');
  const counter = el('libraryAdvancedCount');
  const advancedFields = el('libraryAdvancedFields');
  if (advanced && advancedFields) {
    const syncDisclosure = () => {
      advancedFields.hidden = !advanced.open;
      advanced.querySelector('summary')?.setAttribute('aria-expanded', String(advanced.open));
    };
    advanced.addEventListener('toggle', syncDisclosure);
    syncDisclosure();
  }

  const keys = ['recordingStatusFilter','recordingChannelFilter','recordingVerifyFilter','libraryFolderFilter','libraryTagFilter'];
  const controls = [...keys, 'recordingSearch', 'libraryOnlyFavorites'].map(el).filter(Boolean);
  function clearFilters() {
    for (const control of controls) {
      if (control.type === 'checkbox') control.checked = false;
      else control.value = '';
    }
    if (advanced) advanced.open = false;
    if (counter) counter.hidden = true;
  }
  document.querySelectorAll('.brand-home').forEach(link => link.addEventListener('click', event => {
    if (event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    clearFilters();
    openLibraryHome();
  }));

  if (advanced && counter) {
    const hasValue = control => control.type === 'checkbox' ? control.checked : !!control.value.trim();
    const sync = () => {
      const count = keys.filter(key => {const field = el(key);return field && hasValue(field);}).length;
      counter.textContent = String(count);
      counter.hidden = !count;
    };
    for(const control of controls){control.addEventListener('input',sync);control.addEventListener('change',sync);}
    el('libraryResetFilters')?.addEventListener('click', () => {
      clearFilters();
      // A single change reloads the full archive after all controls have been cleared.
      const control = el('recordingStatusFilter');
      if (control) {
        control.dispatchEvent(new Event('change', {bubbles:true}));
      }
      el('recordingSearch')?.focus();
    });
    sync();
    // Fetching saved folders or restoring filters may update controls later.
    const library = el('view-library');
    if(library){const observer=new MutationObserver(sync);observer.observe(library,{attributes:true,subtree:false,attributeFilter:['class','hidden']});}
  }

  // Quick keyboard access when reviewing a large archive. Do not steal '/'
  // while editing a field, playing video, or using a modal.
  document.addEventListener('keydown', event => {
    if (event.key !== '/' || event.ctrlKey || event.metaKey || event.altKey || event.shiftKey) return;
    const focused = document.activeElement;
    if (focused?.matches('input,textarea,select,[contenteditable="true"]') || document.querySelector('dialog[open]')) return;
    const view = document.querySelector('.view.active');
    if (view?.id === 'view-library' && !el('libraryRecordsPanel')?.hidden) {
      event.preventDefault();el('recordingSearch')?.focus();
    } else if (view?.id === 'view-channels') {
      event.preventDefault();el('channelSearch')?.focus();
    }
  });
})();
