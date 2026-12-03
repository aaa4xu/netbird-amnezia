{ pkgs, android-client, androidHome, aar }:

let
  gradleZip = pkgs.fetchurl {
    url = "https://services.gradle.org/distributions/gradle-8.14.3-bin.zip";
    sha256 = "bd71102213493060956ec229d946beee57158dbd89d0e62b91bca0fa2c5f3531";
  };

  common = {
    version = android-client.shortRev;
    src = android-client;
    nativeBuildInputs = [ pkgs.jdk17_headless ];
    JAVA_HOME = pkgs.jdk17_headless.home;
    ANDROID_HOME = androidHome;
    dontConfigure = true;
    postPatch = ''
      substituteInPlace gradle/wrapper/gradle-wrapper.properties \
        --replace-fail 'https\://services.gradle.org/distributions/gradle-8.14.3-bin.zip' \
          'file://${gradleZip}'
      ln -s ${aar}/netbird.aar gomobile/netbird.aar
    '';
    preBuild = ''
      export HOME="$TMPDIR/home"
      export JAVA_TOOL_OPTIONS="-Duser.home=$HOME"
      export GRADLE_USER_HOME="$HOME/.gradle"
      mkdir -p "$HOME"
    '';
    dontFixup = true;
  };

  assemble = flags: ''
    bash gradlew ${flags} --no-daemon --max-workers="$NIX_BUILD_CORES" \
      -Pandroid.aapt2FromMavenOverride="${androidHome}/build-tools/35.0.0/aapt2" \
      -PversionName="dev-${android-client.shortRev}-awg" :app:assembleDebug
  '';

  # Keep the downloaded Maven artifacts, not Gradle's machine-local caches.
  mavenRepo = pkgs.stdenvNoCC.mkDerivation (common // {
    pname = "netbird-android-maven-deps";
    buildPhase = ''
      runHook preBuild
      ${assemble ""}
    '';
    installPhase = ''
      mkdir -p "$out"
      cd "$GRADLE_USER_HOME/caches/modules-2/files-2.1"
      for file in */*/*/*/*; do
        IFS=/ read -r group artifact version checksum filename <<< "$file"
        install -Dm644 "$file" "$out/''${group//.//}/$artifact/$version/$filename"
      done

      # Gradle caches some AndroidX AARs under their variant display name.
      # Expose those files at the URLs declared in the Gradle module metadata.
      while IFS= read -r module; do
        dir=$(dirname "$module")
        while IFS=$'\t' read -r name url; do
          if [[ -f "$dir/$name" && ! -e "$dir/$url" ]]; then
            ln "$dir/$name" "$dir/$url"
          fi
        done < <(${pkgs.jq}/bin/jq -r '
          .variants[].files[]? | select(.name != .url) | [.name, .url] | @tsv
        ' "$module")
      done < <(find "$out" -name '*.module')
    '';
    outputHashMode = "recursive";
    outputHash = "sha256-F7TAnnBsPXMw52H2EF4hHSMO3vynhXLCOEA2+XnooWU=";
  });
  offlineInit = pkgs.writeText "android-offline.gradle" ''
    beforeSettings { settings ->
      settings.pluginManagement.repositories.maven { url = uri("${mavenRepo}") }
      settings.dependencyResolutionManagement.repositories.maven { url = uri("${mavenRepo}") }
    }
  '';
in
pkgs.stdenvNoCC.mkDerivation (common // {
  pname = "netbird-android-debug";
  buildPhase = ''
    runHook preBuild
    ${assemble "--offline --init-script ${offlineInit}"}
  '';
  installPhase = ''
    install -Dm644 app/build/outputs/apk/debug/app-debug.apk "$out/netbird-debug.apk"
  '';
})
