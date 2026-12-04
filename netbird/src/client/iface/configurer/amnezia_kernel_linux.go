//go:build linux && !android

package configurer

import (
	"fmt"

	awgctrl "github.com/Jipok/wgctrl-go"
	awg "github.com/Jipok/wgctrl-go/wgtypes"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	pb "github.com/netbirdio/netbird/shared/management/proto"
)

// Keep the existing peer lifecycle, AllowedIP mirror and stats cache. Only
// the kernel control client and the initial Management profile differ.
func NewAmneziaKernelConfigurer(name string, p *pb.AmneziaProfile) (*KernelConfigurer, error) {
	client, err := awgctrl.New()
	if err != nil {
		return nil, err
	}
	dev, err := client.Device(name)
	if err != nil {
		client.Close()
		return nil, err
	}
	if dev.Type != awg.LinuxKernel || dev.AmneziaVersion != awg.AWG31 {
		client.Close()
		return nil, fmt.Errorf("%s requires AmneziaWG 3.1, got %s (%s)", name, dev.AmneziaVersion, dev.Type)
	}
	var headers [4]string
	for i, start := range p.HeaderStarts {
		headers[i] = fmt.Sprintf("%d-%d", start, start+255)
	}
	pad := int(p.Padding)
	err = client.ConfigureDevice(name, awg.Config{
		Jc: new(int(p.JunkCount)), Jmin: new(int(p.JunkMin)), Jmax: new(int(p.JunkMax)),
		S1: &pad, S2: &pad, S3: &pad, S4: &pad,
		H1: &headers[0], H2: &headers[1], H3: &headers[2], H4: &headers[3],
		HeaderProtectionKey: (*[32]byte)(p.HeaderProtectionKey), RandomTrailers: &p.RandomTrailers,
	})
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("apply AmneziaWG profile to %s: %w", name, err)
	}
	cfg := newKernelConfigurer(name, func() (wgClient, error) {
		c, err := awgctrl.New()
		return awgKernelClient{c}, err
	})
	cfg.client = awgKernelClient{client}
	return cfg, nil
}

type awgKernelClient struct{ *awgctrl.Client }

func (c awgKernelClient) ConfigureDevice(name string, cfg wgtypes.Config) error {
	out := awg.Config{
		PrivateKey: (*awg.Key)(cfg.PrivateKey), ListenPort: cfg.ListenPort,
		FirewallMark: cfg.FirewallMark, ReplacePeers: cfg.ReplacePeers,
	}
	for _, p := range cfg.Peers {
		out.Peers = append(out.Peers, awg.PeerConfig{
			PublicKey: awg.Key(p.PublicKey), PresharedKey: (*awg.Key)(p.PresharedKey),
			Remove: p.Remove, UpdateOnly: p.UpdateOnly, Endpoint: p.Endpoint,
			PersistentKeepaliveInterval: p.PersistentKeepaliveInterval,
			ReplaceAllowedIPs:           p.ReplaceAllowedIPs, AllowedIPs: p.AllowedIPs,
		})
	}
	return c.Client.ConfigureDevice(name, out)
}

func (c awgKernelClient) Device(name string) (*wgtypes.Device, error) {
	d, err := c.Client.Device(name)
	if err != nil {
		return nil, err
	}
	out := &wgtypes.Device{
		Name: d.Name, Type: wgtypes.LinuxKernel, PublicKey: wgtypes.Key(d.PublicKey),
		ListenPort: d.ListenPort, FirewallMark: d.FirewallMark,
	}
	for _, p := range d.Peers {
		out.Peers = append(out.Peers, wgtypes.Peer{
			PublicKey: wgtypes.Key(p.PublicKey), PresharedKey: wgtypes.Key(p.PresharedKey),
			Endpoint: p.Endpoint, AllowedIPs: p.AllowedIPs,
			PersistentKeepaliveInterval: p.PersistentKeepaliveInterval, LastHandshakeTime: p.LastHandshakeTime,
			ReceiveBytes: p.ReceiveBytes, TransmitBytes: p.TransmitBytes, ProtocolVersion: p.ProtocolVersion,
		})
	}
	return out, nil
}
