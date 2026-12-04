# All three Linux components share a bridge but have separate network namespaces.
let
  project = builtins.getFlake ("path:" + toString ../..);
  pkgs = project.inputs.nixpkgs.legacyPackages.x86_64-linux;
  kernelVM = import ./kernel-vm.nix { inherit project; };
  inherit (project.packages.x86_64-linux) netbird netbird-server;
in pkgs.dockerTools.buildLayeredImage {
  name = "netbird-e2e";
  tag = "test";
  contents = [
    kernelVM netbird netbird-server pkgs.busybox pkgs.iptables pkgs.iproute2
    pkgs.dockerTools.caCertificates
  ];
  extraCommands = ''
    mkdir -p tmp var/lib/netbird var/run/wireguard etc/netbird
    chmod 1777 tmp
  '';
  config.Env = [ "PATH=/bin:/sbin" "HOME=/tmp" ];
}
