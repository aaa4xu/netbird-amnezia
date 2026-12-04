# A disposable bridge-network container for each Linux component. Both use the
# exact flake packages that users install, including their runtime libraries.
let
  project = builtins.getFlake ("path:" + toString ../..);
  pkgs = project.inputs.nixpkgs.legacyPackages.x86_64-linux;
  inherit (project.packages.x86_64-linux) netbird netbird-server;
in pkgs.dockerTools.buildLayeredImage {
  name = "netbird-e2e";
  tag = "test";
  contents = [
    netbird netbird-server pkgs.busybox pkgs.iptables pkgs.iproute2
    pkgs.dockerTools.caCertificates
  ];
  extraCommands = ''
    mkdir -p tmp var/lib/netbird var/run/wireguard etc/netbird
    chmod 1777 tmp
  '';
  config.Env = [ "PATH=/bin:/sbin" "HOME=/tmp" ];
}
