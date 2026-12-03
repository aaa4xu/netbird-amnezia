//go:build android

package device

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"sync"
	"syscall"

	awgconn "github.com/amnezia-vpn/amneziawg-go/v3/conn"
	awgtun "github.com/amnezia-vpn/amneziawg-go/v3/tun"

	"github.com/netbirdio/netbird/client/iface/bind"
	"github.com/netbirdio/netbird/client/iface/wgbackend"
)

// AWG and NetBird use different named callback and endpoint slice types.
type amneziaBind struct{ *bind.ICEBind }

func (b amneziaBind) ParseEndpoint(s string) (awgconn.Endpoint, error) {
	return b.ICEBind.ParseEndpoint(s)
}

func (b amneziaBind) Send(p [][]byte, e awgconn.Endpoint) error { return b.ICEBind.Send(p, e) }

func (b amneziaBind) Open(port uint16) ([]awgconn.ReceiveFunc, uint16, error) {
	fns, actual, err := b.ICEBind.Open(port)
	if err != nil {
		return nil, 0, err
	}
	out := make([]awgconn.ReceiveFunc, len(fns))
	for i, fn := range fns {
		// Each receive function has a dedicated AWG reader.
		endpoints := make([]wgbackend.Endpoint, b.BatchSize())
		out[i] = func(bufs [][]byte, sizes []int, eps []awgconn.Endpoint) (int, error) {
			n, err := fn(bufs, sizes, endpoints)
			for j := 0; j < n; j++ {
				eps[j] = endpoints[j]
			}
			return n, err
		}
	}
	return out, actual, nil
}

// Both utun and Android RenewableTUN read one packet at a time. Merge filtered host traffic with
// already-filtered forwarding responses before AWG looks up the destination.
type amneziaTUN struct {
	*FilteredDevice
	events    chan awgtun.Event
	packets   chan []byte
	readErr   chan error
	injected  chan []byte
	consumed  chan struct{}
	done      chan struct{}
	workers   sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
	record    func([]byte)
}

func newAmneziaTUN(d *FilteredDevice, record func([]byte)) *amneziaTUN {
	t := &amneziaTUN{
		FilteredDevice: d,
		events:         make(chan awgtun.Event),
		packets:        make(chan []byte),
		readErr:        make(chan error, 1),
		injected:       make(chan []byte, 64),
		consumed:       make(chan struct{}),
		done:           make(chan struct{}),
		record:         record,
	}
	t.workers.Add(2)
	go t.readHost()
	go func() {
		defer t.workers.Done()
		defer close(t.events)
		for {
			select {
			case <-t.done:
				return
			case e, ok := <-d.Events():
				if !ok {
					return
				}
				select {
				case t.events <- awgtun.Event(e):
				case <-t.done:
					return
				}
			}
		}
	}()
	return t
}

func (t *amneziaTUN) Events() <-chan awgtun.Event { return t.events }

func (t *amneziaTUN) readHost() {
	defer t.workers.Done()
	const prefix = 4 // Darwin AF header, stripped by the native TUN
	buf := make([]byte, 65535+prefix)
	bufs := [][]byte{buf}
	sizes := []int{0}
	for {
		n, err := t.FilteredDevice.Read(bufs, sizes, prefix)
		if err != nil {
			select {
			case t.readErr <- err:
			case <-t.done:
			}
			return
		}
		if n == 0 {
			continue
		}
		if n != 1 || sizes[0] < 0 || sizes[0] > len(buf)-prefix {
			select {
			case t.readErr <- fmt.Errorf("invalid host TUN read: packets=%d size=%d", n, sizes[0]):
			case <-t.done:
			}
			return
		}
		select {
		case t.packets <- buf[prefix : prefix+sizes[0]]:
		case <-t.done:
			return
		}
		select {
		case <-t.consumed:
		case <-t.done:
			return
		}
	}
}

func (t *amneziaTUN) Read(bufs [][]byte, sizes []int, off int) (int, error) {
	var p []byte
	select {
	case <-t.done:
		return 0, net.ErrClosed
	case err := <-t.readErr:
		return 0, err
	case p = <-t.injected:
	case p = <-t.packets:
		defer func() {
			select {
			case t.consumed <- struct{}{}:
			case <-t.done:
			}
		}()
	}
	if len(p) > len(bufs[0])-off {
		return 0, io.ErrShortBuffer
	}
	sizes[0] = copy(bufs[0][off:], p)
	return 1, nil
}

func (t *amneziaTUN) Write(bufs [][]byte, off int) (int, error) {
	// Only authenticated, non-keepalive IP packets reach the tunnel.
	for _, b := range bufs {
		t.record(b[off:])
	}
	return t.FilteredDevice.Write(bufs, off)
}

func (t *amneziaTUN) inject(pkt []byte) error {
	select {
	case <-t.done:
		return net.ErrClosed
	default:
	}
	select {
	case t.injected <- bytes.Clone(pkt):
		return nil
	default:
		return syscall.ENOBUFS
	}
}

func (t *amneziaTUN) Close() error {
	t.closeOnce.Do(func() {
		close(t.done)
		t.closeErr = t.FilteredDevice.Close()
		t.workers.Wait()
	})
	return t.closeErr
}
