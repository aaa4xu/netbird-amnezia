package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"github.com/netbirdio/netbird/route"
	"github.com/netbirdio/netbird/shared/management/client/rest"
	"github.com/netbirdio/netbird/shared/management/http/api"
)

type config struct {
	StateDir, ManagementURL, Endpoint, TokenFile, Socket string
	Port                                                 int
	Services                                             serviceConfig
}

type gateway struct {
	ctx      context.Context
	config   config
	db       *store
	keys     listenerKeys
	listener *ingress
	mgmt     *rest.Client
	mu       sync.Mutex
	peers    map[string]registration
	workers  map[string]*instance
	pending  map[string]bool
}

type request struct {
	Action, Name, Public string
	Groups               []string
	Exit                 route.NetID
}

type record struct {
	Name    string       `json:"name"`
	ID      string       `json:"id"`
	Address netip.Prefix `json:"address"`
	Revoked bool         `json:"revoked"`
}

type response struct {
	Peers      []record    `json:"peers,omitempty"`
	Status     *status     `json:"status,omitempty"`
	Enrollment *enrollment `json:"enrollment,omitempty"`
	Error      string      `json:"error,omitempty"`
}

var peerLabel = regexp.MustCompile("^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$")

func validName(s string) bool { return peerLabel.MatchString(s) }

func (g *gateway) setup(ctx context.Context, name string, groups []string) (*api.SetupKeyClear, error) {
	ids := []string{}
	if len(groups) > 0 {
		all, err := g.mgmt.Groups.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, group := range groups {
			var id string
			for _, v := range all {
				if v.Name != group && v.Id != group {
					continue
				}
				if id != "" {
					return nil, fmt.Errorf("ambiguous group %q, specify ID", group)
				}
				id = v.Id
			}
			if id == "" {
				return nil, fmt.Errorf("unknown group %q", group)
			}
			ids = append(ids, id)
		}
	}
	return g.mgmt.SetupKeys.Create(ctx, api.PostApiSetupKeysJSONRequestBody{Name: "virtual-" + name, AutoGroups: ids, Type: "one-off", UsageLimit: 1, ExpiresIn: 600})
}

func (g *gateway) create(ctx context.Context, q request, public wgtypes.Key) (response, error) {
	setup, err := g.setup(ctx, q.Name, q.Groups)
	if err != nil {
		return response{}, fmt.Errorf("create one-off setup key: %w", err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if err := g.mgmt.SetupKeys.Delete(cleanup, setup.Id); err != nil && !rest.IsNotFound(err) {
			log.Printf("remove one-off key: %v", err)
		}
	}()
	r, err := g.db.prepare(q.Name, public, setup.AutoGroups)
	if err != nil {
		return response{}, fmt.Errorf("prepare enrollment: %w", err)
	}
	spec := g.spec(r)
	spec.Setup = setup.Key
	proc, addr, err := spawn(g.ctx, spec)
	if err != nil {
		return response{}, fmt.Errorf("register virtual peer: %w", err)
	}
	defer func() {
		if proc != nil {
			proc.stop()
		}
	}()
	r.Prefix = addr
	ip := addr.Addr().String()
	list, err := g.mgmt.Peers.List(ctx, rest.PeerIPFilter(ip))
	if err != nil {
		return response{}, err
	}
	for _, candidate := range list {
		if candidate.Ip == ip && strings.EqualFold(candidate.Hostname, r.Name) {
			r.ID = candidate.Id
			break
		}
	}
	if r.ID == "" {
		return response{}, fmt.Errorf("cannot verify Management ID for %s (%s)", q.Name, ip)
	}
	if err = g.db.add(r); err != nil {
		return response{}, fmt.Errorf("save enrollment, retry create with the same name and groups: %w", err)
	}
	g.mu.Lock()
	g.peers[q.Name] = r
	g.workers[q.Name] = g.supervise(r, proc)
	proc = nil
	g.mu.Unlock()
	return g.issued(r), nil
}

func (g *gateway) issued(r registration) response {
	e := g.keys.enrollment(r.Prefix, g.config.Endpoint, g.config.Services.Portal)
	return response{Enrollment: &e}
}

func (g *gateway) do(ctx context.Context, q request) (response, error) {
	if q.Action == "list" {
		g.mu.Lock()
		defer g.mu.Unlock()
		result := response{}
		for _, r := range g.peers {
			result.Peers = append(result.Peers, record{r.Name, r.ID, r.Prefix, r.Revoked})
		}
		sort.Slice(result.Peers, func(i, j int) bool { return result.Peers[i].Name < result.Peers[j].Name })
		return result, nil
	}
	if !validName(q.Name) {
		return response{}, errors.New("expected a DNS label as device name")
	}
	g.mu.Lock()
	if g.pending[q.Name] {
		g.mu.Unlock()
		return response{}, errors.New("another operation on this device is in progress")
	}
	g.pending[q.Name] = true
	r, found := g.peers[q.Name]
	p := g.workers[q.Name]
	g.mu.Unlock()
	defer func() { g.mu.Lock(); delete(g.pending, q.Name); g.mu.Unlock() }()
	if found && q.Action == "create" {
		return response{}, errors.New("device already registered")
	}
	if !found && q.Action != "create" {
		return response{}, errors.New("unknown device")
	}
	switch q.Action {
	case "show", "select":
		if p == nil {
			return response{}, errors.New("device revoked")
		}
		if q.Action == "select" && q.Exit == "" {
			return response{}, errors.New("missing exit ID")
		}
		if q.Action == "show" {
			q.Exit = ""
		}
		s, err := p.query(q.Exit)
		if err != nil {
			return response{}, err
		}
		return response{Status: &s}, nil
	case "create", "rotate-key":
		key, err := wgtypes.ParseKey(q.Public)
		if err != nil || key == (wgtypes.Key{}) || key == g.keys.Secret.PublicKey() {
			return response{}, errors.New("invalid AWG public key")
		}
		if q.Action == "create" {
			return g.create(ctx, q, key)
		}
		if err := g.db.rotate(q.Name, key); err != nil {
			return response{}, err
		}
		if p != nil {
			p.stop()
		}
		r.Public = key
		r.Revoked = false
		g.mu.Lock()
		g.peers[q.Name] = r
		g.workers[q.Name] = g.supervise(r, nil)
		g.mu.Unlock()
		return g.issued(r), nil
	case "revoke", "delete":
		if err := g.db.revoke(q.Name); err != nil {
			return response{}, err
		}
		if p != nil {
			p.stop()
		}
		r.Revoked = true
		g.mu.Lock()
		delete(g.workers, q.Name)
		g.peers[q.Name] = r
		g.mu.Unlock()
		if q.Action == "delete" {
			if err := g.mgmt.Peers.Delete(ctx, r.ID); err != nil && !rest.IsNotFound(err) {
				return response{}, fmt.Errorf("access revoked, retry Management deletion: %w", err)
			}
			if err := os.Remove(g.spec(r).SelectionFile); err != nil && !errors.Is(err, os.ErrNotExist) {
				return response{}, err
			}
			if err := g.db.remove(q.Name); err != nil {
				return response{}, err
			}
			g.mu.Lock()
			delete(g.peers, q.Name)
			g.mu.Unlock()
		}
		return response{}, nil
	default:
		return response{}, errors.New("unknown command")
	}
}

func (g *gateway) admin(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" || r.URL.Path != "/admin" {
		http.NotFound(w, r)
		return
	}
	var q request
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&q); err != nil || dec.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid command", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 100*time.Second)
	defer cancel()
	res, err := g.do(ctx, q)
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		res = response{Error: err.Error()}
		w.WriteHeader(http.StatusBadRequest)
	}
	_ = json.NewEncoder(w).Encode(res)
}

func serve(ctx context.Context, c config) error {
	token, err := os.ReadFile(c.TokenFile)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(token)) == "" {
		return errors.New("empty Management token")
	}
	if err = os.MkdirAll(c.StateDir, 0700); err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(c.Socket), 0700); err != nil {
		return err
	}
	l, err := adminSocket(c.Socket)
	if err != nil {
		return err
	}
	defer l.Close()
	db, keys, err := openStore(c.StateDir, c.ManagementURL)
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.load()
	if err != nil {
		return err
	}
	ingress, err := listenAWG(keys, c.Port)
	if err != nil {
		return err
	}
	defer ingress.device.Close()
	root, cancel := context.WithCancel(ctx)
	client := rest.NewWithOptions(
		rest.WithManagementURL(c.ManagementURL),
		rest.WithPAT(strings.TrimSpace(string(token))),
		rest.WithHttpClient(&http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}),
	)
	g := &gateway{
		ctx: root, config: c, db: db, keys: keys, listener: ingress, mgmt: client,
		peers: make(map[string]registration), workers: make(map[string]*instance), pending: make(map[string]bool),
	}
	for _, r := range rows {
		g.peers[r.Name] = r
		if !r.Revoked {
			g.workers[r.Name] = g.supervise(r, nil)
		}
	}
	httpd := &http.Server{Handler: http.HandlerFunc(g.admin), ReadTimeout: 10 * time.Second, WriteTimeout: 120 * time.Second, IdleTimeout: 10 * time.Second}
	log.Printf("gateway ready: UDP %d, portal https://%s, %d devices", c.Port, c.Services.Portal, len(rows))
	stop := context.AfterFunc(root, func() { l.Close() })
	err = httpd.Serve(l)
	cancel()
	stop()
	_ = httpd.Shutdown(context.Background())
	for _, i := range g.workers {
		i.stop()
	}
	if errors.Is(err, net.ErrClosed) || errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func adminSocket(path string) (net.Listener, error) {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("admin socket path already exists")
		}
		conn, err := net.DialTimeout("unix", path, time.Second)
		if err == nil {
			conn.Close()
			return nil, errors.New("gateway already running")
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			return nil, fmt.Errorf("check existing admin socket: %w", err)
		}
		if err = os.Remove(path); err != nil {
			return nil, err
		}
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}
