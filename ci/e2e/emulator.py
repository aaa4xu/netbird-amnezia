"""Check the API 35 AOSP emulator before starting any NetBird test."""
import os
from pathlib import Path
import re
import subprocess
import sys
import time
import xml.etree.ElementTree as ET


class NotReady(RuntimeError):
    """Only raised for a failed emulator preflight or a known system ANR."""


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


def report(message):
    print(message, file=sys.stderr, flush=True)
    if "GITHUB_STEP_SUMMARY" in os.environ:
        with open(os.environ["GITHUB_STEP_SUMMARY"], "a") as summary:
            print(f"- {message}", file=summary)


def handle_error_dialog(ui, waited):
    wait = ui.get("android:id/aerr_wait")
    if wait is None and "android:id/aerr_close" not in ui:
        return False
    title = ui.get("android:id/alertTitle")
    message = title.get("text", "") if title is not None else ""
    # Only the OS gets one Wait, shared by preflight and all enrollment screens.
    if wait is not None and message.replace("’", "'") in {
        "Quickstep isn't responding", "com.android.launcher3 isn't responding",
        "System UI isn't responding", "Process system isn't responding",
    }:
        if waited:
            raise NotReady(f"Repeated system ANR: {message}")
        report(f"Waiting once for Android to recover from {message}")
        press(wait)
        return True
    kind = "ANR" if wait is not None else "crash"
    raise RuntimeError(f"Android {kind}: {message or 'unknown process'}")


def wait_until_ready(timeout=90):
    deadline = time.monotonic() + timeout
    waited = False
    home_sent = False
    stable = 0
    reason = "boot incomplete"
    while time.monotonic() < deadline:
        try:
            if shell("getprop", "sys.boot_completed").strip() != "1":
                reason = "boot incomplete"
            elif not shell("pm", "path", "android").startswith("package:"):
                reason = "package manager unavailable"
            else:
                if not home_sent:
                    shell("input", "keyevent", "KEYCODE_WAKEUP")
                    shell("wm", "dismiss-keyguard")
                    shell("input", "keyevent", "KEYCODE_HOME")
                    home_sent = True
                ui = controls()
                if handle_error_dialog(ui, waited):
                    waited = True
                    reason = "system dialog"
                elif (any(n.get("package") == "com.android.launcher3" for n in ui.values())
                      and re.search(r"mCurrentFocus=.*\bcom\.android\.launcher3/",
                                    shell("dumpsys", "window"))):
                    stable += 1
                    if stable == 2:
                        return waited
                    time.sleep(1)
                    continue
                else:
                    reason = "launcher not focused or UI unavailable"
        except (subprocess.CalledProcessError, subprocess.TimeoutExpired, ET.ParseError):
            reason = "ADB or UIAutomator unavailable"
            home_sent = False
        stable = 0
        time.sleep(1)
    raise NotReady(f"Emulator preflight timed out ({reason})")


if __name__ == "__main__":
    try:
        if wait_until_ready():
            Path(os.environ["E2E_DIAGNOSTICS"], "system-wait").touch()
        report("Emulator ready · package manager and launcher responded twice")
    except NotReady as error:
        report(str(error))
        sys.exit(75)
