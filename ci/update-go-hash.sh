#!/usr/bin/env bash
# Run on Linux with Nix. The checkout already has the candidate lock.
set -euo pipefail

checkout=$PWD
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
mkdir "$stage/project"
cp -R flake.nix flake.lock android netbird linux server "$stage/project/"
cd "$stage/project"

# Neither source depends on vendor hashes. Fail on patch or protoc errors
# before running a dependency fetcher or changing either hash in the checkout.
echo 'Checking client and Management patches'
nix build --no-link --no-update-lock-file path:.#netbird-server-src

refresh() {
  local target=$1 file=$2 drv line hash='' state=0
  drv=$(nix eval --raw --no-update-lock-file "$target.drvPath")
  [[ $drv == /nix/store/*.drv ]] || return 1
  echo "Checking $target"
  if nix build --no-link "$drv^out" 2>"$stage/build.log"; then return 0; fi

  # Accept only Nix's diagnostic for the target itself. Do not treat
  # nested dependency mismatches, log output or network failures as hashes.
  while IFS= read -r line || [[ -n $line ]]; do
    if [[ $line == "error: hash mismatch in fixed-output derivation '$drv':" ]]; then
      state=1
    elif [[ $state == 1 && $line =~ ^[[:space:]]+specified:[[:space:]]+sha256-[A-Za-z0-9+/]{43}=$ ]]; then
      state=2
    elif [[ $state == 2 && $line =~ ^[[:space:]]+got:[[:space:]]+(sha256-[A-Za-z0-9+/]{43}=)$ ]]; then
      hash=${BASH_REMATCH[1]}
      break
    else
      state=0
    fi
  done < "$stage/build.log"
  if [[ -z $hash ]]; then
    cat "$stage/build.log" >&2
    echo "Could not refresh $target ($drv)" >&2
    return 1
  fi
  printf '"%s"\n' "$hash" > "$file"
}

refresh path:.#netbird.goModules netbird/vendor-hash.nix
refresh path:.#android-aar.goProxy android/go-deps-hash.nix

# The client and server now have the same fixed-output path. Rebuild the
# server's vendor tree independently before publishing either candidate.
nix build --no-link --no-update-lock-file path:.#netbird.goModules \
  path:.#android-aar.goProxy
nix build --no-link --no-update-lock-file --rebuild path:.#netbird-server.goModules
cp netbird/vendor-hash.nix "$checkout/netbird/vendor-hash.nix"
cp android/go-deps-hash.nix "$checkout/android/go-deps-hash.nix"
