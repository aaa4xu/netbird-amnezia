{ pkgs, netbird-src }:
pkgs.buildGo126Module {
  pname = "netbird-awg-iface-tests";
  version = netbird-src.rev;
  src = netbird-src;
  vendorHash = import ../netbird/vendor-hash.nix;
  env.CGO_ENABLED = "0";
  buildPhase = ''
    runHook preBuild
    go test -tags netgo,osusergo,awg_vm_test -c -o iface.test ./client/iface
    runHook postBuild
  '';
  doCheck = false; # Runs in the VM with a real TUN and AmneziaWG module.
  installPhase = ''install -Dm755 iface.test "$out/bin/awg-iface-tests"'';
}
