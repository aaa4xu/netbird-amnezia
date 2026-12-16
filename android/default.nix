{ pkgs, netbird-src, android-client }:

let
  sdk = (pkgs.androidenv.composeAndroidPackages {
    platformVersions = [ "36" ];
    buildToolsVersions = [ "35.0.0" ];
    includeNDK = true;
    ndkVersion = "23.1.7779620";
    includeCmake = false;
  }).androidsdk;

  androidHome = "${sdk}/libexec/android-sdk";

  aar = import ./aar.nix { inherit pkgs netbird-src android-client androidHome; };
in
{
  android-aar = aar;
  android-tests = import ./tests.nix { inherit pkgs netbird-src androidHome; };
  android-client-release = import ./apk.nix { inherit pkgs android-client androidHome aar; release = true; };
  android-client = import ./apk.nix { inherit pkgs android-client androidHome aar; };
}
