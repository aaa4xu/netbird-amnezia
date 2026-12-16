{ pkgs, netbird }:

let
  # The upstream proto/generate.sh uses protoc-gen-go v1.26.
  protocGenGo = pkgs.buildGoModule rec {
    pname = "protoc-gen-go";
    version = "1.26.0";
    src = pkgs.fetchFromGitHub {
      owner = "protocolbuffers";
      repo = "protobuf-go";
      tag = "v${version}";
      hash = "sha256-n2LHI8DXQFFWhTPOFCegBgwi/0tFvRE226AZfRW8Bnc=";
    };
    vendorHash = null;
    subPackages = [ "cmd/protoc-gen-go" ];
    doCheck = false;
  };
in
pkgs.applyPatches {
  name = "netbird-src-${netbird.shortRev}";
  src = netbird;
  patches = [
    ./patches/management-profile.patch
    ./patches/userspace-forwarding.patch
    ./patches/linux-tunnel.patch
    ./patches/android-tunnel.patch
    ./patches/linux-kernel.patch
    ./patches/linux-cleanup.patch
    ./patches/lazy-handshake.patch
  ];
  patchFlags = [ "-p1" "--fuzz=0" ];
  nativeBuildInputs = [ pkgs.protobuf protocGenGo ];
  postPatch = ''
    cp -R --update=none-fail ${./src}/. .
    (cd shared/management/proto && protoc --go_out=paths=source_relative:. management.proto)
  '';
}
