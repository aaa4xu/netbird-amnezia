#!/usr/bin/env bash
set -euo pipefail

cache=${ANDROID_NIX_CACHE_DIR:-/cache}
if [[ -f "$cache/store/nix-cache-info" ]]; then
  # Only this Actions-restored store is trusted without a signature.
  export NIX_CONFIG="${NIX_CONFIG:-}
extra-substituters = file://$cache/store?trusted=1&priority=10"
fi

case "$TASK" in
  update) bash ci/update-go-hash.sh ;;
  build) ;;
  *) echo "Unknown Android CI task: $TASK" >&2; exit 1 ;;
esac

roots=$(nix build --no-link --no-update-lock-file --print-out-paths \
  path:.#android-aar.goProxy path:.#android-client-release.mavenRepo path:.#android-aar)
if [[ ${SAVE_CACHE:-false} == true ]]; then
  # Start a fresh snapshot: a partial hit can contain a previous core revision.
  mapfile -t paths <<< "$roots"
  fresh=$(mktemp -d "$cache/store.XXXXXXXX")
  nix copy --to "file://$fresh?compression=zstd" "${paths[@]}"
  chmod 755 "$fresh"
  if [[ -d "$cache/store" ]]; then mv "$cache/store" "$cache/previous"; fi
  mv "$fresh" "$cache/store"
fi

if [[ $TASK == build ]]; then bash ci/build-android.sh; fi
