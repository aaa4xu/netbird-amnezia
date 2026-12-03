{ pkgs, netbird-src, android-client, androidHome }:

let
  # gomobile creates temporary Go modules, so the main module's vendor tree
  # alone cannot serve the bind step. Use the same upstream build for fetching.
  buildBindings = {
    version = builtins.substring 0 7 netbird-src.rev;
    src = netbird-src;
    nativeBuildInputs = [ pkgs.go_1_26 pkgs.jdk17_headless pkgs.gitMinimal pkgs.cacert ];
    ANDROID_HOME = androidHome;
    JAVA_HOME = pkgs.jdk17_headless.home;
    JDK_JAVAC_OPTIONS = "-encoding UTF-8";
    GOTOOLCHAIN = "local";
    dontConfigure = true;
    preBuild = ''
      export HOME="$TMPDIR/home" GOPATH="$TMPDIR/go"
      mkdir -p "$HOME" "$TMPDIR/mobile/gomobile"
      export PATH="$GOPATH/bin:$PATH"
      ln -s "$PWD" "$TMPDIR/mobile/netbird"
    '';
    buildPhase = ''
      runHook preBuild
      CGO_ENABLED=0 go install golang.org/x/mobile/cmd/{gomobile,gobind}
      cd "$TMPDIR/mobile"
      bash ${android-client}/build-android-lib.sh "dev-$version-awg"
    '';
    dontFixup = true;
  };

  goProxy = pkgs.stdenvNoCC.mkDerivation (buildBindings // {
    pname = "netbird-android-go-deps";
    installPhase = ''
      mkdir "$out"
      cd "$GOPATH/pkg/mod/cache/download"
      find . -path ./sumdb -prune -o -type f \( -name '*.mod' -o -name '*.info' \
        -o -name '*.zip' -o -name list \) -exec cp --parents -t "$out" '{}' +
    '';
    outputHashMode = "recursive";
    outputHash = import ./go-deps-hash.nix;
  });
in
pkgs.stdenvNoCC.mkDerivation (buildBindings // {
  pname = "netbird-android-aar";
  passthru = { inherit goProxy; };
  GOPROXY = "file://${goProxy}";
  GOSUMDB = "off";
  installPhase = ''
    install -Dm644 "$TMPDIR/mobile/gomobile/netbird.aar" "$out/netbird.aar"
  '';
})
