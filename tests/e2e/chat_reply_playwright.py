#!/usr/bin/env python3
"""Real Chromium regression for badges, reply layout and auto-follow.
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
        # Dense chat at a single point in the VOD: enough rows to scroll.
        messages=[{'id':str(i), 'user':f'Viewer_{i}', 'text':'PogChamp Kappa! привет!','at_seconds':float(i)*0.075, 'timestamp':'2026-10-22T12:25:20Z', 'color':'#00CC88' if i%2 else '#FF7A7A', 'badges':[{'name':'moderator','version':'1'},{'name':'test-new-event','version':'1'}] if i%2 else [{'name':'vip','version':'1'}], 'twitch_emotes':[{'code':'Kappa','id':'25'}]} for i in range(110)]
        messages[104]['reply_to_user']='Viewer_1'
        messages[104]['reply_to_text']='Спасибо за эфир!'
        messages.append({'id':'new-message','user':'NewestUser','text':'New after seek','at_seconds':10.5,'timestamp':'2026-10-22T12:25:31Z','color':'#F8B3D7','badges':[{'name':'moderator','version':'1'}],'twitch_emotes':[]})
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
                page.wait_for_function("document.querySelectorAll('.jv-player-chat-row').length >= 80",timeout=12000)
                assert page.locator('.jv-player-chat-footer').count()==0
                buttons=page.locator('.jv-player-chat-head-actions button')
                centers=[]
                for idx in range(buttons.count()):
                    button=buttons.nth(idx)
                    rect=button.bounding_box()
                    assert rect and 29.5 <= rect['width'] <= 30.5 and 29.5 <= rect['height'] <= 30.5, f'{width}: malformed chat action: {rect}'
                    icon=button.locator('svg').bounding_box()
                    assert icon and abs((rect['x']+rect['width']/2)-(icon['x']+icon['width']/2))<1.1 and abs((rect['y']+rect['height']/2)-(icon['y']+icon['height']/2))<1.1, f'{width}: off-center toolbar icon {rect} / {icon}'
                    centers.append(rect['y']+rect['height']/2)
                assert len(centers)==3 and max(centers)-min(centers)<1.5, f'{width}: header icons shifted: {centers}'
                assert page.locator('.jv-player-chat-badge-fallback').count()==0
                badges=page.locator('.jv-player-chat-badge-image')
                assert badges.count() >= 2, f'{width}: no Twitch badges: {badges.count()}'
                reply=page.locator('.jv-player-chat-row:has(.jv-player-chat-reply)').first
                assert reply.count()==1, f'{width}: reply row missing'
                assert reply.locator('.jv-player-chat-reply').count()==1
                assert reply.locator('.jv-player-chat-reply .jv-player-chat-badge-image').count()==0
                assert reply.locator('.jv-player-chat-message-line .jv-player-chat-badge-image').count()>=1
                assert reply.locator('.jv-player-chat-message-line .jv-player-chat-user').count()==1
                layout=reply.evaluate("row=>{const reply=row.querySelector('.jv-player-chat-reply').getBoundingClientRect();const badge=row.querySelector('.jv-player-chat-badge-image').getBoundingClientRect();const nick=row.querySelector('.jv-player-chat-user').getBoundingClientRect();return {replyY:reply.top,badgeY:badge.top,nickY:nick.top}}")
                assert layout['replyY']+3 < layout['badgeY'] and abs(layout['badgeY']-layout['nickY'])<12, f'{width}: badge belongs to reply instead of sender: {layout}'
                assert page.locator('.jv-player-chat-user').first.evaluate('el => el.style.color') in ['rgb(255, 122, 122)','rgb(0, 204, 136)']
                # A manual scroll upwards suspends following, and returning to
                # the newest message resumes following without clicking a button.
                chat=page.locator('#playerChatMessages')
                assert chat.evaluate('el=>el.scrollHeight>el.clientHeight+100'), f'{width}: chat does not scroll'
                chat.evaluate('el=>{el.scrollTop=0}')
                page.wait_for_function("document.querySelector('#playerChatFollow').getAttribute('aria-pressed')==='false'",timeout=3000)
                # While reading history, seeking forward must not forcibly
                # replace those rows with newer messages.
                page.evaluate('window.JeyvoPlayerUI.seek(11)')
                page.wait_for_function("document.querySelector('#videoPlayer').currentTime>10",timeout=7000)
                page.wait_for_timeout(450)
                assert chat.locator('.jv-player-chat-user').filter(has_text='NewestUser').count()==0, 'user reading history was interrupted'
                chat.evaluate('el=>{el.scrollTop=el.scrollHeight}')
                page.wait_for_function("document.querySelector('#playerChatFollow').getAttribute('aria-pressed')==='true'",timeout=3000)
                page.wait_for_function("Array.from(document.querySelectorAll('.jv-player-chat-user')).some(el=>el.textContent.includes('NewestUser'))",timeout=4000)
                assert chat.evaluate('el=>el.scrollHeight-el.clientHeight-el.scrollTop<30'), f'{width}: autoscroll did not reach the newest message'
                # Verify real pointer wheel events in Chromium (not just
                # programmatic scrollTop assignments).
                chat.hover()
                page.mouse.wheel(0,-460)
                page.wait_for_function("document.querySelector('#playerChatFollow').getAttribute('aria-pressed')==='false'",timeout=3000)
                page.mouse.wheel(0,2100)
                page.wait_for_function("document.querySelector('#playerChatFollow').getAttribute('aria-pressed')==='true'",timeout=3500)
                assert page.locator('#playerChatSettingsMenu').is_hidden()
                assert page.locator('#playerChatSearchPanel').is_hidden()
                page.screenshot(path=str(output_dir() / f'Jeyvo_chat_closed_{width}.png'),full_page=False)
                old_height=chat.bounding_box()['height']
                page.locator('#playerChatSettingsToggle').click()
                assert page.locator('#playerChatSettingsMenu').is_visible()
                reload=page.locator('#playerEmoteReload')
                refresh_box=reload.bounding_box()
                refresh_icon=reload.locator('svg').bounding_box()
                assert refresh_box and abs(refresh_box['width']-30)<1 and abs(refresh_box['height']-30)<1
                assert refresh_icon and abs(refresh_icon['x']+refresh_icon['width']/2-refresh_box['x']-refresh_box['width']/2)<1.1 and abs(refresh_icon['y']+refresh_icon['height']/2-refresh_box['y']-refresh_box['height']/2)<1.1, f'{width}: refresh glyph misplaced'
                emote_labels=page.locator('.jv-player-emote-strip > label')
                ys=[emote_labels.nth(i).bounding_box()['y']+emote_labels.nth(i).bounding_box()['height']/2 for i in range(3)]
                assert max(ys+[refresh_box['y']+refresh_box['height']/2])-min(ys+[refresh_box['y']+refresh_box['height']/2])<9, f'{width}: refresh icon off the emote row'
                assert abs(page.locator('#playerChatMessages').bounding_box()['height']-old_height)<2, 'settings must overlay, not shrink chat'
                page.screenshot(path=str(output_dir() / f'Jeyvo_chat_reply_{width}.png'),full_page=False)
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
                assert page.locator('.jv-player-chat-row').count()>=80
                page.keyboard.press('Escape')
                assert page.locator('#playerChatSearchPanel').is_hidden()
                assert not errors, f'{width}: JS page errors: {errors}'
                print(f'OK {width}x{height}: badges beside sender, centered icons, scroll resume, settings and search')
                page.close()
            browser.close()

if __name__=='__main__':run()
