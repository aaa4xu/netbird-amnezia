# shellcheck shell=bash
# Called inside the disposable AmneziaWG container. Only the tunnel settings
# go to awg, as on a phone. Apply the profile's IPv4 routes and DNS here so
# awg-quick does not need a host resolver service or writable sysctls.
umask 077
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
cat > "$dir/awg0.conf"
awg-quick strip "$dir/awg0.conf" > "$dir/tunnel"
awg setconf awg0 "$dir/tunnel"

field() { awk -F ' = ' -v key="$1" '$1 == key { print $2 }' "$dir/awg0.conf"; }
address=$(field Address)
[[ $address == "$1/32" ]]
ip address replace "$address" dev awg0
ip link set awg0 mtu "$(field MTU)" up
ip -4 route flush dev awg0
IFS=, read -ra routes <<< "$(field AllowedIPs)"
for route in "${routes[@]}"; do
  [[ $route == *:* ]] && continue
  # The connected bridge route keeps the UDP endpoint outside the tunnel.
  ip -4 route replace "${route# }" dev awg0
done
printf 'nameserver %s\n' "$(field DNS)" > /etc/resolv.conf
