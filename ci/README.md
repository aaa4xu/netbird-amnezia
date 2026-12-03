# Android CI

The hourly updater follows only the default branch of `netbirdio/netbird`.
It keeps one PR, `bot/update-netbird`, with the new lock and, if necessary,
the Go dependency hash. A failed patch or build stays visible on the PR.
Dispatch **Update NetBird** manually to retry the same upstream revision.
AmneziaWG, the Android application and nixpkgs remain pinned independently.

The updater prebuilds the Go proxy, release Maven repository and AAR for the
candidate lock on `main` and saves those three Nix outputs in GitHub Actions
Cache. Both the PR and the post-merge build can restore that snapshot; PRs do
not publish to the shared cache. On a partial hit Nix reuses matching store
paths and builds the missing ones. The final APK is built for each run number.

## One-time GitHub setup

- Install a GitHub App on this repository with **Contents: read/write** and
  **Pull requests: read/write**. In the **netbird-updater** Actions environment,
  set variable `CI_APP_ID` and secret `CI_APP_PRIVATE_KEY`. The app token makes
  the bot's PR and merge trigger the normal PR and push workflows.
- Enable squash merging and auto-merge. Protect `main`: require a PR, the
  **build** and **android-tests** checks from **Android CI**, and an up-to-date
  branch. Do not require human approval for the bot's updates or give it a bypass.
- In the **android-prerelease** environment, set variable `ANDROID_KEY_ALIAS`
  and secrets `ANDROID_KEYSTORE_BASE64`, `ANDROID_STORE_PASSWORD`,
  `ANDROID_KEY_PASSWORD`. Use the same Android signing key across releases.
  Restrict both environments to the `main` branch.

Android CI compiles an unsigned release APK and runs the AWG Go tests on an
Android emulator. On a successful push to `main`, a separate runner signs the
APK and publishes it with its SHA-256 checksum as a GitHub prerelease.
The tag and version name are `android-<versionCode>`, with `versionCode` equal
to 10000 plus the Android CI run number. Retry the original failed run to
complete the same release. The manual **Build Android APK** workflow still
produces a debug APK without signing secrets.
