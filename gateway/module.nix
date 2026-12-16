flake:
{ config, lib, pkgs, ... }:
let
  cfg = config.services.netbird-awg.gateway;
  pathOption = description: lib.mkOption {
    type = lib.types.strMatching "/.*";
    inherit description;
  };
  args = [
    (lib.getExe cfg.package) "serve"
    "--management-url" cfg.managementUrl
    "--endpoint" cfg.publicEndpoint
    "--port" (toString cfg.listenPort)
    "--portal" cfg.portalDomain
    "--dns" cfg.dns
    "--private-dns" cfg.privateDns
    "--max-offline" cfg.maxOffline
  ];
in
{
  options.services.netbird-awg.gateway = {
    enable = lib.mkEnableOption "the always-on NetBird virtual AmneziaWG peer gateway";
    package = lib.mkPackageOption flake.packages.${pkgs.stdenv.hostPlatform.system} "nb-gateway" { };
    managementUrl = lib.mkOption {
      type = lib.types.str;
      example = "https://vpn.example.org";
      description = "Management URL used for both API and gRPC enrollment.";
    };
    publicEndpoint = lib.mkOption {
      type = lib.types.str;
      example = "vpn.example.org:51830";
      description = "Public AmneziaWG endpoint written into both profiles.";
    };
    listenPort = lib.mkOption { type = lib.types.port; default = 51830; };
    openFirewall = lib.mkEnableOption "inbound UDP on the public AmneziaWG port";
    portalDomain = lib.mkOption {
      type = lib.types.str;
      example = "my.vpn.example.org";
      description = "HTTPS name served only inside each device tunnel.";
    };
    tokenFile = pathOption "Management PAT with setup-key management, peer read/delete and group read rights.";
    certificateFile = pathOption "Runtime path to the portal certificate chain in PEM format. Restart the gateway on renewal.";
    privateKeyFile = pathOption "Runtime path to the portal TLS private key.";
    dns = lib.mkOption {
      type = lib.types.str;
      default = "1.1.1.1:53";
      description = "Public fallback IPv4 DNS endpoint for Full, reached only via an exit.";
    };
    privateDns = lib.mkOption {
      type = lib.types.str;
      default = "1.1.1.1:53";
      description = "Public DNS via the host for Private. Replaces public primary resolvers. Overlay servers and split zones stay managed by NetBird.";
    };
    maxOffline = lib.mkOption {
      type = lib.types.str;
      default = "5m";
      description = "Time to keep the last applied network map after loss of Management connectivity.";
    };
  };

  config = lib.mkIf cfg.enable {
    networking.firewall.allowedUDPPorts = lib.optional cfg.openFirewall cfg.listenPort;
    environment.systemPackages = [ cfg.package ];
    systemd.services.netbird-awg-gateway = {
      description = "NetBird virtual peers for AmneziaWG";
      wantedBy = [ "multi-user.target" ];
      wants = [ "network-online.target" ];
      after = [ "network-online.target" "netbird-awg-server.service" ];
      serviceConfig = {
        ExecStart = lib.escapeShellArgs args
          + " --token-file %d/pat --certificate %d/chain --tls-key %d/key";
        LoadCredential = [
          "pat:${cfg.tokenFile}"
          "chain:${cfg.certificateFile}"
          "key:${cfg.privateKeyFile}"
        ];
        StateDirectory = "netbird-awg-gateway";
        StateDirectoryMode = "0700";
        RuntimeDirectory = "netbird-awg-gateway";
        RuntimeDirectoryMode = "0700";
        DynamicUser = true;
        UMask = "0077";
        Restart = "on-failure";
        RestartSec = 5;
        NoNewPrivileges = true;
        CapabilityBoundingSet = "";
        PrivateDevices = true;
        ProtectHome = true;
        ProtectSystem = "strict";
        RestrictAddressFamilies = [ "AF_UNIX" "AF_INET" "AF_INET6" "AF_NETLINK" ];
        LimitCORE = 0;
      };
    };
  };
}
