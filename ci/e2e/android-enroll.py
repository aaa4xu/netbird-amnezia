"""Check emulator readiness and drive the installed NetBird APK through its first-run UI."""
import os
from pathlib import Path
import re
import subprocess
import sys
import time
import xml.etree.ElementTree as ET


class NotReady(RuntimeError):
    """Only a failed Android preflight can request a fresh emulator."""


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


def handle_error_dialog(ui):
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
        if "ANDROID_ANR_WAITED" in os.environ:
            raise NotReady(f"Repeated system ANR: {message}")
        report(f"Waiting once for Android to recover from {message}")
        os.environ["ANDROID_ANR_WAITED"] = "1"
        press(wait)
        return True
    kind = "ANR" if wait is not None else "crash"
    raise RuntimeError(f"Android {kind}: {message or 'unknown process'}")


def wait_until_ready(timeout=90):
    deadline = time.monotonic() + timeout
    home_sent = stable = False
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
                ready = (not handle_error_dialog(ui)
                         and any(n.get("package") == "com.android.launcher3" for n in ui.values())
                         and re.search(r"mCurrentFocus=.*\bcom\.android\.launcher3/", shell("dumpsys", "window")))
                if ready and stable:
                    return
                reason = None if ready else "launcher not focused or UI unavailable"
        except (subprocess.CalledProcessError, subprocess.TimeoutExpired, ET.ParseError):
            reason = "ADB or UIAutomator unavailable"
            home_sent = False
        stable = reason is None
        time.sleep(1)
    raise NotReady(f"Emulator preflight timed out ({reason or 'launcher not stable'})")


def emulator(phase, directory):
    # A boot failure leaves the marker in place. Consume it before preflight
    # so a failure in the test suite can never trigger a second run.
    retry = directory / "retry"
    if phase == "boot":
        directory.mkdir(parents=True, exist_ok=True)
        return retry.touch()
    if not retry.exists():
        sys.exit("Failure outside emulator startup. No retry.")
    retry.unlink()
    if phase == "retry":
        return report("Retrying once on a clean AVD")
    try:
        wait_until_ready()
    except Exception as error:
        subprocess.run(["bash", "ci/e2e/android-diagnostics.sh", directory])
        if not isinstance(error, NotReady):
            raise
        retry.touch()
        report(str(error))
        sys.exit(75)
    report("Emulator ready · package manager and launcher responded twice")
    suites = {"android": ["ci/run-android-tests.sh", "tests"], "e2e": ["ci/e2e/run.sh", "apk/test.apk"]}
    os.execlp("bash", "bash", *suites[phase])


def wait_for(resource, *, reveal_setup_key=False):
    prefix = "io.netbird.client:id/"
    deadline = time.monotonic() + 40
    while time.monotonic() < deadline:
        ui = controls()
        if handle_error_dialog(ui):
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
    diagnostics = os.getenv("E2E_DIAGNOSTICS")
    if sys.argv[1] == "--emulator":
        sys.exit(emulator(sys.argv[2], Path(diagnostics)))

    # Expand the setup-key section before either editor opens the keyboard.
    wait_for("edit_text_setup_key", reveal_setup_key=True)
    press(wait_for("btn_server_self_hosted"))
    enter("edit_text_server_url", sys.argv[1])
    # Do not keep screenshots once credentials could be visible.
    if diagnostics:
        Path(diagnostics, "credentials-entered").touch()
    enter("edit_text_setup_key", os.environ["SETUP_KEY"])
    press(wait_for("btn_continue"))
    press(wait_for("btn_connect"))
