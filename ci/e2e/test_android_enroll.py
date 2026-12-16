import importlib.util
from pathlib import Path
import unittest
from unittest.mock import patch
import xml.etree.ElementTree as ET


spec = importlib.util.spec_from_file_location("enroll", Path(__file__).with_name("android-enroll.py"))
enroll = importlib.util.module_from_spec(spec)
spec.loader.exec_module(enroll)


class DialogTest(unittest.TestCase):
    def test_application_errors_fail_immediately(self):
        for action in ("aerr_wait", "aerr_close"):
            with self.subTest(action=action), patch.object(enroll, "press") as press:
                ui = {"android:id/" + action: ET.Element("node"),
                      "android:id/alertTitle": ET.Element("node", text="NetBird isn't responding")}
                with self.assertRaisesRegex(RuntimeError, "NetBird"):
                    enroll.handle_error_dialog(ui, False)
                press.assert_not_called()

    def test_system_wait_is_bounded(self):
        ui = {"android:id/aerr_wait": ET.Element("node"),
              "android:id/alertTitle": ET.Element("node", text="System UI isn't responding")}
        with patch.object(enroll, "press") as press:
            self.assertTrue(enroll.handle_error_dialog(ui, False))
            with self.assertRaisesRegex(RuntimeError, "ANR"):
                enroll.handle_error_dialog(ui, True)
            press.assert_called_once_with(ui["android:id/aerr_wait"])
        self.assertFalse(enroll.handle_error_dialog({}, False))
