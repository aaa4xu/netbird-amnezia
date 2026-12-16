{
  description = "Upstream sources for NetBird with AmneziaWG";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

    netbird = {
      url = "github:netbirdio/netbird";
      flake = false;
    };

    android-client = {
      url = "github:netbirdio/android-client";
      flake = false;
    };
  };

  outputs = { self, nixpkgs, netbird, android-client, ... }: {
    nixosModules.default.imports = [
      (import ./server/module.nix self)
      (import ./linux/module.nix self)
    ];

    checks.x86_64-linux.kernel-client = import ./linux/kernel-test.nix {
      pkgs = nixpkgs.legacyPackages.x86_64-linux;
      module = self.nixosModules.default;
      inherit (self.packages.x86_64-linux) netbird-src;
    };

    packages = nixpkgs.lib.genAttrs [ "x86_64-linux" "aarch64-linux" "aarch64-darwin" ] (system:
      let
        pkgs = import nixpkgs {
          inherit system;
          config.android_sdk.accept_license = true;
          config.allowUnfree = true;
        };
        netbird-src = import ./netbird { inherit pkgs netbird; };
      in
      { inherit netbird-src; }
      // nixpkgs.lib.optionalAttrs pkgs.stdenv.hostPlatform.isLinux {
        netbird = import ./linux/package.nix { inherit pkgs netbird-src; };
        netbird-server = import ./server/package.nix { inherit pkgs netbird-src; };
      }
      // nixpkgs.lib.optionalAttrs (system != "aarch64-linux")
        (import ./android { inherit pkgs netbird-src android-client; }));
  };
}
