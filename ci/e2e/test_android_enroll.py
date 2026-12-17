import importlib.util
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch
import xml.etree.ElementTree as ET


spec = importlib.util.spec_from_file_location("enroll", Path(__file__).with_name("android-enroll.py"))
enroll = importlib.util.module_from_spec(spec)
spec.loader.exec_module(enroll)


HOME = {"home": ET.Element("node", package="com.android.launcher3")}
QUICKSTEP = {"android:id/aerr_wait": ET.Element("node", bounds="[0,0][100,100]"),
             "android:id/alertTitle": ET.Element("node", text="Quickstep isn't responding")}


@patch.dict(os.environ)
class DialogTest(unittest.TestCase):
    def test_application_errors_fail_immediately(self):
        for action, app in [("aerr_wait", "NetBird"), ("aerr_close", "NetBird"),
                            ("aerr_wait", "Quickstep Demo"), ("aerr_close", "Quickstep")]:
            with self.subTest(action=action, app=app), patch.object(enroll, "press") as press:
                ui = {"android:id/" + action: ET.Element("node"),
                      "android:id/alertTitle": ET.Element("node", text=f"{app} isn't responding")}
                with self.assertRaisesRegex(RuntimeError, app) as raised:
                    enroll.handle_error_dialog(ui)
                self.assertNotIsInstance(raised.exception, enroll.NotReady)
                press.assert_not_called()

    def test_system_wait_is_bounded(self):
        ui = {"android:id/aerr_wait": ET.Element("node"),
              "android:id/alertTitle": ET.Element("node", text="System UI isn't responding")}
        with patch.object(enroll, "press") as press, patch.object(enroll, "report"):
            self.assertTrue(enroll.handle_error_dialog(ui))
            with self.assertRaisesRegex(enroll.NotReady, "ANR"):
                enroll.handle_error_dialog(ui)
            press.assert_called_once_with(ui["android:id/aerr_wait"])
        self.assertFalse(enroll.handle_error_dialog({}))


class PreflightTest(unittest.TestCase):
    def setUp(self):
        responses = {"getprop": "1\n", "pm": "package:/system/framework/framework-res.apk",
                     "dumpsys": "mCurrentFocus=Window{abc u0 com.android.launcher3/.QuickstepLauncher}"}
        self.shell = patch.object(enroll, "shell", side_effect=lambda arg, *_: responses.get(arg, "")).start()
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.directory = Path(tmp.name) / "first"
        enroll.emulator("boot", self.directory)
        self.run_suite = patch("os.execlp").start()
        patch("subprocess.run").start()
        self.controls = patch.object(enroll, "controls", return_value=HOME).start()
        patch.object(enroll, "report", return_value=None).start()
        patch.dict(os.environ).start()
        patch("time.sleep").start()
        patch("time.monotonic", side_effect=range(200)).start()
        self.addCleanup(patch.stopall)

    def test_stability_resets_on_adb_loss_or_missing_ui(self):
        self.controls.side_effect = [HOME, subprocess.TimeoutExpired("adb", 15),
                                     HOME, {}, HOME, HOME]
        enroll.wait_until_ready()
        self.assertEqual(self.controls.call_count, 6)

    def test_quickstep_recovery_before_install(self):
        self.controls.side_effect = [QUICKSTEP, HOME, HOME]
        enroll.wait_until_ready()
        self.assertEqual(os.environ["ANDROID_ANR_WAITED"], "1")
        self.shell.assert_any_call("input", "tap", "50", "50")
        self.assertEqual(self.controls.call_count, 3)

    def test_second_quickstep_anr_needs_a_new_emulator(self):
        self.controls.return_value = QUICKSTEP
        with self.assertRaisesRegex(enroll.NotReady, "Repeated"):
            enroll.wait_until_ready()
        self.assertEqual(self.controls.call_count, 2)

    def test_unavailable_adb_is_bounded(self):
        self.shell.side_effect = subprocess.CalledProcessError(1, ["adb"])
        with self.assertRaisesRegex(enroll.NotReady, "ADB"):
            enroll.wait_until_ready(timeout=5)
        self.assertLessEqual(self.shell.call_count, 5)

    def test_boot_flag_alone_is_insufficient(self):
        self.shell.side_effect = lambda *args: "1" if args[0] == "getprop" else ""
        with self.assertRaisesRegex(enroll.NotReady, "package manager"):
            enroll.wait_until_ready(timeout=5)
        self.controls.assert_not_called()

    def test_boot_failure_allows_retry_once(self):
        enroll.emulator("retry", self.directory)
        with self.assertRaisesRegex(SystemExit, "No retry"):
            enroll.emulator("retry", self.directory)

    def test_health_failure_allows_retry_without_starting_suite(self):
        for ui in ({}, QUICKSTEP):
            enroll.emulator("boot", self.directory)
            self.controls.return_value = ui
            with self.assertRaisesRegex(SystemExit, "75"):
                enroll.emulator("android", self.directory)
            self.run_suite.assert_not_called()
            enroll.emulator("retry", self.directory)

    def test_preflight_bug_is_fatal(self):
        self.controls.side_effect = RuntimeError()
        with self.assertRaises(RuntimeError):
            enroll.emulator("e2e", self.directory)
        self.assertFalse((self.directory / "retry").exists())

    def test_functional_failure_cannot_request_a_retry(self):
        self.run_suite.side_effect = SystemExit(75)
        with self.assertRaises(SystemExit):
            enroll.emulator("e2e", self.directory)
        self.run_suite.assert_called_once_with("bash", "bash", "ci/e2e/run.sh", "apk/test.apk")
        self.assertFalse((self.directory / "retry").exists())
