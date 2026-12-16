package main

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn"
	awg "github.com/amnezia-vpn/amneziawg-go/v3/device"
	"github.com/amnezia-vpn/amneziawg-go/v3/tun"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	nbnet "github.com/netbirdio/netbird/client/net"
)

const mtu = 1280

// Only the penultimate address is reserved by NetBird. Route a separate
// documentation /32 for the Private resolver instead of shadowing a peer.
var privateDNS = netip.MustParseAddr("192.0.2.53")

func serviceAddress(network netip.Prefix) (netip.Addr, error) {
	if !network.Addr().Is4() || network.Bits() < 1 || network.Bits() > 30 || network.Contains(privateDNS) {
		return netip.Addr{}, fmt.Errorf("unsupported or overlapping overlay %s", network)
	}
	return nbnet.GetLastIPFromNetwork(network, 1)
}

type listenerKeys struct {
	Secret wgtypes.Key
	Header [32]byte
}

func generateKeys() (listenerKeys, error) {
	var k listenerKeys
	var err error
	k.Secret, err = wgtypes.GeneratePrivateKey()
	if err != nil {
		return k, err
	}
	_, err = rand.Read(k.Header[:])
	return k, err
}

func (k listenerKeys) settings(port int) string {
	return fmt.Sprintf("private_key=%x\nlisten_port=%d\nheader_protection_key=%x\n"+
		"h1=1\nh2=2\nh3=3\nh4=4\ns1=16\ns2=16\ns3=16\ns4=16\n"+
		"jc=5\njmin=40\njmax=432\nrandom_trailers=true\ncontent_padding_addition=10-100\n",
		k.Secret[:], port, k.Header[:])
}

// Never send a device private key across the admin socket.
type enrollment struct {
	Address   netip.Prefix
	Endpoint  string
	Portal    string
	PublicKey string
	HeaderKey string
}

func (k listenerKeys) enrollment(addr netip.Prefix, endpoint, portal string) enrollment {
	return enrollment{
		Address: addr, Endpoint: endpoint, Portal: portal,
		PublicKey: k.Secret.PublicKey().String(),
		HeaderKey: base64.StdEncoding.EncodeToString(k.Header[:]),
	}
}

func (e enrollment) profiles(deviceKey wgtypes.Key) (map[string]string, error) {
	network := e.Address.Masked()
	dns, err := serviceAddress(network)
	if err != nil {
		return nil, err
	}
	render := func(resolver netip.Addr, routes string) string {
		return fmt.Sprintf(`[Interface]
PrivateKey = %s
Address = %s/32
DNS = %s
MTU = %d
Jc = 5
Jmin = 40
Jmax = 432
S1 = 16
S2 = 16
S3 = 16
S4 = 16
H1 = 1
H2 = 2
H3 = 3
H4 = 4
HeaderProtectionKey = %s
RandomTrailers = 1
ContentPaddingAddition = 10-100

[Peer]
PublicKey = %s
Endpoint = %s
AllowedIPs = %s
PersistentKeepalive = 25
`, deviceKey.String(), e.Address.Addr(), resolver, mtu, e.HeaderKey, e.PublicKey, e.Endpoint, routes)
	}
	return map[string]string{
		"Private": render(privateDNS, network.String()+", "+privateDNS.String()+"/32"),
		// The v4-only gateway discards IPv6. Ask dual-stack clients to
		// send that family into the same tunnel instead of a native route.
		"Full": render(dns, "0.0.0.0/0, ::/0"),
	}, nil
}

type binding struct {
	key wgtypes.Key
	// A worker restart temporarily leaves the authenticated device without
	// a packet destination. Keep the AWG session so recovery needs no rekey.
	link atomic.Pointer[net.UnixConn]
}

type ingress struct {
	// Serialize changes in AWG without holding the packet path's lock.
	// RemovePeer waits for the receiver, which may be inside fromPhone.
	ops    sync.Mutex
	mu     sync.RWMutex
	device *awg.Device
	tun    *packetTUN[tun.Event]
	peers  map[netip.Addr]*binding
}

func listenAWG(k listenerKeys, port int) (*ingress, error) {
	g := &ingress{peers: make(map[netip.Addr]*binding)}
	g.tun = newPacketTUN[tun.Event](mtu, g.fromPhone)
	g.device = awg.NewDevice(g.tun, conn.NewDefaultBind(), awg.NewLogger(awg.LogLevelError, "gateway: "))
	if err := g.device.IpcSet(k.settings(port)); err != nil {
		g.device.Close()
		return nil, err
	}
	if err := g.device.Up(); err != nil {
		g.device.Close()
		return nil, err
	}
	return g, nil
}

func (g *ingress) attach(ip netip.Addr, device *binding) error {
	key := device.key
	if !ip.Is4() || key == (wgtypes.Key{}) {
		return errors.New("invalid peer binding")
	}
	g.ops.Lock()
	defer g.ops.Unlock()
	// All writes to peers hold ops and mu. It is safe to read under either.
	if g.peers[ip] == device {
		return nil
	}
	for addr, b := range g.peers {
		if addr == ip || b.key == key {
			return errors.New("duplicate peer key or address")
		}
	}
	// AWG verifies the decrypted source against this key before TUN.Write.
	if err := g.device.IpcSet(fmt.Sprintf("public_key=%x\nreplace_allowed_ips=true\nallowed_ip=%s/32\n", key[:], ip)); err != nil {
		g.device.RemovePeer(awg.NoisePublicKey(key))
		return err
	}
	g.mu.Lock()
	g.peers[ip] = device
	g.mu.Unlock()
	return nil
}

func (g *ingress) detach(ip netip.Addr, device *binding) {
	g.ops.Lock()
	defer g.ops.Unlock()
	b, ok := g.peers[ip]
	if !ok || b != device {
		return
	}
	g.mu.Lock()
	delete(g.peers, ip)
	g.mu.Unlock()
	g.device.RemovePeer(awg.NoisePublicKey(b.key))
}

func (g *ingress) fromPhone(p []byte) {
	src, _, ok := endpoints(p)
	if !ok {
		return
	}
	g.mu.RLock()
	b, found := g.peers[src]
	g.mu.RUnlock()
	if found {
		if link := b.link.Load(); link != nil {
			sendPacket(link, p)
		}
	}
}

func (g *ingress) toPhone(ip netip.Addr, link *net.UnixConn, p []byte) {
	_, dst, ok := endpoints(p)
	if !ok || dst != ip {
		return
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	if b, found := g.peers[ip]; found && b.link.Load() == link {
		g.tun.enqueue(p)
	}
}
