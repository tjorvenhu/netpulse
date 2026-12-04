package nodes

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

func TestNameFormat(t *testing.T) {
	tests := []struct {
		country, location string
		networkType       protocol.NetworkType
		seq               int
		want              string
	}{
		{"DE", "FRA", protocol.NetDatacenter, 1, "DE-FRA-DC-001"},
		{"de", "fra", "dc", 42, "DE-FRA-DC-042"},
		{"US", "NYC", protocol.NetResidential, 999, "US-NYC-RES-999"},
		{"US", "NYC", protocol.NetResidential, 1000, "US-NYC-RES-1000"},
		{"JP", "TYO", protocol.NetMobile, 7, "JP-TYO-MOB-007"},
		{"GB", "LON", protocol.NetEnterprise, 12, "GB-LON-ENT-012"},
		{"NL", "AMS", protocol.NetEducation, 3, "NL-AMS-EDU-003"},
		{"", "", "", 1, "XX-UNK-UNK-001"},
		{"DEU", "FRA", protocol.NetDatacenter, 1, "XX-FRA-DC-001"},
		{"D1", "FRA", protocol.NetDatacenter, 1, "XX-FRA-DC-001"},
		{"DE", "", protocol.NetDatacenter, 1, "DE-UNK-DC-001"},
		{"DE", "F", protocol.NetDatacenter, 1, "DE-UNK-DC-001"},
		{"DE", "FRANKFURT", protocol.NetDatacenter, 1, "DE-UNK-DC-001"},
		{"DE", "FR-A", protocol.NetDatacenter, 1, "DE-UNK-DC-001"},
		{"DE", "FRA", "SATELLITE", 1, "DE-FRA-UNK-001"},
		{" de ", " fra ", protocol.NetUnknown, 5, "DE-FRA-UNK-005"},
	}
	for _, tc := range tests {
		key := NewNameKey(tc.country, tc.location, tc.networkType)
		got := FormatName(key, tc.seq)
		if got != tc.want {
			t.Errorf("FormatName(%q, %q, %q, %d) = %q, want %q", tc.country, tc.location, tc.networkType, tc.seq, got, tc.want)
		}
		if !ValidName(got) {
			t.Errorf("%q is not a valid name", got)
		}
		parsed, seq, ok := ParseName(got)
		if !ok || parsed != key || seq != tc.seq {
			t.Errorf("ParseName(%q) = %v %d %v", got, parsed, seq, ok)
		}
	}
}

func TestParseNameRejects(t *testing.T) {
	for _, name := range []string{"", "DE-FRA-DC", "DE-FRA-DC-01", "de-fra-dc-001", "DE-FRA-XYZ-001", "DE-FRA-DC-001 ", "my-node", "DE-FRA-DC-0a1", "DEU-FRA-DC-001"} {
		if _, _, ok := ParseName(name); ok {
			t.Errorf("ParseName(%q) accepted", name)
		}
	}
	if k, ok := parseNameKey("DE-FRA-DC"); !ok || k.String() != "DE-FRA-DC" {
		t.Errorf("parseNameKey: %v %v", k, ok)
	}
	if _, ok := parseNameKey("nonsense"); ok {
		t.Error("parseNameKey accepted nonsense")
	}
}

func TestPublicIDAndClaimCode(t *testing.T) {
	idPattern := regexp.MustCompile(`^np-[a-z2-7]{10}$`)
	claimPattern := regexp.MustCompile(`^([A-HJKMNP-Z2-9]{4}-){7}[A-HJKMNP-Z2-9]{4}$`)
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		id := NewPublicID()
		if !idPattern.MatchString(id) {
			t.Fatalf("public id %q has the wrong form", id)
		}
		code := NewClaimCode()
		if !claimPattern.MatchString(code) {
			t.Fatalf("claim code %q has the wrong form", code)
		}
		if strings.ContainsAny(code, "01OIL") {
			t.Fatalf("claim code %q contains an ambiguous character", code)
		}
		if seen[id] || seen[code] {
			t.Fatal("collision in 200 random values")
		}
		seen[id], seen[code] = true, true
	}
	code := NewClaimCode()
	if !bytes.Equal(HashClaimCode(code), HashClaimCode("  "+strings.ToLower(code)+"\n")) {
		t.Fatal("claim code hash must ignore case and surrounding space")
	}
	if bytes.Equal(HashClaimCode(code), HashClaimCode(NewClaimCode())) {
		t.Fatal("different codes hash equal")
	}
}

func TestClockCorrection(t *testing.T) {
	tests := map[int64]time.Duration{
		0:      0,
		250:    0,
		-999:   0,
		1000:   time.Second,
		-1000:  -time.Second,
		45_000: 45 * time.Second,
	}
	for in, want := range tests {
		if got := ClockCorrection(in); got != want {
			t.Errorf("ClockCorrection(%d) = %v, want %v", in, got, want)
		}
	}
}
