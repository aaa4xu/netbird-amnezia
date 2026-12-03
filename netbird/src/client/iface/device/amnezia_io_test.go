//go:build android

package device

import (
	"bytes"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	awgconn "github.com/amnezia-vpn/amneziawg-go/v3/conn"
	awg "github.com/amnezia-vpn/amneziawg-go/v3/device"
	awgtest "github.com/amnezia-vpn/amneziawg-go/v3/tun/tuntest"
	nbtest "github.com/netbirdio/wireguard-go/tun/tuntest"
	"github.com/stretchr/testify/require"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"github.com/netbirdio/netbird/client/iface/bind"
	"github.com/netbirdio/netbird/client/iface/wgaddr"
	proxybind "github.com/netbirdio/netbird/client/iface/wgproxy/bind"
	pb "github.com/netbirdio/netbird/shared/management/proto"
)

func TestAmneziaTUNCloseIsIdempotent(t *testing.T) {
	tunnel := newAmneziaTUN(newDeviceFilter(nbtest.NewChannelTUN().TUN()), func([]byte) {})
	require.NoError(t, tunnel.Close())
	require.NoError(t, tunnel.Close())
}

func testAmneziaDataPath(t *testing.T) {
	t.Helper()
	local := netip.MustParseAddr("100.64.0.1")
	remote := netip.MustParseAddr("100.64.0.2")
	settings, err := AmneziaSettings(&pb.AmneziaProfile{HeaderProtectionKey: bytes.Repeat([]byte{23}, 32), Padding: 16, HeaderStarts: []uint32{512, 1024, 2048, 4096}, RandomTrailers: true}, 1280)
	require.NoError(t, err)
	localKey, err := wgtypes.GeneratePrivateKey()
	require.NoError(t, err)
	remoteKey, err := wgtypes.GeneratePrivateKey()
	require.NoError(t, err)

	host := nbtest.NewChannelTUN()
	peer := awgtest.NewChannelTUN()
	received := make(chan struct{}, 1)
	tunnel := newAmneziaTUN(newDeviceFilter(host.TUN()), func([]byte) {
		select {
		case received <- struct{}{}:
		default:
		}
	})
	ice := bind.NewAmneziaICEBind(nil, wgaddr.Address{IP: local, Network: netip.PrefixFrom(local, 24).Masked()}, 1280)
	logger := awg.NewLogger(awg.LogLevelSilent, "")
	a := awg.NewDevice(tunnel, amneziaBind{ice}, logger)
	t.Cleanup(a.Close)
	b := awg.NewDevice(peer.TUN(), awgconn.NewDefaultBind(), logger)
	t.Cleanup(b.Close)
	localPub := localKey.PublicKey()
	require.NoError(t, b.IpcSet(fmt.Sprintf("%sprivate_key=%x\nlisten_port=0\npublic_key=%x\nallowed_ip=%s/32\n", settings, remoteKey[:], localPub[:], local)))
	require.NoError(t, b.Up())
	state, err := b.IpcGet()
	require.NoError(t, err)
	port := ""
	for line := range strings.SplitSeq(state, "\n") {
		if p, ok := strings.CutPrefix(line, "listen_port="); ok {
			port = p
		}
	}
	require.NotEmpty(t, port)
	pub := remoteKey.PublicKey()
	require.NoError(t, a.IpcSet(fmt.Sprintf("%sprivate_key=%x\npublic_key=%x\nendpoint=127.0.0.1:%s\nallowed_ip=%s/32\n", settings, localKey[:], pub[:], port, remote)))
	require.NoError(t, a.Up())
	_, err = ice.GetICEMux()
	require.NoError(t, err)
	send := func(out chan []byte, p []byte) {
		t.Helper()
		select {
		case out <- p:
		case <-time.After(3 * time.Second):
			t.Fatal("TUN read stalled")
		}
	}
	expect := func(in chan []byte, p []byte) {
		t.Helper()
		select {
		case got := <-in:
			require.Equal(t, p, got)
		case <-time.After(8 * time.Second):
			t.Fatal("missing AWG payload")
		}
	}
	request := awgtest.Ping(remote, local)
	send(host.Outbound, request)
	expect(peer.Inbound, request)
	reply := awgtest.Ping(local, remote)
	send(peer.Outbound, reply)
	expect(host.Inbound, reply)
	select {
	case <-received:
	default:
		t.Fatal("authenticated payload not recorded")
	}
	require.NoError(t, tunnel.inject(request))
	expect(peer.Inbound, request)

	// Replace the ICE endpoint with NetBird's relay proxy. A connected UDP socket
	// stands in for the relay stream; the other device learns its new endpoint.
	addr, err := net.ResolveUDPAddr("udp4", net.JoinHostPort("127.0.0.1", port))
	require.NoError(t, err)
	relay, err := net.DialUDP("udp4", nil, addr)
	require.NoError(t, err)
	proxy := proxybind.NewProxyBind(ice, 1280)
	require.NoError(t, proxy.AddRelayedConn(t.Context(), &net.UDPAddr{IP: remote.AsSlice(), Port: 51820}, relay))
	proxy.Work()
	t.Cleanup(func() { require.NoError(t, proxy.CloseConn()) })
	require.NoError(t, a.IpcSet(fmt.Sprintf("public_key=%x\nendpoint=%s\n", pub[:], proxy.EndpointAddr())))
	send(host.Outbound, request)
	expect(peer.Inbound, request)
	send(peer.Outbound, reply)
	expect(host.Inbound, reply)
}
