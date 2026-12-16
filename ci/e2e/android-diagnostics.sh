#!/usr/bin/env bash
set -u
dir=$1
if ! timeout 5 adb get-state 2>/dev/null | grep -qx device; then
  echo "ADB unavailable" > "$dir/events.log"
  exit 0
fi
timeout 10 adb logcat -d -b events -s am_anr am_crash > "$dir/events.log" || true
timeout 10 adb shell dumpsys activity lastanr > "$dir/last-anr.log" || true
timeout 10 adb shell dumpsys activity exit-info io.netbird.client > "$dir/exit-info.log" || true
if [[ -n ${E2E_DIAGNOSTICS:-} && ! -e $dir/credentials-entered ]]; then
  timeout 10 adb exec-out screencap -p > "$dir/screen.png" || true
fi
tail -n 10 "$dir/events.log" >&2 || true
