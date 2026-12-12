#!/usr/bin/env python3
"""Chromium test of real MP4 playback and current player shortcuts.

Requires Python Playwright, a local Chromium and FFmpeg. Does not use Twitch or
modify user recordings. It uses the project's actual HTML, CSS, and player JS.
Run: python tests/e2e/player_playwright.py
"""
from __future__ import annotations

import base64
import re
import shutil
import subprocess
import tempfile
from pathlib import Path

from playwright.sync_api import sync_playwright
from browser_support import launch_chromium, output_dir

ROOT = Path(__file__).resolve().parents[2] / 'internal' / 'webui' / 'static'


def run():
    if not shutil.which('ffmpeg'):
        raise RuntimeError('ffmpeg is required for the playback E2E test')
    with tempfile.TemporaryDirectory() as tmp:
        path = Path(tmp) / 'sample.mp4'
        subprocess.run([
            'ffmpeg', '-hide_banner', '-loglevel', 'error', '-y',
            '-f', 'lavfi', '-i', 'testsrc2=size=320x180:rate=24',
            '-t', '16', '-an', '-c:v', 'libx264', '-pix_fmt', 'yuv420p',
            '-movflags', '+faststart', str(path),
        ], check=True, timeout=60)
        markup = (ROOT / 'index.html').read_text()
        markup = re.sub(r'<script\b[^>]*>.*?</script>', '', markup, flags=re.I | re.S)
        for css in ('styles.css', 'recording_pages.css', 'player_ui.css'):
            markup = markup.replace(f'<link rel="stylesheet" href="/{css}">',
                                    '<style>' + (ROOT / css).read_text() + '</style>')
        rec = {
            'id': 'sample', 'name': 'demo', 'title': 'Тестовый стрим',
            'platform': 'twitch', 'started_at': '2026-10-20T17:00:00Z',
            'status': 'done', 'duration_seconds': 16,
            'verification': {'status': 'verified', 'duration_seconds': 16},
            'files': [{'path': '/test.mp4', 'bytes': path.stat().st_size}],
            'chat_file': '',
        }
        with sync_playwright() as p:
            browser = launch_chromium(p,  headless=True,
                                        args=['--no-sandbox', '--disable-dev-shm-usage'])
            page = browser.new_page(viewport={'width': 1600, 'height': 900})
            page_errors = []
            page.on('pageerror', lambda e: page_errors.append(str(e)))
            page.set_content(markup, wait_until='domcontentloaded')
            page.evaluate("""() => {
              window.currentView = 'watch';
              window.readWatchRoute = () => null;
              window.switchView = name => {
                window.currentView = name;
                document.querySelectorAll('.view').forEach(v => {v.hidden=true;v.classList.remove('active')});
                const node = document.getElementById('view-'+name);
                if(node){node.hidden=false;node.classList.add('active')}
              };
              window.toast = () => {};
              window.api = async pathname => {
                if (pathname.endsWith('/playback-info')) return {captured_seconds:16,metadata_seconds:16,video_seconds:16,format_seconds:16,metadata_available:true};
                if (pathname.endsWith('/capture-timeline')) return {available:true,segments:150,gap_count:0,gaps:[],auto_sync:false,program_date_coverage:1,duration_seconds:16};
                if (pathname.endsWith('/chat/activity') || pathname.endsWith('/chat/summary')) return {available:false,total_messages:0,activity:[]};
                if (pathname.endsWith('/markers')) return {markers:[]};
                if (pathname.endsWith('/chat/sync')) return {offset_seconds:0};
                if (pathname.endsWith('/emotes')) return {emotes:[],providers:{}};
                if (pathname.endsWith('/badges')) return {badges:[]};
                return {};
              };
              window.JeyvoTimelineMath = {offsetAt:()=>0,videoAtChat:(_a,t)=>t};
              window.switchView('watch');
            }""")
            # Intercept setting media source: playback remains a real MP4 blob,
            # while all other VOD logic is the unchanged production JS.
            page.evaluate("""b64 => {
              const bytes = Uint8Array.from(atob(b64),c => c.charCodeAt(0));
              const localVideo = URL.createObjectURL(new Blob([bytes],{type:'video/mp4'}));
              const v = document.getElementById('videoPlayer');
              const desc = Object.getOwnPropertyDescriptor(HTMLMediaElement.prototype,'src');
              Object.defineProperty(v,'src',{configurable:true,get(){return desc.get.call(this)},set(path){desc.set.call(this,localVideo)}});
            }""", base64.b64encode(path.read_bytes()).decode('ascii'))
            page.add_script_tag(content=(ROOT / 'player_ui.js').read_text())
            page.evaluate('(rec) => window.JeyvoPlayerUI.open(rec,0,false)', rec)
            page.wait_for_function("document.getElementById('videoPlayer').readyState >= 1", timeout=15000)
            page.wait_for_timeout(150)
            assert page.locator('#playerDiagnostics').is_hidden(), 'Healthy recording should not show HLS card'
            assert page.locator('#playerGapPanel').is_hidden(), 'No-gap HLS map must stay hidden'
            assert page.locator('#playerSyncNotice').is_hidden(), 'Notice is inside collapsed sync editor'
            video = page.locator('#videoPlayer')
            click_at = {'position': {'x': 80, 'y': 65}}
            assert video.evaluate('(v) => v.paused')
            video.click(**click_at)
            page.wait_for_timeout(400)
            assert not video.evaluate('(v) => v.paused'), 'single click should play'
            video.click(**click_at)
            page.wait_for_timeout(400)
            assert video.evaluate('(v) => v.paused'), 'single click should pause'
            video.dblclick(**click_at)
            page.wait_for_timeout(200)
            assert page.evaluate('document.fullscreenElement?.id') == 'playerStage', 'double click must fullscreen'
            assert video.evaluate('(v) => v.paused'), 'double click must not toggle playback twice'
            page.keyboard.press('Escape')
            page.wait_for_timeout(180)
            assert page.evaluate('document.fullscreenElement') is None
            page.locator('#playerChatFollow').focus()
            page.keyboard.press('k')
            page.wait_for_timeout(100)
            assert not video.evaluate('(v) => v.paused'), 'K should play while focus is on a separate button'
            page.keyboard.press('k')
            page.wait_for_timeout(100)
            assert video.evaluate('(v) => v.paused'), 'K should pause'
            page.locator('#playerStage').focus()
            page.keyboard.press('Space')
            page.wait_for_timeout(100)
            assert not video.evaluate('(v) => v.paused'), 'Space should play'
            page.keyboard.press('Space')
            page.wait_for_timeout(100)
            assert video.evaluate('(v) => v.paused'), 'Space should pause'
            page.keyboard.press('ArrowRight')
            page.wait_for_timeout(190)
            current = video.evaluate('(v) => v.currentTime')
            print('ArrowRight currentTime:', current)
            assert current > 3.5, 'ArrowRight seeks forward by 5 seconds'
            page.keyboard.press('Digit5')
            page.wait_for_timeout(190)
            current = video.evaluate('(v) => v.currentTime')
            assert 7.0 < current < 9.5, 'Digit5 jumps to 50%'
            page.keyboard.press('m')
            assert video.evaluate('(v) => v.muted')
            page.keyboard.press('m')
            assert not video.evaluate('(v) => v.muted')
            page.keyboard.press('f')
            page.wait_for_timeout(150)
            assert page.evaluate('document.fullscreenElement?.id') == 'playerStage'
            page.keyboard.press('f')
            page.wait_for_timeout(150)
            assert page.evaluate('document.fullscreenElement') is None
            assert page.locator('#playerChatPanel').is_hidden(), 'A recording without chat should open with a wider video'
            page.locator('#playerChatToggle').click()
            page.locator('#playerChatSearchToggle').click()
            page.locator('#playerChatSearch').fill('abc')
            page.locator('#playerChatSearch').press('k')
            assert video.evaluate('(v) => v.paused'), 'search input must not start playback'
            page.locator('#playerChatSearch').blur()
            # Confirm no visible full-width sync footnote after chat.
            assert page.locator('.jv-player-footer-note').count() == 0
            page.locator('#playerChatToggle').click()
            assert not page.locator('#playerChatPanel').is_visible()
            page.locator('#playerChatToggle').click()
            assert page.locator('#playerChatPanel').is_visible()
            page.locator('#playerTheater').click()
            assert not page.locator('#appSidebar').is_visible()
            page.locator('#playerTheater').click()
            assert page.locator('#appSidebar').is_visible()
            for width, height in ((1220, 800), (1024, 768), (390, 844), (320, 680)):
                page.set_viewport_size({'width': width, 'height': height})
                page.wait_for_timeout(140)
                bounds = page.evaluate('''() => {
                    const stage = document.getElementById('playerStage').getBoundingClientRect();
                    const ctrls = document.querySelector('.jv-player-controls').getBoundingClientRect();
                    return {stageLeft:stage.left,stageRight:stage.right,controlLeft:ctrls.left,controlRight:ctrls.right,screen:innerWidth};
                }''')
                assert 0 <= bounds['stageLeft'] and bounds['stageRight'] <= width + 2, f'Stage overflow {width}: {bounds}'
                assert bounds['controlLeft'] >= bounds['stageLeft']-2 and bounds['controlRight'] <= bounds['stageRight']+2, f'Controls overflow {width}: {bounds}'
                assert page.locator(".jv-player-control-group").evaluate_all(
                    "groups => groups.every(group => group.scrollWidth <= group.clientWidth + 1)"
                ), f'Overlapping controls at {width}px'
                if width <= 390:
                    frame = video.bounding_box()
                    play = page.locator('#playerBigPlay').bounding_box()
                    controls = page.locator('.jv-player-controls').bounding_box()
                    assert frame['y'] + frame['height'] <= controls['y'] + 1
                    assert abs(play['y'] + play['height']/2 - frame['y'] - frame['height']/2) < 1
            browser.close()
            assert not page_errors, f'Unhandled browser exceptions: {page_errors[:3]}'
            print('Chromium real-MP4 mouse, keyboard, fullscreen, and hidden-controls tests passed')


if __name__ == '__main__':
    run()
