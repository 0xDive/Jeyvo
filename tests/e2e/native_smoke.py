#!/usr/bin/env python3
"""Exercise the real Jeyvo server and browser on the runner's native OS.

Only a temporary data directory is used. This test intentionally does
not connect accounts, open real recording folders, or require Twitch access.
"""

import hashlib
import json
import os
import socket
import subprocess
import tempfile
import time
from pathlib import Path
from urllib.error import URLError
from urllib.parse import parse_qs, urlsplit
from urllib.request import urlopen

from playwright.sync_api import TimeoutError as PlaywrightTimeoutError, sync_playwright
from browser_support import launch_chromium


def free_port():
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as listener:
        listener.bind(("127.0.0.1", 0))
        return listener.getsockname()[1]


def await_health(process, address):
    deadline = time.monotonic() + 40
    while time.monotonic() < deadline:
        if process.poll() is not None:
            raise RuntimeError(f"Jeyvo exited before readiness (code {process.returncode})")
        try:
            with urlopen(address + "/api/health", timeout=1) as response:
                status = json.load(response)
                if response.status == 200 and status.get("status") == "ok":
                    return status
        except (URLError, OSError, ValueError):
            pass
        time.sleep(0.25)
    raise TimeoutError("Jeyvo did not start within 40 seconds")


def check_player_tools(page):
    # Exercise the real video element, but never enqueue a job on the server.
    clips = []

    def clip_api(route):
        if route.request.method == "POST":
            clips.append(route.request.post_data_json)
            return route.fulfill(status=202, json={"id": "test", "state": "pending"})
        route.fulfill(json={"clips": []})

    page.route("**/api/clips/sample", clip_api)
    if not page.locator("#playerChatPanel").is_visible():
        page.locator("#playerChatToggle").click()
    for width, height in [(1366, 850), (390, 844)]:
        page.set_viewport_size({"width": width, "height": height})
        page.wait_for_timeout(200)
        layout = page.evaluate("""() => {
            const main = document.querySelector('.jv-player-main');
            const bounds = () => ['.jv-player-header','#playerChatPanel'].map(selector => {
                const r = document.querySelector(selector).getBoundingClientRect();
                return [r.top,r.bottom];
            });
            const before = bounds();
            main.scrollTop = main.scrollHeight;
            const after = bounds(), offset = main.scrollTop;
            main.scrollTop = 0;
            return {before,after,offset};
        }""")
        assert layout["before"] == layout["after"] and layout["offset"] > 0, layout
        assert layout["after"][1][1] <= height
        page.locator("#playerClip").click()
        page.locator("#clipSave:enabled").wait_for(timeout=6000)
        assert page.locator("#clipEditor").evaluate("el=>el.scrollWidth<=el.clientWidth+1")
        page.locator("#clipLeft").press("ArrowRight")
        assert page.locator("#clipStart").input_value() == "00:00:00.1"
        page.locator("#clipStart").fill("0.3")
        page.locator("#clipEnd").fill("0.4")
        page.locator("#clipSave").click()
        assert page.locator("#clipError").is_visible() and not clips
        page.locator("#clipEnd").fill("1.5")
        page.locator("#clipError").wait_for(state="hidden", timeout=2000)
        page.locator("#clipPlay").click()
        try:
            page.wait_for_function("""() => {
                const v = document.querySelector('#clipPreview');
                return !v.paused && v.currentTime > 0.3 && v.currentTime < 1.5;
            }""", timeout=5000)
        except PlaywrightTimeoutError:
            print("Clip preview", width, page.locator("#clipPreview").evaluate("""v => ({
                paused: v.paused, time: v.currentTime, duration: v.duration,
                ready: v.readyState, error: v.error?.message, seeking: v.seeking,
                message: document.querySelector('#clipError').textContent
            })"""))
            raise
        assert page.locator("#videoPlayer").evaluate("v => v.paused")
        if width == 1366:
            page.locator("#clipCancel").click()
            assert not clips
        else:
            page.locator("#clipSave").click()
            page.locator("#clipEditor").wait_for(state="hidden")
            assert len(clips) == 1 and clips[0]["exact"]
            assert abs(clips[0]["at_seconds"] - 0.9) < 0.001
            assert clips[0]["before_seconds"] == clips[0]["after_seconds"] == 0.6
    page.set_viewport_size({"width":1366,"height":850})


def check_record_details(page, card, recording):
    filename = "запись_" + "a" * 140 + ".mp4"
    path = "F:\\Архив\\" + "папка\\" * 25 + filename
    record = {**recording, "files": [{"path": path, "bytes": 42000000}]}
    page.route("**/api/recordings/sample", lambda route: route.fulfill(json={"record": record}))
    page.route("**/api/recordings/sample/sources", lambda route: route.fulfill(json={"sources": [
        {"filename": "source.ts", "path": "F:\\Архив\\source.ts", "index": 1,
         "available": True, "committed_bytes": 43000000}
    ]}))
    requests = []
    artwork = []

    def load_artwork(route):
        artwork.append(route.request.url)
        route.fulfill(json={})

    page.route("**/api/recordings/sample/badges", load_artwork)
    page.route("**/api/recordings/sample/emotes", load_artwork)

    def chat_page(route):
        params = parse_qs(urlsplit(route.request.url).query)
        requests.append(params)
        offset, limit = int(params["offset"][0]), int(params["limit"][0])
        assert limit <= 50
        rows = []
        while offset < 427 and len(rows) < limit:
            user = "viewer" + str(offset % 3)
            text = f"Сообщение {offset} " + ("текст " * (offset % 5) * 10)
            if params.get("author", [user])[0] == user and params.get("q", [""])[0] in text:
                rows.append(dict(user=user, text=text, at_seconds=offset))
            offset += 1
        route.fulfill(json=dict(messages=rows, next_offset=offset, has_more=offset < 427))

    page.route("**/api/recordings/sample/chat?*", chat_page)
    card.locator("summary").click()
    card.locator('[data-action="details"]').click()
    dialog = page.locator("#recordDetailDialog")
    dialog.locator("#recordDetailPoster").wait_for()
    dialog.locator("#recordRawSources a[download]").wait_for()
    assert not card.locator(".jv-record-menu").evaluate("el => el.open")
    folder = dialog.locator("#recordRevealFolder")
    tabs = dialog.locator('[role="tablist"]')

    def check_center():
        assert dialog.evaluate("""d => {
            const r = d.getBoundingClientRect();
            return Math.abs(r.top + r.bottom - innerHeight) <= 2 && Math.abs(r.left + r.right - innerWidth) <= 2;
        }""")

    dialog.locator("#recordDetailFiles summary").click()
    assert dialog.locator("#recordDetailFiles details > div").inner_text() == path
    for width, height in [(1366, 850), (768, 720), (390, 844), (320, 620)]:
        page.set_viewport_size({"width": width, "height": height})
        dialog.evaluate("d => d.scrollTop = 0")
        check_center()
        bounds = folder.bounding_box()
        assert bounds["y"] + bounds["height"] + 8 <= tabs.bounding_box()["y"]
        assert dialog.evaluate("d => d.scrollWidth <= d.clientWidth + 1")
        assert dialog.locator("#recordFilesFold").evaluate("el => el.scrollWidth <= el.clientWidth + 1")
        assert dialog.locator(".record-file").first.bounding_box()["y"] >= tabs.bounding_box()["y"] + tabs.bounding_box()["height"] - 1
        tabs.get_by_role("tab", name="Файлы").press("ArrowRight")
        check_center()
        assert dialog.locator("#recordVerifyFast").is_visible()
        assert dialog.locator("#recordDetailFiles").is_hidden()
        assert dialog.locator('[role="tabpanel"]:visible').count() == 1
        tabs.get_by_role("tab", name="Диагностика").press("Home")
        assert dialog.locator("#recordDetailFiles").is_visible()
    page.set_viewport_size({"width": 1366, "height": 850})
    assert not requests and not artwork
    tabs.get_by_role("tab", name="Чат").click()
    chat = dialog.locator("#recordChat")
    chat.locator('[data-seek="49"]').wait_for()
    check_center()
    for forward, targets in [(True, [99, 149, 199, 249, 299, 349, 399, 426]), (False, [250, 200, 150, 100, 50, 0])]:
        for target in targets:
            anchor, top = chat.evaluate("""(el, forward) => {
                el.scrollTop = forward ? el.scrollHeight : 0;
                const button = [...el.querySelectorAll('[data-seek]')].at(forward ? -1 : 0);
                return [button.dataset.seek, button.getBoundingClientRect().top];
            }""", forward)
            chat.locator(f'[data-seek="{target}"]').wait_for()
            assert chat.locator(".jv-record-chat-row").count() <= 150
            assert abs(chat.locator(f'[data-seek="{anchor}"]').bounding_box()["y"] - top) < 2
    chat.locator('[data-seek="55"]').locator("..").locator("[data-chat-author]").click()
    chat.locator('[data-seek="148"]').wait_for()
    assert requests[-1]["author"] == ["viewer1"]
    dialog.locator("#recordChatSearch").fill("Сообщение 421 ")
    chat.locator('[data-seek="421"]').wait_for()
    assert chat.locator(".jv-record-chat-row").count() == 1
    chat.locator("[data-chat-marker]").click()
    assert dialog.locator("#recordMarkerTime").input_value() == "421"
    assert "Сообщение 421" in dialog.locator("#recordMarkerLabel").input_value()
    assert len(artwork) == 2
    page.keyboard.press("Escape")
    dialog.wait_for(state="hidden")
    page.set_viewport_size({"width": 1366, "height": 850})


def check_missing_record(page, history_file, video):
    dialog = page.locator("#deleteRecordDialog")
    confirm = dialog.locator("#confirmDeleteRecord")

    def open_delete(container):
        container.locator(".jv-record-menu summary").click()
        container.locator('[data-action="delete"]').click()
        confirm.wait_for(timeout=5000)

    open_delete(page.locator(".library-card"))
    assert dialog.locator('input[value="trash"]').is_checked()
    dialog.locator('input[value="disk"]').check()
    assert confirm.is_disabled()
    dialog.locator("#cancelDeleteRecord").click()
    assert history_file.exists() and video.exists()
    open_delete(page.locator(".library-card"))
    video.unlink()
    confirm.click()
    dialog.locator("#deleteRecordError").wait_for(timeout=5000)
    assert "Список файлов изменился" in dialog.locator("#deleteRecordError").inner_text()
    assert history_file.exists()
    dialog.locator("#cancelDeleteRecord").click()
    open_delete(page.locator(".library-card"))
    assert "Видеофайл не найден" in dialog.locator("#deleteRecordNotice").inner_text()
    assert dialog.locator("#deleteRecordOptions").is_hidden()
    assert confirm.inner_text() == "Удалить из базы"
    page.keyboard.press("Escape")
    assert history_file.exists()

    # The integrity table must open the same review without queuing a
    # verification job or silently removing the record on cancellation.
    requests = []
    def track_mutations(request):
        if request.method != "GET" and "/api/recordings/missing" in request.url:
            requests.append(request.url)

    page.on("request", track_mutations)
    page.locator('#appSidebar [data-view="integrity"]').click()
    page.locator("#integrityAdvanced summary").first.click()
    page.locator('[data-remove-integrity="missing"]').click(timeout=5000)
    confirm.wait_for(timeout=5000)
    assert confirm.inner_text() == "Удалить из базы"
    dialog.locator("#cancelDeleteRecord").click()
    dialog.wait_for(state="hidden")
    page.locator('#appSidebar [data-view="library"]').click()
    page.locator(".library-card").wait_for(timeout=5000)
    page.remove_listener("request", track_mutations)
    assert history_file.exists() and not requests, requests

    page.locator("#libraryViewToggle").click()
    open_delete(page.locator("#historyRows"))
    with page.expect_request(lambda r: r.method == "DELETE") as deletion:
        confirm.click()
    assert deletion.value.post_data_json["mode"] == "history"
    assert deletion.value.post_data_json["token"]
    dialog.wait_for(state="hidden")
    page.locator("#archiveEmpty").wait_for()
    assert not history_file.exists()
    page.locator("#libraryGridView").click()


def check_archive(page):
    """Use deterministic recordings without reading or writing a user's archive."""
    page.locator("#archiveEmpty").wait_for()
    assert page.url.endswith("#library")
    assert page.locator("#archiveEmptyAction").inner_text() == "Добавить канал"
    recording = {
        "id": "sample", "name": "demo", "title": "Вечерний эфир",
        "started_at": "2026-10-20T17:00:00Z", "status": "done",
        "duration_seconds": 180, "files": [{"path": "demo.mp4"}],
    }

    long_recording = {
        **recording, "id": "second", "name": "long_channel_name" * 4,
        "title": "Длинное название трансляции " * 5 + "(часть 2)",
        "bytes": 282171392, "status": "incomplete",
    }
    page.route("**/api/recordings/sample/poster*", lambda route: route.fulfill(
        path=Path(__file__).resolve().parents[2] / "internal/webui/static/favicon.svg"
    ))
    page.route("**/api/recordings/second/poster*", lambda route: route.fulfill(status=404))

    more = {**recording, "id": "third", "title": "Утренняя прогулка"}
    page.route("**/api/recordings/third/poster*", lambda route: route.fulfill(status=404))

    def browse(route):
        query = parse_qs(urlsplit(route.request.url).query)
        rows = [row for row in (more, recording, long_recording) if query.get("q", [""])[0] in row["title"]]
        route.fulfill(json={"total": len(rows), "records": rows})

    page.route("**/api/recordings?*", browse)
    media = (Path(__file__).resolve().parents[2] / "internal/app/testdata/legacy_mp4.mp4").read_bytes()

    def serve_video(route):
        # The preview and frame sampler seek independently, as they do with
        # the native server. A full HTTP 200 response is not always seekable.
        headers = {"Accept-Ranges": "bytes"}
        requested = route.request.headers.get("range")
        if not requested:
            return route.fulfill(body=media, headers=headers, content_type="video/mp4")
        start, end = requested.removeprefix("bytes=").split("-", 1)
        first = int(start) if start else max(0, len(media) - int(end))
        last = min(int(end), len(media) - 1) if start and end else len(media) - 1
        if first > last:
            return route.fulfill(status=416, headers={"Content-Range": f"bytes */{len(media)}"})
        headers["Content-Range"] = f"bytes {first}-{last}/{len(media)}"
        route.fulfill(status=206, body=media[first:last + 1], headers=headers, content_type="video/mp4")

    page.route("**/api/recordings/sample/video", serve_video)
    page.evaluate("localStorage.setItem('jeyvo.resume.sample', JSON.stringify({at:42,saved:Date.now()}))")
    page.keyboard.press("/")
    assert page.locator("#recordingSearch").evaluate("el => el === document.activeElement")
    page.keyboard.type("404")
    page.locator('#archiveEmptyAction[value="filtered"]').wait_for()
    page.locator("#archiveEmptyAction").click()
    page.locator(".archive-play progress").wait_for()
    page.locator(".library-card-poster.is-missing").first.wait_for()
    cards = page.locator(".library-card")
    assert cards.count() == 3
    assert cards.nth(1).locator("img").get_attribute("src").endswith("/poster?size=cover")
    assert page.locator("#archiveResume").count() == 0
    check_record_details(page, cards.nth(1), recording)
    cards.nth(1).locator(".archive-play").click()
    page.locator("#view-watch").wait_for()
    assert page.url.endswith("#watch/sample?t=42")
    check_player_tools(page)
    page.locator("#appSidebar .brand-symbol").click()
    page.locator("#view-library").wait_for()
    assert page.url.endswith("#library")
    assert page.locator("#videoPlayer").evaluate("el => el.paused")
    assert cards.last.locator("strong span").last.inner_text() == "(часть 2)"
    assert cards.last.locator("button.archive-play").get_attribute("title") == long_recording["title"]
    for selector in ("strong", "summary", ".library-card-meta", ".library-card-meta span:nth-child(2)"):
        boxes = cards.locator(selector).evaluate_all("""els => els.map(el => {
            const rect = el.getBoundingClientRect();
            const parent = el.closest('article').getBoundingClientRect();
            return [rect.x - parent.x, rect.y, rect.height];
        })""")
        assert all(max(values) - min(values) < 1 for values in zip(*boxes)), (selector, boxes)
    assert cards.last.evaluate("card => card.scrollWidth <= card.clientWidth")
    cards.last.locator("summary").click()
    cards.last.locator(".jv-record-menu-items").wait_for()
    page.keyboard.press("Escape")
    assert not cards.last.locator(".jv-record-menu-items").is_visible()
    assert page.locator("#recordingSearch").input_value() == ""
    # Closing the two-second MP4 fixture stores its real position. Seed the
    # independent search scenario with a saved point in the full-length record.
    page.evaluate("localStorage.setItem('jeyvo.resume.sample', JSON.stringify({at:42,saved:Date.now()}))")
    with page.expect_response(lambda r: "q=%" in r.url and "/api/recordings?" in r.url):
        page.locator("#recordingSearch").fill("эфир")
    cards.last.locator(".library-card-state").wait_for(state="hidden")
    page.locator('.archive-play[data-action="preview"]').click()
    page.locator("#view-watch").wait_for()
    assert page.url.endswith("#watch/sample?t=42")
    assert page.locator("#videoDialogTitle").inner_text() == recording["title"]
    page.locator("#closeVideo").click()
    page.locator("#view-library").wait_for()
    assert page.locator("#recordingSearch").input_value() == "эфир"
    page.locator("#libraryViewToggle").click()
    page.set_viewport_size({"width": 375, "height": 812})
    page.locator("#historyRows .jv-record-primary").wait_for()
    assert page.locator("#libraryList .table-scroll").evaluate("el => el.scrollWidth <= el.clientWidth")
    row = page.locator("#historyRows tr").first
    assert row.locator(".cell-primary").inner_text() == recording["title"]
    row.locator(".cell-primary").click()
    page.locator("#view-watch").wait_for()
    assert page.locator("#videoDialogTitle").inner_text() == recording["title"]
    page.locator("#closeVideo").click()
    page.locator("#view-library").wait_for()
    row.press("Enter")
    page.locator("#view-watch").wait_for()
    page.locator("#closeVideo").click()
    assert page.locator("#recordingSearch").input_value() == "эфир"
    page.locator("#libraryAdvancedFilters summary").click()
    page.locator("#recordingStatusFilter").wait_for()
    page.locator("#libraryResetFilters").click()
    assert page.locator("#recordingSearch").input_value() == ""
    page.locator("#libraryGridView").click()
    page.locator(".archive-play").first.wait_for()
    page.locator("#libraryOnlyFavorites").check()
    page.locator('#archiveEmptyAction[value="favorites"]').wait_for()
    page.locator("#archiveEmptyAction").click()
    page.locator(".archive-play").first.wait_for()
    assert not page.locator("#libraryOnlyFavorites").is_checked()
    page.locator("#mobileNavToggle").click()
    page.locator('[data-view="channels"]').click()
    page.locator("#view-channels").wait_for()
    page.locator(".workspace-path .brand-home").click()
    page.locator("#libraryRecordsPanel").wait_for()
    page.locator("#recordingSearch").fill("эфир")
    page.locator("#libraryShowTrash").click()
    page.locator("#mobileNavToggle").click()
    page.locator("#appSidebar .brand-name").click()
    page.locator("#libraryRecordsPanel").wait_for()
    assert page.locator("#recordingSearch").input_value() == ""
    assert page.locator("#mobileNavToggle").get_attribute("aria-expanded") == "false"
    assert page.url.endswith("#library")


def check_orphan_job(page, job_file):
    page.locator('#appSidebar [data-view="processing"]').click()
    page.locator('#view-processing [data-processing-view="failed"]').click()
    jobs = page.locator("#processingJobs")
    remove = jobs.get_by_role("button", name="Удалить задачу")
    remove.wait_for(timeout=5000)
    assert jobs.locator('[data-jv-action="record"]').count() == 0
    remove.click()
    page.locator("#confirmDeleteRecord").wait_for(timeout=5000)
    page.locator("#cancelDeleteRecord").click()
    assert job_file.exists()
    page.once("dialog", lambda dialog: dialog.accept())
    jobs.get_by_role("button", name="Отметить решённым").click()
    jobs.locator(".empty").wait_for(timeout=5000)
    assert job_file.exists()
    page.locator('#view-processing [data-processing-view="history"]').click()
    page.locator('#view-processing [data-processing-group="operation"]').click()
    remove.click(timeout=5000)
    page.locator("#confirmDeleteRecord").click(timeout=5000)
    jobs.locator(".empty").wait_for(timeout=5000)
    assert not job_file.exists()
    assert page.locator("#sw24CountHistory").inner_text() == "0"


def main():
    binary = os.environ.get("JEYVO_BINARY")
    if not binary:
        raise RuntimeError("JEYVO_BINARY must point at the native Jeyvo executable")
    binary = Path(binary).resolve(strict=True)
    with tempfile.TemporaryDirectory(prefix="jeyvo-e2e-") as temporary:
        data_dir = Path(temporary) / "state"
        archive = Path(temporary) / "Jeyvo_Recordings"
        parts = archive / "stream - parts"
        parts.mkdir(parents=True)
        for i in range(1, 21):
            (parts / f"часть {i:02}.mp4").write_bytes(b"fixture")
        (parts / "notes.txt").write_text("keep")
        video = Path(temporary) / "recording.mp4"
        video.write_bytes(b"fixture")
        history_file = data_dir / "history" / (hashlib.sha256(b"missing").hexdigest() + ".json")
        history_file.parent.mkdir(parents=True)
        history_file.write_text(json.dumps({
            "id": "missing", "name": "demo", "title": "Missing video", "status": "done",
            "recordings_root": str(video.parent), "files": [{"path": str(video)}],
        }), encoding="utf-8")
        job_file = data_dir / "jobs" / "orphan.json"
        job_file.parent.mkdir(parents=True)
        job_file.write_text(json.dumps({
            "id": "orphan", "kind": "import_vod", "state": "failed",
            "record_id": "vod_missing", "last_error": "Ошибка импорта",
        }), encoding="utf-8")
        port = free_port()
        address = f"http://127.0.0.1:{port}"
        process = subprocess.Popen(
            [str(binary), "--console", "--tray=false", "--data-dir", str(data_dir), "--port", str(port)],
            stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
            cwd=temporary, env={**os.environ, "HOME": temporary, "USERPROFILE": temporary},
        )
        try:
            status = await_health(process, address)
            assert status["status"] == "ok", status
            with sync_playwright() as playwright:
                browser = launch_chromium(playwright, headless=True)
                try:
                    page = browser.new_page(viewport={"width": 1366, "height": 850})
                    errors = []
                    page.on("pageerror", lambda error: errors.append(str(error)))
                    response = page.goto(address, wait_until="domcontentloaded", timeout=30000)
                    assert response is not None and response.status == 200
                    assert "Jeyvo" in page.title()
                    assert page.locator("#appSidebar .brand-name").inner_text() == "Jeyvo"
                    page.locator("#sidebarMore summary").click()
                    page.locator("#sidebarMore [data-view=storage]").click()
                    page.locator("#view-storage").wait_for()
                    assert not page.locator("#sidebarMore").evaluate("el => el.open")
                    page.locator("#storageRows input").check(timeout=6000)
                    page.locator("#storageRemove").click()
                    page.locator("#deleteFileList li").first.wait_for(timeout=5000)
                    assert page.locator("#deleteFileList li").count() == 20
                    assert page.locator("#confirmDeleteRecord").is_disabled()
                    page.locator("#deleteDiskConfirmed").check()
                    page.locator("#confirmDeleteRecord").click()
                    page.locator("#deleteRecordDialog").wait_for(state="hidden", timeout=5000)
                    assert list(parts.iterdir()) == [parts / "notes.txt"]
                    page.locator("#storageRows .empty").wait_for(timeout=5000)
                    page.locator("#sidebarToggle").click()
                    assert page.locator("#appSidebar").bounding_box()["width"] < 500
                    assert page.locator("#view-storage").is_visible()
                    for width in (2000, 1366, 920):
                        page.set_viewport_size({"width": width, "height": 850})
                        assert page.locator("#appSidebar .brand-name").evaluate("e => e.scrollWidth <= e.clientWidth && e.clientWidth > 0")
                        assert page.locator("#appSidebar").evaluate("e => e.scrollWidth <= e.clientWidth")
                        assert page.locator('#appSidebar [data-view="settings"]').count() == 1
                        assert page.locator('#appSidebar [data-view="integrity"]').count() == 1
                        assert not page.locator("#appSidebar .sidebar-tools").count()
                    page.set_viewport_size({"width": 1366, "height": 850})
                    assert page.locator('#view-overview, [data-view="overview"]').count() == 0
                    page.evaluate("location.hash = 'overview'")
                    page.wait_for_url("**/#library")
                    page.locator("#view-library").wait_for()
                    page.evaluate("location.hash = 'storage'")
                    page.locator("#view-storage").wait_for()
                    page.locator("#appSidebar .brand-name").click()
                    page.locator("#view-library").wait_for()
                    page.locator("#sidebarToggle").click()
                    check_missing_record(page, history_file, video)
                    check_archive(page)
                    page.set_viewport_size({"width": 1366, "height": 850})
                    check_orphan_job(page, job_file)
                    page.locator('button[data-view="library"].nav-link').click()
                    assert page.locator("#view-library").is_visible()
                    page.locator('button[data-view="settings"].nav-link').click()
                    assert page.locator("#settingsForm").is_visible()
                    page.locator('[data-settings-target="settings-twitch"]').click()
                    assert page.locator("#settingsSaveBar").is_hidden()
                    assert page.locator("#eventSubState").is_visible()
                    assert page.locator("#eventSubClientID").is_visible()
                    assert page.locator("#twitchExtra").is_visible()
                    assert not page.locator("#twitchExtra").evaluate("el=>el.open")
                    page.locator('[data-settings-target="settings-appearance"]').click()
                    assert not errors, "JavaScript errors: " + "; ".join(errors)
                    page.close()
                finally:
                    browser.close()
            print(f"PASS: native Jeyvo server, /api/health and browser navigation ({os.name})")
        finally:
            process.terminate()
            try:
                process.wait(timeout=15)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait(timeout=5)


if __name__ == "__main__":
    main()
