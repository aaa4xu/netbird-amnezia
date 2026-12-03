flake:
{ config, lib, pkgs, ... }:
{
  options.services.netbird-awg.client.enable = lib.mkEnableOption "the NetBird client with userspace AmneziaWG";

  config = lib.mkIf config.services.netbird-awg.client.enable {
    boot.kernelModules = [ "tun" ];
    services.netbird = {
      enable = true;
      package = flake.packages.${pkgs.stdenv.hostPlatform.system}.netbird;
      ui.enable = lib.mkDefault false;
    };
  };
}
