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
installed=false
cleanup() {
  result=$?
  if (( result != 0 )); then
    "$engine" logs --tail 40 "$server" >&2 || true
    "$engine" logs --tail 40 "$linux" >&2 || true
  fi
  if $installed; then
    adb shell rm -f /data/local/tmp/netbird-e2e.xml || true
    adb uninstall "$app" >/dev/null || true
  fi
  "$engine" rm -f "$linux" "$server" >/dev/null 2>&1 || true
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
  '{"name":"e2e","type":"reusable","expires_in":86400,"usage_limit":2,"auto_groups":[]}' \
  "$url/api/setup-keys" | jq -er .key)

"$engine" run -d --name "$linux" --hostname linux-e2e -e USER=root --network "$network" \
  --device /dev/net/tun --cap-add NET_ADMIN --cap-add NET_RAW \
  netbird-e2e:test netbird service run --log-file console >/dev/null
peer() { "$engine" exec "$linux" "$@"; }
retry peer test -S /var/run/netbird.sock
timeout 90 "$engine" exec "$linux" netbird up --disable-dns --setup-key "$SETUP_KEY" --management-url "$url"

adb install -g "$apk"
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

both_online() {
  api "${auth[@]}" "$url/api/peers" > "$work/peers.json" &&
    jq -e 'length == 2 and all(.[]; .connected == true) and ([.[].ip] | unique | length == 2)' \
      "$work/peers.json" >/dev/null
}
retry both_online
linux_ip=$(peer netbird status -4 | tr -d '\r\n')
android_ip=$(jq -er --arg ip "$linux_ip" '
  if any(.[]; .ip == $ip) then .[] | select(.ip != $ip) | .ip else empty end' "$work/peers.json")
echo "Registered and online: Linux $linux_ip, Android $android_ip"
find_android_tun() {
  android_tun=$(adb shell ip -o -4 addr show | awk -v ip="$android_ip" '$4 ~ /\// {split($4, a, "/"); if (a[1] == ip) print $2}')
  [[ -n $android_tun ]]
}
retry find_android_tun
retry peer ping -I wt0 -c 3 -s 512 -W 2 "$android_ip"
retry adb shell ping -I "$android_tun" -c 3 -s 512 -W 2 "$linux_ip"
