package internal

import (
	"github.com/netbirdio/netbird/client/iface/wgaddr"
	nbdns "github.com/netbirdio/netbird/dns"
	"github.com/netbirdio/netbird/route"
	pb "github.com/netbirdio/netbird/shared/management/proto"
)

// The gateway is built separately. Publish only the calculated map, after
// the normal rule and peer reconciliation, for both legacy and delta syncs.
var VirtualNetworkReady func(*Engine, *pb.NetworkMap)
var VirtualNetworkChanging func()

// V1 supports peer addresses and IPv4 exit nodes. Do not become a router or
// start the host's dynamic resource resolvers on behalf of the phone.
func virtualRoutes(input []*pb.Route) []*route.Route {
	var exits []*pb.Route
	for _, r := range input {
		if r.GetNetwork() == "0.0.0.0/0" && len(r.GetDomains()) == 0 {
			exits = append(exits, r)
		}
	}
	return toRoutes(exits)
}

func VirtualDNS(m *pb.NetworkMap, addr wgaddr.Address) nbdns.Config {
	return toDNSConfig(m.GetDNSConfig(), addr)
}
