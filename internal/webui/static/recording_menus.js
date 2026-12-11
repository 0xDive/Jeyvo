'use strict';
// Native disclosure menus keep keyboard semantics. Because data tables use
// horizontal scrolling, their contents float at viewport coordinates to avoid
// clipping by a scroll container. No injected HTML, no inline style attribute.
(() => {
  const menus=':is(.jv-record-menu,.jv-recovery-more)';
  const position=menu=>{
    if(!menu.open)return;
    const trigger=menu.querySelector('summary');
    const panel=menu.querySelector('.jv-record-menu-items,.jv-recovery-more-items');
    if(!trigger||!panel)return;
    const rect=trigger.getBoundingClientRect();
    const panelWidth=Math.min(220,window.innerWidth-16);
    panel.style.left=Math.max(8,Math.min(window.innerWidth-panelWidth-8,rect.right-panelWidth))+'px';
    const height=panel.offsetHeight;
    const top=rect.bottom+4+height<=window.innerHeight-8 ? rect.bottom+4 : rect.top-height-4;
    panel.style.top=Math.max(8,top)+'px';
  };
  document.addEventListener('click',event=>{
    const summary=event.target.closest(`${menus} > summary`);
    if(summary){
      const menu=summary.parentElement;
      document.querySelectorAll(`${menus}[open]`).forEach(item=>{if(item!==menu)item.open=false;});
      requestAnimationFrame(()=>position(menu));
      return;
    }
    const clicked=event.target.closest(menus);
    document.querySelectorAll(`${menus}[open]`).forEach(item=>{if(item!==clicked)item.open=false;});
  });
  document.addEventListener('keydown',event=>{
    if(event.key==='Escape')document.querySelectorAll(`${menus}[open]`).forEach(menu=>menu.open=false);
  });
  document.addEventListener('toggle',event=>{
    if(event.target.matches?.(menus)&&event.target.open)position(event.target);
  },true);
  // Scrolling invalidates anchored geometry. Closing avoids a misplaced menu.
  document.addEventListener('scroll',event=>{
    if(event.target.closest?.('.jv-record-menu,.jv-recovery-more'))return;
    document.querySelectorAll(`${menus}[open]`).forEach(menu=>menu.open=false);
  },true);
  document.addEventListener('click',event=>{
    if(event.target.closest('#recordDetailMore .jv-record-action-menu-items button')){
      const menu=document.getElementById('recordDetailMore');
      if(menu)menu.open=false;
    }
  });
})();
