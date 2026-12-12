"""Cross-platform Playwright browser and scratch-output helpers.

CI uses Chrome on Linux and Chromium headless shell elsewhere. Developers may override
JEYVO_TEST_BROWSER to test against a system-installed browser.
"""
import os
import tempfile
from pathlib import Path


def launch_chromium(playwright, **kwargs):
    kwargs.setdefault("headless", True)
    override = os.environ.get("JEYVO_TEST_BROWSER", "").strip()
    if override:
        browser = Path(override).expanduser()
        if not browser.is_file():
            raise FileNotFoundError(f"JEYVO_TEST_BROWSER does not exist: {browser}")
        kwargs["executable_path"] = str(browser)
    return playwright.chromium.launch(**kwargs)


def output_dir():
    folder = Path(os.environ.get("JEYVO_E2E_OUTPUT", "").strip() or (Path(tempfile.gettempdir()) / "jeyvo-e2e"))
    folder.mkdir(parents=True, exist_ok=True)
    return folder
