"""Exercise dependency recovery without network access or sleeping."""
from contextlib import redirect_stderr
import io
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import nix_retry


MAVEN = "warning: HTTP error 418 from local cache\nLast 150 log lines:\n> Received status code 429 from server"
SUMDB = "stream error: stream ID 505; INTERNAL_ERROR; received from peer"


class RetryTest(unittest.TestCase):
    def simulate(self, *failures, target="android-aar.goProxy"):
        runs = [subprocess.CompletedProcess([], 7, "partial", s) for s in failures]
        runs.append(subprocess.CompletedProcess([], 0, "output", ""))
        with tempfile.TemporaryDirectory() as tmp, redirect_stderr(io.StringIO()), \
                patch("subprocess.run", side_effect=runs) as run, patch("time.sleep") as sleep, \
                patch("random.uniform", return_value=0.25), patch.dict(os.environ, GITHUB_STEP_SUMMARY=tmp + "/log"):
            summary = Path(tmp, "log")
            try:
                self.assertEqual(nix_retry.nix(target, "build"), "output")
                code = 0
            except SystemExit as error:
                code = error.code
            self.summary = summary.read_text() if summary.exists() else ""
        self.assertEqual(run.call_count, sleep.call_count + 1)
        return code, [call.args[0] for call in sleep.call_args_list]

    def test_schedules_and_recovery(self):
        self.assertEqual(self.simulate(), (0, []))
        self.assertEqual(self.simulate(SUMDB, "read: connection reset by peer", "i/o timeout"),
                         (0, [5.25, 15.25, 45.25]))
        self.assertIn("recovered on attempt 4", self.summary)
        self.assertEqual(self.simulate("HTTP error 502", "HTTP/2 503", "status code 504"),
                         (0, [10.25, 30.25, 60.25]))
        self.assertEqual(self.simulate(MAVEN, MAVEN, MAVEN), (7, [60.25, 120.25]))
        self.assertIn("exhausted", self.summary)
        self.assertEqual(self.simulate(*([SUMDB] * 4)), (7, [5.25, 15.25, 45.25]))

    def test_retry_after(self):
        self.assertEqual(self.simulate(MAVEN + "\nRetry-After: 300"), (0, [300]))
        self.assertEqual(self.simulate(MAVEN + "\nRetry-After: 75"), (0, [75.25]))
        self.assertEqual(self.simulate(MAVEN + "\nretry-after: invalid"), (0, [60.25]))
        self.assertEqual(self.simulate(MAVEN + "\nRetry-After: 600"), (7, []))

    def test_permanent_errors_and_unrelated_cache_warnings(self):
        for error in ("hash mismatch in fixed-output derivation", "checksum mismatch",
                      "compilation failed", "FAIL example/test", "HTTP error 403",
                      "404 Not Found", "HTTP 401 Unauthorized"):
            with self.subTest(error=error):
                self.assertEqual(self.simulate(MAVEN + "\n" + error), (7, []))
        self.assertEqual(self.simulate(SUMDB, target="android-aar"), (7, []))
        self.assertEqual(self.simulate("HTTP error 503\nLast 25 log lines:\n> syntax error"),
                         (7, []))
        self.assertEqual(self.simulate("Could not find org.example:missing:1"), (7, []))
        self.assertEqual(self.simulate("read timed out", "invalid version"), (7, [5.25]))


@patch.dict(os.environ, RUNNER_TEMP="/tmp")
class CacheTest(unittest.TestCase):
    def setUp(self):
        self.copy = patch("subprocess.call", return_value=0).start()
        self.build = patch.object(nix_retry, "nix").start()
        self.report = patch.object(nix_retry, "report").start()
        self.addCleanup(patch.stopall)

    def test_exact_restore(self):
        for target in ("android-aar.goProxy", "android-aar"):
            self.assertFalse(nix_retry.prepare(target, "/nix/store/output", True))
            args = self.copy.call_args.args[0]
            self.assertEqual(args[:4], ["nix", "copy", "--from", "file:///tmp/output"])
            self.assertEqual(args[-1], "/nix/store/output")
            self.assertEqual("--no-check-sigs" in args, target == "android-aar")
            self.assertIn("cache hit", self.report.call_args.args[0])
            self.build.assert_not_called()

    def test_partial_missing_or_corrupt_cache_falls_back_to_build(self):
        for hit, status in [(True, 1), (False, 1), (False, 0)]:
            self.copy.return_value = status
            save = nix_retry.prepare("android-aar.goProxy", "/nix/store/output", hit)
            self.assertEqual(self.copy.call_args.args[0][2], "--from" if hit else "--to")
            self.assertEqual(self.build.call_args.args[-1], "path:.#android-aar.goProxy")
            self.assertIn("cache miss", self.report.call_args.args[0])
            self.assertEqual(save, status == 0)
