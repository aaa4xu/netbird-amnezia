# Each component runs in a separate container on the same test bridge.
let
  project = builtins.getFlake ("path:" + toString ../..);
  pkgs = project.inputs.nixpkgs.legacyPackages.x86_64-linux;
  kernelVM = import ./kernel-vm.nix { inherit project; };
  inherit (project.packages.x86_64-linux) netbird netbird-server nb-gateway;
  loadProfile = pkgs.writeShellApplication {
    name = "load-awg-profile";
    runtimeInputs = [ pkgs.iproute2 pkgs.coreutils pkgs.amneziawg-tools ];
    text = builtins.readFile ./load-profile.sh;
  };
in pkgs.dockerTools.buildLayeredImage {
  name = "netbird-e2e";
  tag = "test";
  contents = [
    kernelVM netbird netbird-server nb-gateway
    loadProfile pkgs.amneziawg-go pkgs.amneziawg-tools pkgs.curl pkgs.dig
    pkgs.busybox pkgs.iptables pkgs.iproute2 pkgs.dockerTools.caCertificates
  ];
  extraCommands = ''
    mkdir -p tmp var/lib/netbird var/run/wireguard etc/netbird
    chmod 1777 tmp
  '';
  config.Env = [ "PATH=/bin:/sbin" "HOME=/tmp" ];
}
