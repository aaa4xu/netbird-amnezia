package peer

import (
	"errors"
	"net"
	"testing"

	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"

	"github.com/netbirdio/netbird/client/iface/wgproxy"
)

type burstProxy struct {
	wgproxy.Proxy
	sent [][]byte
}

func (p *burstProxy) InjectPacket(b []byte) error {
	if len(p.sent) == 2 {
		return errors.New("transport lost")
	}
	p.sent = append(p.sent, b)
	return nil
}

type burstConn struct {
	net.Conn
	sent [][]byte
}

func (c *burstConn) Write(b []byte) (int, error) {
	c.sent = append(c.sent, b)
	return len(b), nil
}

func TestAmneziaLazyReplay(t *testing.T) {
	packets := [][]byte{{1}, {2}, {3}, {4}, {5}}
	c := &Conn{Log: log.WithField("test", true), pendingFirstPackets: packets}
	proxy, direct := &burstProxy{}, &burstConn{}
	c.injectPendingFirstPackets(proxy, nil)
	require.Equal(t, packets[:2], proxy.sent)
	c.injectPendingFirstPackets(nil, direct)
	c.injectPendingFirstPackets(nil, direct)
	require.Equal(t, packets[2:], direct.sent)
	require.Empty(t, c.pendingFirstPackets)
}
