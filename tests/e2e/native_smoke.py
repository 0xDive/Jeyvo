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
