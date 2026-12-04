flake:
{ config, lib, pkgs, ... }:
let
  cfg = config.services.netbird-awg.client;
in
{
  options.services.netbird-awg.client = {
    enable = lib.mkEnableOption "the NetBird client with AmneziaWG";
    useKernelModule = lib.mkEnableOption "the AmneziaWG 3.1 kernel backend for the default NetBird client";
  };

  config = lib.mkIf cfg.enable {
    boot.kernelModules = [ (if cfg.useKernelModule then "amneziawg" else "tun") ];
    boot.extraModulePackages = lib.optional cfg.useKernelModule config.boot.kernelPackages.amneziawg;
    services.netbird = {
      enable = true;
      package = flake.packages.${pkgs.stdenv.hostPlatform.system}.netbird;
      clients.default.environment.NB_AWG_KERNEL = lib.mkIf cfg.useKernelModule "true";
      ui.enable = lib.mkDefault false;
    };
  };
}
