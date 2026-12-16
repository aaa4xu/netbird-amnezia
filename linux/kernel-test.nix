{ pkgs, module, netbird-src }:
let
  peer = {
    imports = [ module ];
    services.netbird-awg.client.enable = true;
    services.netbird.clients.default.autoStart = false;
  };
in pkgs.testers.runNixOSTest {
  name = "netbird-amnezia-kernel";
  nodes = {
    kernel = {
      imports = [ peer ];
      boot.kernelModules = [ "dummy" "tun" ];
      environment.systemPackages = [ (import ./iface-tests.nix { inherit pkgs netbird-src; }) ];
      services.netbird-awg.client.useKernelModule = true;
    };
    userspace = peer;
    control = {
      imports = [ module ];
      networking.firewall.allowedTCPPorts = [ 8080 ];
      networking.firewall.allowedUDPPorts = [ 3478 ];
      services.netbird-awg.server = {
        enable = true;
        environmentFile = "/etc/netbird-test.env";
        settings = {
          listenAddress = ":8080";
          exposedAddress = "http://control:8080";
          auth.issuer = "http://control:8080/oauth2";
          disableAnonymousMetrics = true;
        };
      };
      environment.etc."netbird-test.env".text = ''
        NB_SETUP_PAT_ENABLED=true
        NB_DISABLE_GEOLOCATION=true
        NB_AUTH_SECRET=test-relay-secret
        NB_STORE_ENCRYPTION_KEY=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=
      '';
    };
  };
  testScript = ''
    import json
    import shlex

    start_all()
    kernel.wait_for_unit("netbird.service")
    kernel.succeed("awg-iface-tests -test.v -test.run ^TestAmneziaVM -test.timeout=30s")
    url = "http://control:8080"
    control.wait_until_succeeds(f"curl -fsS {url}/oauth2/.well-known/openid-configuration", timeout=60)

    def post(path, body, token=None):
        headers = ["-H", "Content-Type: application/json"]
        if token:
            headers.extend(["-H", "Authorization: Token " + token])
        cmd = ["curl", "-fsS", *headers, "--data", json.dumps(body), url + path]
        return json.loads(control.succeed(shlex.join(cmd)))

    owner = post("/api/setup", {
        "email": "owner@example.org", "name": "Owner", "password": "Test-passw0rd!", "create_pat": True,
    })
    key = post("/api/setup-keys", {
        "name": "vm", "type": "reusable", "expires_in": 86400, "usage_limit": 2, "auto_groups": [],
    }, owner["personal_access_token"])["key"]
    for node in [kernel, userspace]:
        node.wait_for_unit("netbird.service")
        node.succeed(f"netbird up --disable-dns --management-url {url} --setup-key {shlex.quote(key)}", timeout=80)
        if node == kernel:
            initial_ifindex = kernel.succeed("cat /sys/class/net/wt0/ifindex")

    def verify_tunnel():
        kernel.wait_until_succeeds("ip -d link show wt0 | grep -w amneziawg", timeout=30)
        userspace.wait_until_succeeds("test -S /var/run/wireguard/wt0.sock", timeout=30)
        for node, other in [(kernel, userspace), (userspace, kernel)]:
            remote_ip = other.succeed("netbird status -4").strip()
            node.wait_until_succeeds(f"ping -I wt0 -c1 -W2 {remote_ip}", timeout=60)
            assert json.loads(node.succeed("netbird status --json"))["usesKernelInterface"] == (node == kernel)

    verify_tunnel()
    # Enrolling the userspace peer pushes a new map to the kernel peer.
    # An unchanged AWG profile must leave the existing tunnel in place.
    assert kernel.succeed("cat /sys/class/net/wt0/ifindex") == initial_ifindex
    kernel.succeed("netbird down")
    kernel.wait_until_fails("ip link show wt0", timeout=30)
    kernel.succeed("netbird up", timeout=60)
    verify_tunnel()
  '';
}
