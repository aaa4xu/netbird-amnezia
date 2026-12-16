{ pkgs, netbird-src, androidHome }:

pkgs.buildGo126Module {
  pname = "netbird-android-tests";
  version = builtins.substring 0 7 netbird-src.rev;
  src = netbird-src;
  inherit (import ../netbird/vendor.nix netbird-src) vendorHash overrideModAttrs;
  ANDROID_HOME = androidHome;
  buildPhase = ''
    runHook preBuild
    bash ${../ci/build-android-tests.sh} "$out"
    runHook postBuild
  '';
  doCheck = false; # Run the binaries on the emulator, not the build host.
  dontInstall = true;
  dontFixup = true;
}
