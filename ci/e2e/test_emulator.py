"""Exercise the actual preflight and the boundary that permits a new AVD."""
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch
import xml.etree.ElementTree as ET

import emulator


HOME = {"home": ET.Element("node", package="com.android.launcher3")}
QUICKSTEP = {"android:id/aerr_wait": ET.Element("node", bounds="[0,0][100,100]"),
             "android:id/alertTitle": ET.Element("node", text="Quickstep isn't responding")}


class PreflightTest(unittest.TestCase):
    def setUp(self):
        def fake_shell(*args):
            if args[0] == "getprop":
                return "1\n"
            if args[0] == "pm":
                return "package:/system/framework/framework-res.apk\n"
            if args[0] == "dumpsys":
                return "mCurrentFocus=Window{abc u0 com.android.launcher3/.QuickstepLauncher}"
            return ""

        self.shell = patch.object(emulator, "shell", side_effect=fake_shell).start()
        self.controls = patch.object(emulator, "controls").start()
        patch.object(emulator, "report").start()
        patch("time.sleep").start()
        patch("time.monotonic", side_effect=range(100)).start()
        self.addCleanup(patch.stopall)

    def test_stability_resets_on_adb_loss_or_missing_ui(self):
        self.controls.side_effect = [HOME, subprocess.TimeoutExpired("adb", 15),
                                     HOME, {}, HOME, HOME]
        self.assertFalse(emulator.wait_until_ready())
        self.assertEqual(self.controls.call_count, 6)

    def test_quickstep_recovery_before_install(self):
        self.controls.side_effect = [QUICKSTEP, HOME, HOME]
        self.assertTrue(emulator.wait_until_ready())
        self.shell.assert_any_call("input", "tap", "50", "50")
        self.assertEqual(self.controls.call_count, 3)

    def test_second_quickstep_anr_needs_a_new_emulator(self):
        self.controls.return_value = QUICKSTEP
        with self.assertRaisesRegex(emulator.NotReady, "Repeated"):
            emulator.wait_until_ready()
        self.assertEqual(self.controls.call_count, 2)

    def test_unavailable_adb_is_bounded(self):
        self.shell.side_effect = subprocess.CalledProcessError(1, ["adb"])
        with self.assertRaisesRegex(emulator.NotReady, "ADB"):
            emulator.wait_until_ready(timeout=5)
        self.assertLessEqual(self.shell.call_count, 5)

    def test_boot_flag_alone_is_insufficient(self):
        self.controls.return_value = HOME
        self.shell.side_effect = lambda *args: "1" if args[0] == "getprop" else ""
        with self.assertRaisesRegex(emulator.NotReady, "package manager"):
            emulator.wait_until_ready(timeout=5)
        self.controls.assert_not_called()


class AttemptTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.cwd = Path(tmp.name)
        self.env = dict(os.environ, PATH=tmp.name + os.pathsep + os.environ["PATH"],
                        SUITE="e2e", E2E_DIAGNOSTICS=str(self.cwd / "first"),
                        GITHUB_OUTPUT=str(self.cwd / "output"),
                        GITHUB_STEP_SUMMARY=str(self.cwd / "summary"))
        (self.cwd / "ci/e2e").mkdir(parents=True)
        for name, script in [("python3", 'exit "$HEALTH_EXIT"'),
                             ("ci/e2e/android-diagnostics.sh", "exit 0"),
                             ("ci/e2e/run.sh", 'echo test >> runs; exit "$TEST_EXIT"')]:
            path = self.cwd / name
            path.write_text("#!/bin/sh\n" + script + "\n")
            path.chmod(0o755)
        self.assertEqual(self.invoke("boot"), 0)

    def invoke(self, phase, health=0, test=0):
        script = Path(__file__).resolve().parents[1] / "run-emulator.sh"
        return subprocess.run(["bash", script, phase], cwd=self.cwd, capture_output=True,
                              env=dict(self.env, HEALTH_EXIT=str(health), TEST_EXIT=str(test))).returncode

    def test_boot_failure_allows_retry(self):
        self.assertEqual(self.invoke("retry"), 0)
        self.assertIn("retry=true", (self.cwd / "output").read_text())
        self.assertNotEqual(self.invoke("retry"), 0)

    def test_health_failure_allows_retry_without_starting_suite(self):
        self.assertEqual(self.invoke("run", health=75), 75)
        self.assertEqual(self.invoke("retry"), 0)
        self.assertFalse((self.cwd / "runs").exists())

    def test_preflight_bug_is_fatal(self):
        self.assertEqual(self.invoke("run", health=1), 1)
        self.assertNotEqual(self.invoke("retry"), 0)

    def test_functional_failure_cannot_request_a_retry(self):
        self.assertEqual(self.invoke("run", test=75), 75)
        self.assertNotEqual(self.invoke("retry"), 0)
        self.assertEqual((self.cwd / "runs").read_text(), "test\n")
        self.assertFalse((self.cwd / "output").exists())
