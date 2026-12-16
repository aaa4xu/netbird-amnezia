#!/usr/bin/env bash
# buildGoModule supplies the pinned vendor tree, including test dependencies.
set -euo pipefail
out=$1
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local
export GOOS=android CGO_ENABLED=1
case "${GOARCH:=amd64}" in
  amd64) triple=x86_64-linux-android ;;
  arm64) triple=aarch64-linux-android ;;
  *) echo "Unsupported emulator architecture: $GOARCH" >&2; exit 1 ;;
esac
export GOARCH
# NDK r23 has a single prebuilt host toolchain per host OS.
clang=("$ANDROID_HOME"/ndk/23.1.7779620/toolchains/llvm/prebuilt/*/bin/"${triple}26-clang")
export CC=${clang[0]}
mkdir -p "$out"
go test -ldflags=-checklinkname=0 -mod=vendor -c -o "$out/configurer.test" ./client/iface/configurer
go test -ldflags=-checklinkname=0 -mod=vendor -c -o "$out/device.test" ./client/iface/device
