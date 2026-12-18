{
  description = "Upstream sources for NetBird with AmneziaWG";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

    netbird = {
      url = "github:netbirdio/netbird/refs/tags/v0.85.2";
      flake = false;
    };

    android-client = {
      url = "github:netbirdio/android-client/refs/tags/v0.6.5";
      flake = false;
    };
  };

  outputs = { self, nixpkgs, netbird, android-client, ... }: {
    nixosModules.default.imports = [
      (import ./server/module.nix self)
      (import ./linux/module.nix self)
      (import ./gateway/module.nix self)
    ];

    checks = nixpkgs.lib.genAttrs [ "x86_64-linux" "aarch64-linux" "aarch64-darwin" ] (system:
      let
        pkgs = nixpkgs.legacyPackages.${system};
        guest = if system == "aarch64-darwin" then "aarch64-linux" else system;
        module = self.nixosModules.default;
      in {
        gateway = import ./gateway/test.nix {
          inherit pkgs module;
          inherit (self.packages.${guest}) nb-gateway netbird netbird-server;
        };
      } // nixpkgs.lib.optionalAttrs (system == "x86_64-linux") {
        kernel-client = import ./linux/kernel-test.nix {
          inherit pkgs module;
          inherit (self.packages.${system}) netbird-src;
        };
      });

    packages = nixpkgs.lib.genAttrs [ "x86_64-linux" "aarch64-linux" "aarch64-darwin" ] (system:
      let
        pkgs = import nixpkgs {
          inherit system;
          config.android_sdk.accept_license = true;
          config.allowUnfree = true;
        };
        netbird-src = import ./netbird { inherit pkgs netbird; };
        netbird-server-src = pkgs.applyPatches {
          name = "netbird-server-src-${netbird.shortRev}";
          src = netbird-src;
          patches = [ ./netbird/patches/management-awg-profile.patch ];
          patchFlags = [ "-p1" "--fuzz=0" ];
        };
      in
      { inherit netbird-src netbird-server-src; }
      // nixpkgs.lib.optionalAttrs pkgs.stdenv.hostPlatform.isLinux {
        netbird = import ./linux/package.nix { inherit pkgs netbird-src; };
        netbird-deb = import ./linux/deb {
          inherit pkgs;
          inherit (self.packages.${system}) netbird;
        };
        nb-gateway = import ./gateway/package.nix { inherit pkgs netbird-src; };
        netbird-server = import ./server/package.nix { inherit pkgs netbird-server-src; };
      }
      // nixpkgs.lib.optionalAttrs (system != "aarch64-linux")
        (import ./android { inherit pkgs netbird-src android-client; }));
  };
}
