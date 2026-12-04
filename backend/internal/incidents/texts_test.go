package incidents

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
	"github.com/tjorvenhu/netpulse/backend/internal/loctext"
)

// The texts of the text tests are collected with their keys and written to
// testdata/texts.golden.json. packages/i18n renders every sample from its
// English dictionary and compares it with the English sentence, so the
// templates there cannot drift from the sentences here.

var updateTexts = flag.Bool("update", false, "rewrite testdata/texts.golden.json from the texts of the text tests")

const textsGolden = "testdata/texts.golden.json"

type textSample struct {
	EN   string                 `json:"en"`
	Text *loctext.LocalizedText `json:"text"`
}

var (
	samplesMu sync.Mutex
	samples   = map[string]textSample{}
)

// collectText checks that an English text has its key form and keeps the pair
// as a sample.
func collectText(t *testing.T, en string, text *ltext) {
	t.Helper()
	if text == nil || text.Key == "" {
		t.Errorf("text %q has no key", en)
		return
	}
	if _, err := json.Marshal(text); err != nil {
		t.Errorf("text %q is not JSON: %v", en, err)
	}
	samplesMu.Lock()
	samples[en] = textSample{EN: en, Text: text}
	samplesMu.Unlock()
}

func TestMain(m *testing.M) {
	flag.Parse()
	code := m.Run()
	// Only a full run sees every sample.
	if code == 0 && flag.Lookup("test.run").Value.String() == "" {
		if err := checkGolden(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			code = 1
		}
	}
	os.Exit(code)
}

func checkGolden() error {
	list := make([]textSample, 0, len(samples))
	for _, s := range samples {
		list = append(list, s)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].EN < list[j].EN })
	want, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	want = append(want, '\n')
	if *updateTexts {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			return err
		}
		return os.WriteFile(textsGolden, want, 0o644)
	}
	got, err := os.ReadFile(textsGolden)
	if err != nil {
		return err
	}
	if !bytes.Equal(bytes.ReplaceAll(got, []byte("\r\n"), []byte("\n")), want) {
		return fmt.Errorf("%s is out of date: run go test ./internal/incidents -update", textsGolden)
	}
	return nil
}

// Routing summaries stored before summary_text existed have no key, so the
// observation that quotes them has none either and the client shows English.
// The same holds for a routing kind the client has no word for (the fixture
// uses the anomaly kind, the detector writes the routing kind).
var withoutKey = []string{"38 of 40 peers withdrew the prefix", "bgp origin change"}

func keyExpected(en string) bool {
	for _, s := range withoutKey {
		if strings.Contains(en, s) {
			return false
		}
	}
	return true
}

func TestGeneratedTextKeys(t *testing.T) {
	f := newFix()
	cfg := DefaultConfig()
	now := at(15)
	states := []State{
		{Status: StatusSuspected, DetectedAt: at(5)},
		{Status: StatusConfirmed, DetectedAt: at(5), ConfirmedAt: ptr(at(8))},
		{Status: StatusConfirmed, DetectedAt: at(5)},
		{Status: StatusMonitoring, DetectedAt: at(5), ConfirmedAt: ptr(at(8)), RecoveringSince: ptr(at(20))},
		{Status: StatusMonitoring, DetectedAt: at(5)},
		{Status: StatusResolved, DetectedAt: at(5), ResolvedAt: ptr(at(30))},
		{Status: StatusResolved, DetectedAt: at(5)},
		{Status: StatusFalsePositive, DetectedAt: at(5), ResolvedAt: ptr(at(9))},
	}
	for _, tc := range textCases(f) {
		t.Run(tc.name, func(t *testing.T) {
			g := f.oneGroup(t, tc.anoms...)
			as := Assess(g, f.wc, cfg, now)
			en, text := title(g, as, f.wc)
			if en != Title(g, as, f.wc) || !reflect.DeepEqual(text, TitleText(g, as, f.wc)) {
				t.Errorf("title and TitleText differ from title()")
			}
			if text != nil && text.Params["label"] == nil && text.Key != "incident.title.platform" && text.Key != "incident.title.platform_degraded" {
				t.Errorf("title %s has no label", text.Key)
			}
			collectText(t, en, text)
			obs, locs := observations(g, f.wc)
			if len(obs) != len(locs) {
				t.Fatalf("%d observations, %d texts", len(obs), len(locs))
			}
			for i := range obs {
				if keyExpected(obs[i]) {
					collectText(t, obs[i], locs[i])
				} else if locs[i] != nil {
					t.Errorf("observation %q has a key without a routing key", obs[i])
				}
			}
			for _, h := range Hypotheses(g, as, f.wc, cfg) {
				collectText(t, h.Text, h.Loc)
			}
			for _, st := range states {
				var first *ltext
				if len(locs) > 0 {
					first = locs[0]
				}
				sum := SummaryText(obs, first, st)
				if len(obs) > 0 && !keyExpected(obs[0]) {
					if sum != nil {
						t.Errorf("summary of an observation without key has a key")
					}
					continue
				}
				collectText(t, Summary(obs, st), sum)
			}
		})
	}
}

func TestSummaryTextKeys(t *testing.T) {
	first := loctext.New("incident.observation.further", loctext.P{"count": 4})
	obs := []string{"4 further anomalies are linked as evidence."}
	tests := []struct {
		name   string
		st     State
		obs    []string
		first  *ltext
		key    string
		state  string
		params loctext.P
	}{
		{"suspected", State{Status: StatusSuspected}, obs, first, "incident.summary", "incident.state.not_confirmed", loctext.P{}},
		{"investigating", State{Status: StatusInvestigating}, obs, first, "incident.summary", "incident.state.not_confirmed", loctext.P{}},
		{"confirmed at", State{Status: StatusConfirmed, ConfirmedAt: ptr(at(8))}, obs, first, "incident.summary", "incident.state.confirmed_at",
			loctext.P{"at": "2026-11-18T12:08:00Z"}},
		{"monitoring since", State{Status: StatusMonitoring, RecoveringSince: ptr(at(20))}, obs, first, "incident.summary", "incident.state.monitoring_since",
			loctext.P{"since": "2026-11-18T12:20:00Z"}},
		{"resolved without a time", State{Status: StatusResolved}, obs, first, "incident.summary", "incident.state.resolved", loctext.P{}},
		{"false positive", State{Status: StatusFalsePositive, ResolvedAt: ptr(at(9))}, obs, first, "incident.summary", "incident.state.false_positive", loctext.P{}},
		{"no observations: the state alone", State{Status: StatusSuspected}, nil, nil, "incident.state.not_confirmed", "", loctext.P{}},
		{"an observation without key gives none", State{Status: StatusSuspected}, obs, nil, "", "", nil},
		{"a status without a sentence", State{Status: "unknown"}, obs, first, "", "", nil},
	}
	for _, tt := range tests {
		got := SummaryText(tt.obs, tt.first, tt.st)
		if tt.key == "" {
			if got != nil {
				t.Errorf("%s: %v, want none", tt.name, got)
			}
			continue
		}
		if got == nil || got.Key != tt.key {
			t.Fatalf("%s: %v, want key %s", tt.name, got, tt.key)
		}
		if tt.state == "" {
			continue
		}
		if got.Params["observation"] != tt.first {
			t.Errorf("%s: observation %v", tt.name, got.Params["observation"])
		}
		state := got.Params["state"].(*ltext)
		if state.Key != tt.state || !reflect.DeepEqual(state.Params, tt.params) {
			t.Errorf("%s: state %s %v, want %s %v", tt.name, state.Key, state.Params, tt.state, tt.params)
		}
	}
}

func TestTitleTextKeys(t *testing.T) {
	f := newFix()
	target := Group{Rule: RuleTarget, Side: SideTarget, Targets: f.ids("example-shop")}
	observer := Group{Rule: RuleObserverASN, Side: SideObserver, ASN: 3320}
	tests := []struct {
		category string
		g        Group
		impact   string
		key      string
	}{
		{CategoryDNSResolverOutage, target, anomaly.ImpactOutage, "incident.title.resolver_failing"},
		{CategoryDNSResolverOutage, target, anomaly.ImpactDegraded, "incident.title.resolver_elevated"},
		{CategoryAuthoritativeDNSIssue, target, anomaly.ImpactOutage, "incident.title.dns_failing"},
		{CategoryElevatedLatency, observer, anomaly.ImpactDegraded, "incident.title.latency_inside"},
		{CategoryPacketLoss, target, anomaly.ImpactDegraded, "incident.title.loss"},
		{CategoryIPv6Connectivity, target, anomaly.ImpactDegraded, "incident.title.ipv6"},
		{CategoryPotentialBGPHijack, target, anomaly.ImpactOutage, "incident.title.origin_change"},
		{CategoryISPOutage, observer, anomaly.ImpactOutage, "incident.title.isp_inside"},
		{CategoryServiceOutage, target, anomaly.ImpactDegraded, "incident.title.elevated"},
		{CategoryGlobalInternetOutage, Group{Rule: RuleGlobal, Side: SideTarget, Targets: f.ids("example-shop", "quad9-dns")}, anomaly.ImpactOutage,
			"incident.title.widespread"},
		{CategoryMeasurementInfrastructure, Group{Rule: RulePlatform, Side: SidePlatform}, anomaly.ImpactDegraded, "incident.title.platform_degraded"},
	}
	for _, tt := range tests {
		g := tt.g
		g.Category = tt.category
		as := Assessment{Impact: tt.impact}
		got := TitleText(g, as, f.wc)
		if got == nil || got.Key != tt.key {
			t.Errorf("%s (%s, %s): %v, want %s", tt.category, g.Side, tt.impact, got, tt.key)
			continue
		}
		collectText(t, Title(g, as, f.wc), got)
	}
}

func TestLabelTexts(t *testing.T) {
	f := newFix()
	tests := []struct {
		name string
		g    Group
		want any
	}{
		{"one target is its name", Group{Rule: RuleTarget, Targets: f.ids("quad9-dns")}, "Quad9"},
		{"a network is its label", Group{Rule: RuleObserverASN, Side: SideObserver, ASN: 3320}, "AS3320"},
		{"a country is its code", Group{Rule: RuleObserverCountry, Side: SideObserver, Country: "DE"}, "DE"},
		{"the platform has a key", Group{Rule: RulePlatform, Side: SidePlatform}, loctext.New("incident.label.platform", nil)},
		{"several targets of one provider", Group{Rule: RuleProvider, ProviderSlug: "examplecloud", Targets: f.ids("examplecloud-eu", "examplecloud-us")},
			loctext.New("incident.label.provider_targets", loctext.P{"name": "ExampleCloud", "count": 2})},
		{"monitored targets of the whole platform", Group{Rule: RuleGlobal, Targets: f.ids("example-shop", "quad9-dns")},
			loctext.New("incident.label.monitored_targets", loctext.P{"count": 2})},
	}
	for _, tt := range tests {
		got := groupPhrase(tt.g, f.wc).loc
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: %#v, want %#v", tt.name, got, tt.want)
		}
	}
}

// Times are params in RFC 3339 UTC, never clock strings.
func TestTimeParams(t *testing.T) {
	when := time.Date(2026, 11, 18, 12, 5, 7, 900, time.FixedZone("CET", 3600))
	if got := loctext.Time(when); got != "2026-11-18T11:05:07Z" {
		t.Errorf("time %q", got)
	}
}
