"""凭据扫描仅输出位置与规则。"""
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

from scripts.ci.secret_scan import scan_text


class SecretScanTest(unittest.TestCase):
    def test_known_formats_detected_without_value(self):
        key = "sk-proj-" + "X" * 50
        result = scan_text("safe\n" + key)
        self.assertEqual(result, [{"rule": "provider_key", "line": 2}])
        self.assertNotIn(key, str(result))

    def test_common_safe_values(self):
        self.assertEqual(scan_text("ci-local-placeholder\nhttp://mock-llm:8081/v1\nsk-example\na" * 64), [])

    def test_cli_failure_does_not_echo_secret(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "synthetic.txt"
            value = "ghp_" + "X" * 36
            path.write_text(value)
            result = subprocess.run(
                [sys.executable, "-m", "scripts.ci.secret_scan", "--paths", str(path)],
                capture_output=True, text=True,
            )
            self.assertEqual(result.returncode, 1)
            self.assertIn("synthetic.txt:1: github_token", result.stdout)
            self.assertNotIn(value, result.stdout + result.stderr)
