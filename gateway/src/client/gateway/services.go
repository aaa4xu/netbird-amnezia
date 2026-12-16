package main

import (
	"crypto/tls"
	"net/http"
	"net/netip"
	"time"

	"github.com/miekg/dns"
	"github.com/netbirdio/netbird/client/iface/wgbackend"
)

func pump(t wgbackend.TUN, send func([]byte)) error {
	buf := [][]byte{make([]byte, 65535)}
	sizes := []int{0}
	for {
		n, err := t.Read(buf, sizes, 0)
		if err != nil {
			return err
		}
		if n != 0 {
			send(buf[0][:sizes[0]])
		}
	}
}

// These listeners live only on the process's in-memory NIC. No host ports,
// no proxying through the public HTTP server and no peer ID from the browser.
func startServices(w *worker) (*localServices, error) {
	cfg := w.spec.Services
	local, network, err := wgbackend.CreateNetTUN([]netip.Addr{w.serviceIP, privateDNS}, nil, mtu)
	if err != nil {
		return nil, err
	}
	mesh, meshNet, err := wgbackend.CreateNetTUN([]netip.Addr{w.addr.IP}, nil, mtu)
	if err != nil {
		return nil, err
	}
	s := &localServices{local: local, mesh: mesh, meshNet: meshNet, failed: make(chan error, 8), flows: make(map[dnsFlow]time.Time)}
	go func() { s.failed <- pump(local, w.toPhone) }()
	go func() { s.failed <- pump(mesh, func(p []byte) { s.track(p); w.toMesh(p) }) }()
	for _, ip := range []netip.Addr{w.serviceIP, privateDNS} {
		addr := netip.AddrPortFrom(ip, 53)
		udp, err := network.ListenUDPAddrPort(addr)
		if err != nil {
			return nil, err
		}
		tcp, err := network.ListenTCPAddrPort(addr)
		if err != nil {
			return nil, err
		}
		handler := resolver{w: w, private: ip == privateDNS, limit: make(chan struct{}, 64)}
		go func() { s.failed <- dns.ActivateAndServe(nil, udp, handler) }()
		go func() { s.failed <- dns.ActivateAndServe(tcp, nil, handler) }()
	}
	listener, err := network.ListenTCPAddrPort(netip.AddrPortFrom(w.serviceIP, 443))
	if err != nil {
		return nil, err
	}
	server := http.Server{
		Handler:           portalHandler(cfg.Portal, w.snapshot, w.exits.choose),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 12 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12},
	}
	go func() { s.failed <- server.ServeTLS(listener, cfg.Certificate, cfg.TLSKey) }()
	return s, nil
}
