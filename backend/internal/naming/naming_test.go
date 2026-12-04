package naming

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/tjorvenhu/netpulse/protocol"
)

var allTypes = []protocol.NetworkType{
	protocol.NetDatacenter, protocol.NetResidential, protocol.NetMobile,
	protocol.NetEnterprise, protocol.NetEducation, protocol.NetUnknown,
}

func TestFormat(t *testing.T) {
	tests := []struct {
		country, loc string
		nt           protocol.NetworkType
		seq          int
		want         string
	}{
		{"DE", "FRA", protocol.NetDatacenter, 1, "DE-FRA-DC-001"},
		{"US", "NYC", protocol.NetResidential, 42, "US-NYC-RES-042"},
		{"JP", "R13", protocol.NetMobile, 999, "JP-R13-MOB-999"},
		{"GB", "LON", protocol.NetEnterprise, 1000, "GB-LON-ENT-1000"},
		{"NL", "AMS", protocol.NetEducation, 123456, "NL-AMS-EDU-123456"},
		{"DE", "HE", protocol.NetUnknown, 7, "DE-HE-UNK-007"},
		{"AT", "R9", protocol.NetDatacenter, 0, "AT-R9-DC-000"},

		// Unknown or unusable components are replaced.
		{"", "", "", 1, "XX-UNK-UNK-001"},
		{"de", "fra", "dc", 1, "DE-FRA-DC-001"},
		{" de ", " fra ", " dc ", 1, "DE-FRA-DC-001"},
		{"DEU", "FRA", protocol.NetDatacenter, 1, "XX-FRA-DC-001"},
		{"D1", "FRA", protocol.NetDatacenter, 1, "XX-FRA-DC-001"},
		{"DE", "FRANKFURT", protocol.NetDatacenter, 1, "DE-UNK-DC-001"},
		{"DE", "F", protocol.NetDatacenter, 1, "DE-UNK-DC-001"},
		{"DE", "F-A", protocol.NetDatacenter, 1, "DE-UNK-DC-001"},
		{"DE", "FRA", "CLOUD", 1, "DE-FRA-UNK-001"},
		{"DE", "FRA", protocol.NetDatacenter, -5, "DE-FRA-DC-000"},
	}
	for _, tt := range tests {
		got := Format(tt.country, tt.loc, tt.nt, tt.seq)
		if got != tt.want {
			t.Errorf("Format(%q, %q, %q, %d) = %q, want %q", tt.country, tt.loc, tt.nt, tt.seq, got, tt.want)
		}
		if !Valid(got) {
			t.Errorf("Format(%q, %q, %q, %d) = %q, which Parse rejects", tt.country, tt.loc, tt.nt, tt.seq, got)
		}
	}
}

func TestParse(t *testing.T) {
	valid := map[string]Name{
		"DE-FRA-DC-001":   {"DE", "FRA", protocol.NetDatacenter, 1},
		"XX-UNK-UNK-000":  {"XX", "UNK", protocol.NetUnknown, 0},
		"AT-R9-RES-1000":  {"AT", "R9", protocol.NetResidential, 1000},
		"JP-R13-MOB-042":  {"JP", "R13", protocol.NetMobile, 42},
		"MX-RMEX-ENT-999": {"MX", "RMEX", protocol.NetEnterprise, 999},
		"FR-20R-EDU-010":  {"FR", "20R", protocol.NetEducation, 10},
	}
	for name, want := range valid {
		got, err := Parse(name)
		if err != nil || got != want {
			t.Errorf("Parse(%q) = %+v, %v, want %+v", name, got, err, want)
		}
		if back := Default.FormatName(got); back != name {
			t.Errorf("FormatName(Parse(%q)) = %q", name, back)
		}
	}

	invalid := []string{
		"",
		"DE",
		"DE-FRA-DC",                     // number missing
		"DE-FRA-DC-001-X",               // one component too many
		"de-fra-dc-001",                 // lower case is not canonical
		"DE-FRA-DC-1",                   // not padded
		"DE-FRA-DC-01",                  // not padded
		"DE-FRA-DC-0001",                // padded too far
		"DE-FRA-DC-00a",                 // not a number
		"DE-FRA-DC-+01",                 // sign
		"DE-FRA-DC--01",                 // empty component
		"DE-FRA-DC-001 ",                // trailing space
		" DE-FRA-DC-001",                // leading space
		"DE-FRA-XX-001",                 // unknown network type
		"DE-FRA-dc-001",                 // lower-case type
		"D1-FRA-DC-001",                 // digit in country
		"DEU-FRA-DC-001",                // three-letter country
		"DE-F-DC-001",                   // location too short
		"DE-FRANK-DC-001",               // location too long
		"DE-FR.-DC-001",                 // punctuation in location
		"DE--DC-001",                    // empty location
		"DE_FRA_DC_001",                 // other separator
		"DE-FRA-DC-0０1",                 // full-width digit
		"DE-FRÄ-DC-001",                 // non-ASCII letter
		"DE-FRA-DC-001\n",               // line break
		"DE-FRA-DC-1234567890123456789", // absurd number
	}
	for _, name := range invalid {
		if n, err := Parse(name); err == nil {
			t.Errorf("Parse(%q) = %+v, want an error", name, n)
		} else if !errors.Is(err, ErrInvalidName) {
			t.Errorf("Parse(%q): error %v is not ErrInvalidName", name, err)
		}
		if Valid(name) {
			t.Errorf("Valid(%q) = true", name)
		}
	}
}

// TestFormatParseRoundTrip checks both directions for every scheme: what
// Format writes, Parse reads back, and formatting that again gives the same
// string.
func TestFormatParseRoundTrip(t *testing.T) {
	schemes := []Scheme{
		Default,
		{Separator: "_"},
		{Separator: "."},
		{Separator: "--", SequenceWidth: 5},
		{Order: []Component{Type, Country, Location, Sequence}, SequenceWidth: 4},
		{Separator: ".", Order: []Component{Sequence, Location, Country, Type}, SequenceWidth: 1},
	}
	countries := []string{"DE", "US", "XX", "JP", "ZA", "BR"}
	locations := []string{"FRA", "NYC", "UNK", "R13", "HE", "RMEX", "20R", "R9"}
	rng := rand.New(rand.NewPCG(7, 11))
	for _, s := range schemes {
		if err := s.Validate(); err != nil {
			t.Fatalf("scheme %+v: %v", s, err)
		}
		for i := 0; i < 2000; i++ {
			want := Name{
				Country:  countries[rng.IntN(len(countries))],
				Location: locations[rng.IntN(len(locations))],
				Type:     allTypes[rng.IntN(len(allTypes))],
				Seq:      rng.IntN(1500),
			}
			if i%10 == 0 {
				want.Seq = rng.IntN(5_000_000)
			}
			name := s.FormatName(want)
			got, err := s.Parse(name)
			if err != nil || got != want {
				t.Fatalf("scheme %+v: Parse(%q) = %+v, %v, want %+v", s, name, got, err, want)
			}
			if again := s.FormatName(got); again != name {
				t.Fatalf("scheme %+v: %q formats again as %q", s, name, again)
			}
			if !s.Valid(name) {
				t.Fatalf("scheme %+v: Valid(%q) = false", s, name)
			}
		}
	}
}

func TestSchemeFormat(t *testing.T) {
	tests := []struct {
		scheme Scheme
		want   string
	}{
		{Scheme{}, "DE-FRA-DC-007"},
		{Scheme{Separator: "_"}, "DE_FRA_DC_007"},
		{Scheme{Separator: ".", SequenceWidth: 2}, "DE.FRA.DC.07"},
		{Scheme{SequenceWidth: 5}, "DE-FRA-DC-00007"},
		{Scheme{Order: []Component{Type, Country, Location, Sequence}}, "DC-DE-FRA-007"},
		{Scheme{Separator: "_", Order: []Component{Location, Sequence, Type, Country}, SequenceWidth: 1}, "FRA_7_DC_DE"},
	}
	for _, tt := range tests {
		if got := tt.scheme.Format("DE", "FRA", protocol.NetDatacenter, 7); got != tt.want {
			t.Errorf("%+v: Format = %q, want %q", tt.scheme, got, tt.want)
		}
	}
	// A name of one scheme is not a name of another.
	if (Scheme{Separator: "_"}).Valid("DE-FRA-DC-007") || Default.Valid("DC-DE-FRA-007") {
		t.Error("a name was accepted by a scheme it does not belong to")
	}
}

func TestSchemeValidate(t *testing.T) {
	invalid := []Scheme{
		{Separator: "a"},
		{Separator: " "},
		{Separator: "----"},
		{Separator: "-x"},
		{Separator: "/"},
		{Order: []Component{Country, Location, Type}},
		{Order: []Component{Country, Location, Type, Sequence, Sequence}},
		{Order: []Component{Country, Country, Type, Sequence}},
		{Order: []Component{Country, Location, Type, "city"}},
		{SequenceWidth: -1},
		{SequenceWidth: 10},
	}
	for _, s := range invalid {
		if err := s.Validate(); err == nil {
			t.Errorf("Validate(%+v) = nil", s)
		}
		if _, err := s.Parse("DE-FRA-DC-001"); err == nil {
			t.Errorf("Parse with %+v succeeded", s)
		}
		// Format never fails: an unusable scheme writes the default pattern.
		if got := s.Format("DE", "FRA", protocol.NetDatacenter, 1); got != "DE-FRA-DC-001" {
			t.Errorf("Format with %+v = %q", s, got)
		}
	}
}

func TestSchemeJSON(t *testing.T) {
	in := Scheme{Separator: "_", Order: []Component{Type, Country, Location, Sequence}, SequenceWidth: 4}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"separator":"_","order":["type","country","location","sequence"],"sequence_width":4}`
	if string(data) != want {
		t.Errorf("JSON = %s, want %s", data, want)
	}
	var out Scheme
	if err := json.Unmarshal(data, &out); err != nil || !reflect.DeepEqual(in, out) {
		t.Errorf("round trip = %+v, %v", out, err)
	}
	// An empty settings object is the default pattern.
	var empty Scheme
	if err := json.Unmarshal([]byte(`{}`), &empty); err != nil || empty.Validate() != nil ||
		empty.Format("DE", "FRA", protocol.NetDatacenter, 1) != "DE-FRA-DC-001" {
		t.Errorf("empty scheme = %+v, %v", empty, err)
	}
}

func TestValidators(t *testing.T) {
	for s, want := range map[string]bool{
		"DE": true, "XX": true, "de": false, "D": false, "DEU": false, "D1": false, "": false, "D ": false, "ÄÖ": false,
	} {
		if got := ValidCountry(s); got != want {
			t.Errorf("ValidCountry(%q) = %v", s, got)
		}
	}
	for s, want := range map[string]bool{
		"FRA": true, "HE": true, "R9": true, "R13": true, "RMEX": true, "20R": true, "UNK": true, "12": true,
		"F": false, "": false, "FRANK": false, "fra": false, "F-A": false, "FR ": false, "FRÄ": false,
	} {
		if got := ValidLocationCode(s); got != want {
			t.Errorf("ValidLocationCode(%q) = %v", s, got)
		}
	}
	for _, nt := range allTypes {
		if !ValidNetworkType(nt) {
			t.Errorf("ValidNetworkType(%q) = false", nt)
		}
	}
	for _, nt := range []protocol.NetworkType{"", "dc", "CLOUD", "DC "} {
		if ValidNetworkType(nt) {
			t.Errorf("ValidNetworkType(%q) = true", nt)
		}
	}
	if NormalizeCountry(" nl ") != "NL" || NormalizeCountry("Netherlands") != "XX" || NormalizeCountry("") != "XX" {
		t.Error("NormalizeCountry")
	}
	if NormalizeLocationCode(" ams ") != "AMS" || NormalizeLocationCode("amsterdam") != "UNK" || NormalizeLocationCode("") != "UNK" {
		t.Error("NormalizeLocationCode")
	}
	if NormalizeNetworkType("res") != protocol.NetResidential || NormalizeNetworkType("home") != protocol.NetUnknown {
		t.Error("NormalizeNetworkType")
	}
}
