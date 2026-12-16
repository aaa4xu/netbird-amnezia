package main

import (
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"

	"github.com/netbirdio/netbird/client/iface/wgbackend"
	nbdns "github.com/netbirdio/netbird/client/internal/dns"
	"github.com/netbirdio/netbird/client/internal/dns/local"
	model "github.com/netbirdio/netbird/dns"
)

type zoneTable struct {
	records *local.Resolver
	zones   []model.CustomZone
	groups  []*model.NameServerGroup
}

func makeZones(conf model.Config) *zoneTable {
	t := &zoneTable{records: local.NewResolver(), zones: conf.CustomZones, groups: conf.NameServerGroups}
	t.records.Update(t.zones)
	return t
}

type answerWriter struct {
	dns.ResponseWriter
	answer *dns.Msg
}

func (a *answerWriter) WriteMsg(m *dns.Msg) error { a.answer = m; return nil }

// Local authoritative NXDOMAIN must not leak a private name to public DNS.
// NetBird marks a non-authoritative miss with the continuation bit.
func (t *zoneTable) localAnswer(w dns.ResponseWriter, q *dns.Msg) *dns.Msg {
	for _, z := range t.zones {
		if !dns.IsSubDomain(dns.Fqdn(z.Domain), q.Question[0].Name) {
			continue
		}
		out := answerWriter{ResponseWriter: w}
		t.records.ServeDNS(&out, q)
		if out.answer != nil && !out.answer.Zero {
			return out.answer
		}
		break
	}
	return nil
}

// A negative match means no assignment, zero is the default group, and
// a positive match is the length of the most specific split DNS domain.
func (t *zoneTable) servers(name string) ([]netip.AddrPort, int) {
	best := -1
	var servers []netip.AddrPort
	for _, g := range t.groups {
		match := -1
		if g.Primary {
			match = 0
		}
		for _, domain := range g.Domains {
			if dns.IsSubDomain(dns.Fqdn(domain), name) {
				match = max(match, len(domain))
			}
		}
		if match < 0 || match < best {
			continue
		}
		if match > best {
			best = match
			servers = nil
		}
		for _, s := range g.NameServers {
			if s.IP.Is4() && s.Port > 0 && s.Port <= 65535 && s.NSType == model.UDPNameServerType {
				servers = append(servers, netip.AddrPortFrom(s.IP, uint16(s.Port)))
			}
		}
	}
	return servers, best
}

type resolver struct {
	w       *worker
	private bool
	limit   chan struct{}
}

func (d resolver) ServeDNS(out dns.ResponseWriter, q *dns.Msg) {
	reply := new(dns.Msg).SetRcode(q, dns.RcodeServerFailure)
	select {
	case d.limit <- struct{}{}:
		defer func() { <-d.limit }()
		if len(q.Question) != 1 || q.Opcode != dns.OpcodeQuery || q.Question[0].Qclass != dns.ClassINET {
			reply.SetRcode(q, dns.RcodeRefused)
		} else if m := d.lookup(out, q); m != nil {
			reply = m
		}
	default:
	}
	if out.RemoteAddr().Network() == "udp" {
		size := dns.MinMsgSize
		if opt := q.IsEdns0(); opt != nil {
			size = min(1232, int(opt.UDPSize()))
		}
		reply.Truncate(size)
	}
	_ = out.WriteMsg(reply)
}

func (d resolver) lookup(out dns.ResponseWriter, q *dns.Msg) *dns.Msg {
	w := d.w
	name := q.Question[0].Name
	if strings.EqualFold(name, dns.Fqdn(w.spec.Services.Portal)) {
		m := new(dns.Msg).SetReply(q)
		m.Authoritative = true
		m.RecursionAvailable = true
		if q.Question[0].Qtype == dns.TypeA || q.Question[0].Qtype == dns.TypeANY {
			m.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 30}, A: w.serviceIP.AsSlice()}}
		}
		return m
	}
	t := w.dns.Load()
	if t == nil {
		return nil
	}
	if m := t.localAnswer(out, q); m != nil {
		return m
	}
	servers, match := t.servers(name)
	assigned := match >= 0
	if d.private && match == 0 {
		// Respect overlay resolvers, but never make public lookups for
		// Private depend on an exit. Explicit split zones never fall back.
		servers = slices.DeleteFunc(servers, func(s netip.AddrPort) bool {
			return !w.addr.Network.Contains(s.Addr())
		})
		assigned = len(servers) > 0
	}
	if !assigned {
		if d.private {
			servers = []netip.AddrPort{w.spec.Services.PrivateUpstream}
		} else {
			servers = []netip.AddrPort{w.spec.Services.Upstream}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	for _, server := range servers {
		if !server.IsValid() || server.Addr() == w.serviceIP || server.Addr() == privateDNS || server.Addr() == w.addr.IP {
			continue
		}
		sub, done := context.WithTimeout(ctx, 2*time.Second)
		m, err := d.exchange(sub, server, q.Copy(), assigned)
		done()
		if err == nil && m != nil && m.Id == q.Id && m.Response && len(m.Question) == 1 && m.Question[0] == q.Question[0] {
			return m
		}
	}
	return nil
}

func (d resolver) exchange(ctx context.Context, up netip.AddrPort, q *dns.Msg, assigned bool) (*dns.Msg, error) {
	// Only the explicitly configured independent Private resolver may use
	// host sockets. Never dial an address supplied by a phone or Network Map
	// via the gateway's host network.
	if d.private && !assigned {
		m, _, err := nbdns.ExchangeWithFallback(ctx, &dns.Client{Timeout: 2 * time.Second}, q, up.String())
		return m, err
	}
	if !d.w.addr.Network.Contains(up.Addr()) && (!d.w.exits.online.Load() || !publicIP(up.Addr())) {
		return nil, errors.New("no exit for DNS")
	}
	return nbdns.ExchangeWithNetstack(ctx, d.w.services.meshNet, q, up.String())
}

// DNS upstream sockets share the phone's overlay address. Deliver only
// replies to flows opened by our resolver to its gVisor stack.
type dnsFlow struct {
	peer  netip.AddrPort
	local uint16
	proto byte
}

func flow(p []byte, reverse bool) (dnsFlow, bool) {
	src, dst, ok := endpoints(p)
	if !ok || p[9] != 6 && p[9] != 17 || binary.BigEndian.Uint16(p[6:8])&0x1fff != 0 {
		return dnsFlow{}, false
	}
	i := int(p[0]&15) * 4
	if len(p) < i+4 {
		return dnsFlow{}, false
	}
	a, b := binary.BigEndian.Uint16(p[i:]), binary.BigEndian.Uint16(p[i+2:])
	if reverse {
		dst = src
		a, b = b, a
	}
	return dnsFlow{netip.AddrPortFrom(dst, b), a, p[9]}, true
}

type localServices struct {
	local, mesh wgbackend.TUN
	meshNet     *wgbackend.NetstackNet
	failed      chan error
	mu          sync.Mutex
	flows       map[dnsFlow]time.Time
	sweep       time.Time
}

func (s *localServices) track(p []byte) {
	f, ok := flow(p, false)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if now.After(s.sweep) {
		for k, until := range s.flows {
			if now.After(until) {
				delete(s.flows, k)
			}
		}
		s.sweep = now.Add(5 * time.Second)
	}
	s.flows[f] = now.Add(15 * time.Second)
}

func (s *localServices) dnsReply(p []byte) bool {
	f, ok := flow(p, true)
	if !ok {
		return false
	}
	s.mu.Lock()
	until := s.flows[f]
	s.mu.Unlock()
	if until.IsZero() || time.Now().After(until) {
		return false
	}
	_, _ = s.mesh.Write([][]byte{p}, 0)
	return true
}

func (s *localServices) servePacket(p []byte) { _, _ = s.local.Write([][]byte{p}, 0) }
