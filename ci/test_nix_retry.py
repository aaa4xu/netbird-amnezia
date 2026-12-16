"""Exercise dependency recovery without accessing remote services or sleeping."""
from contextlib import redirect_stderr, redirect_stdout
import io
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import nix_retry


MAVEN = """warning: HTTP error 418 from local cache
error: Cannot build '/nix/store/deps.drv'.
  Last 150 log lines:
    > Could not GET 'https://repo.maven.apache.org/example.pom'.
    > Received status code 429 from server: Too Many Requests
    > BUILD FAILED in 5m 2s"""
SUMDB = """gomobile: go mod tidy failed: exit status 1
go: verifying go.mod: reading https://sum.golang.org/lookup/example:
stream error: stream ID 505; INTERNAL_ERROR; received from peer"""


class RetryTest(unittest.TestCase):
    def simulate(self, *failures):
        # If retries are exhausted, the final success must never be reached.
        runs = [subprocess.CompletedProcess([], 7, "partial", s) for s in failures]
        runs.append(subprocess.CompletedProcess([], 0, "output", ""))
        out = io.StringIO()
        with tempfile.TemporaryDirectory() as tmp:
            summary = Path(tmp, "summary")
            with patch.dict(os.environ, GITHUB_STEP_SUMMARY=str(summary)), \
                    patch("subprocess.run", side_effect=runs) as run, \
                    patch("random.uniform", return_value=0.25), \
                    patch("time.sleep") as sleep, \
                    redirect_stderr(io.StringIO()), redirect_stdout(out):
                code = nix_retry.run("example", ["nix", "build"])
            self.assertEqual(out.getvalue(), "output" if code == 0 else "")
            self.assertEqual(run.call_count, sleep.call_count + 1)
            self.summary = summary.read_text() if summary.exists() else ""
            return code, [c.args[0] for c in sleep.call_args_list]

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
        self.assertEqual(self.simulate(MAVEN + "\nRetry-After: 75"), (0, [75.25]))
        self.assertEqual(self.simulate(MAVEN + "\nretry-after: invalid"), (0, [60.25]))
        self.assertEqual(self.simulate(MAVEN + "\nRetry-After: 600"), (7, []))

    def test_permanent_errors_and_unrelated_cache_warnings(self):
        for error in ("hash mismatch in fixed-output derivation", "checksum mismatch",
                      "compilation failed", "FAIL example/test", "HTTP error 403",
                      "404 Not Found", "HTTP 401 Unauthorized"):
            with self.subTest(error=error):
                self.assertEqual(self.simulate(MAVEN + "\n" + error), (7, []))
        self.assertEqual(self.simulate("HTTP error 503\nLast 25 log lines:\n> syntax error"),
                         (7, []))
        self.assertEqual(self.simulate("Could not find org.example:missing:1"), (7, []))
        self.assertEqual(self.simulate("read timed out", "invalid version"), (7, [5.25]))


class CacheTest(unittest.TestCase):
    def prepare(self, hit, broken=False, target="android-aar.goProxy"):
        with tempfile.TemporaryDirectory() as tmp:
            command = Path(tmp, "nix")
            command.write_text('#!/bin/sh\necho "$*" >> "$TRACE"\n'
                               'if [ "$1" = copy ]; then exit "$COPY_EXIT"; fi\n')
            command.chmod(0o755)
            env = dict(os.environ, PATH=tmp + os.pathsep + os.environ["PATH"],
                       CACHE_DIR=tmp, OUTPUT="/nix/store/test-output", TARGET=target,
                       GITHUB_STEP_SUMMARY=f"{tmp}/summary", TRACE=f"{tmp}/trace",
                       CACHE_HIT=hit, COPY_EXIT="1" if broken else "0")
            subprocess.run(["bash", Path(__file__).with_name("nix-dependency.sh")],
                           env=env, capture_output=True, check=True)
            return Path(env["TRACE"]).read_text().splitlines(), Path(env["GITHUB_STEP_SUMMARY"]).read_text()

    def test_exact_restore(self):
        commands, summary = self.prepare("true")
        self.assertEqual(len(commands), 1)
        self.assertTrue(commands[0].startswith("copy --from file://"))
        self.assertTrue(commands[0].endswith(" /nix/store/test-output"))
        self.assertNotIn("--no-check-sigs", commands[0])
        self.assertIn("cache hit", summary)

    def test_partial_missing_or_corrupt_cache_falls_back_to_build(self):
        for hit in ("", "false", "true"):
            with self.subTest(hit=hit):
                commands, summary = self.prepare(hit, broken=True)
                self.assertEqual(len(commands), 2 if hit == "true" else 1)
                self.assertTrue(commands[-1].startswith("build "))
                self.assertIn("path:.#android-aar.goProxy", commands[-1])
                self.assertIn("cache miss", summary)
