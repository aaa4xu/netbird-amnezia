#!/usr/bin/env bash
# The run number stays the same on retries; debug APKs use code 9999.
set -euo pipefail
export ANDROID_VERSION_CODE=$((10000 + GITHUB_RUN_NUMBER))
apk=$(nix build --no-update-lock-file --no-link --print-out-paths --impure --expr '
  let project = builtins.getFlake ("path:" + toString ./.);
  in (builtins.getAttr builtins.currentSystem project.packages).android-client-release.overrideAttrs {
    releaseCode = builtins.getEnv "ANDROID_VERSION_CODE";
  }')
src=$(nix build --no-update-lock-file --no-link --print-out-paths 'path:.#netbird-src')
nix develop --no-update-lock-file 'path:.#android-aar' -c bash "$PWD/ci/build-android-tests.sh" "$src" "$PWD/out/tests"
cp "$apk/netbird-release.apk" out/
