#!/usr/bin/env bash
# The cache is optional. Only import the exact output selected by the flake.
set -euo pipefail

if [[ $CACHE_HIT == true ]]; then
  options=()
  # The AAR is input-addressed. Only this local, branch-scoped Actions
  # archive can supply it. Go and Maven use Nix's fixed-output verification.
  if [[ $TARGET == android-aar ]]; then options+=(--no-check-sigs); fi
  if nix copy --from "file://$CACHE_DIR" "${options[@]}" "$OUTPUT"; then
    echo "- \`$TARGET\` · cache hit" >> "$GITHUB_STEP_SUMMARY"
    exit 0
  fi
  echo "::warning::Could not restore $TARGET. Building from source."
fi

echo "- \`$TARGET\` · cache miss, preparing dependency" >> "$GITHUB_STEP_SUMMARY"
args=(build --no-link --no-update-lock-file --option log-lines 150 "path:.#$TARGET")
if [[ $TARGET == android-aar ]]; then
  # This is compilation using the already prepared Go proxy.
  nix "${args[@]}"
else
  python3 ci/nix_retry.py "$TARGET" "${args[@]}"
fi
