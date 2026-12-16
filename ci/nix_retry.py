"""Retry transient downloads while preparing Nix dependencies in CI."""
from datetime import datetime, timezone
from email.utils import parsedate_to_datetime
import os
import random
import re
import subprocess
import sys
import time

# Only dependency fetches and flake evaluation use this wrapper. In particular,
# warnings about a cache server in a failed build are not a reason to retry it.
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
    if value.isdecimal():
        return int(value)
    try:
        until = parsedate_to_datetime(value)
        return max(0, (until - datetime.now(timezone.utc)).total_seconds())
    except (TypeError, ValueError, OverflowError):
        return 0


def retry_policy(log):
    # Nix can recover from earlier substituter errors and subsequently fail
    # for an unrelated reason. Inspect the failed builder's own diagnostics.
    if PERMANENT.search(log):
        return None
    log = re.split(r"Last \d+ log lines:", log)[-1]
    codes = set(HTTP.findall(log))
    if codes - {"408", "429", "502", "503", "504"}:
        return None
    if "429" in codes or "429 Too Many Requests" in log:
        return "HTTP 429", (60, 120)
    if codes & {"502", "503", "504"}:
        return "upstream 5xx", (10, 30, 60)
    if "408" in codes or TRANSPORT.search(log):
        return "transport error", (5, 15, 45)
    return None


def report(message):
    print(message, file=sys.stderr, flush=True)
    if "GITHUB_STEP_SUMMARY" in os.environ:
        with open(os.environ["GITHUB_STEP_SUMMARY"], "a") as summary:
            print(f"- {message}", file=summary)


def run(label, command):
    for attempt in range(4):
        result = subprocess.run(command, capture_output=True, text=True, errors="replace")
        sys.stderr.write(result.stderr)
        if result.returncode == 0:
            sys.stdout.write(result.stdout)
            if attempt:
                report(f"{label} recovered on attempt {attempt + 1}")
            return 0
        policy = retry_policy(result.stderr)
        if not policy:
            return result.returncode
        reason, delays = policy
        if attempt >= len(delays):
            report(f"{label} exhausted {attempt} retries ({reason})")
            return result.returncode
        delay = retry_after(result.stderr) or delays[attempt]
        if delay > 300:
            report(f"{label} stopped because the requested wait exceeds 5 minutes")
            return result.returncode
        delay += random.uniform(0, 3)
        report(f"{label} · {reason} · retry {attempt + 1}/{len(delays)} in {delay:.1f}s")
        time.sleep(delay)


if __name__ == "__main__":
    sys.exit(run(sys.argv[1], ["nix", *sys.argv[2:]]))
