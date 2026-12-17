"""Prepare a single Nix output for the Actions cache."""
from datetime import datetime, timezone
from email.utils import parsedate_to_datetime
import os
from pathlib import Path
import random
import re
import subprocess
import sys
import time

PERMANENT = re.compile(
    r"hash mismatch|checksum mismatch|checksum does not match|verification failed|"
    r"\bFAIL\s+\S+|compilation failed|patch .* failed|"
    r"\b(?:401 Unauthorized|403 Forbidden|404 Not Found)\b", re.I
)
HTTP = re.compile(r"(?:\bHTTP(?:/\S+)?(?: error)?|\bstatus code)\s*[:=]?\s*(\d{3})\b", re.I)
TRANSPORT = re.compile(
    r"connection reset by peer|(?:connect(?:ion)?|read|operation) timed out|"
    r"TLS handshake timeout|i/o timeout|context deadline exceeded|"
    r"temporary failure in name resolution|could not resolve host|"
    r"stream error: .*INTERNAL_ERROR; received from peer", re.I
)


def retry_after(log):
    match = re.search(r"retry-after\s*:\s*([^\r\n]+)", log, re.I)
    if not match:
        return 0
    value = match[1].strip()
    try:
        if value.isdecimal():
            return int(value)
        return max(0, (parsedate_to_datetime(value) - datetime.now(timezone.utc)).total_seconds())
    except (TypeError, ValueError, OverflowError):
        return 0


def retry_policy(log):
    # Discard earlier substituter warnings when Nix supplies the failed builder log.
    failure = re.split(r"Last \d+ log lines:", log)[-1]
    codes = set(HTTP.findall(failure))
    if PERMANENT.search(log) or codes - {"408", "429", "502", "503", "504"}:
        return None
    if "429" in codes or "429 Too Many Requests" in failure:
        return "HTTP 429", (60, 120)
    if codes & {"502", "503", "504"}:
        return "upstream 5xx", (10, 30, 60)
    if "408" in codes or TRANSPORT.search(failure):
        return "transport error", (5, 15, 45)


def report(message):
    print(message, file=sys.stderr, flush=True)
    if "GITHUB_STEP_SUMMARY" in os.environ:
        with open(os.environ["GITHUB_STEP_SUMMARY"], "a") as summary:
            print(f"- {message}", file=summary)


def nix(target, action, *args):
    command = ["nix", action, "--no-update-lock-file", *args]
    for attempt in range(4):
        result = subprocess.run(command, capture_output=True, text=True, errors="replace")
        sys.stderr.write(result.stderr)
        if not result.returncode:
            if attempt:
                report(f"{target} recovered on attempt {attempt + 1}")
            return result.stdout.strip()
        # Never retry offline AAR compilation.
        policy = retry_policy(result.stderr)
        if not policy or (action == "build" and target == "android-aar"):
            break
        reason, delays = policy
        if attempt >= len(delays):
            report(f"{target} exhausted {attempt} retries ({reason})")
            break
        delay = retry_after(result.stderr) or delays[attempt]
        if delay > 300:
            report(f"{target} stopped because the requested wait exceeds 5 minutes")
            break
        delay = min(300, delay + random.uniform(0, 3))
        report(f"{target} · {reason} · retry {attempt + 1}/{len(delays)} in {delay:.1f}s")
        time.sleep(delay)
    sys.exit(result.returncode)


def prepare(target, output, hit):
    cache = Path(os.environ["RUNNER_TEMP"], Path(output).name).as_uri()
    # Only the input-addressed AAR needs an unsigned local import.
    flags = ["--no-check-sigs"] if target == "android-aar" else []
    restore = ["nix", "copy", "--from", cache, *flags, output]
    if hit and subprocess.call(restore, stdout=sys.stderr) == 0:
        report(f"{target} · cache hit")
        return False
    report(f"{target} · cache miss, preparing dependency")
    nix(target, "build", "--no-link", "--option", "log-lines", "150", f"path:.#{target}")
    export = ["nix", "copy", "--to", cache + "?compression=none", output]
    return not hit and subprocess.call(export, stdout=sys.stderr) == 0


if __name__ == "__main__":
    target = os.environ["TARGET"]
    if sys.argv[1] == "plan":
        output = nix(target, "eval", "--raw", f"path:.#{target}.outPath")
        if Path(output).parent != Path("/nix/store"):
            sys.exit(f"Invalid Nix output: {output}")
        print(f"output={output}")
        print(f"name={Path(output).name}")
    elif prepare(target, os.environ["OUTPUT"], os.environ["CACHE_HIT"] == "true"):
        print("save=true")
