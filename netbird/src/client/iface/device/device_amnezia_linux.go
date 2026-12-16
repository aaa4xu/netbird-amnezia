//go:build linux && !android

package device

import (
	"errors"
	"fmt"
	"net"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn"
	awg "github.com/amnezia-vpn/amneziawg-go/v3/device"
	"github.com/amnezia-vpn/amneziawg-go/v3/tun"
	"github.com/vishvananda/netlink"

	"github.com/netbirdio/netbird/client/iface/configurer"
)

// AmneziaDevice runs AWG in-process. ICE reads a separate STUN-filtered raw socket;
// encrypted datagrams go straight to AWG without NetBird parsing their headers.
type AmneziaDevice struct {
	*TunKernelDevice
	settings string
	engine   *awg.Device
	listener net.Listener
}

// NewAmneziaDevice uses the Linux link, ICE socket and native forwarding path.
func NewAmneziaDevice(base *TunKernelDevice, settings string) *AmneziaDevice {
	return &AmneziaDevice{TunKernelDevice: base, settings: settings}
}

// Create opens a TUN and configures its AWG engine before bringing the link up.
func (t *AmneziaDevice) Create() (_ WGConfigurer, err error) {
	if t.engine != nil {
		return nil, errors.New("AmneziaWG device already created")
	}
	// TUNSETIFF can attach to an existing persistent TUN. Refuse to
	// reconfigure a device that was not created by this instance.
	var missing netlink.LinkNotFoundError
	if _, err := netlink.LinkByName(t.name); err == nil {
		return nil, fmt.Errorf("interface %s already exists", t.name)
	} else if !errors.As(err, &missing) {
		return nil, err
	}
	iface, err := tun.CreateTUN(t.name, int(t.mtu))
	if err != nil {
		return nil, fmt.Errorf("create AmneziaWG TUN: %w", err)
	}
	engine := awg.NewDevice(iface, conn.NewDefaultBind(), awg.NewLogger(wgLogLevel(), "[amneziawg] "))
	t.engine = engine
	defer func() {
		if err != nil {
			err = errors.Join(err, t.Close())
		}
	}()
	if err := engine.IpcSet(t.settings); err != nil {
		return nil, fmt.Errorf("apply AmneziaWG profile: %w", err)
	}
	t.link = newWGLink(t.name)
	if err := t.assignAddr(); err != nil {
		return nil, err
	}
	t.listener, err = listenAmnezia(t.name, engine)
	if err != nil {
		return nil, err
	}
	cfg := configurer.NewKernelConfigurer(t.name)
	t.configurer = cfg
	if err := cfg.ConfigureInterface(t.key, t.wgPort); err != nil {
		return nil, err
	}
	if err := engine.Up(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Close releases the shared ICE socket and the TUN owned by the userspace engine.
func (t *AmneziaDevice) Close() error {
	t.ctxCancel()
	err := t.closeNetworking()
	if t.listener != nil {
		err = errors.Join(err, t.listener.Close())
		t.listener = nil
	}
	if t.engine != nil {
		t.engine.Close()
		t.engine = nil
	}
	t.link = nil
	return err
}
