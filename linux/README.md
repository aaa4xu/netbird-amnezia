# Linux client

`netbird` is the CLI and daemon for x86_64-linux and aarch64-linux. By default it runs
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

The service is `netbird.service` and the default interface is `wt0`. The userspace
backend needs `/dev/net/tun`.

## Kernel backend

To use the AmneziaWG 3.1 kernel module for the default NixOS client:

```nix
services.netbird-awg.client = {
  enable = true;
  useKernelModule = true;
};
```

NixOS builds the module from `boot.kernelPackages.amneziawg` for the
configured kernel and loads it at boot. When switching kernel versions,
boot the rebuilt system. For other Linux installations, load a compatible
AmneziaWG 3.1 module and set `NB_AWG_KERNEL=true` in the daemon environment.
This mode requires the kernel backend; it fails if the module or profile
is incompatible. Both modes use the same Management profile and enrollment.

After connecting, `ip -details link show wt0` should report `amneziawg`,
and `netbird status --json` should report `"usesKernelInterface": true`.
The NetBird daemon configures the module directly using netlink; no external
`awg` tool is needed.

On x86_64 Linux with KVM, run the kernel-to-userspace interoperability test with
`nix build .#checks.x86_64-linux.kernel-client`.
