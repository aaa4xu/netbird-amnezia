#!/usr/bin/env bash
# The run number stays the same on retries; debug APKs use code 9999.
set -euo pipefail

out=${RUNNER_TEMP:-.}/out
mode=${1:-all}
case "$mode" in apk|tests|all) ;; *) exit 1 ;; esac
if [[ $mode != apk ]]; then
  tests=$(nix build --no-update-lock-file --no-link --print-out-paths 'path:.#android-tests')
  mkdir -p "$out/tests"
  cp -f "$tests"/*.test "$out/tests/"
  if [[ $mode == tests ]]; then exit 0; fi
fi

export ANDROID_VERSION_CODE=$((10000 + GITHUB_RUN_NUMBER))
apk=$(nix build --no-update-lock-file --no-link --print-out-paths --impure --expr '
  let project = builtins.getFlake ("path:" + toString ./.);
  in (builtins.getAttr builtins.currentSystem project.packages).android-client-release.overrideAttrs {
    releaseCode = builtins.getEnv "ANDROID_VERSION_CODE";
  }')
mkdir -p "$out"
cp -f "$apk/netbird-release.apk" "$out/"
