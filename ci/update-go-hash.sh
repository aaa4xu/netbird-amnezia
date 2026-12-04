#!/usr/bin/env bash
# A new NetBird revision changes the Go proxy derivation's name. Try its
# existing hash first. Accept only Nix's mismatch for that exact derivation.
set -euo pipefail
target=path:.#android-aar.goProxy
drv=$(nix eval --raw --no-update-lock-file "$target.drvPath")
log=$(mktemp)
trap 'rm -f "$log"' EXIT
if nix build --no-link "$drv^out" 2>"$log"; then exit 0; fi
cat "$log" >&2
hash=
mismatch=
while IFS= read -r line || [[ -n $line ]]; do
  if [[ $line == *'hash mismatch in fixed-output derivation'* ]]; then
    mismatch=$line
  elif [[ $mismatch == *"$drv"* && $line =~ ^[[:space:]]*got:[[:space:]]+([^[:space:]]+) ]]; then
    hash=${BASH_REMATCH[1]}
    break
  fi
done < "$log"
[[ $hash =~ ^sha256-[A-Za-z0-9+/]{43}=$ ]] || exit 1
printf '"%s"\n' "$hash" > android/go-deps-hash.nix
nix build --no-link --no-update-lock-file "$target"
