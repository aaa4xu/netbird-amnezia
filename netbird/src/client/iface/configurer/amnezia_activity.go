//go:build android

package configurer

import (
	"net"
	"net/netip"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"github.com/netbirdio/netbird/monotime"
)

// AmneziaActivityConfigurer tracks authenticated traffic independently of the AWG wire format.
type AmneziaActivityConfigurer struct {
	*KernelConfigurer
	mu   sync.Mutex
	last map[wgtypes.Key]monotime.Time
}

// NewAmneziaActivityConfigurer configures the device through its userspace socket.
func NewAmneziaActivityConfigurer(name string) *AmneziaActivityConfigurer {
	return &AmneziaActivityConfigurer{KernelConfigurer: NewKernelConfigurer(name), last: make(map[wgtypes.Key]monotime.Time)}
}

// UpdatePeer programs the peer and initializes its activity clock.
func (c *AmneziaActivityConfigurer) UpdatePeer(key string, ips []netip.Prefix, keepalive time.Duration, ep *net.UDPAddr, psk *wgtypes.Key) error {
	if err := c.KernelConfigurer.UpdatePeer(key, ips, keepalive, ep, psk); err != nil {
		return err
	}
	k, err := wgtypes.ParseKey(key)
	if err != nil {
		return err
	}
	c.mu.Lock()
	if _, ok := c.last[k]; !ok {
		c.last[k] = monotime.Now()
	}
	c.mu.Unlock()
	return nil
}

// RemoveEndpointAddress resets the session while retaining its preshared key.
func (c *AmneziaActivityConfigurer) RemoveEndpointAddress(key string) error {
	k, err := wgtypes.ParseKey(key)
	if err != nil {
		return err
	}
	peer, err := c.getPeer(k)
	if err != nil {
		return err
	}
	return c.clearPeerEndpoint(k, &peer.PresharedKey)
}

// RemovePeer removes the peer and its recorded activity.
func (c *AmneziaActivityConfigurer) RemovePeer(key string) error {
	if err := c.KernelConfigurer.RemovePeer(key); err != nil {
		return err
	}
	k, err := wgtypes.ParseKey(key)
	if err != nil {
		return err
	}
	c.mu.Lock()
	delete(c.last, k)
	c.mu.Unlock()
	return nil
}

// RecordPacket counts decrypted IP data against the peer owning its source prefix.
func (c *AmneziaActivityConfigurer) RecordPacket(packet []byte) {
	if len(packet) < 20 {
		return
	}
	var src netip.Addr
	switch packet[0] >> 4 {
	case 4:
		src = netip.AddrFrom4([4]byte(packet[12:16]))
	case 6:
		if len(packet) < 40 {
			return
		}
		src = netip.AddrFrom16([16]byte(packet[8:24])).Unmap()
	default:
		return
	}
	c.allowedIPs.mu.RLock()
	defer c.allowedIPs.mu.RUnlock()
	for bits := src.BitLen(); bits >= 0; bits-- {
		k, ok := c.allowedIPs.owners[netip.PrefixFrom(src, bits).Masked()]
		if ok {
			c.mu.Lock()
			c.last[k] = monotime.Now()
			c.mu.Unlock()
			return
		}
	}
}

// LastActivities returns the most recent authenticated traffic per peer.
func (c *AmneziaActivityConfigurer) LastActivities() map[string]monotime.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	result := make(map[string]monotime.Time, len(c.last))
	for k, t := range c.last {
		result[k.String()] = t
	}
	return result
}
