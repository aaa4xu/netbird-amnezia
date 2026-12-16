package device

import (
	"errors"
	"net"

	awg "github.com/amnezia-vpn/amneziawg-go/v3/device"

	"github.com/netbirdio/netbird/client/iface/bind"
	"github.com/netbirdio/netbird/client/iface/configurer"
	"github.com/netbirdio/netbird/client/iface/udpmux"
	"github.com/netbirdio/netbird/client/iface/wgaddr"
	"github.com/netbirdio/netbird/client/iface/wgbackend"
)

// Reuse the mobile ICE bind, authenticated activity recorder and packet
// filter. No kernel device, UAPI listener, SOCKS server or host forwarding.
type VirtualDevice struct {
	*TunNetstackDevice
	engine   *awg.Device
	ice      *bind.ICEBind
	tunnel   *amneziaTUN
	settings string
}

func NewVirtualDevice(name string, address wgaddr.Address, port int, key string, mtu uint16, ice *bind.ICEBind, tun wgbackend.TUN, settings string) *VirtualDevice {
	d := NewNetstackDevice(name, address, port, key, mtu, ice, "")
	d.filteredDevice = newDeviceFilter(tun)
	return &VirtualDevice{TunNetstackDevice: d, ice: ice, settings: settings}
}

func (d *VirtualDevice) Create() (WGConfigurer, error) {
	cfg := configurer.NewVirtualConfigurer(d.name, func() *awg.Device { return d.engine }, d.address.Network)
	d.configurer = cfg
	d.tunnel = newAmneziaTUN(d.filteredDevice, cfg.RecordPacket)
	d.engine = awg.NewDevice(d.tunnel, amneziaBind{d.ice}, awg.NewLogger(wgLogLevel(), "[virtual] "))
	err := d.engine.IpcSet(d.settings)
	if err == nil {
		err = cfg.ConfigureInterface(d.key, d.port)
	}
	if err != nil {
		_ = d.Close()
		return nil, err
	}
	return cfg, nil
}

func (d *VirtualDevice) Up() (*udpmux.UniversalUDPMuxDefault, error) {
	if err := d.engine.Up(); err != nil {
		return nil, err
	}
	mux, err := d.ice.GetICEMux()
	d.udpMux = mux
	return mux, err
}

func (d *VirtualDevice) UpdateAddr(addr wgaddr.Address) error {
	if addr != d.address {
		return errors.New("virtual address changed, re-enrollment required")
	}
	return nil
}

func (d *VirtualDevice) CreateOutboundPacket(packet []byte, _ net.IP) error {
	return d.tunnel.inject(packet)
}

func (d *VirtualDevice) Close() error {
	if d.configurer != nil {
		d.configurer.Close()
	}
	if d.engine != nil {
		d.engine.Close()
	} else {
		_ = d.filteredDevice.Close()
	}
	if d.udpMux != nil {
		return d.udpMux.Close()
	}
	return nil
}
