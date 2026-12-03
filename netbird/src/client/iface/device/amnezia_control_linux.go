//go:build linux && !android

package device

import (
	"net"

	awg "github.com/amnezia-vpn/amneziawg-go/v3/device"

	"github.com/netbirdio/netbird/client/iface/wgbackend"
)

// Serve peer updates on the userspace socket discovered by wgctrl.
func listenAmnezia(name string, engine *awg.Device) (net.Listener, error) {
	fd, err := wgbackend.UAPIOpen(name)
	if err != nil {
		return nil, err
	}
	listener, err := wgbackend.UAPIListen(name, fd)
	fd.Close()
	if err != nil {
		return nil, err
	}

	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			go engine.IpcHandle(c)
		}
	}()
	return listener, nil
}
