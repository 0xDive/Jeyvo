'use strict';
// Browser preferences only. Theme/density never call the server settings API.
// Dialog artwork uses static markup and CSS preview tokens; no external assets.
(() => {
  const byId = id => document.getElementById(id);
  const picker = byId('themePickerDialog');
  const container = byId('themePickerGrid');
  const openButton = byId('openThemePicker');
  if (!picker || !container || !openButton || !window.JeyvoAppearance || !window.JeyvoDensity) return;

  const groups = [
    {title:'Автоматически', items:[['system','Как в системе','Авто']]},
    {title:'Базовые', items:[['graphite','Graphite','Тёмная'],['graphite-light','Graphite','Светлая'],['dark','Тёмная','Классическая'],['light','Светлая','Классическая']]},
    {title:'Цветовые палитры', items:[
      ['everforest-dark','Everforest','Тёмная'],['everforest-light','Everforest','Светлая'],
      ['gruvbox-dark','Gruvbox','Тёмная'],['gruvbox-light','Gruvbox','Светлая'],
      ['nord','Nord','Тёмная'],['nord-light','Nord','Светлая'],
      ['catppuccin','Catppuccin Mocha','Тёмная'],['catppuccin-light','Catppuccin Latte','Светлая'],
      ['tokyo-night','Tokyo Night','Тёмная'],['tokyo-night-light','Tokyo Day','Светлая']
    ]}
  ];
  const themes = new Map(groups.flatMap(group => group.items.map(([id,name,variant]) => [id,{name,variant}])));
  const byChoice = new Map();
  const sections = [];
  let selectedFilter = 'all';
  const create = (tag, className, text) => {
    const el = document.createElement(tag);
    if (className) el.className = className;
    if (text !== undefined) el.textContent = text;
    return el;
  };

  for (const group of groups) {
    const section = create('section','jv-theme-dialog-category');
    const title = create('h3','',group.title);
    const cards = create('div','jv-theme-dialog-cards');
    section.append(title,cards);
    for (const [id,name,variant] of group.items) {
      const card = create('button','jv-theme-option');
      card.type = 'button';
      card.dataset.themeChoice = id;
      card.setAttribute('aria-label',`Применить тему ${name}, ${variant.toLowerCase()}`);
      card.setAttribute('aria-pressed','false');
      const preview = create('span','jv-theme-option-preview');
      preview.setAttribute('aria-hidden','true');
      const side = create('span','jv-theme-option-side');
      for(let i=0;i<3;i++) side.append(create('i'));
      const body = create('span','jv-theme-option-body');
      const head = create('span','jv-theme-option-headbar');
      head.append(create('b'),create('i'));
      const content = create('span','jv-theme-option-content');
      content.append(create('i'),create('i'));
      body.append(head,content,create('span','jv-theme-option-stripe'));
      preview.append(side,body);
      const label = create('span','jv-theme-option-label');
      const labelText = create('strong','',name);
      const suffix = create('small','',variant);
      const check = create('span','jv-theme-option-check','✓');
      check.hidden = true;
      label.append(labelText,suffix,check);
      card.append(preview,label);
      card.addEventListener('click',()=>{
        window.JeyvoAppearance.set(id);
        syncAppearance();
        byId('themePickerStatus').textContent = `Применено: ${themeDisplayName(id)}.`;
      });
      cards.append(card);
      byChoice.set(id,{card,check,section});
    }
    container.append(section);
    sections.push({element:section,ids:group.items.map(item=>item[0])});
  }
  function themeDisplayName(id) {
    const t=themes.get(id);
    return t ? `${t.name} · ${t.variant.toLowerCase()}` : 'Как в системе';
  }
  function isLight(id) {return id==='light' || id.endsWith('-light');}
  function syncAppearance() {
    const value = window.JeyvoAppearance.current();
    byId('currentThemeName').textContent = themeDisplayName(value);
    const select=byId('themeSelect');
    if(select)select.value=value;
    for(const [id,{card,check}] of byChoice) {
      const active=id===value;
      card.setAttribute('aria-pressed', String(active));
      check.hidden=!active;
    }
    for(const button of document.querySelectorAll('[data-density-choice]')) {
      button.setAttribute('aria-pressed',String(button.dataset.densityChoice === window.JeyvoDensity.current()));
    }
  }
  function updateFilter(filter) {
    selectedFilter=['all','light','dark'].includes(filter) ? filter : 'all';
    for(const button of document.querySelectorAll('[data-theme-filter]'))
      button.setAttribute('aria-pressed',String(button.dataset.themeFilter===selectedFilter));
    for(const [id,{card}] of byChoice)
      card.hidden=selectedFilter !== 'all' && id !== 'system' && (selectedFilter === 'light' ? !isLight(id) : isLight(id));
    for(const section of sections)
      section.element.hidden = section.ids.every(id => byChoice.get(id).card.hidden);
  }
  openButton.addEventListener('click',()=>{
    syncAppearance();
    updateFilter('all');
    byId('themePickerStatus').textContent = 'Выбранная тема уже сохранена в этом браузере.';
    picker.showModal();
  });
  byId('themePickerClose').addEventListener('click',()=>picker.close());
  byId('themePickerDone').addEventListener('click',()=>picker.close());
  for(const button of document.querySelectorAll('[data-theme-filter]'))
    button.addEventListener('click',()=>updateFilter(button.dataset.themeFilter));
  for(const button of document.querySelectorAll('[data-density-choice]'))
    button.addEventListener('click',()=>window.JeyvoDensity.set(button.dataset.densityChoice));
  window.JeyvoSettingsUI={syncAppearance};
  syncAppearance();
})();
