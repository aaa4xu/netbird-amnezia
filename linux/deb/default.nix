{ pkgs, netbird }:

let
  arch = { x86_64-linux = "amd64"; aarch64-linux = "arm64"; }.${pkgs.stdenv.hostPlatform.system};
  lock = builtins.fromJSON (builtins.readFile ../../flake.lock);
  upstream = pkgs.lib.removePrefix "refs/tags/v" lock.nodes.netbird.original.ref;
in
pkgs.runCommand "netbird-amnezia-${arch}" {
  nativeBuildInputs = [ pkgs.dpkg ];
  inherit arch upstream;
  releaseCode = "0";
} ''
  set -euo pipefail
  version="$upstream+awg.$releaseCode"
  mkdir -p pkg/DEBIAN "$out"
  cat > pkg/DEBIAN/control <<EOF
  Package: netbird-amnezia
  Version: $version
  Architecture: $arch
  Maintainer: aaa4xu <aaa4xu@users.noreply.github.com>
  Section: net
  Priority: optional
  Homepage: https://github.com/aaa4xu/netbird-amnezia
  Depends: ca-certificates, iproute2, init-system-helpers, systemd
  Conflicts: netbird, netbird-ui
  Description: NetBird CLI and daemon with AmneziaWG support
   Connects to an AWG-enabled Management server using a Linux TUN device.
  EOF
  install -m755 ${./postinst} pkg/DEBIAN/postinst
  install -m755 ${./prerm} pkg/DEBIAN/prerm
  install -m755 ${./postrm} pkg/DEBIAN/postrm
  install -Dm755 ${netbird}/bin/netbird pkg/usr/bin/netbird
  install -Dm644 ${./netbird.service} pkg/lib/systemd/system/netbird.service

  doc=pkg/usr/share/doc/netbird-amnezia
  install -Dm644 ${netbird.src}/LICENSE "$doc/copyright"
  (cd ${netbird.goModules}
   find . -type f \( -iname 'license*' -o -iname 'notice*' -o -iname 'copying*' \) -print0 |
     sort -z | xargs -0 sh -ec 'for f do printf "\n%s\n" "$f"; cat "$f"; done' sh
  ) | gzip -n > "$doc/third-party-licenses.gz"

  export SOURCE_DATE_EPOCH=1
  dpkg-deb --root-owner-group -Zxz --build pkg "$out/netbird-amnezia_$arch.deb"
''
