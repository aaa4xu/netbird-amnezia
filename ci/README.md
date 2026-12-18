# Android and Debian CI

## Updating NetBird manually

NetBird core and the Android app use independent stable release tags in
`flake.nix`. Choose a release from [NetBird](https://github.com/netbirdio/netbird/releases/latest)
or [Android](https://github.com/netbirdio/android-client/releases/latest) and
change the corresponding `refs/tags/v...` in the `netbird` or `android-client`
URL. Then run the following from the repository root on x86_64 Linux with Nix.

```sh
nix flake lock path:.
bash ci/update-go-hash.sh
nix build --no-link --no-update-lock-file path:.#android-client
```

The hash script first applies the client and Management patches and regenerates
the protobuf bindings. If a patch fails, adapt it to the new revision and
rerun the script with the same lock. Keep `--fuzz=0`. The script only writes
`netbird/vendor-hash.nix` and `android/go-deps-hash.nix` after verifying the
dependency builds for the Linux client, server and Android in a temporary copy.
Run `python3 -B ci/test_go_hash.py` to test the script offline.

Review the tags, locked commits, patches, tests and hashes together in one PR.
AmneziaWG and nixpkgs are pinned independently.

## Nix cache

The [shared setup action](../.github/actions/setup-nix/action.yml) installs
Nix 2.36.0 directly on the runner for Android, Debian and E2E image builds.
The [dependency action](../.github/actions/nix-dependency/action.yml)
stores individual Nix outputs in GitHub Actions Cache. Docker loads and
runs the E2E image.

Cache entries written by a PR are scoped to that PR. A cache miss
falls back to a normal Nix build. The release APK includes the run number,
and the Android Go tests compile separately in `nix develop`.

## One-time GitHub setup

- Protect `main` by requiring a PR, the **build**, **android-tests** and
  **e2e / server-linux-android** checks, and an up-to-date branch.
- In the **android-prerelease** environment, set variable `ANDROID_KEY_ALIAS`
  and secrets `ANDROID_KEYSTORE_BASE64`, `ANDROID_STORE_PASSWORD`,
  `ANDROID_KEY_PASSWORD`. Use the same Android signing key across releases.
  Restrict this environment to the `main` branch.

Android CI starts the builds in parallel. `build` produces the unsigned release
APK and Go test binaries. `e2e-image` builds the Docker image and uploads the
gzip archive as a one-day artifact. Android Go tests can start as soon as
`build` succeeds. The [cross-platform E2E workflow](../.github/workflows/e2e.yml)
waits for both builds, downloads the image and APK from the same run and
signs a test copy of the APK. If either build fails, the required E2E check
fails before downloading artifacts or starting an emulator. Each test job
uses its own emulator.

The [Debian workflow](../.github/workflows/build-deb.yml) builds
`netbird-deb` on native amd64 and arm64 Ubuntu runners. Each runner installs
the package, starts the service, queries the daemon and purges the package.
See the [Linux instructions](../linux/README.md) for installation.

On a push to `main`, the prerelease job waits for both Debian packages,
Android tests and E2E before signing the APK. It publishes the APK, both
packages and one `SHA256SUMS` file as a GitHub prerelease.
The tag and version name are `android-<versionCode>`, with `versionCode` equal
to 10000 plus the Android CI run number. Retry the original failed run to
complete the same release. Debian versions use `<NetBird version>+awg.<versionCode>`.
The manual **Build Android APK and Debian packages** workflow produces a debug
APK and both packages with the local version suffix `+awg.0` without signing
secrets or publishing a release.

## Server, Linux and Android end-to-end test

The test enrolls three peers on one fresh Management server: a Linux
userspace client, a Linux kernel client and the Android release APK signed with
a disposable test key. The server and userspace daemon run in separate
containers. A third container boots a NixOS VM with the flake's kernel client
and matching AmneziaWG module; the host only needs KVM. SSH with a per-run
key drives commands in the guest.

Before enrolling Android, the VM checks that both Linux backends preserve a
foreign wt0 and handle both rotated and explicitly replaced peer PSKs.
Both Linux daemons force Lazy Connection. The test requires idle peers, a single
successful first ping and replay of the AWG handshake burst (4–8 junk datagrams followed by the initiation).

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
