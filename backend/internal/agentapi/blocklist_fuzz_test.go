package agentapi

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/registry/netpolicy"
)

// FuzzPlanBlocklist loads one blocklist row, as it is stored, into the plan's
// blocklist. What goes to the agent is a masked prefix, a host name or a
// suffix with a leading dot, and the plan drops the same targets as the
// scheduler's matcher (netpolicy). go test runs the seeds only;
// .github/workflows/fuzz.yml runs the fuzzer on a schedule.
func FuzzPlanBlocklist(f *testing.F) {
	for _, e := range [][2]string{{"cidr", "192.0.2.0/24"}, {"cidr", "2001:db8::/32"}, {"cidr", "::ffff:192.0.2.0/120"}, {"cidr", "192.0.2.7"},
		{"cidr", "::ffff:192.0.2.0/104"}, {"hostname", "web.example.org"}, {"hostname", ".x.example"}, {"domain_suffix", "blocked-operator.org"},
		{"domain_suffix", "..a.org."}, {"asn", "13335"}, {"asn", "as15169"}, {"asn", "12abc"}, {"other", "x"}} {
		f.Add(e[0], e[1], "web.example.org", int64(13335))
	}
	f.Fuzz(func(t *testing.T, kind, value, host string, asn int64) {
		b := &blocklist{hosts: map[string]bool{}, asns: map[int64]bool{}}
		b.add(kind, value)
		for _, w := range b.wire {
			if p, err := netip.ParsePrefix(w); err == nil {
				if p != p.Masked() || p.Addr().Is4In6() || p.String() != w {
					t.Fatalf("row %s %q sends prefix %q", kind, value, w)
				}
				continue
			}
			name := strings.TrimPrefix(w, ".")
			if name == "" || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") || name != strings.ToLower(name) {
				t.Fatalf("row %s %q sends %q", kind, value, w)
			}
		}
		// For rows in the stored form, the plan and the scheduler agree.
		stored, err := netpolicy.NormalizeEntry(kind, value)
		if err != nil || stored != value {
			return
		}
		list, _ := netpolicy.NewBlocklist([]netpolicy.Entry{{Kind: kind, Value: value}})
		h := netpolicy.CanonicalHost(host)
		if _, zoned := netip.ParseAddr(h); zoned == nil && strings.Contains(h, "%") {
			return
		}
		_, want := list.Match(h, asn)
		var a *int64
		if asn > 0 {
			a = &asn
		}
		if got := b.blocks(h, a); got != want {
			t.Fatalf("row %s %q, target %q AS%d: plan blocks %v, scheduler %v", kind, value, h, asn, got, want)
		}
	})
}
