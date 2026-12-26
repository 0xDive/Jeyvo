import json
import os
from pathlib import Path
import runpy
import textwrap
import unittest
from unittest.mock import patch


ROOT = Path(__file__).resolve().parents[2]
CI = runpy.run_path(str(ROOT / "scripts/ci_plan.py"))
plan = CI["plan"]
workflow = (ROOT / ".github/workflows/ci.yml").read_text(encoding="utf-8")


def pr(*paths):
    return plan("pull_request", "refs/pull/7/merge", paths)


class CISelectionTests(unittest.TestCase):
    def test_docs_and_frontend(self):
        self.assertEqual(pr("README.md", "docs/releases.md"), (set(), False))
        for path in ("internal/webui/static/app.js", "internal/webui/static/player.css"):
            self.assertEqual(pr(path, "docs/releases.md"), ({"browser-e2e"}, False))

    def test_go_and_mixed_changes(self):
        base = {"source-checks", "go-native", "go-race"}
        self.assertEqual(pr("internal/hlsclient/client.go"), (base, False))
        jobs, windows = pr("internal/app/routes_jobs.go", "internal/ffmpeg/progress.go",
                           "packaging/windows/Jeyvo.iss")
        self.assertTrue(windows)
        self.assertEqual(jobs, base | {"browser-e2e", "macos-tests", "release-windows"})

    def test_platform_packages(self):
        for os_name in ("macos", "linux", "windows"):
            self.assertEqual(pr(f"packaging/{os_name}/installer")[0],
                             {"source-checks", f"release-{os_name}"})

    def test_main(self):
        main = {"source-checks", "go-native", "go-race", "browser-e2e", "macos-tests"}
        for path in ("internal/webui/static/app.js", "cmd/jeyvo/main.go"):
            self.assertEqual(plan("push", "refs/heads/main", [path]), (main, True))
        packaged, _ = plan("push", "refs/heads/main", ["packaging/macos/JeyvoMenu.swift"])
        self.assertEqual(packaged, main - {"macos-tests"} | {"release-macos"})

    def test_full_runs(self):
        full = (CI["FULL"], True)
        self.assertEqual(pr(), full)
        for path in (".github/workflows/ci.yml", "scripts/ci_plan.py", "go.mod", "unknown"):
            self.assertEqual(pr(path), full)
        self.assertEqual(plan("workflow_dispatch", "refs/heads/test", ["README.md"]), full)
        self.assertEqual(plan("push", "refs/tags/v1.2.0", ["README.md"]), full)
        self.assertIn("github.event_name == 'push' && startsWith(github.ref, 'refs/tags/v')", workflow)

    def test_gate_requires_selected_jobs(self):
        # Execute the actual inline check without needing a YAML dependency.
        gate = textwrap.dedent(workflow.split("python3 - <<'PY'\n", 1)[1].split("\n          PY", 1)[0])
        for selected, status, ok in [(False, "skipped", True), (True, "success", True),
                                     (True, "failure", False), (True, "cancelled", False),
                                     (True, "skipped", False), (False, "failure", False)]:
            results = {"plan": {"result": "success", "outputs": {
                "jobs": json.dumps(["go-native"] if selected else [])}},
                "go-native": {"result": status}}
            with patch.dict(os.environ, RESULTS=json.dumps(results)):
                if ok:
                    exec(gate, {})
                else:
                    with self.assertRaises(SystemExit):
                        exec(gate, {})
