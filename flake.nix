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

    amneziawg-tools = {
      url = "github:amnezia-vpn/amneziawg-tools";
      flake = false;
    };
  };

  outputs = { nixpkgs, netbird, android-client, ... }: {
    packages = nixpkgs.lib.genAttrs [ "x86_64-linux" "aarch64-darwin" ] (system:
      let
        pkgs = import nixpkgs {
          inherit system;
          config.android_sdk.accept_license = true;
          config.allowUnfree = true;
        };
        netbird-src = import ./netbird { inherit pkgs netbird; };
      in
      { inherit netbird-src; } // import ./android { inherit pkgs netbird-src android-client; });
  };
}
