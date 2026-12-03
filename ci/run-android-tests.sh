#!/usr/bin/env bash
set -euo pipefail
remote=$(adb shell mktemp -d /data/local/tmp/netbird.XXXXXXXX | tr -d '\r')
trap 'adb shell rm -rf "$remote"' EXIT
for binary in configurer device; do
  adb push "$1/$binary.test" "$remote/$binary.test"
  adb shell chmod 755 "$remote/$binary.test"
  adb shell "$remote/$binary.test" -test.list Amnezia | grep -q '^Test'
  adb shell "$remote/$binary.test" -test.v -test.timeout=2m -test.run 'Amnezia'
done
