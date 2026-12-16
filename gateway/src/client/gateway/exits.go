package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/netip"
	"os"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/netbirdio/netbird/client/internal/peer"
	"github.com/netbirdio/netbird/client/internal/routemanager"
	"github.com/netbirdio/netbird/route"
)

type exit struct {
	ID        string `json:"id"`
	Selected  bool   `json:"selected"`
	Active    bool   `json:"active"`
	Online    bool   `json:"online"`
	Relayed   bool   `json:"relayed"`
	LatencyMS int64  `json:"latencyMs"`
}

type status struct {
	Name       string       `json:"name"`
	Address    netip.Prefix `json:"address"`
	Management bool         `json:"management"`
	DNS        bool         `json:"dns"`
	RX         uint64       `json:"rx"`
	TX         uint64       `json:"tx"`
	Exits      []exit       `json:"exits"`
}

type exitControl struct {
	mu      sync.Mutex
	manager routemanager.Manager
	path    string
	// nil follows Auto Apply. An empty selection means the chosen route
	// was revoked: no implicit reassignment to a different public IP.
	choice   *route.NetID
	online   atomic.Bool
	updating bool
}

func (c *exitControl) load(path string) error {
	c.path = path
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var id route.NetID
	if err = json.Unmarshal(b, &id); err != nil {
		return err
	}
	c.choice = &id
	return nil
}

func (c *exitControl) store(id route.NetID) error {
	b, err := json.Marshal(id)
	if err != nil {
		return err
	}
	if err = os.WriteFile(c.path+".tmp", b, 0600); err != nil {
		return err
	}
	if err = os.Rename(c.path+".tmp", c.path); err != nil {
		return err
	}
	c.choice = &id
	return nil
}

func (c *exitControl) changing() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.online.Store(false)
	c.updating = true
}

func (c *exitControl) reconcile(m routemanager.Manager) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.manager = m
	c.updating = false
	available := m.GetClientRoutesWithNetID()
	if c.choice == nil {
		// Remember an automatically selected exit too, so its removal cannot
		// silently cause a different exit to be used.
		for id := range available {
			if m.GetRouteSelector().IsSelected(id) {
				if err := c.store(id); err != nil {
					log.Printf("remember auto exit: %v", err)
				}
				break
			}
		}
		return
	}
	id := *c.choice
	if _, ok := available[id]; id == "" || !ok {
		m.DeselectAllRoutes()
		if id != "" {
			if err := c.store(""); err != nil {
				log.Printf("clear exit: %v", err)
			}
		}
		return
	}
	if !m.GetRouteSelector().IsSelected(id) {
		if err := m.SelectRoutes([]route.NetID{id}, true); err != nil {
			log.Printf("restore exit: %v", err)
		}
	}
}

func (c *exitControl) choose(id route.NetID) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.updating || c.manager == nil {
		return errors.New("network map unavailable")
	}
	routes := c.manager.GetClientRoutesWithNetID()[id]
	if id == "" || len(routes) == 0 || !route.IsV4DefaultRoute(routes[0].Network) {
		return errors.New("exit not assigned to this peer")
	}
	c.online.Store(false)
	if err := c.manager.SelectRoutes([]route.NetID{id}, true); err != nil {
		return err
	}
	if err := c.store(id); err != nil {
		c.manager.DeselectAllRoutes()
		return fmt.Errorf("save exit selection: %w", err)
	}
	return nil
}

func (c *exitControl) snapshot(peers []peer.State) []exit {
	c.mu.Lock()
	defer c.mu.Unlock()
	items := []exit{}
	if c.updating || c.manager == nil {
		return items
	}
	states := make(map[string]peer.State, len(peers))
	for _, p := range peers {
		states[p.PubKey] = p
	}
	active := c.manager.GetActiveClientRoutes()
	usable := false
	for id, routes := range c.manager.GetClientRoutesWithNetID() {
		x := exit{ID: string(id), Selected: c.manager.GetRouteSelector().IsSelected(id)}
		if c.choice != nil && *c.choice != id {
			x.Selected = false
		}
		for _, r := range routes {
			p, ok := states[r.Peer]
			if !ok || p.ConnStatus != peer.StatusConnected {
				continue
			}
			_, installed := p.GetRoutes()[r.Network.String()]
			carries := installed && x.Selected && len(active[r.GetHAUniqueID()]) > 0
			if x.Online && !carries {
				continue
			}
			x.Online = true
			x.Relayed = p.Relayed
			x.LatencyMS = p.Latency.Milliseconds()
			x.Active = carries
			usable = usable || carries
		}
		items = append(items, x)
	}
	c.online.Store(usable)
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return items
}
