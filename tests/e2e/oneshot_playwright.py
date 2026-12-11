#!/usr/bin/env python3
"""Isolated Chromium smoke: the actual shipped markup/styles and one-shot JS.
No Twitch access and no destructive calls to real files.
"""
from pathlib import Path
import re
from playwright.sync_api import sync_playwright
from browser_support import launch_chromium, output_dir

ROOT=Path(__file__).resolve().parents[2]/'internal'/'webui'/'static'
OUT=output_dir()

def markup():
    source=(ROOT/'index.html').read_text(encoding="utf-8")
    source=re.sub(r'<script\b[^>]*>.*?</script>','',source,flags=re.S|re.I)
    for css in ['styles.css','recording_pages.css','vod_import_ui.css','integrity_history_ui.css','player_ui.css','one_shot_ui.css']:
        source=source.replace(f'<link rel="stylesheet" href="/{css}">',f'<style>{(ROOT/css).read_text(encoding="utf-8")}</style>')
    return source

STUB=r'''() => {
  let item={favorite:false,folder:'',tags:[]};
  window.__requests=[];window.__refreshes=0;
  window.api=async (path,method='GET',body=undefined)=>{
    window.__requests.push({path,method,body});
    if(path.startsWith('/api/vod-catalog?'))return {vods:[{id:'1234567890',title:'Stream with special <img>',thumbnail:'',created_at:'2026-10-20T10:00:00Z',duration_seconds:1800,imported:false,queued:false},{id:'0987654321',title:'Already saved',thumbnail:'',created_at:'2026-10-18T10:00:00Z',duration_seconds:1600,imported:true,record_id:'record1'}]};
    if(path==='/api/vod-catalog/queue')return {queued:1,skipped:[]};
    if(path==='/api/search/status')return {ready:2,stale:1,messages:270,progress:{running:false,indexed:0,message_count:0,error:''}};
    if(path==='/api/search/index')return {started:true};
    if(path.startsWith('/api/search?'))return {total:1,indexed_archives:1,unindexed_archives:0,results:[{record_id:'record1',at_seconds:82,streamer:'stintik',title:'Test stream',user:'viewer',text:'Hello <img src=x>',started_at:'2026-10-22T12:00:00Z'}]};
    if(path.startsWith('/api/integrity/map/'))return {record_id:'record1',regions:[{from_seconds:0,to_seconds:60,state:'ok'},{from_seconds:60,to_seconds:120,state:'damaged',error:'bad decode'}],damaged:1,capture:{gaps:[{}]},checked_at:'2026-10-22T12:00:00Z'};
    if(path==='/api/integrity/sources/preview')return {token:'mock',expires_at:new Date(Date.now()+300000).toISOString(),items:[{record_id:'record1',streamer:'stintik',bytes:23000,files:2}],bytes:23000};
    if(path==='/api/integrity/sources/cleanup')return {removed_files:2,freed_bytes:23000,errors:[]};
    if(path==='/api/storage/policies')return {default_days:30,by_streamer:{}};
    if(path==='/api/storage/forecast')return {recent_recordings:3,average_bytes_per_second:1200000,free_available:true,free_bytes:12000000000,continuous_capture_hours:100,dvr_cache_files:2,dvr_cache_bytes:120000};
    if(path==='/api/storage/dvr-cache/prune')return {removed_files:2,remaining_files:0,remaining_bytes:0};
    if(path==='/api/library-meta' && method==='GET')return {items:{record1:item},favorites:item.favorite?['record1']:[],folders:item.folder?{[item.folder]:1}:{},recent_favorites:item.favorite?[{id:'record1',name:'stintik',title:'Test stream'}]:[]};
    if(path==='/api/library-meta/record1' && method==='PUT'){item=body;return {item,record_id:'record1'}};
    return {items:[],queued:0,total:0};
  };
  window.bytes=(n)=>`${n} байт`;window.duration=(n)=>`${Math.floor(n/60)} мин`;
  window.loadArchive=()=>{window.__refreshes++};
  window.JeyvoVODImports={refresh:()=>{}};
  window.confirm=()=>true;
  window.switchView=(name)=>{document.querySelectorAll('.view').forEach(view=>{view.hidden=view.id!=='view-'+name;view.classList.toggle('active',view.id==='view-'+name)})};
  window.switchView('import');
}'''

def run():
    with sync_playwright() as playwright:
        browser=launch_chromium(playwright, headless=True,  args=['--no-sandbox','--disable-dev-shm-usage'])
        for width,height in [(1600,900),(1024,768),(390,844)]:
            page=browser.new_page(viewport={'width':width,'height':height})
            errors=[]
            page.on('pageerror',lambda error:errors.append(str(error)))
            page.set_content(markup())
            page.evaluate(STUB)
            page.add_script_tag(content=(ROOT/'one_shot_ui.js').read_text(encoding="utf-8"))
            page.locator('#vodImportURL').fill('stintik')
            page.evaluate('window.JeyvoCatalogUI.find()')
            page.wait_for_function("document.querySelectorAll('#vodCatalogList article').length===2")
            assert page.locator('#vodCatalogList img').count()==0,'unsafe title was parsed as HTML'
            page.locator('#vodCatalogSelect').click()
            page.locator('#vodCatalogQueue').click()
            page.wait_for_function("document.querySelector('#vodCatalogStatus').textContent.includes('Добавлено в очередь 1')")
            page.evaluate("window.switchView('search')")
            page.evaluate("window.JeyvoOneShot.refreshSearch()")
            page.wait_for_function("document.querySelector('#globalSearchStatus').textContent.includes('2 архивов')")
            page.wait_for_function("window.__requests.some(r=>r.method==='POST' && r.path==='/api/search/index')")
            page.locator('#globalSearchFrom').fill('2026-10-01')
            page.locator('#globalSearchTo').fill('2026-10-22')
            page.locator('#globalSearchExact').check()
            page.locator('#globalSearchText').fill('Hello')
            page.locator('#globalSearchForm button[type=submit]').click()
            page.wait_for_function("document.querySelectorAll('#globalSearchResults article').length===1")
            assert page.evaluate("window.__requests.some(r=>r.path.startsWith('/api/search?') && r.path.includes('from=2026-10-01') && r.path.includes('to=2026-10-22') && r.path.includes('exact=1'))")
            assert page.locator('#globalSearchResults img').count()==0,'unsafe chat rendered as HTML'
            page.locator('#globalSearchResults button.jv-next-search-link').click()
            assert 'watch/record1?t=82' in page.evaluate('location.hash')
            page.evaluate("window.switchView('storage')")
            page.locator('#storageMaintenance').evaluate('el => el.open = true')
            page.locator('#sourceCleanupPreview').evaluate('el => {const p=el.closest("details");if(p)p.open=true}')
            page.locator('#sourceCleanupPreview').click()
            page.wait_for_function("document.querySelector('#sourceCleanupStatus').textContent.includes('2')")
            assert page.locator('#sourceCleanupGo').is_disabled(), 'cleanup should require explicit consent'
            page.locator('#sourceCleanupConsent').check()
            assert page.locator('#sourceCleanupGo').is_enabled(), 'verified cleanup should be possible'
            page.locator('#sourceCleanupGo').click()
            page.wait_for_function("document.querySelector('#sourceCleanupStatus').textContent.includes('Удалено файлов: 2')")
            page.evaluate("window.switchView('watch'); window.JeyvoOneShot.setPlayerRecord('record1')")
            page.wait_for_function("document.getElementById('playerMetaStatus').textContent===''" )
            page.locator('#playerMetaFavorite').check()
            page.locator('#playerMetaFolder').fill('Турниры')
            page.locator('#playerMetaTags').fill('рейд, хайлайт')
            page.locator('#playerMetaSave').click()
            page.wait_for_function("document.querySelector('#libraryFavoriteShelf').textContent.includes('stintik')")
            assert page.evaluate("window.__requests.some(r=>r.method==='PUT' && r.path.endsWith('/record1') && r.body.favorite && r.body.tags.length===2)")
            page.evaluate("window.switchView('storage')")
            page.locator('#storageMaintenance').evaluate('el => el.open = true')
            page.locator('#storageDVRPrune').click()
            page.wait_for_function("document.querySelector('#storageDVRPruneStatus').textContent.includes('Убрано старых DVR-снимков: 2')")
            page.evaluate("window.switchView('library')")
            page.locator('#libraryOnlyFavorites').check()
            assert page.evaluate('window.__refreshes')>=1
            page.evaluate("window.switchView('search')")
            assert page.evaluate('document.documentElement.scrollWidth<=window.innerWidth+4'),f'horizontal overflow on width={width}'
            if width in (1600,390):
                page.screenshot(path=str(OUT/f'Jeyvo_451_search_{width}.png'),full_page=False)
            assert not errors,(width,errors)
            print(f'PASS {width}x{height}: catalog, queue, search, safe cleanup, favorites, folders, tags, responsive')
            page.close()
        browser.close()

if __name__=='__main__':run()
