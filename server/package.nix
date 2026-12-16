{ pkgs, netbird-server-src }:

pkgs.buildGo126Module (finalAttrs: {
  pname = "netbird-server";
  version = "dev-${builtins.substring 0 7 netbird-server-src.rev}-awg";
  src = netbird-server-src;
  inherit (import ../netbird/vendor.nix netbird-server-src) vendorHash overrideModAttrs;
  subPackages = [ "combined" ];
  env.CGO_ENABLED = "1"; # SQLite
  tags = [ "netgo" "osusergo" ];
  ldflags = [ "-s" "-w" "-X github.com/netbirdio/netbird/version.version=${finalAttrs.version}" ];

  checkPhase = ''
    runHook preCheck
    go test ./management/internals/shared/grpc -run '^TestAmneziaProfileIsStableAndNetworkSpecific$'
    runHook postCheck
  '';
  postInstall = ''mv "$out/bin/combined" "$out/bin/netbird-server"'';
  meta = {
    mainProgram = "netbird-server";
    license = pkgs.lib.licenses.agpl3Only;
    platforms = [ "x86_64-linux" "aarch64-linux" ];
  };
})
