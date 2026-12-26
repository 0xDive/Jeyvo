"""Select checks from the complete Git diff, including both sides of renames."""
import json
import os
import subprocess


GO = {"go-native", "go-race"}
PACKAGES = {"release-linux", "release-windows", "release-macos"}
FULL = GO | PACKAGES | {"source-checks", "browser-e2e"}
MAC_MEDIA = ("internal/ffmpeg/", "internal/media", "internal/postprocess/",
             "internal/app/ffmpeg", "internal/app/video_processing",
             "internal/app/finalize", "internal/app/remux", "internal/app/vod_",
             "internal/app/repair", "internal/app/mac", "internal/platform/")


def plan(event, ref, paths):
    if event == "workflow_dispatch" or ref.startswith("refs/tags/") or not paths:
        return FULL, True
    jobs = set()
    windows_browser = False
    for path in paths:
        if path.startswith("docs/") or (path.startswith("README") and "/" not in path):
            continue
        jobs.add("source-checks")
        if path.startswith(("internal/webui/static/", "tests/frontend/", "browser-extension/")) and path.endswith(
                (".css", ".js", ".mjs", ".html", ".svg", ".png", ".woff2", ".json")):
            jobs.add("browser-e2e")
            windows_browser |= path.startswith("browser-extension/")
        elif path.startswith("tests/e2e/"):
            jobs.update({"browser-e2e", "macos-tests"})
            windows_browser = True
        elif path.startswith(("packaging/windows/", "tests/release/windows_", "scripts/build_windows")):
            jobs.add("release-windows")
        elif path.startswith(("packaging/linux/", "scripts/package_appimage", "scripts/fetch_appimagetool", "tests/release/test_linux_")):
            jobs.add("release-linux")
        elif path.startswith(("packaging/macos/", "tests/release/macos_", "scripts/package_macos_", "scripts/build_macos_")):
            jobs.add("release-macos")
        elif path.startswith(("internal/", "cmd/")) and (path.endswith(".go") or "/testdata/" in path):
            jobs.update(GO)
            if path.startswith(MAC_MEDIA) or "_darwin" in path:
                jobs.add("macos-tests")
            if path.startswith(("internal/app/", "internal/httpapi/", "internal/webui/", "cmd/jeyvo/")):
                jobs.add("browser-e2e")
                windows_browser |= path.startswith(("internal/app/routes_", "internal/app/server",
                                                    "internal/httpapi/", "internal/webui/", "cmd/jeyvo/"))
        else:
            # CI, shared build tooling, dependency changes and unknown paths.
            return FULL, True
    if jobs and event == "push":
        jobs.update(GO | {"browser-e2e", "macos-tests"})
        windows_browser = True
    elif jobs == {"source-checks", "browser-e2e"}:
        # A frontend-only PR runs the JS suite in the Linux browser job.
        jobs.remove("source-checks")
    if "release-macos" in jobs:
        jobs.discard("macos-tests")  # packaging already runs both native suites
    return jobs, windows_browser


def changed_paths(base, head, pull_request):
    if not base or not head or not base.strip("0"):
        return []
    try:
        revision = base + ("..." if pull_request else "..") + head
        raw = subprocess.check_output(["git", "diff", "--no-renames", "--name-only",
                                       "-z", revision, "--"])
    except subprocess.CalledProcessError:
        return []  # e.g. unreachable previous tip after a force push
    return [os.fsdecode(p) for p in raw.split(b"\0") if p]


if __name__ == "__main__":
    event = os.environ["GITHUB_EVENT_NAME"]
    paths = changed_paths(os.getenv("BASE"), os.getenv("HEAD_SHA"), event == "pull_request")
    jobs, windows = plan(event, os.environ["GITHUB_REF"], paths)
    browsers = ["ubuntu-24.04"] + (["windows-2025"] if windows else [])
    print("Selected checks", sorted(jobs), "for", len(paths), "paths")
    with open(os.environ["GITHUB_OUTPUT"], "a", encoding="utf-8") as output:
        print("jobs=" + json.dumps(sorted(jobs)), file=output)
        print("browsers=" + json.dumps(browsers), file=output)
