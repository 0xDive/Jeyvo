#!/usr/bin/env python3
"""Opt-in real Chromium regression for Jeyvo's compact VOD chat UI.
Requires a local Chromium and Python Playwright. No Twitch network or user files.
"""
import base64
import re
import subprocess
import tempfile
from pathlib import Path
from playwright.sync_api import sync_playwright
from browser_support import launch_chromium, output_dir

ROOT = Path(__file__).resolve().parents[2] / 'internal' / 'webui' / 'static'

def run():
    with tempfile.TemporaryDirectory() as temp:
        clip=Path(temp)/'sample.mp4'
        subprocess.run(['ffmpeg','-hide_banner','-loglevel','error','-y','-f','lavfi','-i','testsrc2=size=320x180:rate=12','-t','12','-an','-c:v','libx264','-pix_fmt','yuv420p','-movflags','+faststart',str(clip)],check=True,timeout=60)
        video_data=clip.read_bytes()
        markup=(ROOT/'index.html').read_text()
        markup=re.sub(r'<script\b[^>]*>.*?</script>','',markup,flags=re.I|re.S)
        for file in ['styles.css','recording_pages.css','player_ui.css']:
            markup=markup.replace(f'<link rel="stylesheet" href="/{file}">','<style>'+(ROOT/file).read_text()+'</style>')
        rec={'id':'demo','name':'stintik','title':'Тестовый архив Twitch','platform':'twitch','started_at':'2026-10-22T12:25:20Z','status':'done','duration_seconds':12,'verification':{'status':'verified','duration_seconds':12},'files':[{'path':'sample.mp4','bytes':len(video_data)}],'chat_file':'demo.chat.jsonl'}
        messages=[{'id':str(i), 'user':f'Viewer_{i}', 'text':'PogChamp Kappa! привет!','at_seconds':float(i),'timestamp':f'2026-10-22T12:25:{20+i:02d}Z', 'color':'#00CC88' if i%2 else '#FF7A7A', 'badges':[{'name':'moderator','version':'1'},{'name':'test-new-event','version':'1'}] if i%2 else [{'name':'vip','version':'1'}], 'twitch_emotes':[{'code':'Kappa','id':'25'}]} for i in range(10)]
        messages[4]['reply_to_user']='Viewer_1'
        messages[4]['reply_to_text']='Спасибо за эфир!'
        uuid='e33d2521-c8ec-4e1a-a326-6f5c00fea0e0'
        with sync_playwright() as p:
            browser=launch_chromium(p, headless=True,args=['--no-sandbox','--disable-dev-shm-usage','--autoplay-policy=no-user-gesture-required'])
            for width,height in [(1600,900),(1024,768),(390,844)]:
                page=browser.new_page(viewport={'width':width,'height':height})
                errors=[]
                page.on('pageerror',lambda e: errors.append(str(e)))
                page.set_content(markup,wait_until='domcontentloaded')
                page.evaluate('''()=>{const saved=new Map();Object.defineProperty(window,'localStorage',{configurable:true,value:{getItem(key){return saved.get(key)||null},setItem(key,val){saved.set(key,String(val))},removeItem(key){saved.delete(key)}}});}''')
                page.evaluate('''([messages,uuid])=>{
                    window.currentView='watch'; window.readWatchRoute=()=>null; window.toast=()=>{};
                    window.switchView=name=>{window.currentView=name;document.querySelectorAll('.view').forEach(v=>{v.hidden=true;v.classList.remove('active')});const v=document.getElementById('view-'+name);if(v){v.hidden=false;v.classList.add('active')}};
                    window.api=async url=>{
                      if(url.endsWith('/playback-info'))return {captured_seconds:12,metadata_seconds:12,video_seconds:12,metadata_available:true};
                      if(url.endsWith('/capture-timeline'))return {available:false,gap_count:0,auto_sync:false};
                      if(url.endsWith('/chat/summary'))return {available:true,total_messages:messages.length,first_message_seconds:0,last_message_seconds:9,duration_seconds:12,activity:[{at_seconds:0,messages:10}],bucket_seconds:60};
                      if(url.includes('/chat/window'))return {messages,at_seconds:8};
                      if(url.endsWith('/chat/sync'))return {offset_seconds:0};
                      if(url.includes('/chat?author=')){
                        const args=new URL(url,'http://localhost').searchParams;
                        const user=args.get('author');
                        const first=args.get('offset')==='0';
                        return {messages:[{user,at_seconds:first?2:6,text:first?'Первое':'Второе'}],next_offset:521,has_more:first};
                      }
                      if(url.includes('/chat?'))return {messages,next_offset:10,has_more:false};
                      if(url.endsWith('/markers'))return {markers:[]};
                      if(url.endsWith('/emotes'))return {emotes:[{code:'PogChamp',provider:'bttv',id:'5e8a94948c0f2517d65f5049'}],channel_status:{'7tv':'loaded','bttv':'loaded','ffz':'loaded'},global_counts:{},channel_counts:{}};
                      if(url.endsWith('/badges'))return {badges:[{name:'moderator',version:'1',image_id:uuid,title:'Модератор'},{name:'vip',version:'1',image_id:uuid,title:'VIP'},{name:'test-new-event',version:'1',image_id:uuid,title:'Special badge'}]};
                      if(url.endsWith('/variants'))return {variants:[]};
                      return {};
                    };
                    window.JeyvoTimelineMath={offsetAt:()=>0,videoAtChat:(_a,t)=>t};
                    window.switchView('watch');
                  }''',[messages,uuid])
                page.evaluate('''([videoData,imageData])=>{
                  const bytes=Uint8Array.from(atob(videoData),c=>c.charCodeAt(0));
                  const url=URL.createObjectURL(new Blob([bytes],{type:'video/mp4'}));
                  const video=document.getElementById('videoPlayer');
                  const src=Object.getOwnPropertyDescriptor(HTMLMediaElement.prototype,'src');
                  Object.defineProperty(video,'src',{configurable:true,get(){return src.get.call(this)},set(_){src.set.call(this,url)}});
                  const original=Object.getOwnPropertyDescriptor(HTMLImageElement.prototype,'src');
                  Object.defineProperty(HTMLImageElement.prototype,'src',{configurable:true,get(){return original.get.call(this)},set(value){return original.set.call(this,typeof value==='string'&&value.startsWith('/api/')?'data:image/png;base64,'+imageData:value)}});
                }''',[base64.b64encode(video_data).decode('ascii'),'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jDrUAAAAASUVORK5CYII='])
                page.add_script_tag(content=(ROOT/'player_ui.js').read_text())
                page.evaluate('(record)=>window.JeyvoPlayerUI.open(record,0,false)',rec)
                page.wait_for_function("document.querySelector('#videoPlayer').readyState >= 1",timeout=16000)
                page.evaluate('window.JeyvoPlayerUI.seek(8)')
                page.wait_for_function("document.querySelectorAll('.jv-player-chat-row').length >= 8",timeout=12000)
                gap=page.locator('#playerChatMessages').evaluate(
                    'el => el.getBoundingClientRect().bottom - el.lastElementChild.getBoundingClientRect().bottom')
                assert 0 <= gap <= 12, f'{width}: last message is {gap}px above the bottom after seek'
                assert page.locator('.jv-player-chat-footer').count()==0
                buttons=page.locator('.jv-player-chat-head-actions button')
                centers=[]
                for idx in range(buttons.count()):
                    rect=buttons.nth(idx).bounding_box()
                    assert rect and 27 <= rect['width'] <= 33 and 27 <= rect['height'] <= 33, f'{width}: malformed chat action: {rect}'
                    centers.append(rect['y']+rect['height']/2)
                assert len(centers)==3 and max(centers)-min(centers)<1.5, f'{width}: header icons shifted: {centers}'
                assert page.locator('.jv-player-chat-badge-fallback').count()==0, 'fake Twitch badges must not render'
                assert page.locator('#playerChatSettingsMenu').is_hidden()
                assert page.locator('#playerChatSearchPanel').is_hidden()
                badges=page.locator('.jv-player-chat-badge-image')
                assert badges.count() >= 2, f'{width}: no Twitch badges: {badges.count()}'
                assert page.locator('.jv-player-chat-user').first.evaluate('el => el.style.color') in ['rgb(255, 122, 122)','rgb(0, 204, 136)']
                page.locator('#videoPlayer').evaluate('v=>v.pause()')
                nick=page.locator('#playerChatMessages .jv-player-chat-user').last
                author=nick.inner_text().rstrip(':')
                nick.click()
                assert page.locator('#chatAuthorName').inner_text()==author
                assert page.locator('#chatAuthorRows .jv-player-chat-user').inner_text()==author+':'
                assert 'Первое' in page.locator('#chatAuthorRows').inner_text()
                page.locator('#chatAuthorNext').click()
                assert 'Второе' in page.locator('#chatAuthorRows').inner_text()
                assert page.locator('#chatAuthorNext').is_disabled()
                page.locator('#chatAuthorPrev').click()
                assert 'Первое' in page.locator('#chatAuthorRows').inner_text()
                page.keyboard.press('Escape')
                assert page.locator('#chatAuthor').is_hidden()
                nick.click()
                page.locator('#chatAuthorRows .jv-player-chat-timestamp').click()
                assert page.locator('#chatAuthor').is_hidden()
                assert abs(page.locator('#videoPlayer').evaluate('v=>v.currentTime')-2)<0.2
                page.evaluate('window.JeyvoPlayerUI.seek(8)')
                page.wait_for_function("document.querySelectorAll('#playerChatMessages .jv-player-chat-row').length >= 8")
                old_height=page.locator('#playerChatMessages').bounding_box()['height']
                page.locator('#playerChatSettingsToggle').click()
                assert page.locator('#playerChatSettingsMenu').is_visible()
                assert abs(page.locator('#playerChatMessages').bounding_box()['height']-old_height)<2, 'settings must overlay, not shrink chat'
                page.screenshot(path=str(output_dir() / f'Jeyvo_chat_{width}.png'),full_page=False)
                page.locator('#playerChatShowBadges').uncheck()
                assert page.locator('.jv-player-chat-badge-image').count()==0
                page.locator('#playerChatShowBadges').check()
                assert page.locator('.jv-player-chat-badge-image').count()>=2
                page.locator('#playerChatShowColors').uncheck()
                assert page.locator('.jv-player-chat-user').first.evaluate('el => el.style.color') == ''
                page.locator('#playerChatShowColors').check()
                page.locator('#playerChatTimeMode').select_option('video')
                assert page.locator('.jv-player-chat-timestamp').first.inner_text().startswith('0:'), 'relative time not updated'
                page.locator('#playerChatFontSize').select_option('15')
                assert page.locator('#playerChatMessages').evaluate("el => el.style.getPropertyValue('--jv-chat-font-size')")=='15px'
                preferences=page.evaluate("JSON.parse(localStorage.getItem('jeyvo.chat.preferences.v1'))")
                assert preferences['fontSize']==15 and preferences['timeMode']=='video' and preferences['badges'] is True
                page.locator('#playerChatSync').locator('summary').click()
                assert page.locator('#playerSyncPlus1').is_visible(), 'sync settings must be accessible from gear'
                assert abs(page.locator('#playerChatMessages').bounding_box()['height']-old_height)<2, 'sync must not shrink chat history'
                page.keyboard.press('Escape')
                assert page.locator('#playerChatSettingsMenu').is_hidden()
                page.locator('#playerChatSearchToggle').click()
                assert page.locator('#playerChatSearchPanel').is_visible()
                page.locator('#playerChatSearch').fill('Kappa')
                page.wait_for_timeout(400)
                assert page.locator('.jv-player-chat-row').count()>=8
                gap=page.locator('#playerChatMessages').evaluate(
                    'el => el.firstElementChild.getBoundingClientRect().top - el.getBoundingClientRect().top')
                assert gap <= 12, f'{width}: search results should start at the top'
                page.keyboard.press('Escape')
                assert page.locator('#playerChatSearchPanel').is_hidden()
                assert not errors, f'{width}: JS page errors: {errors}'
                print(f'OK {width}x{height}: badges, search, settings, styles, overlay, scroll')
                page.close()
            browser.close()

if __name__=='__main__':run()
