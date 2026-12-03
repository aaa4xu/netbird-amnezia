# Linux client

`netbird` is the CLI and daemon for x86_64-linux and aarch64-linux. It runs
AmneziaWG in userspace through a Linux TUN device. Management supplies the
AWG profile, and NetBird manages peer keys, endpoints and AllowedIPs. The
client requires the AWG-enabled Management server: it rejects a missing
profile rather than silently starting a plain WireGuard tunnel.

```sh
nix build .#netbird
./result/bin/netbird version
```

On NixOS, include `inputs.netbird-amnezia.nixosModules.default` in the host's
modules and enable the client:

```nix
services.netbird-awg.client.enable = true;
```

This uses the standard `services.netbird` service and CLI wrapper with the AWG
package. After `nixos-rebuild switch`, enroll the machine with a setup key
from your Management server:

```sh
sudo netbird up --management-url https://vpn.example.org --setup-key-file /run/secrets/netbird-setup-key
netbird status
```

The service is `netbird.service` and the default interface is `wt0`. It needs
`/dev/net/tun`; no AmneziaWG kernel module or separate `awg` tool is required.
