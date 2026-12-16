"""Drive the installed NetBird APK through its normal first-run UI."""
import os
from pathlib import Path
import sys
import time

from emulator import controls, handle_error_dialog, press, shell


_diagnostics = os.getenv("E2E_DIAGNOSTICS")
waited = bool(_diagnostics and Path(_diagnostics, "system-wait").exists())


def wait_for(resource, *, reveal_setup_key=False):
    global waited
    prefix = "io.netbird.client:id/"
    deadline = time.monotonic() + 40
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
