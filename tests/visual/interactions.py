from pathlib import Path
import re, json, urllib.parse
from playwright.sync_api import sync_playwright
project=Path(__file__).resolve().parents[2]
root=project/'internal/webui/static'
previews=project/'design-previews'/'ux-4645';previews.mkdir(parents=True,exist_ok=True)
html=(root/'index.html').read_text()
css='\n'.join((root/name).read_text() for name in re.findall(r'<link rel="stylesheet" href="/([^"]+)"\s*>',html))
html=re.sub(r'<script[^>]*src="/[^"]+"[^>]*></script>','',html)
html=re.sub(r'<link rel="stylesheet"[^>]+>','',html)
html=html.replace('</head>','<style>'+css+'</style></head>').replace('<html lang="ru">','<html lang="ru" data-theme="graphite">')
icon='data:image/svg+xml,'+urllib.parse.quote((root/'favicon.svg').read_text())
html=html.replace('src="/favicon.svg"','src="'+icon+'"')
with sync_playwright() as p:
 browser=p.chromium.launch(headless=True,executable_path='/usr/bin/chromium',args=['--no-sandbox'])
 page=browser.new_page(viewport={'width':1440,'height':900})
 page.set_content(html,wait_until='domcontentloaded')
 page.evaluate('''() => {
   window.$ = id => document.getElementById(id);
   window.escapeHtml = s => String(s??'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
   window.bytes = n => Math.round(n/1024/1024)+' МиБ'; window.age=()=> '2 мин';
   window.qualityLabels={source:'Исходное'}; window.stateNames={recording:'В эфире'};
   window.currentView='overview';
   window.lastAlertFetch=0;
   window.appState={channels:[]};
   window.dateTime=()=>['08.11.2026','14:22'];
   window.api=async (path) => {
      if(path==='/api/vod-imports') return {imports:Array.from({length:35},(_,i)=>({id:String(i),name:'Видео '+i,url:'https://twitch.tv/videos/'+i,state:'done',record_ready:true,record_id:'abc'+i,source:{present:false}}))};
      if(path==='/api/alerts') return {recent:Array.from({length:40},(_,i)=>({kind:'start',channel_id:'example',state:'done',at:'2026-11-08T12:00:00Z'}))};
      return {};
   };
   document.querySelectorAll('.view').forEach(v=>{v.hidden=v.id!=='view-library';v.classList.toggle('active',v.id==='view-library')});
 }''')
 page.add_script_tag(content=(root/'navigation_ui.js').read_text())
 trigger=page.locator('#libraryAdvancedFilters summary');orig=trigger.bounding_box()
 trigger.click();page.wait_for_timeout(60);now=trigger.bounding_box()
 assert abs(orig['y']-now['y'])<1,(orig,now)
 assert page.locator('#libraryAdvancedFields').is_visible()
 page.locator('#libraryTagFilter').fill('topic')
 page.locator('#libraryResetFilters').click();page.wait_for_timeout(60)
 assert page.locator('#libraryAdvancedFields').is_hidden()
 assert page.locator('#libraryTagFilter').input_value()==''
 print('ADVANCED FILTER toggle/close/reset: PASS')
 page.evaluate("()=>{document.querySelectorAll('.view').forEach(v=>{v.hidden=v.id!=='view-channels';v.classList.toggle('active',v.id==='view-channels')})}")
 page.add_script_tag(content=(root/'channel_hub_ui.js').read_text())
 state={'channels':[{'id':str(i),'name':f'Стример {i}','url':'https://example.org/stream.m3u8','enabled':True,'quality':'source','group_id':'','runtime':{'state':'recording','bytes':10000000}} for i in range(37)],'channel_groups':[],'channel_views':[]}
 page.evaluate('state=>window.JeyvoChannelHub.render(state)',state)
 assert page.locator('#channelRows tr').count()==15,page.locator('#channelRows tr').count()
 assert page.locator('#channelRows .hub-action-glyph').count()==15*4
 page.evaluate('window.scrollTo(0,0)');page.screenshot(path=str(previews/'channels_real_icons_1440.png'),full_page=False)
 box=page.locator('#channelRows .hub-action-glyph').first.bounding_box()
 assert abs(box['width']-17)<1 and abs(box['height']-17)<1,box
 page.locator('#channelNext').click()
 assert page.locator('#channelRows tr').count()==15
 assert '16–30' in page.locator('#channelPageInfo').inner_text()
 page.evaluate('state=>window.JeyvoChannelHub.render(state)',state)
 assert '16–30' in page.locator('#channelPageInfo').inner_text()
 # Channel toolbar disclosure must not push its trigger onto a new row.
 advanced=page.locator('#channelAdvancedFilters summary')
 advanced.scroll_into_view_if_needed();page.wait_for_timeout(80)
 old=advanced.bounding_box()
 advanced.click();page.wait_for_timeout(80)
 new=advanced.bounding_box()
 assert abs(new['x']-old['x'])<1 and abs(new['y']-old['y'])<1,(old,new)
 assert page.locator('#channelAdvancedFields').is_visible()
 page.evaluate('window.scrollTo(0,0)');page.screenshot(path=str(previews/'channels_real_filters_1440.png'),full_page=False)
 page.locator('#channelEnabledFilter').select_option('disabled')
 page.locator('#channelClearFilters').click()
 assert page.locator('#channelEnabledFilter').input_value()=='all'
 assert page.locator('#channelAdvancedFields').is_hidden()
 assert page.locator('#channelRows tr').count()==15
 print('CHANNEL pagination + icons + refresh stability + advanced filters: PASS')
 page.evaluate("()=>{document.querySelectorAll('.view').forEach(v=>{v.hidden=v.id!=='view-import';v.classList.toggle('active',v.id==='view-import')})}")
 page.add_script_tag(content=(root/'vod_import_ui.js').read_text())
 page.evaluate('()=>window.JeyvoVODImports.refresh()')
 assert page.locator('#vodImportList article').count()==12
 assert '1–12' in page.locator('#vodImportPage').inner_text()
 page.locator('#vodImportNext').click()
 assert '13–24' in page.locator('#vodImportPage').inner_text()
 page.evaluate('()=>window.JeyvoVODImports.refresh()')
 assert '13–24' in page.locator('#vodImportPage').inner_text()
 print('VOD pagination + refresh stability: PASS')
 app=(root/'app.js').read_text()
 snippet=app[app.index('const alertKinds = {'):app.index("$('testTelegram').addEventListener('click',",app.index('const alertKinds = {'))]
 # All other app declarations exist in this test harness as globals.
 page.evaluate("()=>{document.querySelectorAll('.view').forEach(v=>{v.hidden=v.id!=='view-settings';v.classList.toggle('active',v.id==='view-settings')});document.querySelectorAll('.settings-section').forEach(v=>v.hidden=v.id!=='settings-telegram')}")
 page.add_script_tag(content=snippet)
 page.evaluate('()=>loadAlerts()')
 assert page.locator('#alertHistoryRows tr').count()==8
 page.evaluate('window.scrollTo(0,0)');page.screenshot(path=str(previews/'settings_real_alerts_1440.png'),full_page=False)
 page.locator('#alertShowMore').click()
 assert page.locator('#alertHistoryRows tr').count()==16
 page.locator('#alertShowMore').click()
 assert page.locator('#alertHistoryRows tr').count()==24
 for _ in range(2):page.locator('#alertShowMore').click()
 assert page.locator('#alertHistoryRows tr').count()==40
 page.locator('#alertShowMore').click()
 assert page.locator('#alertHistoryRows tr').count()==8
 print('SETTINGS alert history show-more/collapse: PASS')
 browser.close()
