package configurer

import (
	"net/netip"
	"testing"
)

// No missing, denied or offline overlay destination may fall through to an
// exit. Disjointness and the total size prove this for the whole IPv4 space.
func TestVirtualDefaultExcludesOverlay(t *testing.T) {
	for bits := 1; bits <= 32; bits++ {
		overlay := netip.PrefixFrom(netip.MustParseAddr("100.107.89.213"), bits).Masked()
		prefixes := outside(overlay)
		total := uint64(1) << (32 - bits)
		for i, p := range prefixes {
			if p.Overlaps(overlay) {
				t.Fatalf("%v overlaps %v", p, overlay)
			}
			for _, other := range prefixes[:i] {
				if p.Overlaps(other) {
					t.Fatalf("%v overlaps %v", p, other)
				}
			}
			total += uint64(1) << (32 - p.Bits())
		}
		if total != 1<<32 {
			t.Fatalf("%v covers %d addresses with its complement", overlay, total)
		}
	}
}
