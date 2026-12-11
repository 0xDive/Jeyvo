#!/usr/bin/env python3
"""Exercise the real Jeyvo server and browser on the runner's native OS.

Only a temporary, empty data directory is used. This test intentionally does
not connect accounts, open real recording folders, or require Twitch access.
"""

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

from playwright.sync_api import sync_playwright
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

    def browse(route):
        query = parse_qs(urlsplit(route.request.url).query)
        rows = [recording] if query.get("q", [""])[0] in recording["title"] else []
        route.fulfill(json={"total": len(rows), "records": rows})

    page.route("**/api/recordings?*", browse)
    page.route("**/api/recordings/sample/video", lambda route: route.fulfill(
        path=Path(__file__).resolve().parents[2] / "internal/app/testdata/legacy_mp4.mp4"
    ))
    page.evaluate("localStorage.setItem('jeyvo.resume.sample', JSON.stringify({at:42,saved:Date.now()}))")
    page.keyboard.press("/")
    assert page.locator("#recordingSearch").evaluate("el => el === document.activeElement")
    page.keyboard.type("404")
    page.locator('#archiveEmptyAction[value="filtered"]').wait_for()
    page.locator("#archiveEmptyAction").click()
    page.locator(".archive-play progress").wait_for()
    assert page.locator("#recordingSearch").input_value() == ""
    with page.expect_response(lambda r: "q=%" in r.url and "/api/recordings?" in r.url):
        page.locator("#recordingSearch").fill("эфир")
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
    page.locator("#libraryAdvancedFilters summary").click()
    page.locator("#recordingStatusFilter").wait_for()
    page.locator("#libraryResetFilters").click()
    assert page.locator("#recordingSearch").input_value() == ""
    page.locator("#libraryGridView").click()
    page.locator(".archive-play").wait_for()
    page.locator("#libraryOnlyFavorites").check()
    page.locator('#archiveEmptyAction[value="favorites"]').wait_for()
    page.locator("#archiveEmptyAction").click()
    page.locator(".archive-play").wait_for()
    assert not page.locator("#libraryOnlyFavorites").is_checked()
    page.locator("#mobileNavToggle").click()
    page.locator('[data-view="channels"]').click()
    page.locator("#view-channels").wait_for()


def main():
    binary = os.environ.get("JEYVO_BINARY")
    if not binary:
        raise RuntimeError("JEYVO_BINARY must point at the native Jeyvo executable")
    binary = Path(binary).resolve(strict=True)
    with tempfile.TemporaryDirectory(prefix="jeyvo-e2e-") as temporary:
        data_dir = Path(temporary) / "state"
        port = free_port()
        address = f"http://127.0.0.1:{port}"
        process = subprocess.Popen(
            [str(binary), "--console", "--tray=false", "--data-dir", str(data_dir), "--port", str(port)],
            stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
            cwd=temporary,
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
                    check_archive(page)
                    page.set_viewport_size({"width": 1366, "height": 850})
                    page.locator('button[data-view="library"].nav-link').click()
                    assert page.locator("#view-library").is_visible()
                    page.locator('button[data-view="settings"].nav-link').click()
                    assert page.locator("#settingsForm").is_visible()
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
