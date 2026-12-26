"""Check xdg-open policy without opening a real sign-in page."""
from pathlib import Path
import subprocess
import tempfile
import unittest


class BrowserLauncher(unittest.TestCase):
    def launch(self, failure="", status=0, url="https://example.invalid/?test=a&b=c"):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            launcher = (Path(__file__).parents[1] / "deploy/worker/xdg-open").read_text()
            # Run synchronously and simulate a host without Landlock.
            launcher = launcher.replace("2>&1 &\nexit 0", "2>&1").replace(
                "if setpriv --landlock-access fs:execute", "if false")
            browser = root / "chromium"
            launcher = launcher.replace("/usr/bin/chromium", str(browser))
            browser.write_text(f"""#!/bin/bash
set -eu
test -z "${{ANTHROPIC_API_KEY:-}}" || exit 5
test "$HOME" = "$TMPDIR" && test "$PWD" = "$HOME" || exit 6
echo "$HOME" > {root}/profile
echo "$*" >> {root}/calls
if [[ "$*" == *--headless* ]]; then
    echo "{failure}" >&2
    exit {status}
fi
""")
            browser.chmod(0o700)
            result = subprocess.run(["bash", "-c", launcher, "xdg-open", url],
                                    env={"ANTHROPIC_API_KEY": "dummy"}, timeout=10)
            if (root / "profile").exists():
                self.assertFalse(Path((root / "profile").read_text().strip()).exists())
            calls = root / "calls"
            return result.returncode, calls.read_text().splitlines() if calls.exists() else []

    def test_default_sandbox(self):
        code, calls = self.launch()
        self.assertEqual(code, 0)
        probe, login = calls
        self.assertTrue(probe.endswith("about:blank"))
        self.assertNotIn("example.invalid", probe)
        self.assertNotIn("--no-sandbox", login)
        self.assertIn("--proxy-server=http://127.0.0.1:3128", login)
        self.assertTrue(login.endswith("-- https://example.invalid/?test=a&b=c"))

    def test_known_sandbox_failure(self):
        code, calls = self.launch("No usable sandbox", 1)
        self.assertEqual(code, 0)
        probe, login = calls
        self.assertNotIn("--no-sandbox", probe)
        self.assertIn("--no-sandbox", login)

    def test_unknown_failure_or_timeout(self):
        for message, status in [("profile error", 1), ("No usable sandbox", 124)]:
            code, calls = self.launch(message, status)
            self.assertNotEqual(code, 0)
            self.assertEqual(len(calls), 1)

    def test_local_file_rejected(self):
        self.assertEqual(self.launch(url="file:///workspace/test"), (2, []))
