from pathlib import Path
import re
from playwright.sync_api import sync_playwright

project = Path(__file__).resolve().parents[2]
root = project/'internal/webui/static'
html = (root/'index.html').read_text()
css = '\n'.join((root/name).read_text() for name in re.findall(r'<link rel="stylesheet" href="/([^"]+)"\s*>',html))
html = re.sub(r'<script[^>]*src="/[^"]+"[^>]*></script>','',html)
html = re.sub(r'<link rel="stylesheet"[^>]+>','',html)
html = html.replace('</head>','<style>'+css+'</style></head>')
js = (root/'app.js').read_text()
script = js[js.index('let recordFolderId = null;'):js.index("$('recordDetailDialog').addEventListener('close',",js.index('let recordFolderId = null;'))]
screens = project/'design-previews'/'ux-4646'
screens.mkdir(parents=True,exist_ok=True)

with sync_playwright() as p:
    browser = p.chromium.launch(headless=True,executable_path='/usr/bin/chromium',args=['--no-sandbox'])
    for width in [390,768,1440]:
        page = browser.new_page(viewport={'width':width,'height':820})
        page.set_content(html,wait_until='domcontentloaded')
        page.evaluate('''() => {
            window.$ = id => document.getElementById(id);
            window.focusedRecordId = 'demo';
            window.api = async (url, method) => method === 'POST' ? {status:'requested',message:'Команда передана файловому менеджеру на компьютере с Jeyvo. Появление окна не подтверждено.'} : {folder:'C:\\\\Нарезки\\\\Макс\\\\2026-11-08',host_os:'windows',can_open_on_host:true};
            window.toast = (message) => {throw new Error(message)};
        }''')
        page.add_script_tag(content=script)
        page.evaluate("() => revealRecordFolder('demo')")
        page.locator('#recordFolderDialog').wait_for(state='visible')
        assert page.locator('#recordFolderPath').input_value().startswith('C:'), 'missing real path'
        assert page.evaluate('document.documentElement.scrollWidth <= innerWidth'),f'overflow at {width}'
        page.locator('#recordFolderOpenHost').click()
        assert 'не подтверждено' in page.locator('#recordFolderStatus').inner_text()
        page.locator('#recordFolderDialog').screenshot(path=str(screens/f'folder_{width}.png'))
        page.locator('#recordFolderClose').click()
        assert not page.locator('#recordFolderDialog').is_visible()
        print('Folder dialog:',width,'PASS')
        page.close()
    browser.close()
