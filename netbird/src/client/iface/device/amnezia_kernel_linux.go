//go:build linux && !android

package device

import (
	"errors"
	"fmt"

	"github.com/vishvananda/netlink"

	"github.com/netbirdio/netbird/client/iface/configurer"
	pb "github.com/netbirdio/netbird/shared/management/proto"
)

type AmneziaKernelDevice struct {
	*TunKernelDevice
	profile *pb.AmneziaProfile
}

func NewAmneziaKernelDevice(base *TunKernelDevice, profile *pb.AmneziaProfile) *AmneziaKernelDevice {
	return &AmneziaKernelDevice{TunKernelDevice: base, profile: profile}
}

func (t *AmneziaKernelDevice) Create() (_ WGConfigurer, err error) {
	if t.link != nil {
		return nil, errors.New("AmneziaWG kernel device already created")
	}

	if err := validateAmneziaProfile(t.profile, t.mtu); err != nil {
		return nil, err
	}

	// Recover a link left behind by a crashed daemon without removing an
	// unrelated interface with the configured name.
	const owner = "netbird-amnezia"
	old, err := netlink.LinkByName(t.name)
	var missing netlink.LinkNotFoundError
	switch {
	case err == nil:
		if old.Type() != "amneziawg" || old.Attrs().Alias != owner {
			return nil, fmt.Errorf("interface %s already exists and is not a NetBird AmneziaWG link", t.name)
		}
		if err := netlink.LinkDel(old); err != nil {
			return nil, err
		}
	case !errors.As(err, &missing):
		return nil, err
	}

	attrs := netlink.NewLinkAttrs()
	attrs.Name = t.name
	attrs.Alias = owner
	attrs.MTU = int(t.mtu)
	link := &netlink.GenericLink{LinkAttrs: attrs, LinkType: "amneziawg"}
	if err := netlink.LinkAdd(link); err != nil {
		return nil, fmt.Errorf("create %s: load the AmneziaWG 3.1 kernel module: %w", t.name, err)
	}
	// LinkDel resolves an unset index by name. Never let a later Close
	// accidentally target a replacement interface with the same name.
	if link.Attrs().Index == 0 {
		return nil, fmt.Errorf("missing index for new AmneziaWG interface %s", t.name)
	}
	t.link = &wgLink{attrs: link.Attrs()}
	defer func() {
		if err != nil {
			err = errors.Join(err, t.Close())
		}
	}()
	cfg, err := configurer.NewAmneziaKernelConfigurer(t.name, t.profile)
	if err != nil {
		return nil, err
	}
	t.configurer = cfg
	if err := cfg.ConfigureInterface(t.key, t.wgPort); err != nil {
		return nil, err
	}
	if err := t.assignAddr(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (t *AmneziaKernelDevice) Close() error {
	err := t.TunKernelDevice.Close()
	t.link = nil
	return err
}
