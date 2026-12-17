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
  android-client-release = import ./apk.nix { inherit pkgs android-client androidHome aar; release = true; };
  android-client = import ./apk.nix { inherit pkgs android-client androidHome aar; };
  android-tests = pkgs.buildGo126Module {
    pname = "netbird-android-tests";
    inherit (aar) version;
    src = netbird-src;
    inherit (import ../netbird/vendor.nix netbird-src) vendorHash overrideModAttrs;
    ANDROID_HOME = androidHome;
    buildPhase = ''
      runHook preBuild
      bash ${../ci/build-android-tests.sh} "$out"
      runHook postBuild
    '';
    doCheck = false; # Run on the emulator.
    dontInstall = true;
    dontFixup = true;
  };
}
