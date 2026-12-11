#!/usr/bin/env python3
"""Current library history UI: real markup, filters and stale-request protection.

No Twitch login, network access or destructive filesystem operations.
"""
import re
from pathlib import Path
from playwright.sync_api import sync_playwright
from browser_support import launch_chromium

STATIC = Path(__file__).resolve().parents[2] / "internal/webui/static"


def markup():
    content = (STATIC / "index.html").read_text(encoding="utf-8")
    content = re.sub(r"<script\b[^>]*>.*?</script>", "", content, flags=re.I | re.S)
    for name in ("styles.css", "recording_pages.css", "streamer_history_ui.css"):
        content = content.replace(f'<link rel="stylesheet" href="/{name}">',
                                  "<style>" + (STATIC / name).read_text(encoding="utf-8") + "</style>")
    return content


STUB = r"""() => {
  const t = '2026-10-22T09:00:00Z';
  const copy = (id, kind, canPlay, exact = false) => ({record_id:id,kind,can_play:canPlay,
    duration_seconds:1800,verification:'verified',has_chat:kind==='captured',exact_match:exact});
  const records = [
    {id:'one',streamer:'stintik',title:'Matched live',started_at:t,match:'possible_overlap',
     copies:[copy('l1','captured',true),copy('v1','vod',false)]},
    {id:'two',streamer:'stintik',title:'Identical media',started_at:t,match:'exact_file',
     copies:[copy('d1','captured',false,true),copy('d2','captured',false,true)]},
    {id:'three',streamer:'another',title:'<img src=x onerror=alert(1)> new',started_at:t,
     match:'independent',copies:[copy('k1','captured',false)]}
  ];
  window.__opened=[]; window.__calls=[];
  window.api=async(path)=>{
    window.__calls.push(path);
    if(!path.startsWith('/api/streamer-history?'))return {};
    const q=new URL(path,'http://localhost').searchParams;
    const text=(q.get('q')||'').toLowerCase();
    if(text==='slow') await new Promise(resolve=>setTimeout(resolve,700));
    const source=q.get('source')||'all',match=q.get('match')||'all';
    const rows=records.filter(r=>{
      if(text && !JSON.stringify(r).toLowerCase().includes(text))return false;
      if(match!=='all' && r.match!==match)return false;
      const hasVOD=r.copies.some(c=>c.kind==='vod');
      const hasLive=r.copies.some(c=>c.kind==='captured');
      if(source==='mixed' && !(hasVOD&&hasLive))return false;
      if(source==='vod' && !hasVOD)return false;
      if(source==='captured' && !hasLive)return false;
      return true;
    });
    return {sessions:rows,total_sessions:rows.length,total_copies:rows.reduce((n,r)=>n+r.copies.length,0),
      exact_sessions:rows.filter(r=>r.match==='exact_file').length,
      possible_sessions:rows.filter(r=>r.match==='possible_overlap').length};
  };
  window.JeyvoPlayerUI={openById:(id,time)=>window.__opened.push(['play',id,time])};
  window.openRecordDetail=id=>window.__opened.push(['detail',id]);
  const library=document.getElementById('view-library');library.hidden=false;library.classList.add('active');
  document.getElementById('libraryRecordsPanel').hidden=true;
  document.getElementById('streamerHistoryPanel').hidden=false;
}"""


def run():
    with sync_playwright() as playwright:
        browser = launch_chromium(playwright, headless=True, args=["--no-sandbox", "--disable-dev-shm-usage"])
        try:
            for width, height in ((1600, 900), (1024, 768), (390, 844)):
                page = browser.new_page(viewport={"width": width, "height": height})
                errors = []
                page.on("pageerror", lambda error: errors.append(str(error)))
                page.set_content(markup(), wait_until="domcontentloaded")
                page.evaluate(STUB)
                page.add_script_tag(content=(STATIC / "streamer_history_ui.js").read_text(encoding="utf-8"))
                page.evaluate("window.JeyvoHistory4640.refresh()")
                page.wait_for_function("document.querySelectorAll('.jv-history-session').length===3")
                assert page.locator(".jv-history-session img").count() == 0, "Untrusted HTML rendered as markup"
                assert page.locator(".jv-history-session .jv-history-copy").count() == 5
                page.locator(".jv-history-session").first.get_by_role("button", name="Смотреть").click()
                assert page.evaluate("window.__opened.at(-1)") == ["play", "l1", 0]
                page.locator(".jv-history-session").first.get_by_role("button", name="Открыть").click()
                assert page.evaluate("window.__opened.at(-1)") == ["detail", "v1"]
                page.locator("#streamerHistorySource").select_option("mixed")
                page.wait_for_function("document.querySelectorAll('.jv-history-session').length===1")
                page.locator("#streamerHistorySource").select_option("all")
                page.wait_for_function("document.querySelectorAll('.jv-history-session').length===3")
                page.locator("#streamerHistoryMatch").select_option("exact_file")
                page.wait_for_function("document.querySelectorAll('.jv-history-session').length===1")
                assert "Совпадение SHA-256" in page.locator(".jv-history-match").inner_text()
                page.locator("#streamerHistoryMatch").select_option("all")
                page.wait_for_function("document.querySelectorAll('.jv-history-session').length===3")
                page.locator("#streamerHistorySearch").fill("new")
                page.wait_for_function("document.querySelectorAll('.jv-history-session').length===1")
                # A delayed older response must not replace the latest query.
                page.locator("#streamerHistorySearch").fill("slow")
                page.locator("#streamerHistoryRefresh").click()
                page.locator("#streamerHistorySearch").fill("new")
                page.locator("#streamerHistoryRefresh").click()
                page.wait_for_timeout(900)
                assert page.locator(".jv-history-session").count() == 1
                assert "new" in page.locator(".jv-history-session").inner_text().lower()
                assert not errors, (width, errors)
                print(f"PASS {width}x{height}: history, safe text, controls, filters and request ordering")
                page.close()
        finally:
            browser.close()


if __name__ == "__main__":
    run()
