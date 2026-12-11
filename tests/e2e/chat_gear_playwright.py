#!/usr/bin/env python3
"""Regression: the painted settings gear (not merely its SVG viewport)
occupies the actual center of its chat button on different themes and sizes.

Run: python tests/e2e/chat4407_gear_playwright.py
Uses Chromium with real app styles, no network or personal data.
"""
from pathlib import Path
import re
from playwright.sync_api import sync_playwright
from browser_support import launch_chromium, output_dir

STATIC = Path(__file__).resolve().parents[2] / 'internal' / 'webui' / 'static'
MARKUP = (STATIC/'index.html').read_text()
MARKUP = re.sub(r'<script\b[^>]*>.*?</script>', '', MARKUP, flags=re.I|re.S)
for file in ['styles.css', 'recording_pages.css', 'settings_ui.css',
             'vod_import_ui.css', 'player_ui.css']:
    MARKUP = MARKUP.replace(f'<link rel="stylesheet" href="/{file}">',
                            '<style>' + (STATIC/file).read_text() + '</style>')

with sync_playwright() as p:
    browser = launch_chromium(p,  headless=True,
                                args=['--no-sandbox', '--disable-dev-shm-usage'])
    for theme in ['gruvbox-dark', 'graphite-dark', 'gruvbox-light']:
        for width in [1600, 1024, 390]:
            page = browser.new_page(viewport={'width':width, 'height':844})
            page.set_content(MARKUP, wait_until='domcontentloaded')
            page.evaluate('''theme=>{
                document.documentElement.dataset.theme=theme;
                document.querySelectorAll('.view').forEach(el=>{el.hidden=true;el.classList.remove('active')});
                const watch=document.querySelector('#view-watch');
                watch.hidden=false;watch.classList.add('active');
            }''', theme)
            # Include the hovered/selected states from the user's screenshots.
            for active in [False, True]:
                if active:
                    page.locator('#playerChatSettingsToggle').evaluate("el=>el.setAttribute('aria-expanded','true')")
                    page.locator('#playerChatSettingsMenu').evaluate('el=>el.hidden=false')
                metrics = page.evaluate('''()=>{
                    const root=document.querySelector('.jv-player-chat-top'),
                          buttons=[...document.querySelectorAll('.jv-player-chat-head-actions>button')],
                          gear=document.querySelector('#playerChatSettingsToggle'),
                          outline=gear.querySelector('svg path'),
                          hole=gear.querySelector('svg circle');
                    const rect=node=>{const r=node.getBoundingClientRect();return {x:r.x,y:r.y,w:r.width,h:r.height,cx:r.x+r.width/2,cy:r.y+r.height/2}};
                    return {head:rect(root),button:rect(gear),outline:rect(outline),hole:rect(hole),
                            svg:rect(gear.querySelector('svg')),
                            controls:buttons.map(rect),transform:outline.getAttribute('transform'),
                            boxSizing:getComputedStyle(gear).boxSizing};
                }''')
                b, o, h, svg= [metrics[k] for k in ('button','outline','hole','svg')]
                assert metrics['transform'] is None, (theme,width,'transformed gear')
                assert metrics['boxSizing']=='border-box'
                assert abs(b['w']-30)<.2 and abs(b['h']-30)<.2
                assert abs(o['cx']-b['cx'])<.15 and abs(o['cy']-b['cy'])<.15, (theme,width,'PAINTED OUTLINE NOT CENTERED',metrics)
                assert abs(h['cx']-b['cx'])<.15 and abs(h['cy']-b['cy'])<.15, (theme,width,'GEAR HOLE NOT CENTERED',metrics)
                assert abs(svg['cx']-b['cx'])<.15 and abs(svg['cy']-b['cy'])<.15
                cs=metrics['controls']
                assert len(cs)==3 and all(abs(x['h']-30)<.2 for x in cs)
                assert cs[0]['cx']<cs[1]['cx']<cs[2]['cx'], (theme,width,'order of chat toolbar controls',cs)
                assert max(x['cy'] for x in cs)-min(x['cy'] for x in cs)<.15, (theme,width,'chat buttons have different heights',cs)
                assert b['x']>=metrics['head']['x'] and b['x']+b['w']<=metrics['head']['x']+metrics['head']['w']
                if theme=='gruvbox-dark':
                    page.locator('.jv-player-chat-top').screenshot(path=str(output_dir() / f'Jeyvo_header_{width}_{"open" if active else "closed"}.png'))
            page.close()
            print(f'PASS {theme} {width}px: painted gear centered and toolbar aligned (open/closed)')
    browser.close()
