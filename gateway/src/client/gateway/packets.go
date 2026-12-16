package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

// A bounded queue in each direction prevents one disconnected phone from
// stalling the shared UDP reader. WireGuard reuses both batch buffers.
type packetTUN[E ~int] struct {
	mtu     int
	queue   chan []byte
	done    chan struct{}
	events  chan E
	once    sync.Once
	receive func([]byte)
}

func newPacketTUN[E ~int](mtu int, receive func([]byte)) *packetTUN[E] {
	return &packetTUN[E]{mtu: mtu, queue: make(chan []byte, 256), done: make(chan struct{}), events: make(chan E), receive: receive}
}

func (t *packetTUN[E]) File() *os.File        { return nil }
func (t *packetTUN[E]) MTU() (int, error)     { return t.mtu, nil }
func (t *packetTUN[E]) Name() (string, error) { return "virtual", nil }
func (t *packetTUN[E]) BatchSize() int        { return 1 }
func (t *packetTUN[E]) Events() <-chan E      { return t.events }
func (t *packetTUN[E]) Close() error {
	t.once.Do(func() { close(t.done); close(t.events) })
	return nil
}

func (t *packetTUN[E]) enqueue(p []byte) {
	if len(p) > t.mtu {
		return
	}
	select {
	case t.queue <- bytes.Clone(p):
	default:
	}
}

func (t *packetTUN[E]) Read(buf [][]byte, sizes []int, off int) (int, error) {
	select {
	case <-t.done:
		return 0, os.ErrClosed
	case p := <-t.queue:
		if len(buf[0])-off < len(p) {
			return 0, io.ErrShortBuffer
		}
		sizes[0] = copy(buf[0][off:], p)
		return 1, nil
	}
}

func (t *packetTUN[E]) Write(buf [][]byte, off int) (int, error) {
	for _, b := range buf {
		t.receive(b[off:])
	}
	return len(buf), nil
}

func endpoints(p []byte) (src, dst netip.Addr, ok bool) {
	if len(p) < 20 || p[0]>>4 != 4 || p[0]&15 < 5 || int(p[0]&15)*4 > len(p) || int(binary.BigEndian.Uint16(p[2:4])) != len(p) {
		return
	}
	return netip.AddrFrom4([4]byte(p[12:16])), netip.AddrFrom4([4]byte(p[16:20])), true
}

func socketPair(kind int) (*os.File, *os.File, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, kind|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	return os.NewFile(uintptr(fds[0]), "parent"), os.NewFile(uintptr(fds[1]), "child"), nil
}

func asUnix(f *os.File) (*net.UnixConn, error) {
	defer f.Close()
	c, err := net.FileConn(f)
	if err != nil {
		return nil, err
	}
	u, ok := c.(*net.UnixConn)
	if !ok {
		_ = c.Close()
		return nil, errors.New("expected unix socket")
	}
	return u, nil
}

// Preserve datagram boundaries and drop on backpressure. RawConn holds a
// reference to the descriptor until the nonblocking send completes.
func sendPacket(c *net.UnixConn, p []byte) {
	raw, err := c.SyscallConn()
	if err != nil {
		return
	}
	_ = raw.Control(func(fd uintptr) { _ = unix.Send(int(fd), p, unix.MSG_DONTWAIT) })
}

func readPackets(c *net.UnixConn, receive func([]byte)) error {
	var buf [mtu + 1]byte
	for {
		n, err := c.Read(buf[:])
		if err != nil {
			return err
		}
		if n == 0 {
			return io.EOF
		}
		if n <= mtu {
			receive(buf[:n])
		}
	}
}
