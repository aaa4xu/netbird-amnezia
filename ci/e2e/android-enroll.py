"""Drive the installed NetBird APK through its normal first-run UI."""
import os
import re
import subprocess
import sys
import time
import xml.etree.ElementTree as ET


def shell(*args):
    return subprocess.check_output(["adb", "shell", *args], text=True, timeout=15)


def controls():
    path = "/data/local/tmp/netbird-e2e.xml"
    if "dumped to:" not in shell("uiautomator", "dump", path):
        return {}
    tree = ET.fromstring(shell("cat", path))
    return {node.get("resource-id"): node for node in tree.iter("node")}


def press(node):
    x1, y1, x2, y2 = map(int, re.findall(r"\d+", node.attrib["bounds"]))
    shell("input", "tap", str((x1 + x2) // 2), str((y1 + y2) // 2))


def handle_error_dialog(ui, waited):
    wait = ui.get("android:id/aerr_wait")
    if wait is None and "android:id/aerr_close" not in ui:
        return False
    title = ui.get("android:id/alertTitle")
    message = title.get("text", "") if title is not None else ""
    # Only give a known system component one chance to recover. Never
    # dismiss an application crash or hide a NetBird ANR behind retries.
    if wait is not None and not waited and message.startswith(("System UI ", "Process system ")):
        print(f"Waiting once for Android to recover: {message}", file=sys.stderr)
        press(wait)
        return True
    kind = "ANR" if wait is not None else "crash"
    raise RuntimeError(f"Android {kind} during enrollment: {message or 'unknown process'}")


def wait_for(resource, *, reveal_setup_key=False):
    prefix = "io.netbird.client:id/"
    deadline = time.monotonic() + 40
    waited = False
    while time.monotonic() < deadline:
        ui = controls()
        if handle_error_dialog(ui, waited):
            waited = True
            time.sleep(1)
            continue
        target = ui.get(prefix + resource)
        if target is not None and target.get("enabled") == "true":
            return target
        if reveal_setup_key:
            toggle = ui.get(prefix + "switch_setup_key")
            row = ui.get(prefix + "row_setup_key")
            if row is not None and toggle is not None and toggle.get("checked") == "false":
                press(row)
        time.sleep(0.5)
    raise RuntimeError(f"Missing Android control {resource}; visible IDs: {list(ui)}")


def enter(resource, text):
    press(wait_for(resource))
    shell("input", "text", text)
    # adjustPan can leave a node in the accessibility tree while the keyboard
    # covers its tap coordinates. Dismiss only an open IME, not the activity.
    if "mInputShown=true" in shell("dumpsys", "input_method"):
        shell("input", "keyevent", "KEYCODE_BACK")


if __name__ == "__main__":
    # Expand the setup-key section before either editor opens the keyboard.
    wait_for("edit_text_setup_key", reveal_setup_key=True)
    press(wait_for("btn_server_self_hosted"))
    enter("edit_text_server_url", sys.argv[1])
    # Do not keep screenshots once credentials could be visible.
    if os.getenv("E2E_DIAGNOSTICS"):
        open(os.path.join(os.environ["E2E_DIAGNOSTICS"], "credentials-entered"), "w").close()
    enter("edit_text_setup_key", os.environ["SETUP_KEY"])
    press(wait_for("btn_continue"))
    press(wait_for("btn_connect"))
