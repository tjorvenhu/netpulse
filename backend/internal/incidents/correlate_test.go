package incidents

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
)

const (
	minor         = anomaly.SeverityMinor
	informational = anomaly.SeverityInformational
)

func TestCorrelateRules(t *testing.T) {
	f := newFix()
	quad9, cloudflare, google := f.id("quad9-dns"), f.id("cloudflare-dns"), f.id("google-dns")
	allDown := func(skip ...string) []anomaly.Anomaly {
		var out []anomaly.Anomaly
	next:
		for _, tg := range f.w.Targets {
			for _, s := range skip {
				if tg.Slug == s {
					continue next
				}
			}
			out = append(out, f.targetDown(tg.Slug, tg.Types[0], minor))
		}
		return out
	}

	tests := []struct {
		name  string
		anoms []anomaly.Anomaly
		open  []string
		cfg   func(c *Config)
		want  []string
	}{
		{name: "no anomalies"},
		{name: "closed and dismissed anomalies are ignored", anoms: []anomaly.Anomaly{
			f.targetDown("quad9-dns", "dns", minor, closed(at(4), anomaly.CloseRecovered)),
			f.targetDown("cloudflare-dns", "dns", minor, func(a *anomaly.Anomaly) { a.Status = "dismissed" }),
		}},
		{name: "target", anoms: []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", minor)},
			want: []string{"target:quad9-dns|target|target|dns_resolver_outage|target_category|p1|c0|targets=quad9-dns"}},
		{name: "several anomalies of one target form one group", anoms: []anomaly.Anomaly{
			f.targetDown("quad9-dns", "dns", minor), f.targetLatency("quad9-dns", "dns", minor, 14, 30)},
			want: []string{"target:quad9-dns|target|target|dns_resolver_outage|target_category|p2|c0|targets=quad9-dns"}},
		{name: "an informational target anomaly carries nothing", anoms: []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", informational)}},
		{name: "node, category, global and coverage anomalies are never part of an incident", anoms: []anomaly.Anomaly{
			anom(anomaly.FamilyNode, anomaly.KindNodeFailure, anomaly.ScopeNode, f.w.Nodes[0].ID.String(), anomaly.SeverityMajor),
			anom(anomaly.FamilyAvailability, anomaly.KindSuccessRateDrop, anomaly.ScopeCategory, "dns_resolver", anomaly.SeverityMajor),
			anom(anomaly.FamilyAvailability, anomaly.KindSuccessRateDrop, anomaly.ScopeGlobal, "all", anomaly.SeverityMajor),
			anom(anomaly.FamilyCoverage, anomaly.KindCoverageDrop, anomaly.ScopeTarget, quad9.String(), anomaly.SeverityMajor),
			anom(anomaly.FamilyDropout, anomaly.KindNodeDropout, anomaly.ScopeTarget, quad9.String(), anomaly.SeverityMajor),
		}},
		{name: "platform next to a target group", anoms: []anomaly.Anomaly{
			f.targetDown("quad9-dns", "dns", minor), platformAnom("derived", "ingest_lag")},
			want: []string{"platform|platform|platform|measurement_infrastructure|platform|p1|c0",
				"target:quad9-dns|target|target|dns_resolver_outage|target_category|p1|c0|targets=quad9-dns"}},

		{name: "observer asn: pooled anomaly of severity minor", anoms: []anomaly.Anomaly{observerASN(3320, minor)},
			want: []string{"asn:3320|observer_asn|observer|isp_outage|observer_asn|p1|c0|asn=3320"}},
		{name: "observer asn: a pooled informational anomaly is not enough", anoms: []anomaly.Anomaly{observerASN(3320, informational)}},
		{name: "observer asn: three distinct targets", anoms: []anomaly.Anomaly{
			observerASN(3320, informational, forTarget(quad9)), observerASN(3320, informational, forTarget(cloudflare)),
			observerASN(3320, informational, forTarget(google))},
			want: []string{"asn:3320|observer_asn|observer|isp_outage|observer_asn|p3|c0|related=cloudflare-dns,google-dns,quad9-dns|asn=3320"}},
		{name: "observer asn: two distinct targets are not enough", anoms: []anomaly.Anomaly{
			observerASN(3320, informational, forTarget(quad9)), observerASN(3320, informational, forTarget(cloudflare)),
			observerASN(3320, informational, forTarget(cloudflare), ofType("dns"))}},
		{name: "observer asn: two targets are enough when the setting says so", cfg: func(c *Config) { c.ObserverMinTargets = 2 },
			anoms: []anomaly.Anomaly{
				observerASN(3320, informational, forTarget(quad9)), observerASN(3320, informational, forTarget(cloudflare))},
			want: []string{"asn:3320|observer_asn|observer|isp_outage|observer_asn|p2|c0|related=cloudflare-dns,quad9-dns|asn=3320"}},
		{name: "observer asn: sticky while the incident is open", open: []string{"asn:3320"},
			anoms: []anomaly.Anomaly{observerASN(3320, informational, forTarget(quad9))},
			want:  []string{"asn:3320|observer_asn|observer|isp_outage|observer_asn|p1|c0|related=quad9-dns|asn=3320"}},
		{name: "observer asn: sticky does not apply to another network", open: []string{"asn:3209"},
			anoms: []anomaly.Anomaly{observerASN(3320, informational, forTarget(quad9))}},
		{name: "observer asn: failing targets come from the pooled anomaly", anoms: []anomaly.Anomaly{
			observerASN(3320, minor, failingTargets(3, quad9, cloudflare, google))},
			want: []string{"asn:3320|observer_asn|observer|isp_outage|observer_asn|p1|c0|related=cloudflare-dns,google-dns,quad9-dns|asn=3320"}},
		{name: "observer asn: only latency", anoms: []anomaly.Anomaly{
			anom(anomaly.FamilyLatency, anomaly.KindLatencyShift, anomaly.ScopeASN, "3320", minor)},
			want: []string{"asn:3320|observer_asn|observer|elevated_latency|observer_asn|p1|c0|asn=3320"}},
		{name: "observer asn: only loss", anoms: []anomaly.Anomaly{
			anom(anomaly.FamilyLoss, anomaly.KindLoss, anomaly.ScopeASN, "3320", minor)},
			want: []string{"asn:3320|observer_asn|observer|packet_loss|observer_asn|p1|c0|asn=3320"}},
		{name: "observer asn: dropout", anoms: []anomaly.Anomaly{dropout(anomaly.ScopeASN, "3320", 4, 5)},
			want: []string{"asn:3320|observer_asn|observer|isp_outage|observer_asn|p1|c0|asn=3320"}},
		{name: "observer country: pooled anomaly of severity minor", anoms: []anomaly.Anomaly{observerCountry("DE", minor)},
			want: []string{"country:DE|observer_country|observer|regional_internet_outage|observer_country|p1|c0|country=DE"}},
		{name: "observer country: three distinct targets", anoms: []anomaly.Anomaly{
			observerCountry("DE", informational, forTarget(quad9)), observerCountry("DE", informational, forTarget(cloudflare)),
			observerCountry("DE", informational, forTarget(google))},
			want: []string{"country:DE|observer_country|observer|regional_internet_outage|observer_country|p3|c0|related=cloudflare-dns,google-dns,quad9-dns|country=DE"}},
		{name: "observer country: sticky", open: []string{"country:DE"},
			anoms: []anomaly.Anomaly{observerCountry("DE", informational)},
			want:  []string{"country:DE|observer_country|observer|regional_internet_outage|observer_country|p1|c0|country=DE"}},
		{name: "observer country: only latency", anoms: []anomaly.Anomaly{
			anom(anomaly.FamilyLatency, anomaly.KindLatencyShift, anomaly.ScopeCountry, "DE", minor)},
			want: []string{"country:DE|observer_country|observer|elevated_latency|observer_country|p1|c0|country=DE"}},
		{name: "observer country: dropout", anoms: []anomaly.Anomaly{dropout(anomaly.ScopeCountry, "DE", 8, 12)},
			want: []string{"country:DE|observer_country|observer|regional_internet_outage|observer_country|p1|c0|country=DE"}},
		{name: "a network and its country are two groups", anoms: []anomaly.Anomaly{observerCountry("DE", minor), observerASN(3320, minor)},
			want: []string{"asn:3320|observer_asn|observer|isp_outage|observer_asn|p1|c0|asn=3320",
				"country:DE|observer_country|observer|regional_internet_outage|observer_country|p1|c0|country=DE"}},

		{name: "provider: two of three targets", anoms: []anomaly.Anomaly{
			f.targetDown("examplecloud-eu", "http", minor), f.targetDown("examplecloud-us", "http", minor)},
			want: []string{"provider:examplecloud|provider|target|cloud_region_outage|target_category|p2|c0|targets=examplecloud-eu,examplecloud-us" +
				"|absorbs=target:examplecloud-eu,target:examplecloud-us|provider=examplecloud"}},
		{name: "provider: one of three targets stays a target group", anoms: []anomaly.Anomaly{f.targetDown("examplecloud-eu", "http", minor)},
			want: []string{"target:examplecloud-eu|target|target|cloud_region_outage|target_category|p1|c0|targets=examplecloud-eu"}},
		{name: "provider: share of the monitored targets", cfg: func(c *Config) { c.ProviderMinShare = 0.7 }, anoms: []anomaly.Anomaly{
			f.targetDown("examplecloud-eu", "http", minor), f.targetDown("examplecloud-us", "http", minor)},
			want: []string{"target:examplecloud-eu|target|target|cloud_region_outage|target_category|p1|c0|targets=examplecloud-eu",
				"target:examplecloud-us|target|target|cloud_region_outage|target_category|p1|c0|targets=examplecloud-us"}},
		{name: "provider: the only target of a provider stays a target group", anoms: []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", minor)},
			want: []string{"target:quad9-dns|target|target|dns_resolver_outage|target_category|p1|c0|targets=quad9-dns"}},
		{name: "provider: an open provider anomaly", anoms: []anomaly.Anomaly{providerDown("examplecloud", minor)},
			want: []string{"provider:examplecloud|provider|target|cloud_region_outage|target_category|p1|c0|provider=examplecloud"}},
		{name: "provider: an informational provider anomaly is not enough", anoms: []anomaly.Anomaly{providerDown("examplecloud", informational)}},
		{name: "provider: the provider anomaly absorbs the target group", anoms: []anomaly.Anomaly{
			providerDown("examplecloud", minor), f.targetDown("examplecloud-ap", "http", minor)},
			want: []string{"provider:examplecloud|provider|target|cloud_region_outage|target_category|p2|c0|targets=examplecloud-ap" +
				"|absorbs=target:examplecloud-ap|provider=examplecloud"}},
		{name: "provider: sticky while the incident is open", open: []string{"provider:examplecloud"},
			anoms: []anomaly.Anomaly{f.targetDown("examplecloud-eu", "http", minor)},
			want: []string{"provider:examplecloud|provider|target|cloud_region_outage|target_category|p1|c0|targets=examplecloud-eu" +
				"|absorbs=target:examplecloud-eu|provider=examplecloud"}},
		{name: "provider: sticky needs an anomaly", open: []string{"provider:examplecloud"}},

		{name: "global: every monitored target", anoms: allDown(),
			want: []string{"global|global|target|global_internet_outage|global|p10|c0" +
				"|targets=cloudflare-dns,example-games,example-shop,examplecdn-edge,examplecloud-ap,examplecloud-eu,examplecloud-us,google-dns,quad9-dns,reference-anchor" +
				"|absorbs=provider:examplecloud,target:cloudflare-dns,target:example-games,target:example-shop,target:examplecdn-edge," +
				"target:examplecloud-ap,target:examplecloud-eu,target:examplecloud-us,target:google-dns,target:quad9-dns,target:reference-anchor"}},
		{name: "global: nine targets are not ten", anoms: allDown("reference-anchor"),
			want: []string{
				"provider:examplecloud|provider|target|cloud_region_outage|target_category|p3|c0|targets=examplecloud-ap,examplecloud-eu,examplecloud-us" +
					"|absorbs=target:examplecloud-ap,target:examplecloud-eu,target:examplecloud-us|provider=examplecloud",
				"target:cloudflare-dns|target|target|dns_resolver_outage|target_category|p1|c0|targets=cloudflare-dns",
				"target:example-games|target|target|service_outage|target_category|p1|c0|targets=example-games",
				"target:example-shop|target|target|service_outage|target_category|p1|c0|targets=example-shop",
				"target:examplecdn-edge|target|target|cdn_degradation|target_category|p1|c0|targets=examplecdn-edge",
				"target:google-dns|target|target|dns_resolver_outage|target_category|p1|c0|targets=google-dns",
				"target:quad9-dns|target|target|dns_resolver_outage|target_category|p1|c0|targets=quad9-dns"}},
		{name: "global: share of all monitored targets", cfg: func(c *Config) { c.GlobalMinTargets = 3 }, anoms: []anomaly.Anomaly{
			f.targetDown("quad9-dns", "dns", minor), f.targetDown("cloudflare-dns", "dns", minor), f.targetDown("google-dns", "dns", minor)},
			want: []string{"target:cloudflare-dns|target|target|dns_resolver_outage|target_category|p1|c0|targets=cloudflare-dns",
				"target:google-dns|target|target|dns_resolver_outage|target_category|p1|c0|targets=google-dns",
				"target:quad9-dns|target|target|dns_resolver_outage|target_category|p1|c0|targets=quad9-dns"}},
		{name: "global: three targets of three providers with lowered settings",
			cfg: func(c *Config) { c.GlobalMinTargets, c.GlobalMinShare = 3, 0.3 }, anoms: []anomaly.Anomaly{
				f.targetDown("quad9-dns", "dns", minor), f.targetDown("cloudflare-dns", "dns", minor), f.targetDown("google-dns", "dns", minor)},
			want: []string{"global|global|target|global_internet_outage|global|p3|c0|targets=cloudflare-dns,google-dns,quad9-dns" +
				"|absorbs=target:cloudflare-dns,target:google-dns,target:quad9-dns"}},
		{name: "global: three targets of one provider are not global",
			cfg: func(c *Config) { c.GlobalMinTargets, c.GlobalMinShare = 3, 0.3 }, anoms: []anomaly.Anomaly{
				f.targetDown("examplecloud-eu", "http", minor), f.targetDown("examplecloud-us", "http", minor), f.targetDown("examplecloud-ap", "http", minor)},
			want: []string{"provider:examplecloud|provider|target|cloud_region_outage|target_category|p3|c0|targets=examplecloud-ap,examplecloud-eu,examplecloud-us" +
				"|absorbs=target:examplecloud-ap,target:examplecloud-eu,target:examplecloud-us|provider=examplecloud"}},
		{name: "global: sticky while the incident is open", open: []string{"global"}, anoms: []anomaly.Anomaly{
			f.targetDown("quad9-dns", "dns", minor), f.targetDown("examplecloud-eu", "http", minor), f.targetDown("examplecloud-us", "http", minor)},
			want: []string{"global|global|target|global_internet_outage|global|p3|c0|targets=examplecloud-eu,examplecloud-us,quad9-dns" +
				"|absorbs=provider:examplecloud,target:examplecloud-eu,target:examplecloud-us,target:quad9-dns"}},
		{name: "global: sticky needs a target side group", open: []string{"global"}, anoms: []anomaly.Anomaly{observerASN(3320, minor)},
			want: []string{"asn:3320|observer_asn|observer|isp_outage|observer_asn|p1|c0|asn=3320"}},
		{name: "global does not absorb the observer side", open: []string{"global"}, anoms: []anomaly.Anomaly{
			observerASN(3320, minor), f.targetDown("quad9-dns", "dns", minor)},
			want: []string{"asn:3320|observer_asn|observer|isp_outage|observer_asn|p1|c0|asn=3320",
				"global|global|target|global_internet_outage|global|p1|c0|targets=quad9-dns|absorbs=target:quad9-dns"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultConfig()
			if tt.cfg != nil {
				tt.cfg(&cfg)
			}
			var open []OpenKey
			for _, k := range tt.open {
				open = append(open, OpenKey{Key: k})
			}
			// Groups are ordered by the key with the target UUID in it. The
			// order itself is checked in TestCorrelateIsDeterministic.
			got := f.describeAll(Correlate(tt.anoms, f.wc, open, cfg))
			sort.Strings(got)
			if !reflect.DeepEqual(got, tt.want) && (len(got) > 0 || len(tt.want) > 0) {
				t.Errorf("groups:\n got  %s\n want %s", strings.Join(got, "\n      "), strings.Join(tt.want, "\n      "))
			}
		})
	}
}

// The order of the anomalies must not change the result: keys, absorbed keys
// and the anomalies inside a group are sorted.
func TestCorrelateIsDeterministic(t *testing.T) {
	f := newFix()
	var anoms []anomaly.Anomaly
	for i, tg := range f.w.Targets {
		anoms = append(anoms, f.targetDown(tg.Slug, tg.Types[0], minor, detected(at(5+i%3))))
	}
	anoms = append(anoms, observerASN(3320, minor), observerCountry("DE", minor), platformAnom("derived", "ingest_lag"),
		statusPage("quad9", "Quad9", "Resolver issues", "investigating", ""))
	cfg := DefaultConfig()
	want := Correlate(anoms, f.wc, nil, cfg)
	if !sort.SliceIsSorted(want[1:], func(i, j int) bool { return want[1+i].Key < want[1+j].Key }) || want[0].Key != KeyPlatform {
		t.Fatalf("groups are not ordered: %v", f.describeAll(want))
	}
	for _, g := range want {
		if !sort.SliceIsSorted(g.Targets, func(i, j int) bool { return g.Targets[i].String() < g.Targets[j].String() }) {
			t.Errorf("%s: targets are not sorted", g.Key)
		}
		if !sort.StringsAreSorted(g.Absorbs) {
			t.Errorf("%s: absorbed keys are not sorted", g.Key)
		}
		if !sort.SliceIsSorted(g.Primary, func(i, j int) bool {
			if !g.Primary[i].DetectedAt.Equal(g.Primary[j].DetectedAt) {
				return g.Primary[i].DetectedAt.Before(g.Primary[j].DetectedAt)
			}
			return g.Primary[i].Fingerprint < g.Primary[j].Fingerprint
		}) {
			t.Errorf("%s: primary anomalies are not sorted", g.Key)
		}
	}
	reversed := make([]anomaly.Anomaly, len(anoms))
	for i := range anoms {
		reversed[len(anoms)-1-i] = anoms[i]
	}
	for i := 0; i < 20; i++ {
		if got := Correlate(reversed, f.wc, nil, cfg); !reflect.DeepEqual(got, want) {
			t.Fatalf("run %d with reversed input differs:\n got  %v\n want %v", i, f.describeAll(got), f.describeAll(want))
		}
	}
}

func TestCorrelateCorroboration(t *testing.T) {
	f := newFix()
	quad9, cloudflare := f.id("quad9-dns"), f.id("cloudflare-dns")
	base := []anomaly.Anomaly{
		f.targetDown("quad9-dns", "dns", minor), f.targetDown("cloudflare-dns", "dns", minor),
		f.targetDown("examplecloud-eu", "http", minor), f.targetDown("examplecloud-us", "http", minor),
		observerASN(3320, minor), observerCountry("DE", minor), platformAnom("derived", "ingest_lag"),
	}
	const (
		kQuad9, kCloudflare = "target:quad9-dns", "target:cloudflare-dns"
		kCloud, kASN        = "provider:examplecloud", "asn:3320"
	)
	tests := []struct {
		name string
		c    anomaly.Anomaly
		want []string // keys of the groups the anomaly attaches to
	}{
		{"status page of the provider of a target", statusPage("quad9", "Quad9", "Resolver issues", "investigating", ""), []string{kQuad9}},
		{"status page of a provider group", statusPage("examplecloud", "ExampleCloud", "Elevated error rates", "identified", ""), []string{kCloud}},
		{"status page, provider only in the scope", anom(anomaly.FamilyExternal, anomaly.KindExternalStatus, anomaly.ScopeProvider, "quad9", informational), []string{kQuad9}},
		{"status page of a provider without a group", statusPage("google", "Google", "Issue", "investigating", ""), nil},
		{"routing event with a related target", routingEvent(anomaly.KindBGPEvent, "192.0.2.0/24", 64999, 0, relatedTo([]uuid.UUID{cloudflare})), []string{kCloudflare}},
		{"routing event whose origin is the network of a target", routingEvent(anomaly.KindBGPOriginChange, "192.0.2.0/24", 19281, 64999), []string{kQuad9}},
		{"routing event whose previous origin is the network of a target", routingEvent(anomaly.KindBGPOriginChange, "192.0.2.0/24", 64999, 13335), []string{kCloudflare}},
		{"routing event that touches an observer network", routingEvent(anomaly.KindBGPMassWithdrawal, "192.0.2.0/24", 64999, 0, relatedTo(nil, 3320)), []string{kASN}},
		{"routing event with related targets of a provider group", routingEvent(anomaly.KindBGPEvent, "192.0.2.0/24", 64999, 0, relatedTo(f.ids("examplecloud-us"))), []string{kCloud}},
		{"routing event without a relation", routingEvent(anomaly.KindBGPEvent, "192.0.2.0/24", 64999, 64998), nil},
		{"routing anomaly without details", anom(anomaly.FamilyRouting, anomaly.KindBGPEvent, anomaly.ScopePrefix, "192.0.2.0/24", informational), nil},
		{"path changes to a target", pathChange(anomaly.ScopeTarget, quad9.String(), 8, 20), []string{kQuad9}},
		{"path changes from an observer network", pathChange(anomaly.ScopeASN, "3320", 8, 20), []string{kASN}},
		{"path changes from another network", pathChange(anomaly.ScopeASN, "3209", 8, 20), nil},
		{"external signal for an observer network", externalSignal("", 3320), []string{kASN}},
		{"external signal for an observer country", externalSignal("DE", 0), []string{"country:DE"}},
		{"external signal for the network of a target", externalSignal("", 19281), []string{kQuad9}},
		{"external signal for a network without a group", externalSignal("", 64999), nil},
		{"external signal for another country", externalSignal("FR", 0), nil},
		{"external signal that ended before the group began", externalSignal("DE", 0, signalEnded(at(-1))), nil},
		{"external signal that ended after the group began", externalSignal("DE", 0, signalEnded(at(6))), []string{"country:DE"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			groups := Correlate(append(append([]anomaly.Anomaly(nil), base...), tt.c), f.wc, nil, DefaultConfig())
			if len(groups) != 6 {
				t.Fatalf("groups: %v", f.describeAll(groups))
			}
			var got []string
			for _, g := range groups {
				if len(g.Corroborating) > 0 {
					got = append(got, f.slugs(g.Key))
				}
				for _, c := range g.Corroborating {
					if c.ID != tt.c.ID {
						t.Errorf("%s: unexpected corroborating anomaly %s", g.Key, c.Fingerprint)
					}
				}
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("attached to %v, want %v", got, tt.want)
			}
		})
	}

	t.Run("external signal for a network of the affected nodes", func(t *testing.T) {
		list := []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", minor, inASNs(3320, 3209)), observerCountry("DE", minor, inASNs(3209)),
			externalSignal("", 3209)}
		groups := Correlate(list, f.wc, nil, DefaultConfig())
		var got []string
		for _, g := range groups {
			if len(g.Corroborating) > 0 {
				got = append(got, f.slugs(g.Key))
			}
		}
		if !reflect.DeepEqual(got, []string{"country:DE", kQuad9}) {
			t.Errorf("attached to %v", got)
		}
	})

	t.Run("corroborating anomalies never open an incident", func(t *testing.T) {
		groups := Correlate([]anomaly.Anomaly{
			statusPage("quad9", "Quad9", "Resolver issues", "investigating", ""),
			routingEvent(anomaly.KindBGPOriginChange, "192.0.2.0/24", 19281, 64999),
			pathChange(anomaly.ScopeTarget, quad9.String(), 8, 20),
			externalSignal("DE", 0), externalSignal("", 3320),
		}, f.wc, []OpenKey{{Key: "provider:quad9"}, {Key: KeyGlobal}, {Key: "asn:3320"}, {Key: "country:DE"}}, DefaultConfig())
		if len(groups) != 0 {
			t.Errorf("groups: %v", f.describeAll(groups))
		}
	})
}

func TestCorrelateCategory(t *testing.T) {
	f := newFix()
	quad9 := f.ids("quad9-dns")
	down := f.targetDown("quad9-dns", "dns", minor)
	tests := []struct {
		name     string
		anoms    []anomaly.Anomaly
		category string
		rule     string
	}{
		{"origin change on a related prefix", []anomaly.Anomaly{down, routingEvent(anomaly.KindBGPOriginChange, "192.0.2.0/24", 64999, 0, relatedTo(quad9))},
			CategoryPotentialBGPHijack, "origin_change_on_related_prefix"},
		{"rpki invalid on a related prefix", []anomaly.Anomaly{down, routingEvent(anomaly.KindRPKIInvalid, "192.0.2.0/24", 64999, 0, relatedTo(quad9))},
			CategoryPotentialBGPHijack, "origin_change_on_related_prefix"},
		{"mass withdrawal", []anomaly.Anomaly{down, routingEvent(anomaly.KindBGPMassWithdrawal, "192.0.2.0/24", 64999, 0, relatedTo(quad9))},
			CategoryRoutingAnomaly, "routing_event_on_related_prefix"},
		{"suspected leak", []anomaly.Anomaly{down, routingEvent(anomaly.KindBGPLeakSuspected, "192.0.2.0/24", 64999, 0, relatedTo(quad9))},
			CategoryRoutingAnomaly, "routing_event_on_related_prefix"},
		{"origin change wins over a mass withdrawal", []anomaly.Anomaly{down,
			routingEvent(anomaly.KindBGPMassWithdrawal, "192.0.2.0/24", 64999, 0, relatedTo(quad9)),
			routingEvent(anomaly.KindBGPOriginChange, "198.51.100.0/24", 64999, 0, relatedTo(quad9))},
			CategoryPotentialBGPHijack, "origin_change_on_related_prefix"},
		{"an unspecific routing event does not change the category", []anomaly.Anomaly{down, routingEvent(anomaly.KindBGPEvent, "192.0.2.0/24", 64999, 0, relatedTo(quad9))},
			CategoryDNSResolverOutage, "target_category"},
		{"a status page event does not change the category", []anomaly.Anomaly{down, statusPage("quad9", "Quad9", "Resolver issues", "investigating", "")},
			CategoryDNSResolverOutage, "target_category"},
		{"only IPv6, IPv4 healthy", []anomaly.Anomaly{f.divergence("quad9-dns", "dns", 6, minor, byIPVersion(10, 100, 60, 100))},
			CategoryIPv6Connectivity, "only_ipv6_affected"},
		{"only IPv6 next to an availability anomaly, IPv4 at the limit", []anomaly.Anomaly{f.divergence("quad9-dns", "dns", 6, minor, byIPVersion(10, 100, 60, 100)),
			f.targetDown("quad9-dns", "dns", minor)},
			CategoryIPv6Connectivity, "only_ipv6_affected"},
		{"IPv6 worse, IPv4 failing too", []anomaly.Anomaly{f.divergence("quad9-dns", "dns", 6, minor, byIPVersion(11, 100, 60, 100))},
			CategoryDNSResolverOutage, "target_category"},
		{"only IPv6, no numbers for IPv4", []anomaly.Anomaly{f.divergence("quad9-dns", "dns", 6, minor)},
			CategoryIPv6Connectivity, "only_ipv6_affected"},
		{"only IPv4, IPv6 healthy", []anomaly.Anomaly{f.divergence("quad9-dns", "dns", 4, minor, byIPVersion(60, 100, 0, 100))},
			CategoryIPv4Connectivity, "only_ipv4_affected"},
		{"only IPv4 by the dimension", []anomaly.Anomaly{anom(anomaly.FamilyDivergence, anomaly.KindIPv6Divergence, anomaly.ScopeTarget, quad9[0].String(), minor, ipVersion(4))},
			CategoryIPv4Connectivity, "only_ipv4_affected"},
		{"both families diverge", []anomaly.Anomaly{f.divergence("quad9-dns", "dns", 6, minor), f.divergence("quad9-dns", "tcp", 4, minor)},
			CategoryDNSResolverOutage, "target_category"},
		{"loss without failures", []anomaly.Anomaly{f.targetLoss("example-games", minor, 0.5, 12)},
			CategoryPacketLoss, "loss_without_failures"},
		{"loss and latency without failures", []anomaly.Anomaly{f.targetLoss("example-games", minor, 0.5, 12), f.targetLatency("example-games", "ping", minor, 30, 60)},
			CategoryPacketLoss, "loss_without_failures"},
		{"latency without loss", []anomaly.Anomaly{f.targetLatency("example-games", "ping", minor, 30, 60)},
			CategoryElevatedLatency, "latency_without_loss"},
		{"latency with failures", []anomaly.Anomaly{f.targetLatency("example-games", "ping", minor, 30, 60), f.targetDown("example-games", "ping", minor)},
			CategoryServiceOutage, "target_category"},
		{"only TLS failures", []anomaly.Anomaly{f.targetDown("example-shop", "tls", minor)},
			CategoryTLSInfrastructure, "tls_failures_only"},
		{"TLS and HTTP failures", []anomaly.Anomaly{f.targetDown("example-shop", "tls", minor), f.targetDown("example-shop", "http", minor)},
			CategoryServiceOutage, "target_category"},
		{"DNS resolver", []anomaly.Anomaly{down}, CategoryDNSResolverOutage, "target_category"},
		{"CDN", []anomaly.Anomaly{f.targetDown("examplecdn-edge", "http", minor)}, CategoryCDNDegradation, "target_category"},
		{"cloud", []anomaly.Anomaly{f.targetDown("examplecloud-eu", "http", minor)}, CategoryCloudRegionOutage, "target_category"},
		{"service", []anomaly.Anomaly{f.targetDown("example-shop", "http", minor)}, CategoryServiceOutage, "target_category"},
		{"target without a provider", []anomaly.Anomaly{f.targetDown("reference-anchor", "ping", minor)}, CategoryServiceOutage, "target_category"},
		{"provider anomaly, DNS provider", []anomaly.Anomaly{providerDown("quad9", minor)}, CategoryDNSResolverOutage, "target_category"},
		{"provider anomaly, CDN provider", []anomaly.Anomaly{providerDown("examplecdn", minor)}, CategoryCDNDegradation, "target_category"},
		{"provider anomaly, other provider", []anomaly.Anomaly{providerDown("exampleshop", minor)}, CategoryServiceOutage, "target_category"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			groups := Correlate(tt.anoms, f.wc, nil, DefaultConfig())
			if len(groups) != 1 {
				t.Fatalf("groups: %v", f.describeAll(groups))
			}
			if groups[0].Category != tt.category || groups[0].CategoryRule != tt.rule {
				t.Errorf("category %s (%s), want %s (%s)", groups[0].Category, groups[0].CategoryRule, tt.category, tt.rule)
			}
		})
	}

	byTarget := map[string]string{
		"dns_resolver": CategoryDNSResolverOutage, "dns_root": CategoryAuthoritativeDNSIssue, "dns_tld": CategoryAuthoritativeDNSIssue,
		"dns_authoritative": CategoryAuthoritativeDNSIssue, "cdn": CategoryCDNDegradation, "cloud": CategoryCloudRegionOutage,
		"ixp": CategoryDatacenterConnectivity, "isp": CategoryISPOutage, "service": CategoryServiceOutage, "reference": CategoryServiceOutage,
		"": CategoryServiceOutage,
	}
	for tc, want := range byTarget {
		if got := categoryOfTargetCategory(tc); got != want {
			t.Errorf("target category %q gives %s, want %s", tc, got, want)
		}
	}
}

// A group with targets of several categories takes the most frequent one.
func TestCorrelateCategoryVote(t *testing.T) {
	f := newFix()
	cfg := DefaultConfig()
	cfg.GlobalMinTargets = 0
	anoms := []anomaly.Anomaly{f.targetDown("examplecloud-eu", "http", minor), f.targetDown("examplecloud-us", "http", minor),
		f.targetDown("quad9-dns", "dns", minor)}
	g := Group{Rule: RuleProvider, Side: SideTarget, Primary: anoms, Targets: f.ids("examplecloud-eu", "examplecloud-us", "quad9-dns")}
	if c, rule := categoryFor(&g, f.wc, cfg); c != CategoryCloudRegionOutage || rule != "target_category" {
		t.Errorf("category %s (%s)", c, rule)
	}
	// A tie is broken by the name, so the result does not depend on map order.
	g.Targets = f.ids("examplecloud-eu", "quad9-dns")
	for i := 0; i < 20; i++ {
		if c, _ := categoryFor(&g, f.wc, cfg); c != CategoryCloudRegionOutage {
			t.Fatalf("tie gives %s", c)
		}
	}
}
