//go:build linux && !android && awg_vm_test

package iface

import (
	"bytes"
	"testing"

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
			HeaderStarts:        []uint32{512, 1024, 2048, 4096}, Padding: 16,
			JunkCount: 4, JunkMin: 40, JunkMax: 432, RandomTrailers: true,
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
