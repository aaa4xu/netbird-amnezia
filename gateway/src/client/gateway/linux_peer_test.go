package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/require"
	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
	"golang.org/x/sys/unix"

	"github.com/netbirdio/netbird/shared/management/http/api"
)

// Run the repository's ordinary Linux executable in a disposable VM. Its
// real host TUN exercises interoperability with a non-gateway NetBird peer.
func TestLinuxPeer(t *testing.T) {
	binary := os.Getenv("NB_TEST_LINUX_PEER")
	if binary == "" {
		t.Skip("requires a real TUN in the test VM")
	}
	l := newLab(t)
	outsideHost(t)
	l.exitDNS = "198.51.100.2:53"
	l.gateway()
	group := l.group("full")
	l.cli("peer", "create", "phone", "--group", group)
	a := connectPhone(t, l.dir+"/phone/Private.conf")
	ctx := context.Background()
	setup, err := l.management.SetupKeys.Create(ctx, api.PostApiSetupKeysJSONRequestBody{Name: "linux", AutoGroups: []string{}, Type: "one-off", UsageLimit: 1, ExpiresIn: 600})
	require.NoError(t, err)
	cmd := exec.Command(binary, "up", "--foreground-mode", "--config", l.dir+"/linux.json",
		"--log-file", "console", "--hostname", "linux", "--disable-dns",
		"--disable-client-routes", "--disable-ipv6", "--management-url", l.url)
	cmd.Env = append(os.Environ(), "NB_SETUP_KEY="+setup.Key)
	l.start("linux", cmd)
	var address netip.Addr
	var name, id string
	require.Eventually(t, func() bool {
		peers, err := l.management.Peers.List(ctx)
		if err != nil {
			return false
		}
		for _, p := range peers {
			if p.Hostname == "linux" && p.Connected {
				address = netip.MustParseAddr(p.Ip)
				name = p.DnsLabel
				id = p.Id
				if _, err := net.InterfaceByName("wt0"); err == nil {
					return true
				}
			}
		}
		return false
	}, 25*time.Second, 250*time.Millisecond)
	host, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: address.AsSlice(), Port: 8080})
	require.NoError(t, err)
	defer host.Close()
	from := make(chan netip.Addr, 1)
	go func() {
		c, err := host.AcceptTCP()
		if err != nil {
			return
		}
		defer c.Close()
		from <- c.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()
		_ = c.SetDeadline(time.Now().Add(4 * time.Second))
		_, _ = io.Copy(c, c)
	}()
	require.Eventually(t, func() bool { return a.tryTCP(address, 8080) == nil }, 20*time.Second, time.Second)
	require.Equal(t, a.ip, <-from)
	checkDNS(t, a, name, "udp", address.String())
	a.echo(t, 8081)
	c, err := net.DialTimeout("tcp4", net.JoinHostPort(a.ip.String(), "8081"), 4*time.Second)
	require.NoError(t, err)
	defer c.Close()
	require.NoError(t, c.SetDeadline(time.Now().Add(4*time.Second)))
	_, err = c.Write([]byte("direct"))
	require.NoError(t, err)
	buf := make([]byte, 6)
	_, err = io.ReadFull(c, buf)
	require.NoError(t, err)
	require.Equal(t, "direct", string(buf))
	t.Log("Linux wt0 saw the assigned phone IP, TCP worked in both directions")
	c.Close()
	a.device.Close()

	full := connectPhone(t, l.dir+"/phone/Full.conf")
	require.Equal(t, a.ip, full.ip)
	_, err = l.management.Routes.Create(ctx, api.RouteRequest{
		Description: "linux", NetworkId: "linux", Network: new("0.0.0.0/0"),
		Enabled: true, Groups: []string{group}, Peer: &id, Metric: 100, Masquerade: true, SkipAutoApply: new(false),
	})
	require.NoError(t, err)
	waitExit(t, full.portal(t, l.dir+"/tls.crt"), "linux", 1)
	tr := &http.Transport{DialContext: full.network.DialContext, DisableKeepAlives: true}
	client := http.Client{Transport: tr, Timeout: 5 * time.Second}
	resp, err := client.Get("http://198.51.100.2/")
	require.NoError(t, err)
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, "198.51.100.1", string(payload))
	checkDNS(t, full, "internet.example.test", "udp", "192.0.2.77")
	t.Log("a separate network namespace received HTTP and DNS through the Linux exit")
}

// Model the internet beyond the exit. This namespace deliberately has no
// return route to the overlay, so replies require actual masquerading.
func outsideHost(t *testing.T) {
	t.Helper()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	orig, err := netns.Get()
	require.NoError(t, err)
	defer orig.Close()
	pair := &netlink.Veth{LinkAttrs: netlink.LinkAttrs{Name: "lan-out"}, PeerName: "outside"}
	require.NoError(t, netlink.LinkAdd(pair))
	t.Cleanup(func() { _ = netlink.LinkDel(pair) })
	setIP := func(link netlink.Link, cidr string) {
		addr, err := netlink.ParseAddr(cidr)
		require.NoError(t, err)
		require.NoError(t, netlink.LinkSetUp(link))
		require.NoError(t, netlink.AddrAdd(link, addr))
	}
	setIP(pair, "198.51.100.1/24")
	peer, err := netlink.LinkByName("outside")
	require.NoError(t, err)
	h, err := netlink.NewHandle(unix.NETLINK_ROUTE)
	require.NoError(t, err)
	defer h.Close()
	remote, err := netns.New()
	require.NoError(t, err)
	defer remote.Close()
	defer func() { require.NoError(t, netns.Set(orig)) }()
	require.NoError(t, h.LinkSetNsFd(peer, int(remote)))
	peer, err = netlink.LinkByName("outside")
	require.NoError(t, err)
	setIP(peer, "198.51.100.2/24")
	l, err := net.Listen("tcp4", "198.51.100.2:80")
	require.NoError(t, err)
	t.Cleanup(func() { l.Close() })
	go func() {
		_ = http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip, _, _ := net.SplitHostPort(r.RemoteAddr)
			fmt.Fprint(w, ip)
		}))
	}()
	u, err := net.ListenPacket("udp4", "198.51.100.2:53")
	require.NoError(t, err)
	t.Cleanup(func() { u.Close() })
	go func() { _ = dns.ActivateAndServe(nil, u, fixtureDNS("192.0.2.77")) }()
}
