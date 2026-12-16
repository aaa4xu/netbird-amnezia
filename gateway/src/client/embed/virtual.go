package embed

import (
	"github.com/netbirdio/netbird/client/internal/peer"
)

// The gateway stores a stable identity independently of single-use enrollment
// credentials. No daemon config or state files are shared between workers.
func NewVirtual(name, url, key, auth, setup string) (*Client, error) {
	c, err := New(Options{DeviceName: name, ManagementURL: url, PrivateKey: key, DisableIPv6: true, WireguardPort: new(0), LazyConnectionEnabled: new(false)})
	if err != nil {
		return nil, err
	}
	c.config.AuthKey = auth
	if _, err = c.config.AuthSigningKey(); err != nil {
		return nil, err
	}
	c.config.DisableDNS = true
	c.config.DisableFirewall = false
	c.config.ServerSSHAllowed = new(false)
	c.config.RemoteJobsAllowed = new(false)
	c.config.ServerVNCAllowed = new(false)
	c.setupKey = setup
	return c, nil
}

// Snapshot does not block the data plane by probing remote services.
func (c *Client) Snapshot() peer.FullStatus { return c.recorder.GetFullStatus() }
