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
gateway=$network-gateway
phone=$network-phone
outside=$network-outside
probe=$network-probe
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
    for container in "$server" "$linux" "$kernel" "$gateway" "$phone" "$probe"; do
      "$engine" container inspect "$container" >/dev/null 2>&1 || continue
      echo "Logs for $container" >&2
      "$engine" logs --tail 80 "$container" >&2 || true
      if [[ $container == "$gateway" ]]; then
        "$engine" exec "$gateway" nb-gateway peer show phone-e2e >&2 || true
      fi
    done
  fi
  if $installed; then
    adb shell rm -f /data/local/tmp/netbird-e2e.xml || true
    adb uninstall "$app" >/dev/null || true
  fi
  "$engine" rm -f "$phone" "$gateway" "$probe" "$kernel" "$linux" "$server" >/dev/null 2>&1 || true
  "$engine" network rm "$outside" >/dev/null 2>&1 || true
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
  --device /dev/net/tun --cap-add NET_ADMIN --cap-add NET_RAW --sysctl net.ipv4.ip_forward=1 \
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
    jq -e --argjson count "$1" '
      length == $count and all(.[]; .connected == true and (.ip | length > 0))
      and ([.[].ip] | unique | length == $count)' "$work/peers.json" >/dev/null
}
retry all_online 3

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

# Add a fourth peer only after the original lazy handshake and Android checks.
# Gateway creates a one-off enrollment key. Keep the PAT and TLS key out of
# the phone, and stream its profiles directly between the two containers.
portal=https://portal.example.test
mkdir "$work/credentials"
printf '%s' "$token" > "$work/credentials/pat"
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 1 \
  -subj /CN=portal.example.test -addext subjectAltName=DNS:portal.example.test \
  -keyout "$work/credentials/key" -out "$work/credentials/cert"
group=$(api "${auth[@]}" -H 'Content-Type: application/json' \
  --data '{"name":"phones","peers":[]}' "$url/api/groups" | jq -er .id)
# shellcheck disable=SC2016 # Resolve the address in the container.
"$engine" run -d --name "$gateway" --network "$network" \
  -v "$work/credentials:/credentials:ro" netbird-e2e:test sh -ec '
    addr=$(hostname -i | cut -d" " -f1)
    exec nb-gateway serve --management-url "$1" --endpoint "$addr:51830" \
      --token-file /credentials/pat --portal portal.example.test \
      --certificate /credentials/cert --tls-key /credentials/key \
      --private-dns 127.0.0.1:53 --dns 198.51.100.2:53' sh "$url" >/dev/null
gateway_cli() { "$engine" exec "$gateway" nb-gateway "$@"; }
retry gateway_cli peer list
gateway_cli peer create phone-e2e --group "$group" --output /tmp/profiles
phone_address=$(gateway_cli peer show phone-e2e | jq -er .status.address)
phone_ip=${phone_address%/*}
retry all_online 4
jq -e --arg linux "$linux_ip" --arg kernel "$kernel_ip" --arg android "$android_ip" \
  --arg phone "$phone_ip" --arg group "$group" '
    ([.[].ip] | sort) == ([$linux, $kernel, $android, $phone] | sort)
    and any(.[]; .ip == $phone and .hostname == "phone-e2e" and any(.groups[]; .id == $group))
  ' "$work/peers.json" >/dev/null

"$engine" run -d --name "$phone" --network "$network" --device /dev/net/tun --cap-add NET_ADMIN \
  -v "$work/credentials/cert:/portal.crt:ro" netbird-e2e:test amneziawg-go -f awg0 >/dev/null
phone_peer() { "$engine" exec "$phone" "$@"; }
retry phone_peer awg show awg0
phone_http() { phone_peer curl -4fsS --noproxy '*' --max-time 5 --cacert /portal.crt "$@"; }
portal_ready() {
  phone_http "$portal/api/status" | jq -e --arg address "$phone_address" '
    .management and .dns and .address == $address and .name == "phone-e2e"' >/dev/null
}
load_profile() {
  echo "Loading $1.conf on AmneziaWG ($phone_ip)"
  "$engine" exec "$gateway" cat "/tmp/profiles/$1.conf" |
    "$engine" exec -i "$phone" load-awg-profile "$phone_ip"
  retry portal_ready
}
check_peer_dns() {
  local name
  name=$(jq -er --arg ip "$1" '.[] | select(.ip == $ip) | .dns_label' "$work/peers.json") &&
    phone_peer dig +short +tries=1 +time=2 "$name" A | grep -Fx "$1"
}

load_profile Private
phone_peer ip route get 198.51.100.2 | grep -w eth0
for asset in / /portal.css /portal.js; do
  phone_http "$portal$asset" >/dev/null
done
for peer_ip in "$linux_ip" "$kernel_ip" "$android_ip"; do
  retry check_peer_dns "$peer_ip"
  retry ping_vpn phone_peer awg0 "$peer_ip"
done
retry ping_vpn userspace_peer wt0 "$phone_ip"
retry ping_vpn kernel_peer wt0 "$phone_ip"
retry ping_vpn android_peer "$android_tun" "$phone_ip"

# Only the two exit nodes can reach this simulated internet. The CGI endpoint
# returns the observed source after NAT, independently of the portal status.
"$engine" network create --internal --subnet 198.51.100.0/24 "$outside" >/dev/null
"$engine" network connect --ip 198.51.100.10 "$outside" "$linux"
"$engine" network connect --ip 198.51.100.20 "$outside" "$kernel"
# shellcheck disable=SC2016 # The HTTP server supplies REMOTE_ADDR.
"$engine" run -d --name "$probe" --network "$outside" --ip 198.51.100.2 netbird-e2e:test sh -ec '
  mkdir -p /www/cgi-bin
  cat >/www/cgi-bin/ip <<\CGI
#!/bin/sh
printf "Content-Type: text/plain\r\n\r\n%s\n" "$REMOTE_ADDR"
CGI
  chmod +x /www/cgi-bin/ip
  echo "outside.example.test 198.51.100.2" > /tmp/hosts
  dnsd -c /tmp/hosts &
  exec httpd -f -p 198.51.100.2:80 -h /www' >/dev/null

add_exit() {
  local id
  id=$(jq -er --arg ip "$2" '.[] | select(.ip == $ip) | .id' "$work/peers.json")
  api "${auth[@]}" -H 'Content-Type: application/json' --data \
    "$(jq -nc --arg name "$1" --arg id "$id" --arg group "$group" '{
      network_id:$name, description:$name, network:"0.0.0.0/0", peer:$id, groups:[$group],
      enabled:true, metric:100, masquerade:true, skip_auto_apply:true
    }')" "$url/api/routes" | jq -er .id
}
exit_state() {
  phone_http "$portal/api/status" | jq -e --arg id "$1" --argjson count "$2" '
    (.exits | length) == $count and ([.exits[] | select(.active) | .id] ==
      (if $id == "" then [] else [$id] end))' >/dev/null
}
select_exit() {
  echo "Selecting $1 on the live AmneziaWG connection"
  phone_http -H "Origin: $portal" -H 'X-NetBird-Portal: 1' -H 'Content-Type: application/json' \
    --data "$(jq -nc --arg id "$1" '{id:$id}')" "$portal/api/exit" >/dev/null
  retry exit_state "$1" "$3"
  retry check_egress "$2"
}
check_egress() {
  local observed
  observed=$(phone_http http://outside.example.test/cgi-bin/ip) || return 1
  echo "Expected exit $1, observed $observed"
  [[ $observed == "$1" ]]
}

load_profile Full
phone_peer ip route get 198.51.100.2 | grep -w awg0
add_exit userspace "$linux_ip" >/dev/null
kernel_route=$(add_exit kernel "$kernel_ip")
retry exit_state "" 2
select_exit userspace 198.51.100.10 2
select_exit kernel 198.51.100.20 2
api "${auth[@]}" -X DELETE "$url/api/routes/$kernel_route" >/dev/null
retry exit_state "" 1
# Use the literal address so a DNS failure cannot mask a working default route.
curl_status=0
phone_http --no-show-error http://198.51.100.2/cgi-bin/ip || curl_status=$?
if (( curl_status != 28 )); then
  echo "Expected a timeout after exit revocation, got curl status $curl_status" >&2
  exit 1
fi
retry ping_vpn phone_peer awg0 "$android_ip"
select_exit userspace 198.51.100.10 1

# Narrow the fresh account's default rule while the exit is active. Both
# devices must still reach Linux, but the phone must lose access to Android.
policy=$(api "${auth[@]}" "$url/api/policies" | jq -er 'select(length == 1) | .[0].id')
all=$(api "${auth[@]}" "$url/api/groups" | jq -er '.[] | select(.name == "All") | .id')
linux_group=$(api "${auth[@]}" -H 'Content-Type: application/json' --data \
  "$(jq -c --arg ip "$linux_ip" '{name:"linux",peers:[.[] | select(.ip == $ip) | .id]}' "$work/peers.json")" \
  "$url/api/groups" | jq -er .id)
allow_destinations() {
  api "${auth[@]}" -X PUT -H 'Content-Type: application/json' --data \
    "$(jq -nc --arg src "$all" --arg dst "$1" '{
      name:"E2E", enabled:true, rules:[{name:"allowed peers", enabled:true,
        sources:[$src], destinations:[$dst], bidirectional:true, action:"accept", protocol:"all"}]
    }')" "$url/api/policies/$policy" >/dev/null
}
android_blocked() {
  local rc=0
  phone_peer ping -I awg0 -c 2 -s 512 -W 2 "$android_ip" > "$work/blocked.log" || rc=$?
  (( rc == 1 )) && grep -Fq ', 100% packet loss' "$work/blocked.log"
}
allow_destinations "$linux_group"
retry android_blocked
echo "NetBird ACL blocked AmneziaWG to Android with the exit still selected"
retry ping_vpn phone_peer awg0 "$linux_ip"
retry ping_vpn android_peer "$android_tun" "$linux_ip"
retry check_egress 198.51.100.10
allow_destinations "$all"
retry ping_vpn phone_peer awg0 "$android_ip"
gateway_cli peer delete phone-e2e
retry all_online 3
jq -e --arg phone "$phone_ip" 'all(.[]; .ip != $phone)' "$work/peers.json" >/dev/null
