#!/usr/bin/env bash
# The emulator action starts and terminates the AVD around each invocation.
set -euo pipefail
state=${E2E_DIAGNOSTICS:?}/state
case "$1" in
  boot)
    mkdir -p "$E2E_DIAGNOSTICS"
    echo booting > "$state"
    ;;
  run)
    echo checking > "$state"
    status=0
    python3 -B ci/e2e/emulator.py || status=$?
    if (( status != 0 )); then
      if (( status == 75 )); then echo unhealthy > "$state"; fi
      bash ci/e2e/android-diagnostics.sh "$E2E_DIAGNOSTICS"
      exit "$status"
    fi
    # From here on even exit 75 is a test failure. Never replay a handshake,
    # an enrollment, or an ACL assertion as part of emulator recovery.
    echo testing > "$state"
    case "$SUITE" in
      android) exec bash ci/run-android-tests.sh tests ;;
      e2e) exec bash ci/e2e/run.sh apk/test.apk ;;
      *) echo "Invalid Android suite" >&2; exit 1 ;;
    esac
    ;;
  retry)
    case "$(cat "$state" 2>/dev/null || true)" in
      booting|unhealthy)
        echo retried > "$state"
        echo "retry=true" >> "$GITHUB_OUTPUT"
        echo "- Emulator failed before tests · retrying once on a clean AVD" >> "$GITHUB_STEP_SUMMARY"
        ;;
      *) echo "::error::Failure outside emulator startup. No retry."; exit 1 ;;
    esac
    ;;
  *) exit 1 ;;
esac
