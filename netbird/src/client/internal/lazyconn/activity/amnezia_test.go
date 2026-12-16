package activity

import (
	"net"
	"testing"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"

	"github.com/netbirdio/netbird/client/internal/lazyconn"
)

type burstIface struct{ MocWGIface }

func (burstIface) LazyHandshakePackets() int { return 5 }

func TestAmneziaLazyCapture(t *testing.T) {
	for _, n := range []int{5, 2} {
		l, err := NewUDPListener(burstIface{}, lazyconn.PeerConfig{Log: log.WithField("test", n)})
		require.NoError(t, err)
		done := make(chan struct{})
		go func() { l.ReadPackets(); close(done) }()
		t.Cleanup(l.Close)
		c, err := net.DialUDP("udp", nil, l.endpoint)
		require.NoError(t, err)
		t.Cleanup(func() { c.Close() })
		var want [][]byte
		for i := range n {
			p := []byte{byte(i), 1, 2}
			want = append(want, p)
			_, err = c.Write(p)
			require.NoError(t, err)
		}
		select {
		case <-done:
			require.Equal(t, want, l.CapturedPackets())
		case <-time.After(2 * time.Second):
			t.Fatal("incomplete burst blocked activation")
		}
	}
}
