//go:build android

package device

import (
	nbnet "github.com/netbirdio/netbird/client/net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/netbirdio/wireguard-go/tun/tuntest"
	"github.com/stretchr/testify/require"
)

// Replacing VpnService's fd must wake a pending read and preserve the TUN
// adapter AWG already owns, including the inbound path to the new fd.
func TestAmneziaRenewTunnel(t *testing.T) {
	r := NewRenewableTUN()
	first := tuntest.NewChannelTUN()
	r.AddDevice(first.TUN())
	tunnel := newAmneziaTUN(newDeviceFilter(r), func([]byte) {})
	t.Cleanup(func() { require.NoError(t, tunnel.Close()) })
	read := func(dev *tuntest.ChannelTUN, p []byte) {
		t.Helper()
		select {
		case dev.Outbound <- p:
		case <-time.After(3 * time.Second):
			t.Fatal("blocked TUN reader")
		}
		bufs := [][]byte{make([]byte, 128)}
		sizes := []int{0}
		n, err := tunnel.Read(bufs, sizes, 16)
		require.NoError(t, err)
		require.Equal(t, 1, n)
		require.Equal(t, p, bufs[0][16:16+sizes[0]])
	}
	read(first, []byte{1, 2, 3})
	second := tuntest.NewChannelTUN()
	r.AddDevice(second.TUN())
	read(second, []byte{4, 5, 6})
	wrote := make(chan error, 1)
	go func() { _, err := tunnel.Write([][]byte{{0, 7, 8}}, 1); wrote <- err }()
	select {
	case p := <-second.Inbound:
		require.Equal(t, []byte{7, 8}, p)
	case <-time.After(3 * time.Second):
		t.Fatal("replacement TUN received no packet")
	}
	require.NoError(t, <-wrote)
}

func TestAmneziaDataPath(t *testing.T) {
	// This standalone test has no VpnService. Verify ICE invokes its socket hook.
	var called atomic.Bool
	nbnet.SetAndroidProtectSocketFn(func(fd int32) bool { called.Store(true); return fd >= 0 })
	t.Cleanup(func() { nbnet.SetAndroidProtectSocketFn(nil) })
	testAmneziaDataPath(t)
	require.True(t, called.Load())
}
