package configurer

import (
	"fmt"
	"net/netip"

	awg "github.com/amnezia-vpn/amneziawg-go/v3/device"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"github.com/netbirdio/netbird/monotime"
)

// Keep /0 in the route manager's mirror, but never let an exit own ANY
// overlay address. This also protects incoming source validation when a
// more-specific peer goes offline, including during an endpoint replacement.
type virtualClient struct {
	*mobileAWGClient
	overlay netip.Prefix
}

func NewVirtualConfigurer(name string, engine func() *awg.Device, overlay netip.Prefix) *AmneziaActivityConfigurer {
	core := newKernelConfigurer(name, func() (wgClient, error) {
		return &virtualClient{&mobileAWGClient{engine()}, overlay}, nil
	})
	return &AmneziaActivityConfigurer{KernelConfigurer: core, last: make(map[wgtypes.Key]monotime.Time)}
}

func (c *virtualClient) ConfigureDevice(name string, cfg wgtypes.Config) error {
	for i := range cfg.Peers {
		p := &cfg.Peers[i]
		var prefixes []netip.Prefix
		for _, n := range p.AllowedIPs {
			ip, ok := netip.AddrFromSlice(n.IP)
			bits, total := n.Mask.Size()
			if !ok || total != 32 || !ip.Unmap().Is4() {
				return fmt.Errorf("invalid virtual allowed IP: %s", n.String())
			}
			switch {
			case bits == 0:
				prefixes = append(prefixes, outside(c.overlay)...)
			case bits == 32 && c.overlay.Contains(ip.Unmap()):
				prefixes = append(prefixes, netip.PrefixFrom(ip.Unmap(), 32))
			default:
				return fmt.Errorf("unexpected virtual route: %s", n.String())
			}
		}
		p.AllowedIPs = prefixesToIPNets(prefixes)
	}
	return c.mobileAWGClient.ConfigureDevice(name, cfg)
}

// Siblings of each node along the path from /0 to the overlay.
func outside(network netip.Prefix) []netip.Prefix {
	result := make([]netip.Prefix, 0, network.Bits())
	for bit := 0; bit < network.Bits(); bit++ {
		addr := network.Addr().As4()
		addr[bit/8] ^= 0x80 >> uint(bit%8)
		result = append(result, netip.PrefixFrom(netip.AddrFrom4(addr), bit+1).Masked())
	}
	return result
}
