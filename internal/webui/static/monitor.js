'use strict';
// Stateless helpers used by both the live dashboard and frontend tests.
(function(root) {
  function safeNumber(v) { const n=Number(v);return Number.isFinite(n) ? Math.max(0,n) : 0; }
  function indicator(health) {
    return ({critical:'Критично',warning:'Внимание',ok:'Норма',waiting:'Ожидание',idle:'Неактивен'})[health] || 'Нет данных';
  }
  function eventParams(filters, offset=0, limit=100) {
    const q=new URLSearchParams();
    for (const [name,key] of [['level','level'],['kind','kind'],['channel_id','channel'],['record_id','record'],['q','search']]) {
      const value=String(filters[key]||'').trim();
      if(value) q.set(name,value);
    }
    if(filters.since) q.set('since',filters.since);
    if(filters.until) q.set('until',filters.until);
    q.set('offset',String(Math.max(0,Math.floor(safeNumber(offset)))));
    q.set('limit',String(Math.max(1,Math.min(200,Math.floor(safeNumber(limit))))));
    return q.toString();
  }
  function chartSeries(points,key) {
    return (points||[]).filter(p => p && Number.isFinite(Date.parse(p.at)))
      .map(p => ({x:Date.parse(p.at),y:key==='cpu_percent' && !p.cpu_sampled ? null : safeNumber(p[key])}));
  }
  const rangeSeconds={"15m":900,"1h":3600,"6h":21600,"24h":86400};
  function chartWindow(range, end=Date.now()) {
    const endTime=Number(end);
    const seconds=rangeSeconds[range]||3600;
    return {start:endTime-seconds*1000,end:endTime};
  }
  root.JeyvoMonitor={indicator,eventParams,chartSeries,chartWindow,safeNumber};
})(typeof window!=='undefined' ? window : globalThis);
