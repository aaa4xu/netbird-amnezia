"""Drive the installed NetBird APK through its normal first-run UI."""
import os
import re
import subprocess
import sys
import time
import xml.etree.ElementTree as ET


def shell(*args):
    return subprocess.check_output(["adb", "shell", *args], text=True, timeout=15)


def tap(resource):
    deadline = time.monotonic() + 40
    seen = []
    while time.monotonic() < deadline:
        status = shell("uiautomator", "dump", "/data/local/tmp/netbird-e2e.xml")
        dump = shell("cat", "/data/local/tmp/netbird-e2e.xml") if "dumped to:" in status else ""
        if dump:
            tree = ET.fromstring(dump)
            seen = [node.get("resource-id") for node in tree.iter("node")]
            for node in tree.iter("node"):
                if node.get("resource-id") == f"io.netbird.client:id/{resource}":
                    x1, y1, x2, y2 = map(int, re.findall(r"\d+", node.attrib["bounds"]))
                    shell("input", "tap", str((x1 + x2) // 2), str((y1 + y2) // 2))
                    return
        time.sleep(0.5)
    raise RuntimeError(f"Missing Android control {resource}; visible IDs: {seen}")


tap("btn_server_self_hosted")
tap("edit_text_server_url")
shell("input", "text", sys.argv[1])
tap("row_setup_key")
tap("edit_text_setup_key")
shell("input", "text", os.environ["SETUP_KEY"])
tap("btn_continue")
tap("btn_connect")
