//go:build linux

package device

import (
	"bytes"
	"strings"
	"testing"

	awgconn "github.com/amnezia-vpn/amneziawg-go/v3/conn"
	awg "github.com/amnezia-vpn/amneziawg-go/v3/device"
	awgtest "github.com/amnezia-vpn/amneziawg-go/v3/tun/tuntest"
	"github.com/stretchr/testify/require"

	pb "github.com/netbirdio/netbird/shared/management/proto"
)

func testAmneziaProfile() *pb.AmneziaProfile {
	return &pb.AmneziaProfile{
		HeaderProtectionKey: bytes.Repeat([]byte{23}, 32),
		Padding:             12, RandomTrailers: true,
		JunkCount: 4, JunkMin: 40, JunkMax: 432,
	}
}

func TestAmneziaSettings(t *testing.T) {
	settings, err := AmneziaSettings(testAmneziaProfile(), 1280)
	require.NoError(t, err)
	dev := awg.NewDevice(awgtest.NewChannelTUN().TUN(), awgconn.NewDefaultBind(), awg.NewLogger(awg.LogLevelSilent, ""))
	t.Cleanup(dev.Close)
	require.NoError(t, dev.IpcSet(settings))
	state, err := dev.IpcGet()
	require.NoError(t, err)
	fields := strings.Split(state, "\n")
	for _, field := range []string{
		"h1=1", "h2=2", "h3=3", "h4=4", "s1=12", "s2=12", "s3=12", "s4=12",
		"header_protection_key=" + strings.Repeat("17", 32), "random_trailers=1", "disable_cookies=0",
		"jc=4", "jmin=40", "jmax=432", "content_padding_addition=10-100",
		"rekey_after_time=100-120", "rekey_timeout=3-7", "reject_after_time=150-180",
		"keepalive_timeout=5-15", "max_handshake_attempts=15-20",
	} {
		require.Contains(t, fields, field)
	}
}

func TestAmneziaInvalidProfile(t *testing.T) {
	_, err := AmneziaSettings(nil, 1280)
	require.Error(t, err)
	for name, modify := range map[string]func(*pb.AmneziaProfile){
		"short key":         func(p *pb.AmneziaProfile) { p.HeaderProtectionKey = p.HeaderProtectionKey[:31] },
		"zero key":          func(p *pb.AmneziaProfile) { clear(p.HeaderProtectionKey) },
		"short nonce":       func(p *pb.AmneziaProfile) { p.Padding = 11 },
		"disabled trailers": func(p *pb.AmneziaProfile) { p.RandomTrailers = false },
		"low junk count":    func(p *pb.AmneziaProfile) { p.JunkCount = 3 },
		"reversed bounds":   func(p *pb.AmneziaProfile) { p.JunkMin = p.JunkMax + 1 },
		"oversized junk":    func(p *pb.AmneziaProfile) { p.JunkMax = 1280 },
	} {
		t.Run(name, func(t *testing.T) {
			p := testAmneziaProfile()
			modify(p)
			_, err := AmneziaSettings(p, 1280)
			require.Error(t, err)
		})
	}
}
