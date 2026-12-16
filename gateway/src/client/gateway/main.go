package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"github.com/netbirdio/netbird/route"
)

const usage = `nb-gateway serve --help
nb-gateway peer create NAME [--group NAME_OR_ID]... [--output NEW_DIRECTORY]
nb-gateway peer list
nb-gateway peer show NAME
nb-gateway peer rotate-key NAME [--output NEW_DIRECTORY]
nb-gateway peer revoke NAME
nb-gateway peer delete NAME
nb-gateway exit list NAME
nb-gateway exit select NAME NET_ID

create and rotate-key write Private.conf and Full.conf once (default ./NAME).
Use one profile at a time. Both use the same device key and NetBird IP.
Private routes the overlay and DNS. Full requires a NetBird exit for internet.
The gateway forwards IPv4 only. Full also directs IPv6 into the tunnel to drop it.
revoke disables the device. rotate-key issues new profiles for the same peer.
delete revokes access and removes the Management registration.
Set NB_GATEWAY_SOCKET to override the local administrative socket.`

func main() {
	syscall.Umask(0077)
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		log.Fatal(err)
	}
}

func run(args []string) error {
	socket := os.Getenv("NB_GATEWAY_SOCKET")
	if socket == "" {
		socket = "/run/netbird-awg-gateway/admin.sock"
	}
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" {
		fmt.Println(usage)
		return nil
	}
	switch args[0] {
	case "worker":
		return runWorker()
	case "serve":
		c, err := options(args[1:], socket)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return serve(ctx, c)
	case "peer", "exit":
		return adminCommand(args, socket)
	default:
		return errors.New(usage)
	}
}

func validHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if !validName(label) {
			return false
		}
	}
	return true
}

func options(args []string, socket string) (config, error) {
	c := config{Socket: socket}
	f := flag.NewFlagSet("serve", flag.ContinueOnError)
	f.StringVar(&c.ManagementURL, "management-url", "", "NetBird Management URL")
	f.StringVar(&c.Endpoint, "endpoint", "", "Public AWG host:port")
	f.IntVar(&c.Port, "port", 51830, "AWG UDP port")
	f.StringVar(&c.StateDir, "state-dir", "/var/lib/netbird-awg-gateway", "Private persistent directory")
	f.StringVar(&c.TokenFile, "token-file", "", "Management personal access token file")
	f.StringVar(&c.Services.Portal, "portal", "", "Internal HTTPS hostname")
	f.StringVar(&c.Services.Certificate, "certificate", "", "Portal certificate chain PEM")
	f.StringVar(&c.Services.TLSKey, "tls-key", "", "Portal private key PEM")
	f.DurationVar(&c.Services.MaxOffline, "max-offline", 5*time.Minute, "Maximum age of disconnected Management session")
	upstream := f.String("dns", "1.1.1.1:53", "Public IPv4 resolver reached via exit")
	private := f.String("private-dns", "1.1.1.1:53", "Independent IPv4 resolver for Private")
	if err := f.Parse(args); err != nil {
		return c, err
	}
	if f.NArg() != 0 {
		return c, errors.New("unexpected serve arguments")
	}
	c.ManagementURL = strings.TrimRight(c.ManagementURL, "/")
	u, err := url.Parse(c.ManagementURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return c, errors.New("invalid Management URL")
	}
	if u.Scheme == "http" {
		log.Print("warning: use HTTPS outside isolated test networks")
	}
	h, p, err := net.SplitHostPort(c.Endpoint)
	port, perr := strconv.ParseUint(p, 10, 16)
	if err != nil || perr != nil || port == 0 || !validHost(h) || c.Port < 1 || c.Port > 65535 {
		return c, errors.New("invalid AWG endpoint or port")
	}
	for _, path := range []string{c.Socket, c.StateDir, c.TokenFile, c.Services.Certificate, c.Services.TLSKey} {
		if !filepath.IsAbs(path) {
			return c, errors.New("provide absolute paths for state, socket, token and TLS files")
		}
	}
	c.Services.Portal = strings.ToLower(c.Services.Portal)
	if !validHost(c.Services.Portal) || !strings.Contains(c.Services.Portal, ".") || c.Services.MaxOffline <= 0 {
		return c, errors.New("invalid portal hostname or max-offline")
	}
	pair, err := tls.LoadX509KeyPair(c.Services.Certificate, c.Services.TLSKey)
	if err != nil {
		return c, err
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return c, err
	}
	if err = leaf.VerifyHostname(c.Services.Portal); err != nil {
		return c, err
	}
	if time.Now().Before(leaf.NotBefore) || time.Now().After(leaf.NotAfter) {
		return c, errors.New("portal certificate is not current")
	}
	c.Services.Upstream, err = netip.ParseAddrPort(*upstream)
	if err != nil || !publicIP(c.Services.Upstream.Addr()) || c.Services.Upstream.Port() == 0 {
		return c, errors.New("invalid exit DNS address")
	}
	c.Services.PrivateUpstream, err = netip.ParseAddrPort(*private)
	if err != nil || !c.Services.PrivateUpstream.Addr().Is4() || c.Services.PrivateUpstream.Port() == 0 {
		return c, errors.New("invalid Private DNS address")
	}
	return c, nil
}

func adminCommand(args []string, socket string) error {
	if len(args) < 2 {
		return errors.New(usage)
	}
	q := request{Action: args[1]}
	var output string
	var secret wgtypes.Key
	switch args[0] + " " + q.Action {
	case "peer list":
		if len(args) != 2 {
			return errors.New(usage)
		}
	case "peer create", "peer rotate-key":
		if len(args) < 3 || !validName(args[2]) {
			return errors.New(usage)
		}
		q.Name = args[2]
		f := flag.NewFlagSet(q.Action, flag.ContinueOnError)
		if q.Action == "create" {
			f.Func("group", "NetBird group name or ID", func(group string) error { q.Groups = append(q.Groups, group); return nil })
		}
		f.StringVar(&output, "output", q.Name, "New directory for both profiles")
		if err := f.Parse(args[3:]); err != nil {
			return err
		}
		if f.NArg() != 0 || output == "" {
			return errors.New(usage)
		}
		key, err := wgtypes.GeneratePrivateKey()
		if err != nil {
			return err
		}
		secret = key
		q.Public = key.PublicKey().String()
		if err = os.Mkdir(output, 0700); err != nil {
			return err
		}
		defer func() {
			// Rmdir can only remove an empty directory. Never unlink
			// a profile or an existing file in its place.
			_ = syscall.Rmdir(output)
		}()
	case "peer show", "peer revoke", "peer delete", "exit list":
		if len(args) != 3 {
			return errors.New(usage)
		}
		q.Name = args[2]
		if q.Action == "list" {
			q.Action = "show"
		}
	case "exit select":
		if len(args) != 4 {
			return errors.New(usage)
		}
		q.Name = args[2]
		q.Exit = route.NetID(args[3])
	default:
		return errors.New(usage)
	}
	result, err := callAdmin(socket, q)
	if err != nil {
		return err
	}
	if output != "" {
		if result.Enrollment == nil {
			return errors.New("missing enrollment response")
		}
		profiles, err := result.Enrollment.profiles(secret)
		if err != nil {
			return err
		}
		for _, kind := range []string{"Private", "Full"} {
			path := filepath.Join(output, kind+".conf")
			if err := writeNew(path, []byte(profiles[kind])); err != nil {
				return fmt.Errorf("profile write failed, rotate-key for a fresh pair: %w", err)
			}
			fmt.Println(path)
		}
		fmt.Fprintf(os.Stderr, "NetBird IP %s. Choose the Full exit at https://%s/ while connected.\n",
			result.Enrollment.Address.Addr(), result.Enrollment.Portal)
		return nil
	}
	if result.Status == nil && q.Action != "list" {
		fmt.Println("OK")
		return nil
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(result)
}

func writeNew(path string, b []byte) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = file.Write(b)
	return errors.Join(err, file.Close())
}

func callAdmin(socket string, q request) (response, error) {
	var result response
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 120 * time.Second}
	b, err := json.Marshal(q)
	if err != nil {
		return result, err
	}
	res, err := client.Post("http://gateway/admin", "application/json", bytes.NewReader(b))
	if err != nil {
		return result, err
	}
	defer res.Body.Close()
	if err = json.NewDecoder(res.Body).Decode(&result); err != nil {
		return result, err
	}
	if result.Error != "" {
		return result, errors.New(result.Error)
	}
	if res.StatusCode != http.StatusOK {
		return result, errors.New(res.Status)
	}
	return result, nil
}
