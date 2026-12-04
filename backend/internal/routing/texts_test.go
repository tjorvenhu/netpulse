package routing

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/loctext"
)

// The summaries of the detector tests are collected with their keys and
// written to testdata/texts.golden.json. packages/i18n renders every sample
// from its English dictionary and compares it with the English summary, so
// the templates there cannot drift from the sentences here.

var updateTexts = flag.Bool("update", false, "rewrite testdata/texts.golden.json from the summaries of the detector tests")

const textsGolden = "testdata/texts.golden.json"

type textSample struct {
	EN   string                 `json:"en"`
	Text *loctext.LocalizedText `json:"text"`
}

var (
	samplesMu sync.Mutex
	samples   = map[string]textSample{}
)

// collectText checks that a recorded finding has its summary as a key and
// keeps the pair as a sample.
func collectText(t *testing.T, n Notable) {
	t.Helper()
	if !n.Record {
		return
	}
	if n.SummaryText == nil || n.SummaryText.Key == "" {
		t.Errorf("summary %q has no key", n.Summary)
		return
	}
	if _, err := json.Marshal(n.SummaryText); err != nil {
		t.Errorf("summary text is not JSON: %v", err)
	}
	samplesMu.Lock()
	samples[n.Summary] = textSample{EN: n.Summary, Text: n.SummaryText}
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
		return os.WriteFile(textsGolden, want, 0o644)
	}
	got, err := os.ReadFile(textsGolden)
	if err != nil {
		return err
	}
	if !bytes.Equal(bytes.ReplaceAll(got, []byte("\r\n"), []byte("\n")), want) {
		return fmt.Errorf("%s is out of date: run go test ./internal/routing -update", textsGolden)
	}
	return nil
}

func TestDurationTextMatchesShortDuration(t *testing.T) {
	tests := []struct {
		d      time.Duration
		key    string
		params loctext.P
	}{
		{45 * time.Second, "common.duration.seconds", loctext.P{"count": 45}},
		{time.Second, "common.duration.seconds", loctext.P{"count": 1}},
		{3 * time.Minute, "common.duration.minutes", loctext.P{"count": 3}},
		{90 * time.Second, "common.duration.min_sec", loctext.P{"min": 1, "sec": 30}},
		{2 * time.Hour, "common.duration.hours", loctext.P{"count": 2}},
		{90 * time.Minute, "common.duration.minutes", loctext.P{"count": 90}},
	}
	for _, tt := range tests {
		got := loctext.Duration(tt.d)
		if got.Key != tt.key || !reflect.DeepEqual(got.Params, tt.params) {
			t.Errorf("%s: %s %v, want %s %v (English %q)", tt.d, got.Key, got.Params, tt.key, tt.params, shortDuration(tt.d))
		}
	}
}

func TestRPKITextKeys(t *testing.T) {
	tests := []struct {
		name   string
		v      Validation
		reason string
		ok     bool
	}{
		{"valid", Validation{Status: RPKIValid}, "", true},
		{"not found", Validation{Status: RPKINotFound}, "", true},
		{"unknown", Validation{Status: RPKIUnknown}, "", true},
		{"invalid origin", Validation{Status: RPKIInvalid, Reason: RPKIReasonASN}, RPKIReasonASN, true},
		{"invalid length", Validation{Status: RPKIInvalid, Reason: RPKIReasonLength}, RPKIReasonLength, true},
		{"a reason only counts for invalid", Validation{Status: RPKIValid, Reason: RPKIReasonASN}, "", true},
		{"a status without a word", Validation{Status: "pending"}, "", false},
	}
	for _, tt := range tests {
		got := rpkiTextOf(tt.v)
		if (got != nil) != tt.ok {
			t.Errorf("%s: %v, want a text: %v", tt.name, got, tt.ok)
			continue
		}
		if got != nil && (got.Key != "routing.rpki" || got.Params["status"] != string(tt.v.Status) || got.Params["reason"] != tt.reason) {
			t.Errorf("%s: %s %v", tt.name, got.Key, got.Params)
		}
	}
}

func TestOriginChangeTextParams(t *testing.T) {
	entry := &WatchEntry{Prefix: netip.MustParsePrefix("203.0.113.0/24"), ExpectedOrigins: []uint32{64496, 64497}}
	bare := &WatchEntry{Prefix: netip.MustParsePrefix("203.0.113.0/24")}
	more := netip.MustParsePrefix("203.0.113.128/25")
	tests := []struct {
		name     string
		entry    *WatchEntry
		previous uint32
		relation string
		want     loctext.P
	}{
		{"previous origin wins over the expected ones", entry, 64496, "sibling",
			loctext.P{"history": "previous", "previous": uint32(64496), "relation": "sibling", "more_specific": true}},
		{"expected origins when nothing was seen before", entry, 0, "same_org",
			loctext.P{"history": "expected", "previous": uint32(0), "relation": "same_org", "more_specific": true}},
		{"neither", bare, 0, "",
			loctext.P{"history": "none", "previous": uint32(0), "relation": "none", "more_specific": true}},
	}
	for _, tt := range tests {
		got := originChangeText(more, tt.entry, 64511, tt.previous, true, 14, 3, Validation{Status: RPKIInvalid, Reason: RPKIReasonASN}, tt.relation, "Example Org")
		if got == nil || got.Key != "routing.origin_change" {
			t.Fatalf("%s: %v", tt.name, got)
		}
		for k, v := range tt.want {
			if !reflect.DeepEqual(got.Params[k], v) {
				t.Errorf("%s: %s = %v, want %v", tt.name, k, got.Params[k], v)
			}
		}
		if got.Params["prefix"] != "203.0.113.128/25" || got.Params["watched"] != "203.0.113.0/24" || got.Params["origin"] != uint32(64511) {
			t.Errorf("%s: %v", tt.name, got.Params)
		}
		if n := len(got.Params["expected"].([]*loctext.LocalizedText)); n != len(tt.entry.ExpectedOrigins) {
			t.Errorf("%s: %d expected origins", tt.name, n)
		}
	}
}

func TestRPKIInvalidTextListsAtMostThreeASNs(t *testing.T) {
	covering := []VRP{{ASN: 64500}, {ASN: 64499}, {ASN: 64500}, {ASN: 64502}, {ASN: 64501}}
	tests := []struct {
		name  string
		vrps  []VRP
		asns  []uint32
		more  bool
		value string
	}{
		{"sorted and without repeats", covering[:3], []uint32{64499, 64500}, false, RPKIReasonASN},
		{"more than three", covering, []uint32{64499, 64500, 64501}, true, RPKIReasonASN},
	}
	for _, tt := range tests {
		got := rpkiInvalidText(netip.MustParsePrefix("192.0.2.0/24"), 64511, Validation{Status: RPKIInvalid, Reason: tt.value, Covering: tt.vrps}, 5, 2)
		list := got.Params["covering"].([]*loctext.LocalizedText)
		var asns []uint32
		for _, a := range list {
			asns = append(asns, a.Params["asn"].(uint32))
		}
		if !reflect.DeepEqual(asns, tt.asns) || got.Params["more"] != tt.more {
			t.Errorf("%s: %v more=%v, want %v more=%v", tt.name, asns, got.Params["more"], tt.asns, tt.more)
		}
	}
}
