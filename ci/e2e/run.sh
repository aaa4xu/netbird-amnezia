#!/usr/bin/env bash
# Requires a disposable Android emulator, a signed APK and the loaded test image.
set -euo pipefail

apk=${1:?pass the signed APK to install}
engine=${CONTAINER_ENGINE:-docker}
app=io.netbird.client
[[ $(adb shell getprop ro.kernel.qemu | tr -d '\r') == 1 ]] || { echo "Expected an Android emulator" >&2; exit 1; }
if adb shell pm path "$app" | grep -q '^package:'; then
  echo "Use a clean emulator: $app is already installed" >&2
  exit 1
fi

umask 077
work=$(mktemp -d)
network=netbird-e2e-${work##*.}
server=$network-server
linux=$network-linux
kernel=$network-kernel
installed=false
if [[ -n ${E2E_DIAGNOSTICS:-} ]]; then mkdir -p "$E2E_DIAGNOSTICS"; fi
android_diagnostics() {
  local dir=${E2E_DIAGNOSTICS:-$work}
  timeout 10 adb logcat -d -b events -s am_anr am_crash > "$dir/events.log" || true
  timeout 10 adb shell dumpsys activity lastanr > "$dir/last-anr.log" || true
  timeout 10 adb shell dumpsys activity exit-info "$app" > "$dir/exit-info.log" || true
  if [[ -n ${E2E_DIAGNOSTICS:-} && ! -e $dir/credentials-entered ]]; then
    timeout 10 adb exec-out screencap -p > "$dir/screen.png" || true
  fi
  tail -n 10 "$dir/events.log" >&2 || true
}
cleanup() {
  result=$?
  if (( result != 0 )); then
    if $installed; then android_diagnostics; fi
    "$engine" logs --tail 40 "$server" >&2 || true
    "$engine" logs --tail 40 "$linux" >&2 || true
    "$engine" logs --tail 80 "$kernel" >&2 || true
  fi
  if $installed; then
    adb shell rm -f /data/local/tmp/netbird-e2e.xml || true
    adb uninstall "$app" >/dev/null || true
  fi
  "$engine" rm -f "$kernel" "$linux" "$server" >/dev/null 2>&1 || true
  "$engine" network rm "$network" >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT
retry() {
  local deadline=$((SECONDS + 90))
  until "$@"; do
    if (( SECONDS >= deadline )); then echo "Timed out: $1" >&2; return 1; fi
    sleep 1
  done
}

"$engine" network create "$network" >/dev/null
# Discover the address inside the new bridge, reachable by the emulator via NAT.
# shellcheck disable=SC2016 # Expand the address in the container.
"$engine" run -d --name "$server" --network "$network" \
  -e NB_SETUP_PAT_ENABLED=true -e NB_DISABLE_GEOLOCATION=true \
  -e NB_AUTH_SECRET="$(openssl rand -hex 32)" -e NB_STORE_ENCRYPTION_KEY="$(openssl rand -base64 32)" \
  netbird-e2e:test sh -ec '
    addr=$(hostname -i | cut -d" " -f1)
    cat > /tmp/server.yml <<YAML
server:
  listenAddress: ":8080"
  exposedAddress: http://$addr:8080
  auth:
    issuer: http://$addr:8080/oauth2
  disableAnonymousMetrics: true
YAML
    exec netbird-server --config /tmp/server.yml' >/dev/null
ip=$("$engine" inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$server")
url=http://$ip:8080
api() { curl --noproxy '*' -fsS --max-time 10 "$@"; }
retry api "$url/oauth2/.well-known/openid-configuration" >/dev/null
token=$(api -H 'Content-Type: application/json' --data \
  "$(jq -nc --arg password "$(openssl rand -hex 24)" '{email:"owner@example.org",name:"Owner",password:$password,create_pat:true}')" \
  "$url/api/setup" | jq -er .personal_access_token)
auth=(-H "Authorization: Token $token")
SETUP_KEY=$(api "${auth[@]}" -H 'Content-Type: application/json' --data \
  '{"name":"e2e","type":"reusable","expires_in":86400,"usage_limit":3,"auto_groups":[]}' \
  "$url/api/setup-keys" | jq -er .key)

"$engine" run -d --name "$linux" --hostname linux-e2e -e USER=root -e NB_LAZY_CONN=true --network "$network" \
  --device /dev/net/tun --cap-add NET_ADMIN --cap-add NET_RAW \
  netbird-e2e:test netbird service run --log-file console >/dev/null
userspace_peer() { "$engine" exec "$linux" "$@"; }
retry userspace_peer test -S /var/run/netbird.sock
timeout 90 "$engine" exec "$linux" netbird up --disable-dns --setup-key "$SETUP_KEY" --management-url "$url"

# Forwarded SSH is only for test control. The VM's NetBird daemon uses the
# bridge network to enroll normally; its VPN packets never go through SSH.
ssh-keygen -q -t ed25519 -N '' -f "$work/guest-key"
"$engine" run -d --name "$kernel" --network "$network" --device /dev/kvm \
  -v "$work/guest-key.pub:/test-key.pub:ro" netbird-e2e:test run-kernel-e2e-vm >/dev/null
guest_ip=$("$engine" inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$kernel")
kernel_peer() {
  ssh -n -F /dev/null -p 2222 -i "$work/guest-key" -o BatchMode=yes -o IdentitiesOnly=yes \
    -o ConnectTimeout=3 -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile="$work/known_hosts" \
    "root@$guest_ip" "$@"
}
retry kernel_peer systemctl is-active --quiet netbird.service
kernel_peer awg-iface-tests -test.v -test.run '^TestAmneziaVM' -test.timeout=30s
kernel_peer timeout 90 netbird up --disable-dns --setup-key "$SETUP_KEY" --management-url "$url"

# Trigger the very first Linux connection before Android can wake either peer.
# One successful ping plus the burst log rules out a pass via handshake retries alone.
lazy_idle() {
  "$1" netbird status --json | jq -e '
    .lazyConnectionEnabled and .peers.total == 1 and .peers.connected == 0' >/dev/null
}
wait_for_lazy_replay() {
  # The first ping can return while the peer is still in wgConfigWorkaround.
  # Poll only the log so we never trigger a second connection attempt.
  local deadline=$((SECONDS + 3))
  until "$engine" logs "$linux" 2>&1 | grep -E 'reinjected lazy handshake \([5-9] datagrams\)' >/dev/null; do
    if (( SECONDS >= deadline )); then
      echo "Timed out waiting for lazy handshake replay (5-9 datagrams) after the first ping" >&2
      return 1
    fi
    sleep 0.1
  done
}
retry lazy_idle userspace_peer
retry lazy_idle kernel_peer
kernel_ip=$(kernel_peer netbird status -4 | tr -d '\r\n')
userspace_peer ping -I wt0 -c 1 -W 12 "$kernel_ip"
wait_for_lazy_replay

# Wait for the full APK to be available before the cold start under KVM load.
adb install --no-incremental -g "$apk"
installed=true
adb shell appops set "$app" ACTIVATE_VPN allow
adb shell input keyevent KEYCODE_WAKEUP
adb shell wm dismiss-keyguard
# On the fresh API 35 AOSP image LatinIME asks for contacts on first input.
# Keep contacts denied without letting that prompt intercept the setup-key tap.
adb shell pm set-permission-flags com.android.inputmethod.latin android.permission.READ_CONTACTS user-fixed
adb shell settings put secure show_ime_with_hard_keyboard 0
adb shell am start -W -n "$app/.MainActivity"
SETUP_KEY="$SETUP_KEY" python3 "$(dirname "$0")/android-enroll.py" "$url"

all_online() {
  api "${auth[@]}" "$url/api/peers" > "$work/peers.json" &&
    jq -e 'length == 3 and all(.[]; .connected == true and (.ip | length > 0))
           and ([.[].ip] | unique | length == 3)' "$work/peers.json" >/dev/null
}
retry all_online

# Check which implementation is actually carrying traffic on each Linux peer.
userspace_peer test -S /var/run/wireguard/wt0.sock
userspace_peer netbird status --json | jq -e '.usesKernelInterface == false' >/dev/null
kernel_peer ip -j -d link show dev wt0 | jq -e '.[0].linkinfo.info_kind == "amneziawg"' >/dev/null
kernel_peer netbird status --json | jq -e '.usesKernelInterface == true' >/dev/null

linux_ip=$(userspace_peer netbird status -4 | tr -d '\r\n')
android_ip=$(jq -er --arg linux "$linux_ip" --arg kernel "$kernel_ip" '
  if $linux != $kernel and any(.[]; .ip == $linux) and any(.[]; .ip == $kernel)
  then .[] | select(.ip != $linux and .ip != $kernel) | .ip else empty end' "$work/peers.json")
find_android_tun() {
  android_tun=$(adb shell ip -o -4 addr show | awk -v ip="$android_ip" '$4 ~ /\// {split($4, a, "/"); if (a[1] == ip) print $2}')
  [[ -n $android_tun ]]
}
retry find_android_tun
echo "Registered and online: Linux userspace $linux_ip, Linux kernel $kernel_ip, Android $android_ip"

android_peer() { adb shell "$@"; }
ping_vpn() {
  local source=$1 interface=$2 destination=$3
  echo "$source ($interface) -> $destination"
  "$source" ping -I "$interface" -c 3 -s 512 -W 2 "$destination" | tee "$work/ping.log" &&
    grep -Fq ', 0% packet loss' "$work/ping.log"
}

retry ping_vpn userspace_peer wt0 "$kernel_ip"
retry ping_vpn kernel_peer wt0 "$linux_ip"
retry ping_vpn userspace_peer wt0 "$android_ip"
retry ping_vpn android_peer "$android_tun" "$linux_ip"
retry ping_vpn kernel_peer wt0 "$android_ip"
retry ping_vpn android_peer "$android_tun" "$kernel_ip"
