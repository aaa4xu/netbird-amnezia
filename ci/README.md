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
  **build**, **android-tests** and **e2e / server-linux-android** checks,
  and an up-to-date branch. Do not require human approval for the bot's updates or give it a bypass.
- In the **android-prerelease** environment, set variable `ANDROID_KEY_ALIAS`
  and secrets `ANDROID_KEYSTORE_BASE64`, `ANDROID_STORE_PASSWORD`,
  `ANDROID_KEY_PASSWORD`. Use the same Android signing key across releases.
  Restrict both environments to the `main` branch.

Android CI builds the unsigned release APK once. After the build, the Android
Go tests and the reusable [cross-platform E2E workflow](../.github/workflows/e2e.yml)
run in parallel on separate emulators. E2E downloads the unsigned APK from
the same run. The updater only enables auto-merge after the whole run succeeds.
On a push to `main`, the prerelease job requires both tests before it signs the
APK and publishes it with its SHA-256 checksum as a GitHub prerelease.
The tag and version name are `android-<versionCode>`, with `versionCode` equal
to 10000 plus the Android CI run number. Retry the original failed run to
complete the same release. The manual **Build Android APK** workflow still
produces a debug APK without signing secrets.

## Server, Linux and Android end-to-end test

The test enrolls three peers on one fresh Management server: a Linux
userspace client, a Linux kernel client and the Android release APK signed with
a disposable test key. The server and userspace daemon run in separate
containers. A third container boots a NixOS VM with the flake's kernel client
and matching AmneziaWG module; the host only needs KVM. SSH with a per-run
key drives commands in the guest.

Before enrolling Android, the VM checks that both Linux backends preserve a
foreign wt0 and a rotated peer PSK. Both Linux daemons force Lazy Connection.
The test requires idle peers, a single successful first ping and replay of the
AWG handshake burst (4–8 junk datagrams followed by the initiation).

For the three-way traffic test, the script requires three distinct online VPN addresses
in Management, checks the userspace socket and the kernel link type, and
matches the remaining address to the Android VPN interface. Every peer then
pings each of the other two **from its own VPN interface**. All six directions
must each return three replies to 512-byte pings within the retry window.

To reproduce on x86_64 Linux with Docker (or rootful Podman), `/dev/kvm`,
`/dev/net/tun`, OpenSSH client tools, `adb`, Bash, curl, jq, OpenSSL and
Python 3, start a **disposable** API 35
phone emulator with NetBird uninstalled. Run from the repository root:

```sh
nix build --impure --file ci/e2e/image.nix -o result-image
docker load -i result-image
nix build .#android-client -o result-apk
ANDROID_SERIAL=emulator-5554 bash ci/e2e/run.sh result-apk/netbird-debug.apk
```

For Podman use `podman load` and set `CONTAINER_ENGINE=podman`. The bridge
address must be reachable from the host and the emulator. Each run removes
its containers, network and test app, including on failure.
