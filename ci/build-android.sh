#!/usr/bin/env bash
# The run number stays the same on retries; debug APKs use code 9999.
set -euo pipefail
# Keep the APK out of the source tree used by subsequent path:. evaluations.
out=${RUNNER_TEMP:-.}/out

build_apk() {
  local apk
  export ANDROID_VERSION_CODE=$((10000 + GITHUB_RUN_NUMBER))
  apk=$(nix build --no-update-lock-file --no-link --print-out-paths --impure --expr '
    let project = builtins.getFlake ("path:" + toString ./.);
    in (builtins.getAttr builtins.currentSystem project.packages).android-client-release.overrideAttrs {
      releaseCode = builtins.getEnv "ANDROID_VERSION_CODE";
    }')
  mkdir -p "$out"
  cp "$apk/netbird-release.apk" "$out/"
}

build_tests() {
  local tests
  tests=$(nix build --no-update-lock-file --no-link --print-out-paths 'path:.#android-tests')
  mkdir -p "$out/tests"
  cp "$tests"/*.test "$out/tests/"
}

case ${1:-all} in
  apk) build_apk ;;
  tests) build_tests ;;
  all) build_apk; build_tests ;;
  *) exit 1 ;;
esac
