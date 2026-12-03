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

    ios-client = {
      url = "github:netbirdio/ios-client";
      flake = false;
    };

    amneziawg-tools = {
      url = "github:amnezia-vpn/amneziawg-tools";
      flake = false;
    };
  };

  outputs = _: { };
}
