{ pkgs, netbird-src }:

pkgs.buildGo126Module (finalAttrs: {
  pname = "nb-gateway";
  version = "dev-${builtins.substring 0 7 netbird-src.rev}-awg";
  src = netbird-src;
  inherit (import ../netbird/vendor.nix netbird-src) vendorHash overrideModAttrs;
  # Keep gateway hooks out of the system clients and Android builds.
  patches = [ ./virtual.patch ];
  patchFlags = [ "-p1" "--fuzz=0" ];
  postPatch = ''
    cp -R --update=none-fail ${./src}/. .
  '';
  subPackages = [ "client/gateway" ];
  env.CGO_ENABLED = "1";
  tags = [ "netgo" "osusergo" ];
  ldflags = [ "-s" "-w" "-X github.com/netbirdio/netbird/version.version=${finalAttrs.version}" ];
  postCheck = ''
    go test ./client/iface/configurer -run '^TestVirtualDefaultExcludesOverlay$'
  '';
  postInstall = ''mv "$out/bin/gateway" "$out/bin/nb-gateway"'';
  meta = {
    mainProgram = "nb-gateway";
    license = pkgs.lib.licenses.bsd3;
    platforms = [ "x86_64-linux" "aarch64-linux" ];
  };
})
