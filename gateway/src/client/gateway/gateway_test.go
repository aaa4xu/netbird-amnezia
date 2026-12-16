package main

import (
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/require"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"github.com/netbirdio/netbird/client/iface/wgbackend"
	model "github.com/netbirdio/netbird/dns"
	"github.com/netbirdio/netbird/route"
)

func TestOneIdentityTwoProfiles(t *testing.T) {
	k, err := generateKeys()
	require.NoError(t, err)
	device, err := wgtypes.GeneratePrivateKey()
	require.NoError(t, err)
	e := k.enrollment(netip.MustParsePrefix("100.82.255.253/16"), "vpn.example.org:51830", portalName)
	p, err := e.profiles(device)
	require.NoError(t, err)
	require.Len(t, p, 2)
	for _, profile := range p {
		require.Contains(t, profile, "Address = 100.82.255.253/32\n")
		require.Contains(t, profile, "PrivateKey = "+device.String()+"\n")
		require.NotContains(t, profile, k.Secret.String())
		require.Equal(t, 1, strings.Count(profile, "[Peer]"))
		require.Contains(t, profile, "Endpoint = vpn.example.org:51830\n")
		require.Contains(t, profile, "RandomTrailers = 1\n")
	}
	require.Contains(t, p["Full"], "DNS = 100.82.255.254\n")
	require.Contains(t, p["Full"], "AllowedIPs = 0.0.0.0/0, ::/0\n")
	require.Contains(t, p["Private"], "DNS = 192.0.2.53\n")
	require.Contains(t, p["Private"], "AllowedIPs = 100.82.0.0/16, 192.0.2.53/32\n")
	for _, prefix := range []string{"192.0.2.0/24", "2001:db8::/32", "100.64.0.1/32"} {
		_, err = serviceAddress(netip.MustParsePrefix(prefix))
		require.Error(t, err)
	}
}

func TestPortalOriginAndScope(t *testing.T) {
	count := 0
	h := portalHandler(portalName, func() status { return status{Name: "phone"} }, func(id route.NetID) error {
		require.Equal(t, route.NetID("west"), id)
		count++
		return nil
	})
	origin := "https://" + portalName
	for _, path := range []string{"/", "/portal.js", "/portal.css", "/api/status"} {
		out := httptest.NewRecorder()
		h.ServeHTTP(out, httptest.NewRequest(http.MethodGet, origin+path, nil))
		require.Equal(t, 200, out.Code, path)
		require.NotEmpty(t, out.Body.String(), path)
		require.Contains(t, out.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'")
		require.Equal(t, "no-store", out.Header().Get("Cache-Control"))
	}
	const valid = `{"id":"west"}`
	for _, tc := range []struct {
		host, origin, mark, body string
		code                     int
	}{
		{"external.test", origin, "1", valid, 421},
		{portalName, "https://external.test", "1", valid, 403},
		{portalName, origin, "", valid, 403},
		{portalName, origin, "1", `{"id":"west","peer":"another"}`, 400},
		{portalName, origin, "1", valid + valid, 400},
		{portalName, origin, "1", valid, 200},
	} {
		out := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "https://"+tc.host+"/api/exit", strings.NewReader(tc.body))
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-NetBird-Portal", tc.mark)
		h.ServeHTTP(out, req)
		require.Equal(t, tc.code, out.Code, tc)
	}
	require.Equal(t, 1, count)
}

func TestPrivateAndAssignedZones(t *testing.T) {
	group := func(ip, zone string) *model.NameServerGroup {
		g := &model.NameServerGroup{NameServers: []model.NameServer{{IP: netip.MustParseAddr(ip), Port: 53, NSType: model.UDPNameServerType}}}
		if zone == "" {
			g.Primary = true
		} else {
			g.Domains = []string{zone}
		}
		return g
	}
	table := makeZones(model.Config{
		CustomZones: []model.CustomZone{{Domain: "mesh.test", Records: []model.SimpleRecord{
			{Name: "phone.mesh.test", TTL: 30, Class: "IN", Type: int(dns.TypeA), RData: "100.64.0.1"},
		}}},
		NameServerGroups: []*model.NameServerGroup{group("100.64.0.2", "dev.example.org"), group("100.64.0.3", "example.org"), group("1.1.1.1", "")},
	})
	for _, test := range []struct{ q, ip string }{
		{"foo.Dev.example.org.", "100.64.0.2:53"}, {"notdev.example.org.", "100.64.0.3:53"}, {"unrelated.test.", "1.1.1.1:53"},
	} {
		up, match := table.servers(test.q)
		require.GreaterOrEqual(t, match, 0)
		require.Equal(t, []netip.AddrPort{netip.MustParseAddrPort(test.ip)}, up)
	}
	answer := table.localAnswer(nil, new(dns.Msg).SetQuestion("missing.mesh.test.", dns.TypeA))
	require.NotNil(t, answer)
	require.Equal(t, dns.RcodeNameError, answer.Rcode)
	require.True(t, answer.Authoritative)
	require.Nil(t, table.localAnswer(nil, new(dns.Msg).SetQuestion("public.example.", dns.TypeA)))
}

func TestPacketBoundaries(t *testing.T) {
	packet := make([]byte, 28)
	packet[0] = 0x45
	packet[9] = 17
	binary.BigEndian.PutUint16(packet[2:], 28)
	copy(packet[12:], []byte{100, 64, 1, 2, 1, 1, 1, 1})
	binary.BigEndian.PutUint16(packet[20:], 41039)
	binary.BigEndian.PutUint16(packet[22:], 53)
	f, ok := flow(packet, false)
	require.True(t, ok)
	require.Equal(t, netip.MustParseAddrPort("1.1.1.1:53"), f.peer)
	require.Equal(t, uint16(41039), f.local)
	for i := 0; i < len(packet); i++ {
		_, _, ok := endpoints(packet[:i])
		require.False(t, ok)
	}
	tun := newPacketTUN[int](mtu, nil)
	tun.enqueue(packet)
	packet[0] = 0x65
	_, _, ok = endpoints(packet)
	require.False(t, ok)
	b := make([]byte, mtu+16)
	sizes := make([]int, 1)
	n, err := tun.Read([][]byte{b}, sizes, 16)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, byte(0x45), b[16])
	require.Equal(t, 28, sizes[0])
	require.NoError(t, tun.Close())
	require.NoError(t, tun.Close())
	_, err = tun.Read([][]byte{b}, sizes, 16)
	require.ErrorIs(t, err, os.ErrClosed)
}

func TestStateIsolation(t *testing.T) {
	dir := t.TempDir()
	const management = "https://management.example.org"
	db, k, err := openStore(dir, management)
	require.NoError(t, err)
	key, err := wgtypes.GeneratePrivateKey()
	require.NoError(t, err)
	pending, err := db.prepare("device", key.PublicKey(), []string{"a", "b"})
	require.NoError(t, err)
	require.NoError(t, db.Close())
	db, _, err = openStore(dir, management)
	require.NoError(t, err)
	_, err = db.prepare("device", key.PublicKey(), []string{"a"})
	require.Error(t, err)
	r, err := db.prepare("device", key.PublicKey(), []string{"b", "a"})
	require.NoError(t, err)
	require.Equal(t, pending, r)
	r.ID = "device-id"
	r.Prefix = netip.MustParsePrefix("100.67.1.1/16")
	require.NoError(t, db.add(r))
	var count int
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM enrolling").Scan(&count))
	require.Zero(t, count)
	duplicate := r
	duplicate.ID, duplicate.Name = "second-id", "second"
	duplicate.Prefix = netip.MustParsePrefix("100.67.1.2/16")
	require.Error(t, db.add(duplicate))
	require.NoError(t, db.Close())
	_, _, err = openStore(dir, "https://another.example.org")
	require.Error(t, err)
	db, k2, err := openStore(dir, management)
	require.NoError(t, err)
	defer db.Close()
	require.Equal(t, k, k2)
	records, err := db.load()
	require.NoError(t, err)
	require.Equal(t, []registration{r}, records)
	data, err := os.ReadFile(dir + "/gateway.db")
	require.NoError(t, err)
	require.NotContains(t, string(data), key.String())
}

func TestPublicDestinations(t *testing.T) {
	for _, s := range []string{"0.0.0.0", "10.3.4.5", "127.0.0.1", "100.92.0.1", "169.254.169.254", "172.16.0.1", "192.168.1.1", "224.0.0.1", "255.255.255.255", "::1"} {
		require.False(t, publicIP(netip.MustParseAddr(s)), s)
	}
	require.True(t, publicIP(netip.MustParseAddr("1.1.1.1")))
}

func TestSocketDoesNotReplaceExistingService(t *testing.T) {
	path := t.TempDir() + "/admin.sock"
	listener, err := adminSocket(path)
	require.NoError(t, err)
	defer listener.Close()
	other, err := adminSocket(path)
	require.Error(t, err)
	require.Nil(t, other)
	require.NoError(t, listener.Close())
	require.NoError(t, os.WriteFile(path, []byte("existing"), 0600))
	_, err = adminSocket(path)
	require.Error(t, err)
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "existing", string(b))
}

func TestDNSRepliesRequireMatchingFlow(t *testing.T) {
	p := make([]byte, 28)
	p[0], p[3], p[9] = 0x45, 28, 17
	copy(p[12:], []byte{1, 1, 1, 1, 100, 64, 1, 2})
	binary.BigEndian.PutUint16(p[20:], 53)
	binary.BigEndian.PutUint16(p[22:], 41500)
	s := &localServices{mesh: newPacketTUN[wgbackend.TUNEvent](mtu, func([]byte) {}), flows: make(map[dnsFlow]time.Time)}
	require.False(t, s.dnsReply(p))
	f, ok := flow(p, true)
	require.True(t, ok)
	s.flows[f] = time.Now().Add(time.Second)
	require.True(t, s.dnsReply(p))
	p[9] = 6
	require.False(t, s.dnsReply(p))
	p[9] = 17
	p[7] = 1
	require.False(t, s.dnsReply(p))
	p[7] = 0
	s.flows[f] = time.Now().Add(-time.Second)
	require.False(t, s.dnsReply(p))
}
