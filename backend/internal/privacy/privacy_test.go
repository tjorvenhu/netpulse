package privacy

import (
	"testing"
)

func TestParseMinGroup(t *testing.T) {
	tests := []struct {
		raw     string
		want    int
		wantErr bool
	}{
		{"", DefaultMinGroup, false},
		{"  ", DefaultMinGroup, false},
		{"3", 3, false},
		{" 5 ", 5, false},
		{"2", 2, false},
		{"50", 50, false},
		{"1", 0, true},
		{"0", 0, true},
		{"-3", 0, true},
		{"51", 0, true},
		{"three", 0, true},
		{"3.5", 0, true},
	}
	for _, tt := range tests {
		got, err := ParseMinGroup(tt.raw)
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("ParseMinGroup(%q) = %d, %v; want %d, error %v", tt.raw, got, err, tt.want, tt.wantErr)
		}
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[int]int{0: DefaultMinGroup, 1: DefaultMinGroup, 2: 2, 7: 7, 500: MinGroupCeiling} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%d) = %d, want %d", in, got, want)
		}
	}
}

type member struct {
	id, op   string
	platform bool
}

func TestGateAllows(t *testing.T) {
	de := Country("DE")
	tests := []struct {
		name    string
		k       int
		members []member
		want    bool
	}{
		{"empty group", 3, nil, true},
		{"one community node", 3, []member{{"a", "u1", false}}, false},
		{"two nodes two operators", 3, []member{{"a", "u1", false}, {"b", "u2", false}}, false},
		{"three nodes one operator", 3, []member{{"a", "u1", false}, {"b", "u1", false}, {"c", "u1", false}}, false},
		{"three nodes two operators", 3, []member{{"a", "u1", false}, {"b", "u1", false}, {"c", "u2", false}}, false},
		{"three nodes three operators", 3, []member{{"a", "u1", false}, {"b", "u2", false}, {"c", "u3", false}}, true},
		{"unclaimed nodes are their own operators", 3, []member{{"a", "", false}, {"b", "", false}, {"c", "", false}}, true},
		{"platform only", 3, []member{{"a", "platform", true}}, true},
		{"platform does not lift a small group", 3, []member{{"a", "", true}, {"b", "", true}, {"c", "u1", false}}, false},
		{"platform next to a large group", 3, []member{{"p", "", true}, {"a", "u1", false}, {"b", "u2", false}, {"c", "u3", false}}, true},
		{"k of two", 2, []member{{"a", "u1", false}, {"b", "u2", false}}, true},
		{"k of five", 5, []member{{"a", "u1", false}, {"b", "u2", false}, {"c", "u3", false}, {"d", "u4", false}}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewGate(tt.k)
			for _, m := range tt.members {
				g.Add(m.id, m.op, m.platform, de)
			}
			if got := g.Allows(de); got != tt.want {
				t.Errorf("Allows = %v, want %v (community %d, operators %d)", got, tt.want, g.Community(de), g.Operators(de))
			}
		})
	}
}

func TestGateAllowsMeasured(t *testing.T) {
	g := NewGate(3)
	for _, id := range []string{"a", "b", "c"} {
		g.AddNode(Node{ID: id, Operator: "op-" + id, Country: "DE", ASN: 3320, NetworkType: "RES"})
	}
	g.AddNode(Node{ID: "p", Platform: true, Country: "FI", ASN: 24940, NetworkType: "DC"})
	tests := []struct {
		name  string
		key   Key
		nodes int
		want  bool
	}{
		{"large group, enough measuring nodes", Country("DE"), 3, true},
		{"large group, one measuring node", Country("DE"), 1, false},
		{"platform only, one node", Country("FI"), 1, true},
		{"unknown group, few nodes", Country("FR"), 2, false},
		{"unknown group, enough nodes", Country("FR"), 3, true},
		{"no group at all", Key{}, 1, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := g.AllowsMeasured(tt.key, tt.nodes); got != tt.want {
				t.Errorf("AllowsMeasured(%s, %d) = %v, want %v", tt.key, tt.nodes, got, tt.want)
			}
		})
	}
}

func TestKeysOfNode(t *testing.T) {
	n := Node{ID: "a", Country: "DE", Region: "BY", ASN: 3320, NetworkType: "RES"}
	got := map[Key]bool{}
	for _, k := range Keys(n) {
		got[k] = true
	}
	for _, want := range []Key{Country("DE"), Continent("EU"), ASN(3320), CountryASN("DE", 3320), Region("DE", "BY"), CountryType("DE", "RES")} {
		if !got[want] {
			t.Errorf("Keys misses %s", want)
		}
	}
	if keys := Keys(Node{ID: "b"}); len(keys) != 0 {
		t.Errorf("a node without country and network has keys %v", keys)
	}
}

func TestOf(t *testing.T) {
	tests := []struct {
		cc   string
		asn  int64
		want Key
	}{
		{"DE", 3320, CountryASN("DE", 3320)},
		{"DE", 0, Country("DE")},
		{"", 3320, ASN(3320)},
		{"", 0, Key{}},
	}
	for _, tt := range tests {
		if got := Of(tt.cc, tt.asn); got != tt.want {
			t.Errorf("Of(%q, %d) = %s, want %s", tt.cc, tt.asn, got, tt.want)
		}
	}
}

func TestGroupsAreIndependent(t *testing.T) {
	// Three operators in a country, but each in a different network: the
	// country passes, none of its networks does.
	g := FromNodes(3, []Node{
		{ID: "a", Operator: "u1", Country: "DE", ASN: 1},
		{ID: "b", Operator: "u2", Country: "DE", ASN: 2},
		{ID: "c", Operator: "u3", Country: "DE", ASN: 3},
	})
	if !g.Allows(Country("DE")) {
		t.Error("country should pass")
	}
	for _, asn := range []int64{1, 2, 3} {
		if g.Allows(ASN(asn)) || g.Allows(CountryASN("DE", asn)) {
			t.Errorf("network %d should be withheld", asn)
		}
	}
}

func TestAddCounts(t *testing.T) {
	g := NewGate(3)
	g.AddCounts(Country("DE"), 0, 2, []string{"t1", "t2"})
	if g.Allows(Country("DE")) {
		t.Fatal("two community nodes passed")
	}
	g.AddCounts(Country("DE"), 0, 1, []string{"t2"})
	if g.Allows(Country("DE")) {
		t.Fatal("three nodes of two operators passed")
	}
	g.AddCounts(Country("DE"), 1, 0, nil)
	g.AddCounts(Country("DE"), 0, 1, []string{"t3"})
	if !g.Allows(Country("DE")) {
		t.Fatal("four nodes of three operators were withheld")
	}
}

func TestNilGate(t *testing.T) {
	var g *Gate
	if !g.Allows(Country("DE")) || g.K() != DefaultMinGroup {
		t.Fatal("a nil gate must allow and report the default threshold")
	}
}

func TestSQLFragments(t *testing.T) {
	if s := OperatorSQL("x"); s == "" || contains(s, " n.") {
		t.Errorf("alias not replaced: %s", s)
	}
	if s := MemberSQL("x", "$7"); !contains(s, "$7") || contains(s, "$cutoff") || contains(s, " n.") {
		t.Errorf("member SQL: %s", s)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
