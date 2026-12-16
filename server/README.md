# NetBird server on NixOS

The flake provides the upstream combined server (Management, Signal, Relay and
STUN) with the Management changes that issue an AmneziaWG profile on login and
sync. Build the binary on Linux with `nix build .#netbird-server`, or import the
service module into your NixOS host:

```nix
# flake.nix: add the input, then include its module in nixosSystem.modules
inputs.netbird-amnezia.url = "github:aaa4xu/netbird-amnezia";

# In the modules list:
# inputs.netbird-amnezia.nixosModules.default
```

For a host with TLS terminated by a reverse proxy:

```nix
{
  services.netbird-awg.server = {
    enable = true;
    environmentFile = "/etc/netbird-awg.env";
    settings = {
      listenAddress = ":8080";
      exposedAddress = "https://vpn.example.org";
      auth.issuer = "https://vpn.example.org/oauth2";
    };
  };
  networking.firewall.allowedUDPPorts = [ 3478 ]; # STUN
}
```

Route HTTPS on port 443 to port 8080 with HTTP/2 gRPC and WebSocket support.
Keep the backend port private. The module does not configure a reverse proxy
or install the optional NetBird dashboard.

Create the root-readable environment file **once**, before starting the service
(run as root with OpenSSL available):

```sh
(
  set -eC
  umask 077
  relay=$(openssl rand -hex 32)
  store=$(openssl rand -base64 32)
  printf 'NB_AUTH_SECRET=%s\nNB_STORE_ENCRYPTION_KEY=%s\n' "$relay" "$store" > /etc/netbird-awg.env
)
```

Keep these values across rebuilds and back them up with `/var/lib/netbird-awg`
(the default SQLite and identity store directory). Management derives the
per-network AWG profile from the store encryption key. Put passwords and keys
in the runtime environment file; `settings` is written into the Nix store.

After `nixos-rebuild switch`, check `systemctl status netbird-awg-server` and
`curl -fsS https://vpn.example.org/oauth2/.well-known/openid-configuration`.

## AmneziaWG 3.1 profile

Management derives a 32-byte header protection key per network and sends it
with the shared prefix length (12–27 bytes), junk settings (4–8 packets of
40–432 bytes) and random trailers on login and sync. The Android and Linux
peers apply the same profile. Management itself does not terminate the tunnel.

With header protection enabled, the peers use the standard message types
(1, 2, 3, 4) and equal S1–S4, following the [AmneziaWG recommendations](https://docs.amnezia.org/documentation/amnezia-wg/).
Both backends use the AWG 3.1 ranges from [wgctrl-go v1.3.1](https://github.com/Jipok/wgctrl-go/blob/v1.3.1/wgtypes/types.go#L589-L594)
for protocol timings, handshake attempts and transport padding. The transport
padding takes precedence over random trailers for data packets. Handshakes
still use random trailers. Cookie flood protection remains enabled.

Deploy the server and peers together. Clients that require custom header
ranges cannot use this profile.
