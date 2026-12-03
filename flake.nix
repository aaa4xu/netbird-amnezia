{
  description = "Upstream sources for NetBird with AmneziaWG";

  inputs = {
    nixpkgs.url = "git+https://github.com/NixOS/nixpkgs.git?ref=nixos-unstable&shallow=1";

    netbird = {
      url = "git+https://github.com/netbirdio/netbird.git?ref=main&shallow=1";
      flake = false;
    };

    android-client = {
      url = "git+https://github.com/netbirdio/android-client.git?ref=main&shallow=1";
      flake = false;
    };

    ios-client = {
      url = "git+https://github.com/netbirdio/ios-client.git?ref=main&shallow=1";
      flake = false;
    };

    amneziawg-tools = {
      url = "git+https://github.com/amnezia-vpn/amneziawg-tools.git?ref=master&shallow=1";
      flake = false;
    };
  };

  outputs = _: { };
}
