# The container runs QEMU; only the guest installs a module, built for its own kernel.
{ project }:
let
  guest = project.inputs.nixpkgs.lib.nixosSystem {
    system = "x86_64-linux";
    modules = [
      project.nixosModules.default
      ({ lib, pkgs, modulesPath, ... }: {
        imports = [
          (modulesPath + "/profiles/minimal.nix")
          (modulesPath + "/virtualisation/qemu-vm.nix")
        ];
        networking.hostName = "kernel-e2e";
        system.stateVersion = "26.05";
        services.netbird-awg.client = { enable = true; useKernelModule = true; };
        services.netbird.clients.default.autoStart = false;
        services.netbird.clients.default.environment.NB_LAZY_CONN = "true";

        services.openssh.enable = true;
        services.openssh.settings.PasswordAuthentication = false;
        boot.kernelModules = [ "qemu_fw_cfg" "dummy" "tun" ];
        environment.systemPackages = [
          (import ../../linux/iface-tests.nix {
            inherit pkgs;
            inherit (project.packages.x86_64-linux) netbird-src;
          })
        ];
        services.openssh.authorizedKeysFiles = [
          "/sys/firmware/qemu_fw_cfg/by_name/opt/netbird-e2e-key/raw"
        ];

        virtualisation = {
          graphics = false;
          diskImage = null;
          memorySize = 768;
          qemu.forceAccel = true;
          forwardPorts = [ { host.port = 2222; guest.port = 22; } ];
          qemu.options = [
            "-fw_cfg name=opt/netbird-e2e-key,file=/test-key.pub"
            "-virtfs local,path=/nix/store,security_model=none,readonly=on,mount_tag=store"
          ];
          # A read-only 9p store needs no virtiofsd or mount privileges in Docker.
          mountHostNixStore = false;
          sharedDirectories = lib.mkForce { };
        };
        boot.initrd.kernelModules = [ "9p" "9pnet_virtio" ];
        virtualisation.fileSystems."/nix/store" = {
          device = "store";
          fsType = "9p";
          options = [ "trans=virtio" "version=9p2000.L" "ro" ];
          neededForBoot = true;
        };
        nix.enable = false;
      })
    ];
  };
in guest.config.system.build.vm
