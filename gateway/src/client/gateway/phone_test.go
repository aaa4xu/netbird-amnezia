package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn"
	awg "github.com/amnezia-vpn/amneziawg-go/v3/device"
	"github.com/amnezia-vpn/amneziawg-go/v3/tun"
	"github.com/miekg/dns"
	"github.com/stretchr/testify/require"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"github.com/netbirdio/netbird/client/iface/wgbackend"
)

type phoneTUN struct {
	wgbackend.TUN
	events chan tun.Event
}

func (p *phoneTUN) Events() <-chan tun.Event { return p.events }
func (p *phoneTUN) Close() error             { close(p.events); return p.TUN.Close() }

type phone struct {
	ip, server netip.Addr
	device     *awg.Device
	network    *wgbackend.NetstackNet
}

// Read the exported file, including the profile-specific DNS and routes.
// This endpoint runs only upstream amneziawg-go and a TCP/IP stack.
func connectPhone(t *testing.T, path string) *phone {
	t.Helper()
	buf, err := os.ReadFile(path)
	require.NoError(t, err)
	fields := map[string]string{}
	for _, line := range strings.Split(string(buf), "\n") {
		if k, v, ok := strings.Cut(line, " = "); ok {
			fields[k] = v
		}
	}
	ip := netip.MustParsePrefix(fields["Address"]).Addr()
	dnsAddr := netip.MustParseAddr(fields["DNS"])
	tdev, network, err := wgbackend.CreateNetTUN([]netip.Addr{ip}, []netip.Addr{dnsAddr}, mtu)
	require.NoError(t, err)
	dev := awg.NewDevice(&phoneTUN{tdev, make(chan tun.Event)}, conn.NewDefaultBind(), awg.NewLogger(awg.LogLevelError, "test-client: "))
	t.Cleanup(dev.Close)
	var cfg strings.Builder
	names := map[string]string{
		"PrivateKey": "private_key", "HeaderProtectionKey": "header_protection_key",
		"PublicKey": "public_key", "RandomTrailers": "random_trailers",
		"ContentPaddingAddition": "content_padding_addition", "PersistentKeepalive": "persistent_keepalive_interval",
	}
	for _, field := range []string{
		"PrivateKey", "HeaderProtectionKey", "Jc", "Jmin", "Jmax", "S1", "S2", "S3", "S4", "H1", "H2", "H3", "H4",
		"RandomTrailers", "ContentPaddingAddition", "PublicKey", "Endpoint", "PersistentKeepalive",
	} {
		v := fields[field]
		require.NotEmpty(t, v, field)
		k := names[field]
		if k == "" {
			k = strings.ToLower(field)
		}
		if strings.HasSuffix(field, "Key") {
			key, err := wgtypes.ParseKey(v)
			require.NoError(t, err)
			v = fmt.Sprintf("%x", key[:])
		}
		fmt.Fprintf(&cfg, "%s=%s\n", k, v)
	}
	for _, n := range strings.Split(fields["AllowedIPs"], ", ") {
		fmt.Fprintf(&cfg, "allowed_ip=%s\n", netip.MustParsePrefix(n))
	}
	require.NoError(t, dev.IpcSet(cfg.String()))
	require.NoError(t, dev.Up())
	return &phone{ip, dnsAddr, dev, network}
}

func (p *phone) resolve(name, protocol string) (*dns.Msg, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, err := p.network.DialContext(ctx, protocol, net.JoinHostPort(p.server.String(), "53"))
	if err != nil {
		return nil, err
	}
	defer c.Close()
	m := new(dns.Msg).SetQuestion(dns.Fqdn(name), dns.TypeA)
	reply, _, err := (&dns.Client{Net: protocol, Timeout: 3 * time.Second}).ExchangeWithConnContext(ctx, m, &dns.Conn{Conn: c})
	return reply, err
}

func (p *phone) portal(t *testing.T, cert string) *http.Client {
	t.Helper()
	pem, err := os.ReadFile(cert)
	require.NoError(t, err)
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(pem))
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, DialContext: p.network.DialContext}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: 6 * time.Second}
}

const portalName = "portal.example.test"

func portalState(client *http.Client, choose string) (status, error) {
	var s status
	method, path := "GET", "/api/status"
	if choose != "" {
		method = "POST"
		path = "/api/exit"
	}
	b, _ := json.Marshal(map[string]string{"id": choose})
	req, err := http.NewRequest(method, "https://"+portalName+path, strings.NewReader(string(b)))
	if err != nil {
		return s, err
	}
	req.Header.Set("Origin", "https://"+portalName)
	req.Header.Set("X-NetBird-Portal", "1")
	req.Header.Set("Content-Type", "application/json")
	r, err := client.Do(req)
	if err != nil {
		return s, err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return s, fmt.Errorf("portal: %s", r.Status)
	}
	err = json.NewDecoder(r.Body).Decode(&s)
	return s, err
}

func (p *phone) tryTCP(ip netip.Addr, port int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	c, err := p.network.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), fmt.Sprint(port)))
	if err != nil {
		return err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err = c.Write([]byte("hello")); err != nil {
		return err
	}
	b := make([]byte, 5)
	_, err = io.ReadFull(c, b)
	if err == nil && string(b) != "hello" {
		return fmt.Errorf("invalid echo")
	}
	return err
}

func (p *phone) echo(t *testing.T, port uint16) {
	t.Helper()
	l, err := p.network.ListenTCPAddrPort(netip.AddrPortFrom(p.ip, port))
	require.NoError(t, err)
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _ = c.SetDeadline(time.Now().Add(5 * time.Second)); _, _ = io.Copy(c, c) }()
		}
	}()
}
