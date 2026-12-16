//go:build android

package configurer

import (
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn"
	awg "github.com/amnezia-vpn/amneziawg-go/v3/device"
	"github.com/amnezia-vpn/amneziawg-go/v3/tun/tuntest"
	"github.com/stretchr/testify/require"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

func TestMobileAmneziaPeerControl(t *testing.T) {
	d := awg.NewDevice(tuntest.NewChannelTUN().TUN(), conn.NewDefaultBind(), awg.NewLogger(awg.LogLevelSilent, ""))
	t.Cleanup(d.Close)
	cfg := NewMobileAmneziaConfigurer("utun", func() *awg.Device { return d })
	t.Cleanup(cfg.Close)
	key, err := wgtypes.GeneratePrivateKey()
	require.NoError(t, err)
	require.NoError(t, cfg.ConfigureInterface(key.String(), 0))
	remote, err := wgtypes.GeneratePrivateKey()
	require.NoError(t, err)
	peer := remote.PublicKey().String()
	psk, err := wgtypes.GenerateKey()
	require.NoError(t, err)
	prefix := netip.MustParsePrefix("100.64.0.2/32")
	require.NoError(t, cfg.UpdatePeer(peer, []netip.Prefix{prefix}, time.Second, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 51820}, &psk))
	rotated, err := wgtypes.GenerateKey()
	require.NoError(t, err)
	require.NoError(t, cfg.SetPresharedKey(peer, rotated, true))
	require.NoError(t, cfg.RemoveEndpointAddress(peer, nil))
	stats, err := cfg.FullStats()
	require.NoError(t, err)
	require.Len(t, stats.Peers, 1)
	require.True(t, stats.Peers[0].PresharedKey == [32]byte(rotated), "lost rotated PSK")
	require.Equal(t, prefix.String(), stats.Peers[0].AllowedIPs[0].String())
	require.Nil(t, stats.Peers[0].Endpoint.IP)
	// An explicit replacement must also survive the next endpoint reset.
	require.NoError(t, cfg.RemoveEndpointAddress(peer, &psk))
	require.NoError(t, cfg.RemoveEndpointAddress(peer, nil))
	stats, err = cfg.FullStats()
	require.NoError(t, err)
	require.Len(t, stats.Peers, 1)
	require.True(t, stats.Peers[0].PresharedKey == [32]byte(psk), "lost replacement PSK")
	require.NoError(t, cfg.RemovePeer(peer))
	stats, err = cfg.FullStats()
	require.NoError(t, err)
	require.Empty(t, stats.Peers)
}
