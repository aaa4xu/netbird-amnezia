//go:build linux && !android && awg_vm_test

package iface

import (
	"bytes"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/vishvananda/netlink"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"github.com/netbirdio/netbird/client/iface/wgaddr"
	pb "github.com/netbirdio/netbird/shared/management/proto"
)

// Run only in the disposable test VM before enrolling its daemon.
func vmInterface(t *testing.T, kernel string) *WGIface {
	t.Helper()
	t.Setenv("NB_AWG_KERNEL", kernel)
	t.Setenv("NB_DISABLE_KERNEL_WG_PROXY", "true")
	key, err := wgtypes.GeneratePrivateKey()
	require.NoError(t, err)
	addr, err := wgaddr.ParseWGAddress("100.64.0.1/24")
	require.NoError(t, err)
	w, err := NewWGIFace(WGIFaceOpts{
		IFaceName: "wt0", Address: addr, WGPrivKey: key.String(), MTU: 1280, WGPort: 51820,
		Amnezia: &pb.AmneziaProfile{
			HeaderProtectionKey: bytes.Repeat([]byte{23}, 32),
			Padding:             16,
			JunkCount:           4, JunkMin: 40, JunkMax: 432, RandomTrailers: true,
		},
	})
	require.NoError(t, err)
	return w
}

func TestAmneziaVMForeignLink(t *testing.T) {
	foreign := &netlink.Dummy{LinkAttrs: netlink.LinkAttrs{Name: "wt0"}}
	require.NoError(t, netlink.LinkAdd(foreign))
	t.Cleanup(func() { require.NoError(t, netlink.LinkDel(foreign)) })
	for _, kernel := range []string{"true", "false"} {
		t.Run("kernel="+kernel, func(t *testing.T) {
			w := vmInterface(t, kernel)
			require.Error(t, w.Create())
			require.NoError(t, w.Close())
			link, err := netlink.LinkByName("wt0")
			require.NoError(t, err)
			require.Equal(t, foreign.Index, link.Attrs().Index)
		})
	}
}

func TestAmneziaVMEndpointReset(t *testing.T) {
	for _, kernel := range []string{"true", "false"} {
		t.Run("kernel="+kernel, func(t *testing.T) {
			w := vmInterface(t, kernel)
			t.Cleanup(func() { require.NoError(t, w.Close()) })
			require.NoError(t, w.Create())
			remote, err := wgtypes.GeneratePrivateKey()
			require.NoError(t, err)
			peer := remote.PublicKey().String()
			ips := []netip.Prefix{netip.MustParsePrefix("100.64.0.2/32")}
			ep := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 51821}
			require.NoError(t, w.UpdatePeer(peer, ips, time.Second, ep, nil))
			psk, err := wgtypes.GenerateKey()
			require.NoError(t, err)
			require.NoError(t, w.SetPresharedKey(peer, psk, true))
			require.NoError(t, w.RemoveEndpointAddress(peer, nil))
			stats, err := w.FullStats()
			require.NoError(t, err)
			require.Len(t, stats.Peers, 1)
			require.Nil(t, stats.Peers[0].Endpoint.IP)
			require.Len(t, stats.Peers[0].AllowedIPs, 1)
			require.Equal(t, ips[0].String(), stats.Peers[0].AllowedIPs[0].String())
			// A reconnect with a Rosenpass-managed key supplies no replacement.
			require.NoError(t, w.UpdatePeer(peer, ips, time.Second, ep, nil))
			stats, err = w.FullStats()
			require.NoError(t, err)
			require.Len(t, stats.Peers, 1)
			require.True(t, stats.Peers[0].PresharedKey == [32]byte(psk), "lost rotated PSK")
			replacement, err := wgtypes.GenerateKey()
			require.NoError(t, err)
			require.NoError(t, w.RemoveEndpointAddress(peer, &replacement))
			require.NoError(t, w.RemoveEndpointAddress(peer, nil))
			stats, err = w.FullStats()
			require.NoError(t, err)
			require.Len(t, stats.Peers, 1)
			require.Nil(t, stats.Peers[0].Endpoint.IP)
			require.True(t, stats.Peers[0].PresharedKey == [32]byte(replacement), "lost replacement PSK")
		})
	}
}
