//go:build linux

package device

import (
	"errors"
	"fmt"
	"strings"

	pb "github.com/netbirdio/netbird/shared/management/proto"
)

// AmneziaSettings validates the Management profile before opening a privileged interface.
func AmneziaSettings(p *pb.AmneziaProfile, mtu uint16) (string, error) {
	if err := validateAmneziaProfile(p, mtu); err != nil {
		return "", err
	}
	var b strings.Builder
	for i, start := range p.HeaderStarts {
		fmt.Fprintf(&b, "h%d=%d-%d\ns%d=%d\n", i+1, start, start+255, i+1, p.Padding)
	}
	fmt.Fprintf(&b, "header_protection_key=%x\njc=%d\njmin=%d\njmax=%d\nrandom_trailers=%t\n", p.HeaderProtectionKey, p.JunkCount, p.JunkMin, p.JunkMax, p.RandomTrailers)
	return b.String(), nil
}

func validateAmneziaProfile(p *pb.AmneziaProfile, mtu uint16) error {
	if len(p.GetHeaderProtectionKey()) != 32 || len(p.GetHeaderStarts()) != 4 {
		return errors.New("missing or invalid AmneziaWG 3.1 profile")
	}
	if p.Padding < 12 || p.Padding > 64 || p.JunkCount > 12 || p.JunkMin > p.JunkMax || p.JunkMax > uint32(mtu) {
		return errors.New("invalid AmneziaWG padding or junk packet bounds")
	}
	for i, start := range p.HeaderStarts {
		if start < 5 || start > ^uint32(0)-255 {
			return errors.New("invalid AmneziaWG header range")
		}
		for _, previous := range p.HeaderStarts[:i] {
			if start <= previous+255 && previous <= start+255 {
				return errors.New("overlapping AmneziaWG header ranges")
			}
		}
	}
	return nil
}
