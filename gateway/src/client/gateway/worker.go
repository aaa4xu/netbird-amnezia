package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/netbirdio/netbird/client/embed"
	"github.com/netbirdio/netbird/client/iface"
	"github.com/netbirdio/netbird/client/iface/wgaddr"
	"github.com/netbirdio/netbird/client/iface/wgbackend"
	"github.com/netbirdio/netbird/client/internal"
	"github.com/netbirdio/netbird/route"
	pb "github.com/netbirdio/netbird/shared/management/proto"
)

type serviceConfig struct {
	Portal          string
	Certificate     string
	TLSKey          string
	Upstream        netip.AddrPort
	PrivateUpstream netip.AddrPort
	MaxOffline      time.Duration
}

type workerSpec struct {
	Name, ManagementURL, Key, Auth, Setup, SelectionFile string
	Expected                                             netip.Prefix
	Services                                             serviceConfig
}

type worker struct {
	spec      workerSpec
	client    *embed.Client
	link      *net.UnixConn
	addr      wgaddr.Address
	serviceIP netip.Addr
	tun       *packetTUN[wgbackend.TUNEvent]
	ready     chan struct{}
	first     sync.Once
	exits     exitControl
	dns       atomic.Pointer[zoneTable]
	running   atomic.Bool
	services  *localServices
	tx, rx    atomic.Uint64
}

func (w *worker) open(addr wgaddr.Address, mtu uint16) (wgbackend.TUN, error) {
	// Rebuild the whole isolated worker on an engine restart. An old TUN
	// may still have queued packets for the previous address.
	if w.tun != nil {
		return nil, errors.New("virtual TUN already opened")
	}
	if w.spec.Expected.IsValid() && w.spec.Expected != addr.Prefix() {
		return nil, errors.New("Management changed the peer address, issue new profiles")
	}
	service, err := serviceAddress(addr.Network)
	if err != nil {
		return nil, err
	}
	if service == addr.IP {
		return nil, errors.New("address collides with reserved DNS")
	}
	w.addr, w.serviceIP = addr, service
	w.tun = newPacketTUN[wgbackend.TUNEvent](int(mtu), w.fromMesh)
	return w.tun, nil
}

func (w *worker) applied(e *internal.Engine, m *pb.NetworkMap) {
	w.dns.Store(makeZones(internal.VirtualDNS(m, w.addr)))
	w.exits.reconcile(e.GetRouteManager())
	w.first.Do(func() { close(w.ready) })
}

func (w *worker) snapshot() status {
	state := w.client.Snapshot()
	return status{Name: w.spec.Name, Address: w.addr.Prefix(), Exits: w.exits.snapshot(state.Peers),
		Management: state.ManagementState.Connected, DNS: w.dns.Load() != nil, TX: w.tx.Load(), RX: w.rx.Load()}
}

// The local resolver and portal are reachable only via the authenticated
// phone channel. Traffic from another NetBird peer cannot access either.
func (w *worker) fromPhone(p []byte) {
	src, dst, ok := endpoints(p)
	if !ok || src != w.addr.IP {
		return
	}
	w.tx.Add(uint64(len(p)))
	if dst == w.serviceIP || dst == privateDNS {
		w.services.servePacket(p)
		return
	}
	w.toMesh(p)
}

func (w *worker) toMesh(p []byte) {
	src, dst, ok := endpoints(p)
	if !ok || src != w.addr.IP || dst == w.addr.IP {
		return
	}
	if !w.addr.Network.Contains(dst) && (!w.exits.online.Load() || !publicIP(dst)) {
		return
	}
	w.tun.enqueue(p)
}

var sharedSpace = netip.MustParsePrefix("100.64.0.0/10")

func publicIP(a netip.Addr) bool {
	return a.Is4() && a.IsGlobalUnicast() && !a.IsPrivate() && !sharedSpace.Contains(a) && a.As4()[0] != 0 && a.As4()[0] < 224
}

func (w *worker) fromMesh(p []byte) {
	src, dst, ok := endpoints(p)
	if !ok || dst != w.addr.IP || src == w.serviceIP || src == privateDNS {
		return
	}
	if !w.running.Load() {
		return
	}
	if !w.addr.Network.Contains(src) && (!w.exits.online.Load() || !publicIP(src)) {
		return
	}
	if w.services.dnsReply(p) {
		return
	}
	w.toPhone(p)
}

func (w *worker) toPhone(p []byte) {
	w.rx.Add(uint64(len(p)))
	sendPacket(w.link, p)
}

type workerCommand struct{ Select route.NetID }
type workerReply struct {
	Status status
	Error  string
}

func runWorker() (result error) {
	data, err := asUnix(os.NewFile(3, "packets"))
	if err != nil {
		return err
	}
	defer data.Close()
	ctl, err := asUnix(os.NewFile(4, "control"))
	if err != nil {
		return err
	}
	defer ctl.Close()
	reader, writer := json.NewDecoder(ctl), json.NewEncoder(ctl)
	acknowledged := false
	defer func() {
		if !acknowledged && result != nil {
			// Report initialization failures to the enrolling administrator.
			_ = writer.Encode(workerReply{Error: result.Error()})
		}
	}()
	w := &worker{link: data, ready: make(chan struct{})}
	if err = reader.Decode(&w.spec); err != nil {
		return err
	}
	if err = w.exits.load(w.spec.SelectionFile); err != nil {
		return err
	}
	iface.OpenVirtualTUN = w.open
	internal.VirtualNetworkChanging = w.exits.changing
	internal.VirtualNetworkReady = w.applied
	w.client, err = embed.NewVirtual(w.spec.Name, w.spec.ManagementURL, w.spec.Key, w.spec.Auth, w.spec.Setup)
	if err != nil {
		return err
	}
	w.spec.Setup = ""
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err = w.client.Start(ctx); err != nil {
		return fmt.Errorf("start virtual peer: %w", err)
	}
	defer func() {
		stop, done := context.WithTimeout(context.Background(), 4*time.Second)
		defer done()
		_ = w.client.Stop(stop)
	}()
	select {
	case <-ctx.Done():
		return fmt.Errorf("waiting for first map: %w", ctx.Err())
	case <-w.ready:
	}
	if w.services, err = startServices(w); err != nil {
		return err
	}
	w.running.Store(true)
	if err = writer.Encode(workerReply{Status: w.snapshot()}); err != nil {
		return err
	}
	acknowledged = true
	defer func() {
		// Stop both directions before the potentially slow engine shutdown.
		w.running.Store(false)
		_ = data.Close()
	}()
	failed := make(chan error, 3)
	go func() { failed <- readPackets(data, w.fromPhone) }()
	go func() {
		for {
			var q workerCommand
			if err := reader.Decode(&q); err != nil {
				failed <- err
				return
			}
			var reply workerReply
			if q.Select != "" {
				if err := w.exits.choose(q.Select); err != nil {
					reply.Error = err.Error()
				}
			}
			reply.Status = w.snapshot()
			if err := writer.Encode(reply); err != nil {
				failed <- err
				return
			}
		}
	}()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	lastConnected := time.Now()
	for {
		select {
		case <-w.tun.done:
			return errors.New("virtual interface closed")
		case err := <-failed:
			return err
		case err := <-w.services.failed:
			return err
		case <-ticker.C:
			if w.snapshot().Management {
				lastConnected = time.Now()
			}
			if time.Since(lastConnected) > w.spec.Services.MaxOffline {
				return errors.New("Management offline too long")
			}
		}
	}
}
