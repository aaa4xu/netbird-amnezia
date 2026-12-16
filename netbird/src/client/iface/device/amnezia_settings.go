//go:build linux

package device

import (
	"errors"
	"fmt"
	"strings"

	awg "github.com/Jipok/wgctrl-go/wgtypes"
	pb "github.com/netbirdio/netbird/shared/management/proto"
)

// amneziaConfig builds the same settings for kernel netlink and userspace UAPI.
func amneziaConfig(p *pb.AmneziaProfile, mtu uint16) (awg.Config, error) {
	if len(p.GetHeaderProtectionKey()) != 32 || [32]byte(p.HeaderProtectionKey) == [32]byte{} {
		return awg.Config{}, errors.New("missing or invalid AmneziaWG header protection key")
	}
	if !p.RandomTrailers || p.Padding < 12 || p.Padding > 64 {
		return awg.Config{}, errors.New("invalid AmneziaWG trailers or padding")
	}
	if p.JunkCount < 4 || p.JunkCount > 12 || p.JunkMin == 0 || p.JunkMin > p.JunkMax || p.JunkMax >= uint32(mtu) {
		return awg.Config{}, errors.New("invalid AmneziaWG junk packet bounds")
	}

	// Header protection hides the standard message types. All four prefixes
	// use the same length and have room for the 12-byte nonce.
	pad := int(p.Padding)
	return awg.Config{
		HeaderProtectionKey: (*[32]byte)(p.HeaderProtectionKey),
		H1:                  new("1"), H2: new("2"), H3: new("3"), H4: new("4"),
		S1: &pad, S2: &pad, S3: &pad, S4: &pad,
		Jc: new(int(p.JunkCount)), Jmin: new(int(p.JunkMin)), Jmax: new(int(p.JunkMax)),
		RandomTrailers: &p.RandomTrailers,
		// Match wgctrl-go's AWG 3.1 ranges, retaining cookie flood protection.
		ContentPaddingAddition: &awg.UintRange{Lo: 10, Hi: 100},
		RekeyAfterTime:         &awg.UintRange{Lo: 100, Hi: 120},
		RekeyTimeout:           &awg.UintRange{Lo: 3, Hi: 7},
		RejectAfterTime:        &awg.UintRange{Lo: 150, Hi: 180},
		KeepaliveTimeout:       &awg.UintRange{Lo: 5, Hi: 15},
		MaxHandshakeAttempts:   &awg.UintRange{Lo: 15, Hi: 20},
	}, nil
}

// AmneziaSettings renders the validated device configuration for amneziawg-go.
func AmneziaSettings(p *pb.AmneziaProfile, mtu uint16) (string, error) {
	c, err := amneziaConfig(p, mtu)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "header_protection_key=%x\n", *c.HeaderProtectionKey)
	fmt.Fprintf(&b, "h1=%s\nh2=%s\nh3=%s\nh4=%s\n", *c.H1, *c.H2, *c.H3, *c.H4)
	fmt.Fprintf(&b, "s1=%d\ns2=%d\ns3=%d\ns4=%d\n", *c.S1, *c.S2, *c.S3, *c.S4)
	fmt.Fprintf(&b, "jc=%d\njmin=%d\njmax=%d\n", *c.Jc, *c.Jmin, *c.Jmax)
	fmt.Fprintf(&b, "random_trailers=%t\ncontent_padding_addition=%s\n", *c.RandomTrailers, c.ContentPaddingAddition)
	fmt.Fprintf(&b, "rekey_after_time=%s\nrekey_timeout=%s\nreject_after_time=%s\n", c.RekeyAfterTime, c.RekeyTimeout, c.RejectAfterTime)
	fmt.Fprintf(&b, "keepalive_timeout=%s\nmax_handshake_attempts=%s\n", c.KeepaliveTimeout, c.MaxHandshakeAttempts)
	return b.String(), nil
}
