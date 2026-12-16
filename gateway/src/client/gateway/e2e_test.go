package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/netbirdio/netbird/shared/management/client/rest"
	"github.com/netbirdio/netbird/shared/management/http/api"
	"github.com/stretchr/testify/require"
)

// Integration tests use a fresh Management database and an isolated network.
// Never take credentials or a Management URL from the caller.
type lab struct {
	t                                   *testing.T
	dir, socket, url, upstream, exitDNS string
	management                          *rest.Client
	startManagement, stopManagement     func()
	maxOffline                          string
}

func (l *lab) file(name string, data []byte) {
	l.t.Helper()
	require.NoError(l.t, os.WriteFile(filepath.Join(l.dir, name), data, 0600))
}

func (l *lab) start(name string, cmd *exec.Cmd) func() {
	t := l.t
	t.Helper()
	cmd.Dir = l.dir
	log, err := os.CreateTemp(l.dir, name+"-*.log")
	require.NoError(t, err)
	cmd.Stdout, cmd.Stderr = log, log
	require.NoError(t, cmd.Start())
	_ = log.Close()
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	stop := func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	}
	t.Cleanup(func() {
		stop()
		b, _ := os.ReadFile(log.Name())
		if i := bytes.Index(b, []byte("WARNING: DATA RACE")); i >= 0 {
			t.Errorf("%s race: %s", name, b[i:min(i+5000, len(b))])
		}
		if t.Failed() {
			t.Logf("%s log: %s", name, b[max(0, len(b)-2000):])
		}
	})
	return stop
}

func (l *lab) certificate() {
	t := l.t
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: portalName}, DNSNames: []string{portalName},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	require.NoError(t, err)
	l.file("tls.crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	secret, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	l.file("tls.pem", pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: secret}))
}

func newLab(t *testing.T) *lab {
	t.Helper()
	if os.Getenv("NB_GATEWAY_E2E") != "1" {
		t.Skip("requires the isolated gateway integration environment")
	}
	l := &lab{t: t, dir: t.TempDir(), url: "http://127.0.0.1:38081", exitDNS: "203.0.113.53:53", maxOffline: "5m"}
	l.socket = l.dir + "/admin.sock"
	l.certificate()
	l.file("server.yml", []byte(fmt.Sprintf(`server:
  dataDir: "%s/control"
  listenAddress: "127.0.0.1:38081"
  exposedAddress: "%s"
  auth:
    issuer: "%s/oauth2"
  stunPorts: [43878]
  disableAnonymousMetrics: true
`, l.dir, l.url, l.url)))
	require.NoError(t, os.Mkdir(l.dir+"/control", 0700))
	key := make([]byte, 32)
	_, err := rand.Read(key)
	require.NoError(t, err)
	env := append(os.Environ(), "NB_SETUP_PAT_ENABLED=true", "NB_DISABLE_GEOLOCATION=true",
		"NB_AUTH_SECRET="+rand.Text(), "NB_STORE_ENCRYPTION_KEY="+base64.StdEncoding.EncodeToString(key))
	l.startManagement = func() {
		cmd := exec.Command(os.Getenv("NETBIRD_SERVER"), "--config", l.dir+"/server.yml")
		cmd.Env = env
		l.stopManagement = l.start("management", cmd)
		require.Eventually(t, func() bool {
			c, err := net.DialTimeout("tcp", "127.0.0.1:38081", time.Second)
			if err != nil {
				return false
			}
			c.Close()
			return true
		}, 15*time.Second, 100*time.Millisecond)
	}
	l.startManagement()
	data, err := json.Marshal(api.SetupRequest{Email: "owner@example.org", Name: "Owner", Password: rand.Text() + "aA1!", CreatePat: new(true)})
	require.NoError(t, err)
	r, err := http.Post(l.url+"/api/setup", "application/json", bytes.NewReader(data))
	require.NoError(t, err)
	defer r.Body.Close()
	require.Less(t, r.StatusCode, 300)
	var answer api.SetupResponse
	require.NoError(t, json.NewDecoder(r.Body).Decode(&answer))
	require.NotNil(t, answer.PersonalAccessToken)
	l.file("pat", []byte(*answer.PersonalAccessToken))
	l.management = rest.New(l.url, *answer.PersonalAccessToken)
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { pc.Close() })
	l.upstream = pc.LocalAddr().String()
	go func() { _ = dns.ActivateAndServe(nil, pc, fixtureDNS("192.0.2.1")) }()
	return l
}

func fixtureDNS(ip string) dns.Handler {
	return dns.HandlerFunc(func(w dns.ResponseWriter, m *dns.Msg) {
		a := new(dns.Msg).SetReply(m)
		a.RecursionAvailable = true
		a.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: m.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET}, A: net.ParseIP(ip)}}
		_ = w.WriteMsg(a)
	})
}

func (l *lab) command(args ...string) *exec.Cmd {
	cmd := exec.Command(os.Getenv("NB_GATEWAY_BIN"), args...)
	cmd.Dir = l.dir
	cmd.Env = append(os.Environ(), "NB_GATEWAY_SOCKET="+l.socket, "GORACE=atexit_sleep_ms=0")
	return cmd
}

func (l *lab) cli(args ...string) string {
	l.t.Helper()
	b, err := l.command(args...).CombinedOutput()
	require.NoError(l.t, err, "%v: %s", args, b)
	return string(b)
}

func (l *lab) gateway() func() {
	l.t.Helper()
	stop := l.start("gateway", l.command("serve",
		"--management-url", l.url, "--endpoint", "127.0.0.1:41830", "--port", "41830",
		"--state-dir", l.dir+"/state", "--token-file", l.dir+"/pat", "--max-offline", l.maxOffline,
		"--portal", portalName, "--certificate", l.dir+"/tls.crt", "--tls-key", l.dir+"/tls.pem",
		"--private-dns", l.upstream, "--dns", l.exitDNS))
	require.Eventually(l.t, func() bool { _, err := callAdmin(l.socket, request{Action: "list"}); return err == nil }, 10*time.Second, 100*time.Millisecond)
	return stop
}

func (l *lab) group(name string) string {
	l.t.Helper()
	g, err := l.management.Groups.Create(context.Background(), api.GroupRequest{Name: name, Peers: &[]string{}})
	require.NoError(l.t, err)
	return g.Id
}

func checkDNS(t *testing.T, p *phone, name, protocol, expected string) {
	t.Helper()
	m, err := p.resolve(name, protocol)
	require.NoError(t, err)
	require.Equal(t, dns.RcodeSuccess, m.Rcode, name)
	require.NotEmpty(t, m.Answer, name)
	require.Equal(t, expected, m.Answer[0].(*dns.A).A.String(), name)
}

func (l *lab) checkSourceBinding() {
	t := l.t
	peer := func(name string) status {
		result, err := callAdmin(l.socket, request{Action: "show", Name: name})
		require.NoError(t, err)
		return *result.Status
	}
	a, b := peer("phone"), peer("laptop")
	profile, err := os.ReadFile(l.dir + "/phone/Full.conf")
	require.NoError(t, err)
	l.file("wrong-source.conf", bytes.Replace(profile, []byte(a.Address.Addr().String()+"/32"), []byte(b.Address.Addr().String()+"/32"), 1))
	impostor := connectPhone(t, l.dir+"/wrong-source.conf")
	require.Equal(t, b.Address.Addr(), impostor.ip)
	_, err = impostor.resolve(portalName, "udp")
	require.Error(t, err)
	impostor.device.Close()
	// A rejected packet must not even have reached the other worker.
	require.Equal(t, b.TX, peer("laptop").TX)
	t.Log("a phone key could not send traffic as the laptop")
}

func TestVirtualGateway(t *testing.T) {
	l := newLab(t)
	stop := l.gateway()
	ctx := context.Background()
	aGroup, bGroup := l.group("phones"), l.group("computers")
	issued := l.cli("peer", "create", "phone", "--group", "phones")
	require.Contains(t, issued, "https://"+portalName+"/")
	require.NotContains(t, issued, "PrivateKey")
	l.cli("peer", "create", "laptop", "--group", bGroup)
	l.checkSourceBinding()
	for _, file := range []string{"Private", "Full"} {
		st, err := os.Stat(l.dir + "/phone/" + file + ".conf")
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0600), st.Mode().Perm())
	}
	a := connectPhone(t, l.dir+"/phone/Full.conf")
	b := connectPhone(t, l.dir+"/laptop/Private.conf")
	require.NotEqual(t, a.ip, b.ip)
	peers, err := l.management.Peers.List(ctx)
	require.NoError(t, err)
	require.Len(t, peers, 2)
	t.Log("registered separate NetBird peers", a.ip, b.ip)
	for _, p := range []*phone{a, b} {
		client := p.portal(t, l.dir+"/tls.crt")
		s, err := portalState(client, "")
		require.NoError(t, err)
		require.Equal(t, p.ip, s.Address.Addr())
		require.True(t, s.DNS)
		require.Empty(t, s.Exits)
		require.True(t, s.Management)
		for _, proto := range []string{"udp", "tcp"} {
			checkDNS(t, p, portalName, proto, a.server.String())
		}
		for _, peer := range peers {
			checkDNS(t, p, peer.DnsLabel, "udp", peer.Ip)
		}
		_, err = portalState(client, "unassigned")
		require.ErrorContains(t, err, "409")
	}
	checkDNS(t, b, "public.example.test", "udp", "192.0.2.1")
	m, err := a.resolve("public.example.test", "udp")
	require.NoError(t, err)
	require.Equal(t, dns.RcodeServerFailure, m.Rcode)
	require.Error(t, a.tryTCP(netip.MustParseAddr("203.0.113.53"), 80))
	t.Log("portal, zone DNS, Private upstream, fail-closed Full without an exit")
	b.echo(t, 8080)
	b.echo(t, 8081)
	a.echo(t, 8080)
	require.Eventually(t, func() bool { return a.tryTCP(b.ip, 8081) == nil }, 20*time.Second, time.Second)
	require.NoError(t, b.tryTCP(a.ip, 8080))
	l.splitDNS(a, b, aGroup, bGroup)
	policies, err := l.management.Policies.List(ctx)
	require.NoError(t, err)
	require.Len(t, policies, 1)
	_, err = l.management.Policies.Create(ctx, api.PolicyUpdate{
		Name: "narrow", Enabled: true,
		Rules: []api.PolicyRuleUpdate{{
			Name: "phone to laptop", Enabled: true, Action: "accept", Protocol: "tcp",
			Ports: &[]string{"8080"}, Sources: &[]string{aGroup}, Destinations: &[]string{bGroup},
		}},
	})
	require.NoError(t, err)
	require.NoError(t, l.management.Policies.Delete(ctx, *policies[0].Id))
	require.Eventually(t, func() bool { return a.tryTCP(b.ip, 8081) != nil }, 12*time.Second, 300*time.Millisecond)
	require.NoError(t, a.tryTCP(b.ip, 8080))
	require.Error(t, b.tryTCP(a.ip, 8080))
	t.Log("live directional and port ACL update")
	stream, err := a.network.DialContext(ctx, "udp", net.JoinHostPort(b.ip.String(), "3000"))
	require.NoError(t, err)
	defer stream.Close()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			if _, err := stream.Write([]byte("ongoing traffic")); err != nil {
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	l.cli("peer", "revoke", "phone")
	stream.Close()
	<-stopped
	require.Error(t, l.command("peer", "show", "phone").Run())
	stop()
	l.gateway()
	require.Contains(t, l.cli("peer", "list"), `"revoked": true`)
	l.cli("peer", "rotate-key", "phone", "--output", "new")
	fresh := connectPhone(t, l.dir+"/new/Private.conf")
	require.Equal(t, a.ip, fresh.ip)
	require.Eventually(t, func() bool { m, err := fresh.resolve(portalName, "udp"); return err == nil && len(m.Answer) == 1 }, 20*time.Second, 300*time.Millisecond)
	_, err = a.resolve(portalName, "udp")
	require.Error(t, err)
	l.cli("peer", "delete", "phone")
	require.NotContains(t, l.cli("peer", "list"), "phone")
	peers, err = l.management.Peers.List(ctx)
	require.NoError(t, err)
	require.Len(t, peers, 1)
	t.Log("revocation survived restart, reissue kept the IP, old key denied, deletion propagated")
}

func (l *lab) splitDNS(a, b *phone, phones, laptops string) {
	t := l.t
	ctx := context.Background()
	dnsSocket, err := b.network.ListenUDPAddrPort(netip.AddrPortFrom(b.ip, 5353))
	require.NoError(t, err)
	defer dnsSocket.Close()
	go func() { _ = dns.ActivateAndServe(nil, dnsSocket, fixtureDNS("192.0.2.90")) }()
	_, err = l.management.DNS.CreateNameserverGroup(ctx, api.NameserverGroupRequest{
		Name: "external", Enabled: true, Groups: []string{laptops}, Primary: true,
		Nameservers: []api.Nameserver{{Ip: "1.1.1.1", NsType: "udp", Port: 53}}, Domains: []string{},
	})
	require.NoError(t, err)
	group, err := l.management.DNS.CreateNameserverGroup(ctx, api.NameserverGroupRequest{
		Name: "office", Enabled: true, Groups: []string{phones}, Domains: []string{"office.example.test"},
		Nameservers: []api.Nameserver{{Ip: b.ip.String(), NsType: "udp", Port: 5353}},
	})
	require.NoError(t, err)
	const name = "wiki.office.example.test"
	require.Eventually(t, func() bool {
		m, err := a.resolve(name, "udp")
		return err == nil && len(m.Answer) == 1 && m.Answer[0].(*dns.A).A.String() == "192.0.2.90"
	}, 10*time.Second, 250*time.Millisecond)
	checkDNS(t, b, "public.example.test", "tcp", "192.0.2.1")
	require.NoError(t, l.management.DNS.DeleteNameserverGroup(ctx, group.Id))
	require.Eventually(t, func() bool {
		m, err := a.resolve(name, "udp")
		return err == nil && m.Rcode == dns.RcodeServerFailure
	}, 10*time.Second, 250*time.Millisecond)
	t.Log("per-group split DNS reached a mesh resolver and tracked live removal")
}

func TestManagementOutage(t *testing.T) {
	l := newLab(t)
	l.maxOffline = "3s"
	l.gateway()
	l.cli("peer", "create", "phone")
	a := connectPhone(t, l.dir+"/phone/Private.conf")
	msg, err := a.resolve(portalName, "udp")
	require.NoError(t, err)
	require.Len(t, msg.Answer, 1)
	l.stopManagement()
	require.Eventually(t, func() bool {
		_, err := callAdmin(l.socket, request{Action: "show", Name: "phone"})
		return err != nil
	}, 15*time.Second, 200*time.Millisecond)
	_, err = a.resolve(portalName, "udp")
	require.Error(t, err)
	l.startManagement()
	require.Eventually(t, func() bool {
		m, err := a.resolve(portalName, "udp")
		return err == nil && len(m.Answer) == 1
	}, 35*time.Second, 500*time.Millisecond)
	state, err := portalState(a.portal(t, l.dir+"/tls.crt"), "")
	require.NoError(t, err)
	require.True(t, state.Management)
	require.Equal(t, a.ip, state.Address.Addr())
	t.Log("stale map expired and access resumed with the original AWG session")
}
