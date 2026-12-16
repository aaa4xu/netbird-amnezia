{ pkgs, module, nb-gateway, netbird, netbird-server }:
let
  tests = nb-gateway.overrideAttrs {
    pname = "nb-gateway-test";
    buildPhase = ''
      runHook preBuild
      go test -tags netgo,osusergo -c -o gateway.test ./client/gateway
      runHook postBuild
    '';
    doCheck = false;
    installPhase = ''install -Dm755 gateway.test "$out/bin/gateway.test"'';
    postInstall = "";
  };
in pkgs.testers.runNixOSTest {
  name = "netbird-amnezia-gateway";
  nodes.machine = { lib, pkgs, ... }: {
    imports = [ module ];
    boot.kernelModules = [ "dummy" "tun" "nf_tables" "veth" ];
    environment.systemPackages = with pkgs; [ openssl jq dig amneziawg-tools amneziawg-go ];
    virtualisation.memorySize = 2048;
    services.netbird-awg.server = {
      enable = true;
      environmentFile = "/etc/gateway-test.env";
      settings = {
        listenAddress = "127.0.0.1:38081";
        exposedAddress = "http://127.0.0.1:38081";
        auth.issuer = "http://127.0.0.1:38081/oauth2";
        disableAnonymousMetrics = true;
      };
    };
    environment.etc."gateway-test.env".text = ''
      NB_SETUP_PAT_ENABLED=true
      NB_DISABLE_GEOLOCATION=true
      NB_AUTH_SECRET=test-relay-secret
      NB_STORE_ENCRYPTION_KEY=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=
    '';
    services.netbird-awg.gateway = {
      enable = true;
      openFirewall = true;
      managementUrl = "http://127.0.0.1:38081";
      publicEndpoint = "127.0.0.1:51830";
      portalDomain = "portal.example.test";
      tokenFile = "/run/test-pat";
      privateKeyFile = "/run/test-key";
      certificateFile = "/run/test-cert";
    };
    systemd.services.netbird-awg-gateway.wantedBy = lib.mkForce [];
  };
  testScript = ''
    import ipaddress
    import json
    import shlex

    machine.wait_for_unit("multi-user.target")
    with subtest("Enroll and restore a peer under the hardened systemd unit"):
        url = "http://127.0.0.1:38081"
        machine.wait_until_succeeds(f"curl -fsS {url}/oauth2/.well-known/openid-configuration", timeout=60)
        setup = shlex.quote(json.dumps({
            "email": "owner@example.org", "name": "Owner",
            "password": "Test-Only-Password-5234", "create_pat": True,
        }))
        machine.succeed(f"umask 077; curl -fsS -H 'Content-Type: application/json' --data {setup} {url}/api/setup | jq -er .personal_access_token >/run/test-pat")
        machine.succeed("openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 1 -subj /CN=portal.example.test -addext subjectAltName=DNS:portal.example.test -keyout /run/test-key -out /run/test-cert")
        machine.succeed("systemctl start netbird-awg-gateway")
        machine.wait_until_succeeds("nb-gateway peer list")
        machine.succeed("nb-gateway peer create test-device --output /run/test-device", timeout=100)
        machine.succeed("test -s /run/test-device/Private.conf && test -s /run/test-device/Full.conf")
        original = json.loads(machine.succeed("nb-gateway peer list"))["peers"]
        assert len(original) == 1
        machine.succeed("systemctl restart netbird-awg-gateway")
        machine.wait_until_succeeds("nb-gateway peer show test-device | jq -e .status.management", timeout=90)
        assert json.loads(machine.succeed("nb-gateway peer list"))["peers"] == original

    with subtest("Load both unmodified profiles using upstream AmneziaWG tools"):
        address = ipaddress.ip_interface(original[0]["address"])
        portal = address.network.broadcast_address - 1
        machine.succeed('systemd-run --unit=test-client "$(command -v amneziawg-go)" -f awg0')
        machine.wait_until_succeeds("awg show awg0", timeout=20)
        machine.succeed(f"ip address add {address.ip}/32 dev awg0; ip link set awg0 mtu 1280 up")
        # Restrict the test VM's routes to the two service IPs. The same VM
        # also runs Management, the gateway and the NixOS test driver.
        machine.succeed(f"ip route add {portal}/32 dev awg0; ip route add 192.0.2.53/32 dev awg0")
        for profile, resolver in [("Private", "192.0.2.53"), ("Full", str(portal))]:
            machine.succeed(f"umask 077; awg-quick strip /run/test-device/{profile}.conf >/run/awg.conf && awg setconf awg0 /run/awg.conf")
            machine.wait_until_succeeds(f"dig +short +tries=1 +time=2 @{resolver} portal.example.test A | grep -Fx {portal}", timeout=30)
            status = machine.succeed(f"curl -fsS --cacert /run/test-cert --resolve portal.example.test:443:{portal} https://portal.example.test/api/status")
            assert json.loads(status)["address"] == str(address)
        machine.succeed("systemctl stop test-client")
        machine.succeed("nb-gateway peer delete test-device")
        machine.succeed("systemctl stop netbird-awg-gateway netbird-awg-server")

    with subtest("Amnezia clients, NetBird policies, DNS and live exit selection"):
        machine.succeed("ip link add fixture type dummy && ip address add 203.0.113.53/32 dev fixture && ip link set fixture up")
        machine.succeed(
            "NB_GATEWAY_E2E=1 NB_GATEWAY_BIN=${pkgs.lib.getExe nb-gateway} "
            "NETBIRD_SERVER=${pkgs.lib.getExe netbird-server} NB_TEST_LINUX_PEER=${pkgs.lib.getExe netbird} "
            "${tests}/bin/gateway.test -test.v -test.timeout=3m", timeout=200
        )
  '';
}
