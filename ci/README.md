# Android CI

The hourly updater follows only the default branch of `netbirdio/netbird`.
It maintains one PR on `bot/update-netbird`. AmneziaWG, the Android application
and nixpkgs remain pinned independently.

1. The read-only job updates the NetBird lock and rejects changes outside that
   input's revision, timestamp and content hash. Scheduled runs skip a candidate
   already prepared on the current main. Manual dispatch repeats preparation.
2. In an isolated copy, `ci/update-go-hash.sh` builds `netbird-server-src`,
   which first applies the client patches and regenerates the protobuf bindings.
   Only then does it refresh `netbird/vendor-hash.nix` and
   `android/go-deps-hash.nix`. A hash is accepted only from a mismatch for
   the exact requested derivation. The client, server and Android dependency
   builds must all pass with the resulting pair of hashes.
3. After the AAR build, the privileged job rechecks the base commit and
   validates the three candidate files before creating or updating the PR.
   Failures in preparation leave the existing PR untouched. Inspect the failed
   **Update NetBird** run for patch rejects or dependency errors. For a patch
   conflict, adapt the patch on main and rerun preparation. Do not relax fuzz.
4. After Android CI passes, the merge job reads the tested commit from Git
   without executing its files. It requires a single commit on current main,
   validates its contents again and requests a squash merge of that SHA only.
   A stale base or changed PR head requires fresh checks.

Run `python3 -B ci/test_update.py` for offline regression tests. On x86_64
Linux, run `bash ci/update-go-hash.sh` after changing the lock to verify a
candidate locally. Use a disposable checkout if testing an upstream revision.

## Nix cache

The [shared setup action](../.github/actions/setup-nix/action.yml) installs
Nix 2.36.0 and adds the public [netbird-amnezia](https://netbird-amnezia.cachix.org)
Cachix cache with its pinned signing key. All jobs can read signed outputs
without credentials. A cache miss falls back to a normal Nix build.

Only Android CI pushes to `main` publish to Cachix. Set the Actions repository
secret `CACHIX_AUTH_TOKEN` to a write token scoped to this cache. PRs and
manual jobs never receive the token. If Cachix rotates its signing key, update
the public key in the setup action.

The [publish action](../.github/actions/publish-cachix/action.yml) selects
the Go proxy, release Maven repository, AAR, Linux client, server and E2E image
when present. Cachix also includes their runtime dependencies. The release
APK varies with each run number and stays a workflow artifact. E2E still
uses the artifact from its own run. Signing runs in a separate job.

## One-time GitHub setup

- Install a GitHub App on this repository with **Contents: read/write** and
  **Pull requests: read/write**. In the **netbird-updater** Actions environment,
  set variable `CI_APP_ID` and secret `CI_APP_PRIVATE_KEY`. The app token makes
  the bot's PR and merge trigger the normal PR and push workflows.
- Enable squash merging. Protect `main` by requiring a PR, the
  **build**, **android-tests** and **e2e / server-linux-android** checks,
  and an up-to-date branch. Do not require human approval for the bot's updates or give it a bypass.
- In the **android-prerelease** environment, set variable `ANDROID_KEY_ALIAS`
  and secrets `ANDROID_KEYSTORE_BASE64`, `ANDROID_STORE_PASSWORD`,
  `ANDROID_KEY_PASSWORD`. Use the same Android signing key across releases.
  Restrict both environments to the `main` branch.

Android CI starts two builds in parallel. `build` produces the unsigned release
APK and Go test binaries. `e2e-image` builds the Docker image and uploads the
gzip archive as a one-day artifact. Android Go tests can start as soon as
`build` succeeds. The [cross-platform E2E workflow](../.github/workflows/e2e.yml)
waits for both builds, downloads the image and APK from the same run and
signs a test copy of the APK. If either build fails, the required E2E check
fails before downloading artifacts or starting an emulator. Each test job
uses its own emulator.

The updater requests a merge only after the whole run succeeds.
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
