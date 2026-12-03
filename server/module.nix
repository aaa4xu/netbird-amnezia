flake:
{ config, lib, pkgs, ... }:

let
  cfg = config.services.netbird-awg.server;
  yaml = pkgs.formats.yaml { };
  stateDir = "/var/lib/netbird-awg";
  serverConfig = yaml.generate "netbird-server.yaml" {
    server = { dataDir = stateDir; } // cfg.settings;
  };
in
{
  options.services.netbird-awg.server = {
    enable = lib.mkEnableOption "the NetBird server with AmneziaWG profiles";
    package = lib.mkPackageOption flake.packages.${pkgs.stdenv.hostPlatform.system} "netbird-server" { };
    settings = lib.mkOption {
      type = lib.types.attrsOf yaml.type;
      default = { };
      description = "Public settings under the combined server's YAML server key. The data directory defaults to `/var/lib/netbird-awg`.";
    };
    environmentFile = lib.mkOption {
      type = lib.types.strMatching "/.*";
      example = "/run/secrets/netbird-server.env";
      description = "Absolute runtime path to a systemd EnvironmentFile containing the persistent store encryption key and relay secret.";
    };
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion = (cfg.settings.exposedAddress or "") != "";
        message = "Set services.netbird-awg.server.settings.exposedAddress to the public server URL.";
      }
      {
        assertion = !(cfg.settings ? authSecret || cfg.settings ? store.encryptionKey);
        message = "Put NB_AUTH_SECRET and NB_STORE_ENCRYPTION_KEY in environmentFile instead of public Nix settings.";
      }
    ];

    systemd.services.netbird-awg-server = {
      description = "NetBird Management, Signal, Relay and STUN with AmneziaWG profiles";
      wantedBy = [ "multi-user.target" ];
      wants = [ "network-online.target" ];
      after = [ "network-online.target" ];
      # Upstream generates an ephemeral key if it is missing. That would change
      # both the data encryption key and every network's AWG profile on restart.
      preStart = ''
        : "''${NB_STORE_ENCRYPTION_KEY:?Set a persistent NB_STORE_ENCRYPTION_KEY in environmentFile}"
      '';
      serviceConfig = {
        ExecStart = "${lib.getExe cfg.package} --config ${serverConfig}";
        EnvironmentFile = cfg.environmentFile;
        DynamicUser = true;
        StateDirectory = "netbird-awg";
        StateDirectoryMode = "0700";
        WorkingDirectory = stateDir;
        AmbientCapabilities = [ "CAP_NET_BIND_SERVICE" ];
        CapabilityBoundingSet = [ "CAP_NET_BIND_SERVICE" ];
        UMask = "0077";
        Restart = "on-failure";
        RestartSec = 5;
      };
    };
  };
}
