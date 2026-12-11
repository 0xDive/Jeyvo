from pathlib import Path
import re, json, urllib.parse
from playwright.sync_api import sync_playwright
src=Path(__file__).resolve().parents[2]/'internal/webui/static'
out=Path(__file__).resolve().parents[2]/'design-previews'/'ux-4645';out.mkdir(parents=True,exist_ok=True)
html=(src/'index.html').read_text()
css_names=re.findall(r'<link rel="stylesheet" href="/([^"]+)"\s*>',html)
css='\n'.join((src/name).read_text() for name in css_names)
html=re.sub(r'<script[^>]*src="/[^"]+"[^>]*></script>','',html)
html=re.sub(r'<link rel="stylesheet"[^>]+>','',html)
html=re.sub(r'<link rel="icon"[^>]+>','',html)
html=html.replace('<html lang="ru">','<html lang="ru" data-theme="graphite">')
html=html.replace('</head>','<style>'+css+'</style></head>')
icon='data:image/svg+xml,'+urllib.parse.quote((src/'favicon.svg').read_text())
html=html.replace('src="/favicon.svg"','src="'+icon+'"')
poster='data:image/svg+xml,'+urllib.parse.quote('<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 640 360"><rect width="640" height="360" fill="#48423d"/><rect x="0" y="225" width="640" height="135" fill="#35302f"/><circle cx="420" cy="115" r="65" fill="#ae9c8c"/><path d="M0 255l145-80 92 40 125-110 200 170" fill="none" stroke="#928678" stroke-width="32"/></svg>')
fixture=r'''({poster})=>{
 const e=id=>document.getElementById(id);
 const make=(tag,cl,t)=>{const n=document.createElement(tag);if(cl)n.className=cl;if(t!==undefined)n.textContent=t;return n};
 const cards=Array.from({length:15},(_,i)=>`<article class="library-card"><div class="library-card-poster ${i%3===0?'is-missing':''}">${i%3===0?'<span class="library-card-poster-fallback">Кадр недоступен</span>':`<img src="${poster}" alt="Кадр">`}</div><div class="library-card-content"><strong>${i%3===0?'Макс':'Неля'}</strong><p>Прямой эфир: запись с длинным названием, эфир сохранён для просмотра</p><span class="library-card-meta">03:27:41 · 11,1 ГиБ</span><span class="library-card-state" data-tone="attention">Требует внимания</span><div class="library-card-actions"><button class="path-button jv-record-primary">Проверить</button><details class="jv-record-menu"><summary>···</summary></details></div></div></article>`);
 e('libraryGrid').innerHTML=cards.join('');e('libraryGrid').hidden=false;e('libraryList').hidden=true;e('recordingsCount').textContent='29 записей';
 const icon='<svg class="hub-action-glyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65"><path d="M4 12h16M12 4v16"/></svg>';
 const a=Array.from({length:7},(_,i)=>`<tr><td><div class="hub-channel-label"><input type="checkbox"><div class="hub-identity"><span class="hub-avatar">М</span><div class="hub-identity-text"><button class="hub-channel-name">Канал ${i+1}</button><div class="cell-secondary"><span class="platform-tag">twitch</span> twitch.tv/example${i}</div></div></div></div></td><td><span class="state-badge">В эфире</span></td><td>Исходное</td><td>34,7 ГиБ</td><td>Без папки</td><td class="right"><div class="action-buttons hub-actions">${Array.from({length:4},()=>`<button type="button" class="icon-button">${icon}</button>`).join('')}</div></td></tr>`).join('');
 e('channelRows').innerHTML=a;e('channelCount').textContent='7 каналов';
 e('channelGroupTree').innerHTML='<button class="button secondary">Все каналы</button><button class="button secondary">Без папки</button>';
 e('sw24HomeIssues').innerHTML='<div class="sw24-home-issue"><strong>Макс</strong><p>Требует проверки — 04:15:56</p><button class="quiet-link">Открыть запись</button></div>';
 e('recentRecords').innerHTML='<div class="sw24-home-record">Недавний эфир · Макс</div>';
 e('liveRows').innerHTML='<div class="sw24-home-channel">Канал Макс · запись идёт</div>';
 for(const id of ['view-settings','view-library','view-channels'])e(id).hidden=true;
 const sampleHistory=e('streamerHistoryRows');sampleHistory.innerHTML=Array.from({length:5},(_,i)=>`<article class="jv-history-session"><div class="jv-history-session-heading"><div class="jv-history-session-title"><h3>Макс</h3><p>${i===0?'Очень длинное название стрима, чтобы проверить переносы текста и границы карточки': 'Прямой эфир'} · 7 ноября 2026</p></div><span class="jv-history-match">Отдельный эфир</span></div><div class="jv-history-copies"><div class="jv-history-copy"><div class="jv-history-copy-info"><strong>Локальный эфир</strong><small>04:15:56 · Без полной проверки</small></div><div class="jv-history-copy-buttons"><button class="button secondary">Открыть</button></div></div></div></article>`).join('');
 const alerts=e('alertHistoryRows');alerts.innerHTML=Array.from({length:8},(_,i)=>`<tr><td>${i%3===0?'Обработка готова':'Начало записи'}</td><td>Макс</td><td>08.11.2026 16:14</td><td>Доставлено</td></tr>`).join('');
 e('alertHistoryStatus').textContent='Показано 8 из 40 последних событий'; e('alertShowMore').hidden=false;
}'''
views=['overview','channels','library','search','import','processing','monitor','analytics','activity','integrity','storage','system','settings','watch']
with sync_playwright() as p:
    browser=p.chromium.launch(headless=True,executable_path='/usr/bin/chromium',args=['--no-sandbox'])
    results=[]
    for width,height in [(1440,900),(768,960),(390,844)]:
        page=browser.new_page(viewport={'width':width,'height':height},device_scale_factor=1)
        page.set_content(html,wait_until='domcontentloaded')
        page.evaluate(fixture,{'poster':poster})
        page.add_script_tag(content=(src/'navigation_ui.js').read_text())
        for name in views:
            page.evaluate('''name=>{document.querySelectorAll('.view').forEach(v=>{v.hidden=v.id!=='view-'+name;v.classList.toggle('active',v.id==='view-'+name)});if(name==='settings'){document.querySelectorAll('.settings-section').forEach(v=>v.hidden=v.id!=='settings-telegram');}}''',name)
            page.wait_for_timeout(20)
            sizes=page.evaluate('''() => {let v=document.querySelector('.view.active'),c=document.querySelector('main.content'),root=document.documentElement;
              return {rootScroll:root.scrollWidth,rootClient:root.clientWidth,contentScroll:c.scrollWidth,contentClient:c.clientWidth,viewScroll:v.scrollWidth,viewClient:v.clientWidth,viewHeight:Math.round(v.getBoundingClientRect().height)};}''')
            results.append({'width':width,'view':name,**sizes})
            if width==1440 or name in ['settings','channels','library','overview']:
                page.screenshot(path=str(out/f'{name}_{width}.png'),full_page=False)
            if sizes['rootScroll']>sizes['rootClient']+3 or sizes['contentScroll']>sizes['contentClient']+3:
                print('GLOBAL OVERFLOW',width,name,sizes)
        # Stable filter trigger with native <details> and a separate sibling panel.
        page.evaluate("()=>{document.querySelectorAll('.view').forEach(v=>{v.hidden=v.id!=='view-library';v.classList.toggle('active',v.id==='view-library')})}")
        trigger=page.locator('#libraryAdvancedFilters summary')
        before=trigger.bounding_box()
        trigger.click();page.wait_for_timeout(50)
        after=trigger.bounding_box()
        fields=page.locator('#libraryAdvancedFields')
        assert fields.is_visible(),f'advanced fields hidden at {width}'
        assert abs(before['y']-after['y'])<1,(before,after)
        assert abs(before['x']-after['x'])<1,(before,after)
        page.screenshot(path=str(out/f'filters_open_{width}.png'),full_page=False)
        page.locator('#libraryAdvancedFilters summary').click();page.wait_for_timeout(65)
        assert fields.is_hidden(),page.evaluate("() => ({opened:document.getElementById('libraryAdvancedFilters').open, hidden:document.getElementById('libraryAdvancedFields').hidden})")
        # Check channel organizer overlay remains in viewport.
        page.evaluate("()=>{document.querySelectorAll('.view').forEach(v=>{v.hidden=v.id!=='view-channels';v.classList.toggle('active',v.id==='view-channels')})}")
        # Static fixtures omit the channel module. Mirror its disclosure binding only;
        # the real module is covered by interactions_4645.py.
        page.evaluate('''() => {const d=document.getElementById('channelAdvancedFilters'),f=document.getElementById('channelAdvancedFields');d.addEventListener('toggle',()=>{f.hidden=!d.open;});}''')
        toggle=page.locator('#channelAdvancedFilters summary')
        pre=toggle.bounding_box();toggle.click();page.wait_for_timeout(35)
        post=toggle.bounding_box()
        assert abs(pre['x']-post['x'])<1 and abs(pre['y']-post['y'])<1,('channel advanced trigger moved',width,pre,post)
        assert page.locator('#channelAdvancedFields').is_visible()
        page.screenshot(path=str(out/f'channels_filters_{width}.png'),full_page=False)
        toggle.click();page.wait_for_timeout(35)
        assert page.locator('#channelAdvancedFields').is_hidden()
        page.locator('#channelOrganizer summary').click();page.wait_for_timeout(35)
        if page.locator('#channelOrganizer .channel-folder-panel').is_visible():
            panel=page.locator('#channelOrganizer .channel-folder-panel').bounding_box()
            if panel['x']<0 or panel['x']+panel['width']>width+2:
                print('CHANNEL POPOVER OVERFLOW',width,panel,page.evaluate("()=>Object.fromEntries(['channelOrganizer','view-channels'].map(id=>{let r=document.getElementById(id).getBoundingClientRect();return [id,{x:r.x,y:r.y,width:r.width,right:r.right}] }))"))
        page.screenshot(path=str(out/f'channels_organizer_{width}.png'),full_page=False)
        page.close()
    browser.close()
(out/'report.json').write_text(json.dumps(results,ensure_ascii=False,indent=2))
print('views checked',len(results),'overflow',len([r for r in results if r['rootScroll']>r['rootClient']+3 or r['contentScroll']>r['contentClient']+3]))
