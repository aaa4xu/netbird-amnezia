import unittest
from unittest.mock import patch
import xml.etree.ElementTree as ET

import emulator as enroll


class DialogTest(unittest.TestCase):
    def test_application_errors_fail_immediately(self):
        for action, app in [("aerr_wait", "NetBird"), ("aerr_close", "NetBird"),
                            ("aerr_wait", "Quickstep Demo"), ("aerr_close", "Quickstep")]:
            with self.subTest(action=action, app=app), patch.object(enroll, "press") as press:
                ui = {"android:id/" + action: ET.Element("node"),
                      "android:id/alertTitle": ET.Element("node", text=f"{app} isn't responding")}
                with self.assertRaisesRegex(RuntimeError, app) as raised:
                    enroll.handle_error_dialog(ui, False)
                self.assertNotIsInstance(raised.exception, enroll.NotReady)
                press.assert_not_called()

    def test_system_wait_is_bounded(self):
        ui = {"android:id/aerr_wait": ET.Element("node"),
              "android:id/alertTitle": ET.Element("node", text="System UI isn't responding")}
        with patch.object(enroll, "press") as press, patch.object(enroll, "report"):
            self.assertTrue(enroll.handle_error_dialog(ui, False))
            with self.assertRaisesRegex(enroll.NotReady, "ANR"):
                enroll.handle_error_dialog(ui, True)
            press.assert_called_once_with(ui["android:id/aerr_wait"])
        self.assertFalse(enroll.handle_error_dialog({}, False))
