package iface

import (
	"errors"

	"github.com/netbirdio/netbird/client/iface/bind"
	"github.com/netbirdio/netbird/client/iface/device"
	"github.com/netbirdio/netbird/client/iface/wgaddr"
	"github.com/netbirdio/netbird/client/iface/wgbackend"
	"github.com/netbirdio/netbird/client/iface/wgproxy"
)

// Set once before starting the process's single embedded client. Each engine
// reset needs a fresh TUN (including a new event channel).
var OpenVirtualTUN func(wgaddr.Address, uint16) (wgbackend.TUN, error)

func newVirtualInterface(opts WGIFaceOpts) (*WGIface, error) {
	if OpenVirtualTUN == nil {
		return nil, errors.New("missing gateway packet transport")
	}
	settings, err := device.AmneziaSettings(opts.Amnezia, opts.MTU)
	if err != nil {
		return nil, err
	}
	tun, err := OpenVirtualTUN(opts.Address, opts.MTU)
	if err != nil {
		return nil, err
	}
	ice := bind.NewAmneziaICEBind(opts.TransportNet, opts.Address, opts.MTU)
	return &WGIface{
		userspaceBind:        true,
		backendOwnsCleanup:   true,
		lazyHandshakePackets: 1 + int(opts.Amnezia.GetJunkCount()),
		tun:                  device.NewVirtualDevice(opts.IFaceName, opts.Address, opts.WGPort, opts.WGPrivKey, opts.MTU, ice, tun, settings),
		wgProxyFactory:       wgproxy.NewUSPFactory(ice, opts.MTU),
	}, nil
}
