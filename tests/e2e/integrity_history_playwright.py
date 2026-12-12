#!/usr/bin/env python3
"""Current integrity page: advanced details, status and safe text rendering.
History is separately covered by history_playwright.py.
"""
import json
import re
from pathlib import Path
from urllib.parse import urlparse
from playwright.sync_api import sync_playwright
from browser_support import launch_chromium, output_dir

OUT=output_dir()
ROOT=Path(__file__).resolve().parents[2] / 'internal' / 'webui' / 'static'
records={
 'total':2,'counts':{'missing':1,'seek':1,'full':0},'needs_attention':1,'not_fully_checked':2,'offset':0,'limit':50,
 'items':[
  {'id':'r1','name':'stintik','title':'Вчерашний стрим','platform':'twitch','started_at':'2026-10-22T10:00:00Z','duration_seconds':3600,'file_duration_seconds':3600,'state':'seek','note':'Проверены контрольные перемотки, не все кадры','checked_at':'2026-10-22T11:00:00Z','bytes':1234567890,'source_count':3,'is_vod':False,'capture_gaps':0,'has_chat':True},
  {'id':'r2','name':'example','title':'<img src=x onerror=alert(1)>','platform':'twitch','started_at':'2026-10-20T10:00:00Z','duration_seconds':3600,'file_duration_seconds':0,'state':'missing','note':'Файл отсутствует','bytes':200,'source_count':0,'is_vod':True,'capture_gaps':1,'has_chat':False}
 ]
}
history={
 'total_sessions':2,'has_possible_matches':True,
 'streamers':[{'key':'twitch:stintik','name':'stintik','platform':'twitch','sessions':1,'copies':2},{'key':'twitch:another','name':'another','platform':'twitch','sessions':1,'copies':1}],
 'sessions':[
 {'id':'history_r1','streamer':'stintik','streamer_key':'twitch:stintik','platform':'twitch','started_at':'2026-10-22T10:00:00Z','title':'Playing today','match':'possible_overlap','copies':[
   {'record_id':'r1','kind':'captured','title':'Playing today','started_at':'2026-10-22T10:00:00Z','duration_seconds':3600,'bytes':1230000000,'verification':'verified','has_chat':True},
   {'record_id':'r3','kind':'vod','title':'Playing today','started_at':'2026-10-22T10:01:00Z','duration_seconds':3590,'bytes':1000000000,'verification':'verified','has_chat':False,'vod_id':'2989617750'}]},
 {'id':'history_r2','streamer':'another','streamer_key':'twitch:another','platform':'twitch','started_at':'2026-10-20T10:00:00Z','title':'Another show','match':'independent','copies':[{'record_id':'r2','kind':'captured','title':'Another show','started_at':'2026-10-20T10:00:00Z','duration_seconds':4000,'bytes':1000000,'verification':'basic','has_chat':False}]}
 ]
}

def run():
 with sync_playwright() as p:
  browser=launch_chromium(p, headless=True,args=['--no-sandbox','--disable-dev-shm-usage'])
  for width,height in [(1600,900),(1024,768),(390,844)]:
   page=browser.new_page(viewport={'width':width,'height':height})
   errors=[];page.on('pageerror',lambda ex:errors.append(str(ex)))
   markup=(ROOT/'index.html').read_text()
   markup=re.sub(r'<script\b[^>]*>.*?</script>', '',markup,flags=re.I|re.S)
   for filename in ['styles.css','recording_pages.css','integrity_history_ui.css']:
    markup=markup.replace(f'<link rel="stylesheet" href="/{filename}">','<style>'+(ROOT/filename).read_text()+'</style>')
   page.set_content(markup,wait_until='domcontentloaded')
   page.evaluate('''([records,history])=>{
     window.api=async path=>{
       if(path.startsWith('/api/integrity?'))return records;
       if(path==='/api/streamer-history/duplicates')return {running:false,completed:false};
       if(path.startsWith('/api/streamer-history?')){
         const query=new URL('http://localhost'+path).searchParams;
         const sessions=history.sessions.filter(s=>(!query.get('streamer')||s.streamer_key===query.get('streamer'))&&(!query.get('q')||JSON.stringify(s).toLowerCase().includes(query.get('q').toLowerCase())));
         return {...history,sessions,total_sessions:sessions.length,available_sessions:history.sessions.length,total_copies:sessions.reduce((n,s)=>n+s.copies.length,0)};
       }
       return {};
     };
     window.escapeHtml=s=>String(s??'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
     window.bytes=n=>`${Math.round(Number(n||0)/1048576)} МБ`;
     window.duration=n=>`${Math.round(Number(n||0)/60)} мин`;
     window.toast=()=>{};
     window.openRecordDetail=()=>{};
     window.switchView=name=>{document.querySelectorAll('.view').forEach(v=>{v.hidden=v.id!=='view-'+name;v.classList.toggle('active',v.id==='view-'+name)});if(name==='history')window.JeyvoIntegrityUI?.refreshHistory();if(name==='integrity')window.JeyvoIntegrityUI?.refresh()};
     window.switchView('integrity');
   }''',[records,history])
   page.add_script_tag(content=(ROOT/'integrity_history_ui.js').read_text())
   page.evaluate("window.JeyvoIntegrityUI.refresh()")
   page.locator('#integrityAdvanced').evaluate('el => el.open = true')
   page.wait_for_selector('#integrityRows tr',state='visible',timeout=10000)
   assert page.locator('#integrityRows tr').count()==2, f'bad integrity render {width}'
   assert page.locator('#integrityRows img').count()==0, 'unsafe HTML injection'
   assert page.locator('#integrityKPIs>div').count()==5
   assert page.evaluate('document.documentElement.scrollWidth<=window.innerWidth+2'),f'integrity overflow at {width}'
   page.screenshot(path=str(OUT/f'Jeyvo_441_integrity_{width}.png'),full_page=False)
   assert page.locator('[data-verify-integrity="r1"]').is_enabled(), 'seek-verified recordings can be queued for verification'
   assert page.locator('[data-verify-integrity="r2"]').count()==0, 'missing originals cannot be queued for verification'
   assert page.locator('[data-remove-integrity="r2"]').is_enabled(), 'missing originals offer removal review'
   assert page.locator('[data-remove-integrity="r1"]').count()==0, 'available recordings retain verification'
   assert page.locator('.jv-next-quality').is_hidden(), 'obsolete diagnostic map must stay hidden'
   assert not errors,(width,errors)
   print(f'PASS {width}x{height}: integrity advanced view, statuses, responsive layout and safe text')
   page.close()
  browser.close()
if __name__=='__main__':run()
