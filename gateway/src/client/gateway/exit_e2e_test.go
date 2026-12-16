package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/require"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"github.com/netbirdio/netbird/client/embed"
	"github.com/netbirdio/netbird/client/iface"
	"github.com/netbirdio/netbird/client/iface/wgaddr"
	"github.com/netbirdio/netbird/client/iface/wgbackend"
	"github.com/netbirdio/netbird/client/internal"
	"github.com/netbirdio/netbird/shared/management/http/api"
	pb "github.com/netbirdio/netbird/shared/management/proto"
)

// Each exit is a separate NetBird engine. The VM owns the documentation
// address on a dummy interface, so the exit's in-memory IP stack can act as
// the public HTTP and DNS destinations without any external connectivity.
func TestExitFixture(t *testing.T) {
	name := os.Getenv("NB_TEST_EXIT")
	if name == "" || os.Getenv("NB_GATEWAY_E2E") != "1" {
		t.Skip("test subprocess")
	}
	r, err := newRegistration(name, wgtypes.Key{})
	require.NoError(t, err)
	ip := netip.MustParseAddr("203.0.113.53")
	var stack *wgbackend.NetstackNet
	iface.OpenVirtualTUN = func(addr wgaddr.Address, mtu uint16) (wgbackend.TUN, error) {
		var tun wgbackend.TUN
		var err error
		tun, stack, err = wgbackend.CreateNetTUN([]netip.Addr{addr.IP, ip}, nil, int(mtu))
		return tun, err
	}
	internal.VirtualNetworkChanging = func() {}
	internal.VirtualNetworkReady = func(*internal.Engine, *pb.NetworkMap) {}
	client, err := embed.NewVirtual(name, "http://127.0.0.1:38081", r.key, r.auth, os.Getenv("NB_TEST_SETUP"))
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, client.Start(ctx))
	listener, err := stack.ListenTCPAddrPort(netip.AddrPortFrom(ip, 80))
	require.NoError(t, err)
	dnsSocket, err := stack.ListenUDPAddrPort(netip.AddrPortFrom(ip, 53))
	require.NoError(t, err)
	go func() { _ = dns.ActivateAndServe(nil, dnsSocket, fixtureDNS(os.Getenv("NB_TEST_DNS"))) }()
	require.NoError(t, os.WriteFile(name+".ready", nil, 0600))
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, name) })
	require.NoError(t, http.Serve(listener, handler))
}

func (l *lab) addExit(id, answer, group string, autoApply bool) (string, func()) {
	t := l.t
	t.Helper()
	ctx := context.Background()
	key, err := l.management.SetupKeys.Create(ctx, api.PostApiSetupKeysJSONRequestBody{Name: "test-" + id, AutoGroups: []string{}, Type: "one-off", UsageLimit: 1, ExpiresIn: 600})
	require.NoError(t, err)
	cmd := exec.Command(os.Args[0], "-test.run=^TestExitFixture$", "-test.v")
	cmd.Env = append(os.Environ(), "NB_USE_NETSTACK_MODE=true", "NB_NETSTACK_SKIP_PROXY=true", "NB_TEST_SETUP="+key.Key, "NB_TEST_EXIT="+id, "NB_TEST_DNS="+answer)
	stop := l.start(id, cmd)
	require.Eventually(t, func() bool { _, err := os.Stat(l.dir + "/" + id + ".ready"); return err == nil }, 20*time.Second, 100*time.Millisecond)
	peers, err := l.management.Peers.List(ctx)
	require.NoError(t, err)
	for _, p := range peers {
		if p.Hostname != id {
			continue
		}
		route, err := l.management.Routes.Create(ctx, api.RouteRequest{
			Description: id, NetworkId: id, Network: new("0.0.0.0/0"), Enabled: true,
			Groups: []string{group}, Peer: &p.Id, Metric: 100, Masquerade: true, SkipAutoApply: new(!autoApply),
		})
		require.NoError(t, err)
		return route.Id, stop
	}
	t.Fatal("missing exit peer")
	return "", nil
}

func (p *phone) internet() (string, error) {
	tr := &http.Transport{DialContext: p.network.DialContext, DisableKeepAlives: true}
	c := http.Client{Transport: tr, Timeout: 2 * time.Second}
	r, err := c.Get("http://203.0.113.53/")
	if err != nil {
		return "", err
	}
	defer r.Body.Close()
	b, err := io.ReadAll(r.Body)
	return string(b), err
}

func waitExit(t *testing.T, c *http.Client, active string, n int) {
	t.Helper()
	var last status
	var err error
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		last, err = portalState(c, "")
		if err == nil && len(last.Exits) == n {
			found := ""
			for _, x := range last.Exits {
				if x.Active {
					found = x.ID
				}
			}
			if found == active {
				return
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("expected %d exits with %q active, got %+v err=%v", n, active, last, err)
}

func TestSwitchExit(t *testing.T) {
	l := newLab(t)
	stop := l.gateway()
	group := l.group("full")
	l.cli("peer", "create", "phone", "--group", group)
	a := connectPhone(t, l.dir+"/phone/Full.conf")
	c := a.portal(t, l.dir+"/tls.crt")
	waitExit(t, c, "", 0)
	_, _ = l.addExit("west", "192.0.2.10", group, true)
	east, stopEast := l.addExit("east", "192.0.2.20", group, false)
	waitExit(t, c, "west", 2)
	l.cli("peer", "create", "limited")
	other := connectPhone(t, l.dir+"/limited/Private.conf")
	otherPortal := other.portal(t, l.dir+"/tls.crt")
	waitExit(t, otherPortal, "", 0)
	_, denied := portalState(otherPortal, "east")
	require.ErrorContains(t, denied, "409")
	checkDNS(t, other, "public.example.test", "udp", "192.0.2.1")
	waitExit(t, c, "west", 2)
	check := func(expected, ip string) {
		t.Helper()
		address, err := a.internet()
		require.NoError(t, err)
		require.Equal(t, expected, address)
		checkDNS(t, a, "public.example.test", "udp", ip)
	}
	check("west", "192.0.2.10")
	t.Log("auto-applied exit carried HTTP and DNS")
	_, err := portalState(c, "east")
	require.NoError(t, err)
	waitExit(t, c, "east", 2)
	check("east", "192.0.2.20")
	t.Log("portal switched both HTTP and DNS with the same live AWG session")
	l.cli("exit", "select", "phone", "west")
	waitExit(t, c, "west", 2)
	check("west", "192.0.2.10")
	l.cli("exit", "select", "phone", "east")
	waitExit(t, c, "east", 2)
	stop()
	l.gateway()
	// Simulate reopening the same stored profile after server restart.
	a.device.Close()
	a = connectPhone(t, l.dir+"/phone/Full.conf")
	c = a.portal(t, l.dir+"/tls.crt")
	waitExit(t, c, "east", 2)
	check("east", "192.0.2.20")
	t.Log("explicit selection survived restart")
	stopEast()
	require.NoError(t, l.management.Routes.Delete(context.Background(), east))
	waitExit(t, c, "", 1)
	_, err = a.internet()
	require.Error(t, err)
	m, err := a.resolve("public.example.test", "udp")
	require.NoError(t, err)
	require.Equal(t, dns.RcodeServerFailure, m.Rcode)
	_, err = portalState(c, "east")
	require.ErrorContains(t, err, "409")
	_, err = portalState(c, "west")
	require.NoError(t, err)
	waitExit(t, c, "west", 1)
	check("west", "192.0.2.10")
	t.Log("revoked exit could not leak or silently fall back, portal remained available")
}
