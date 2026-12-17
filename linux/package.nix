{ pkgs, netbird-src }:

pkgs.buildGo126Module (finalAttrs: {
  pname = "netbird";
  version = "dev-${builtins.substring 0 7 netbird-src.rev}-awg";
  src = netbird-src;
  inherit (import ../netbird/vendor.nix netbird-src) vendorHash overrideModAttrs;
  subPackages = [ "client" ];
  env.CGO_ENABLED = "0";
  tags = [ "netgo" "osusergo" ];
  ldflags = [ "-s" "-w" "-X github.com/netbirdio/netbird/version.version=${finalAttrs.version}" ];
  postCheck = ''
    go test ./client/internal ./client/internal/lazyconn/activity ./client/internal/peer -run '^TestAmnezia(Lazy|Sync)'
  '';
  postInstall = ''mv "$out/bin/client" "$out/bin/netbird"'';
  meta = {
    mainProgram = "netbird";
    license = pkgs.lib.licenses.bsd3;
    platforms = [ "x86_64-linux" "aarch64-linux" ];
  };
})
