package routing

import (
	"bufio"
	"encoding/json"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"
)

// loadSamples reads testdata/ris_live_samples.jsonl: messages captured from
// wss://ris-live.ripe.net/v1/ws/ on 2026-12-03 (see
// docs/architecture/routing.md, "Test data"), one per line, unmodified.
func loadSamples(t testing.TB) [][]byte {
	t.Helper()
	f, err := os.Open("testdata/ris_live_samples.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out [][]byte
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" {
			out = append(out, []byte(line))
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// sampleByID returns the captured message with the given RIS message id.
func sampleByID(t testing.TB, id string) []byte {
	t.Helper()
	for _, raw := range loadSamples(t) {
		if strings.Contains(string(raw), `"id":"`+id+`"`) {
			return raw
		}
	}
	t.Fatalf("no sample with id %s", id)
	return nil
}

func TestParseAllSamples(t *testing.T) {
	samples := loadSamples(t)
	if len(samples) < 30 {
		t.Fatalf("expected at least 30 samples, got %d", len(samples))
	}
	counts := map[string]int{}
	var announcements, withdrawals, v4, v6, withSet, withCommunities, maxPrefixes int
	for i, raw := range samples {
		msg, err := ParseMessage(raw)
		if err != nil {
			t.Fatalf("sample %d: %v\n%s", i+1, err, raw)
		}
		counts[msg.Type+"/"+msg.BGPType]++
		if msg.SkippedPrefixes != 0 {
			t.Errorf("sample %d: %d prefixes skipped", i+1, msg.SkippedPrefixes)
		}
		if len(msg.Events) > maxPrefixes {
			maxPrefixes = len(msg.Events)
		}
		for _, e := range msg.Events {
			if !e.Prefix.IsValid() || e.Prefix != e.Prefix.Masked() {
				t.Errorf("sample %d: prefix %v not canonical", i+1, e.Prefix)
			}
			if !e.PeerIP.IsValid() || e.PeerASN == 0 {
				t.Errorf("sample %d: peer missing", i+1)
			}
			if !strings.HasPrefix(e.Collector, "rrc") || strings.Contains(e.Collector, ".") {
				t.Errorf("sample %d: collector %q", i+1, e.Collector)
			}
			if e.At.Year() != 2026 {
				t.Errorf("sample %d: timestamp %v", i+1, e.At)
			}
			if e.IPVersion() == 4 {
				v4++
			} else {
				v6++
			}
			switch e.Type {
			case Announcement:
				announcements++
				if len(e.Path) == 0 || e.NextHop == "" {
					t.Errorf("sample %d: announcement without path or next hop", i+1)
				}
				if e.OriginIsSet != (e.OriginASN == 0) {
					t.Errorf("sample %d: origin %d, OriginIsSet %v", i+1, e.OriginASN, e.OriginIsSet)
				}
				if !e.OriginIsSet && e.OriginASN != e.Path[len(e.Path)-1] {
					t.Errorf("sample %d: origin is not the last path element", i+1)
				}
				if e.PathHasSet {
					withSet++
				}
				if len(e.Communities) > 0 {
					withCommunities++
				}
			case Withdrawal:
				withdrawals++
				if e.OriginASN != 0 || len(e.Path) != 0 {
					t.Errorf("sample %d: withdrawal with origin or path", i+1)
				}
			}
		}
	}
	for _, want := range []string{"ris_message/UPDATE", "ris_message/NOTIFICATION", "ris_message/OPEN", "ris_error/", "ris_subscribe_ok/", "pong/"} {
		if counts[want] == 0 {
			t.Errorf("no sample of %s, have %v", want, counts)
		}
	}
	if announcements == 0 || withdrawals == 0 || v4 == 0 || v6 == 0 || withSet == 0 || withCommunities == 0 {
		t.Errorf("samples are not representative: ann=%d wd=%d v4=%d v6=%d sets=%d communities=%d",
			announcements, withdrawals, v4, v6, withSet, withCommunities)
	}
	if maxPrefixes < 400 {
		t.Errorf("no large UPDATE among the samples, largest has %d prefixes", maxPrefixes)
	}
}

func TestParseAnnouncement(t *testing.T) {
	msg, err := ParseMessage(sampleByID(t, "89.234.186.6-01a23de683d20004"))
	if err != nil {
		t.Fatal(err)
	}
	if msg.Type != "ris_message" || msg.BGPType != "UPDATE" || len(msg.Events) != 1 {
		t.Fatalf("unexpected message: %+v", msg)
	}
	e := msg.Events[0]
	want := Event{
		At:          time.UnixMilli(1796334846930).UTC(),
		Collector:   "rrc00",
		PeerASN:     204092,
		PeerIP:      netip.MustParseAddr("89.234.186.6"),
		Type:        Announcement,
		Prefix:      netip.MustParsePrefix("130.137.16.0/24"),
		OriginASN:   16509,
		Path:        []uint32{204092, 34019, 16509},
		PathLen:     3,
		Communities: []Community{{34019, 65000}, {34019, 65030}, {34019, 65031}, {64496, 100}, {64496, 2150}, {65512, 2006}},
		NextHop:     "89.234.186.6",
	}
	if got, _ := json.Marshal(e); string(got) != string(mustJSON(want)) {
		t.Errorf("event mismatch\n got %s\nwant %s", got, mustJSON(want))
	}
	if e.Communities[3].String() != "64496:100" {
		t.Errorf("community string %q", e.Communities[3].String())
	}
	if e.IPVersion() != 4 || e.Type.String() != "announcement" {
		t.Errorf("ip version %d, type %s", e.IPVersion(), e.Type)
	}
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func TestParseWithdrawalIPv6Uncompressed(t *testing.T) {
	// RIS Live sends withdrawn IPv6 prefixes uncompressed:
	// "2a12:ca42:0:0:0:0:0:0/32".
	msg, err := ParseMessage(sampleByID(t, "2405:4200:100::15-01a23de683c80001"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"2a12:ca42::/32", "2a12:ca45::/32", "2a12:ca47::/32", "2a02:6480::/32"}
	if len(msg.Events) != len(want) {
		t.Fatalf("got %d events, want %d", len(msg.Events), len(want))
	}
	for i, e := range msg.Events {
		if e.Type != Withdrawal || e.Prefix.String() != want[i] || e.IPVersion() != 6 {
			t.Errorf("event %d: %s %s", i, e.Type, e.Prefix)
		}
		if e.PeerIP != netip.MustParseAddr("2405:4200:100::15") || e.PeerASN != 24482 || e.Collector != "rrc00" {
			t.Errorf("event %d: peer %v AS%d at %s", i, e.PeerIP, e.PeerASN, e.Collector)
		}
	}
}

func TestParseAnnouncementAndWithdrawalInOneUpdate(t *testing.T) {
	msg, err := ParseMessage(sampleByID(t, "203.175.175.15-01a23de687ba000d"))
	if err != nil {
		t.Fatal(err)
	}
	if len(msg.Events) != 2 {
		t.Fatalf("got %d events", len(msg.Events))
	}
	// Withdrawals come first, as in the BGP UPDATE.
	if w := msg.Events[0]; w.Type != Withdrawal || w.Prefix.String() != "130.137.16.0/24" {
		t.Errorf("first event: %s %s", w.Type, w.Prefix)
	}
	a := msg.Events[1]
	if a.Type != Announcement || a.Prefix.String() != "89.174.228.0/24" || a.OriginASN != 206957 {
		t.Errorf("second event: %s %s origin %d", a.Type, a.Prefix, a.OriginASN)
	}
	// Prepending stays in the path: 24482, 29535 and twenty times 206957.
	if len(a.Path) != 22 || a.PathLen != 22 || a.PathHasSet {
		t.Errorf("path length %d/%d, set %v", len(a.Path), a.PathLen, a.PathHasSet)
	}
}

func TestParseASSet(t *testing.T) {
	tests := []struct {
		id       string
		prefix   string
		path     []uint32
		pathLen  int
		wantASN  uint32
		wantOrig bool
	}{
		// path: [202365,6939,12389,210756,42773,42773,[57251]]
		{"194.50.19.4-01a23de8725a0003", "164.215.66.0/24", []uint32{202365, 6939, 12389, 210756, 42773, 42773, 57251}, 7, 0, true},
		// path: [6894,4637,9498,56268,[135724]]
		{"5.57.81.186-01a23de9d44c0028", "103.57.80.0/22", []uint32{6894, 4637, 9498, 56268, 135724}, 5, 0, true},
	}
	for _, tc := range tests {
		t.Run(tc.prefix, func(t *testing.T) {
			msg, err := ParseMessage(sampleByID(t, tc.id))
			if err != nil {
				t.Fatal(err)
			}
			if len(msg.Events) != 1 {
				t.Fatalf("got %d events", len(msg.Events))
			}
			e := msg.Events[0]
			if e.Prefix.String() != tc.prefix {
				t.Errorf("prefix %s", e.Prefix)
			}
			if !e.PathHasSet || e.OriginIsSet != tc.wantOrig || e.OriginASN != tc.wantASN {
				t.Errorf("set %v, origin set %v, origin %d", e.PathHasSet, e.OriginIsSet, e.OriginASN)
			}
			if string(mustJSON(e.Path)) != string(mustJSON(tc.path)) || e.PathLen != tc.pathLen {
				t.Errorf("path %v (len %d), want %v (len %d)", e.Path, e.PathLen, tc.path, tc.pathLen)
			}
		})
	}
}

func TestParseASSetVariants(t *testing.T) {
	// The manual shows multi-element sets and allows them anywhere in the
	// path; the capture only had single-element sets at the end.
	tests := []struct {
		name        string
		path        string
		want        []uint32
		pathLen     int
		origin      uint32
		hasSet      bool
		originIsSet bool
	}{
		{"plain", `[1,2,3,4]`, []uint32{1, 2, 3, 4}, 4, 4, false, false},
		{"set at end", `[1,2,3,[64496,64497]]`, []uint32{1, 2, 3, 64496, 64497}, 4, 0, true, true},
		{"set in the middle", `[1,[2,3],4]`, []uint32{1, 2, 3, 4}, 3, 4, true, false},
		{"empty", `[]`, nil, 0, 0, false, false},
		{"32 bit", `[4200000000,65551]`, []uint32{4200000000, 65551}, 2, 65551, false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw := `{"type":"ris_message","data":{"timestamp":1568279796.63,"peer":"192.0.2.1","peer_asn":"64496","id":"x","host":"rrc21.ripe.net","type":"UPDATE","path":` + tc.path + `,"announcements":[{"next_hop":"192.0.2.1","prefixes":["192.0.3.0/24"]}]}}`
			msg, err := ParseMessage([]byte(raw))
			if err != nil {
				t.Fatal(err)
			}
			e := msg.Events[0]
			if string(mustJSON(e.Path)) != string(mustJSON(tc.want)) || e.PathLen != tc.pathLen || e.OriginASN != tc.origin || e.PathHasSet != tc.hasSet || e.OriginIsSet != tc.originIsSet {
				t.Errorf("got path %v len %d origin %d set %v originSet %v", e.Path, e.PathLen, e.OriginASN, e.PathHasSet, e.OriginIsSet)
			}
			if e.Collector != "rrc21" {
				t.Errorf("collector %q", e.Collector)
			}
		})
	}
}

func TestParseLargeUpdate(t *testing.T) {
	var largest Message
	for _, raw := range loadSamples(t) {
		msg, err := ParseMessage(raw)
		if err != nil {
			t.Fatal(err)
		}
		if len(msg.Events) > len(largest.Events) {
			largest = msg
		}
	}
	if len(largest.Events) < 400 {
		t.Fatalf("largest sample has %d prefixes", len(largest.Events))
	}
	seen := map[netip.Prefix]bool{}
	first := largest.Events[0]
	for _, e := range largest.Events {
		if seen[e.Prefix] {
			t.Errorf("prefix %s twice", e.Prefix)
		}
		seen[e.Prefix] = true
		// All prefixes of one UPDATE share the attributes, and the slices.
		if e.OriginASN != first.OriginASN || len(e.Path) != len(first.Path) || (len(e.Path) > 0 && &e.Path[0] != &first.Path[0]) {
			t.Fatalf("attributes differ within one UPDATE")
		}
	}
}

func TestParseNextHopWithLinkLocal(t *testing.T) {
	msg, err := ParseMessage(sampleByID(t, "2405:aa00:1::8-01a23de6e1a6000a"))
	if err != nil {
		t.Fatal(err)
	}
	e := msg.Events[0]
	if e.NextHop != "2001:de8:1d::20,fe80::fe0a:81ff:fefa:3615" {
		t.Errorf("next hop %q", e.NextHop)
	}
	// A route server peer: the peer's own ASN is not in the path.
	if e.PeerASN != 132213 || e.Path[0] != 6939 || e.OriginASN != 138435 {
		t.Errorf("peer AS%d, path %v", e.PeerASN, e.Path)
	}
}

func TestParseControlMessages(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		typ  string
		err  string
		sub  string
	}{
		{"error with params", `{"type":"ris_error","data":{"params":{"prefix":"not-a-prefix"},"message":"Unable to parse the specified 'prefix'"}}`, "ris_error", "Unable to parse the specified 'prefix'", ""},
		{"error unknown command", `{"type":"ris_error","data":{"message":"Unknown command type","command_type":"bogus"}}`, "ris_error", "Unknown command type", ""},
		{"error without message", `{"type":"ris_error","data":{"detail":"x"}}`, "ris_error", `{"detail":"x"}`, ""},
		{"pong", `{"type":"pong","data":null}`, "pong", "", ""},
		{"subscribe ok", `{"type":"ris_subscribe_ok","data":{"subscription":{"type":"UPDATE","prefix":"1.1.1.0/24","moreSpecific":true,"lessSpecific":false},"socketOptions":{"includeRaw":false,"acknowledge":true}}}`, "ris_subscribe_ok", "", `{"type":"UPDATE","prefix":"1.1.1.0/24","moreSpecific":true,"lessSpecific":false}`},
		{"rrc list", `{"type":"ris_rrc_list","data":["rrc00","rrc01"]}`, "ris_rrc_list", "", ""},
		{"unknown type", `{"type":"ris_future","data":{"x":1}}`, "ris_future", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			msg, err := ParseMessage([]byte(tc.raw))
			if err != nil {
				t.Fatal(err)
			}
			if msg.Type != tc.typ || msg.Error != tc.err || string(msg.Subscription) != tc.sub {
				t.Errorf("got type %q error %q sub %s", msg.Type, msg.Error, msg.Subscription)
			}
		})
	}
	// All three ris_error samples of the capture carry a message.
	n := 0
	for _, raw := range loadSamples(t) {
		if msg, _ := ParseMessage(raw); msg.Type == "ris_error" {
			n++
			if msg.Error == "" {
				t.Errorf("ris_error without text: %s", raw)
			}
		}
	}
	if n != 3 {
		t.Errorf("expected 3 ris_error samples, got %d", n)
	}
}

func TestParsePeerState(t *testing.T) {
	tests := []struct {
		name   string
		raw    string
		state  string
		resets bool
	}{
		{"manual example", `{"type":"ris_message","data":{"timestamp":1568365292.84,"peer":"192.0.2.1","peer_asn":"64496","id":"00-192-0-2-0-180513","host":"rrc00","type":"RIS_PEER_STATE","state":"down"}}`, "down", true},
		{"connected", `{"type":"ris_message","data":{"timestamp":1568365292.84,"peer":"192.0.2.1","peer_asn":"64496","id":"x","host":"rrc00","type":"RIS_PEER_STATE","state":"connected"}}`, "connected", false},
		{"notification cease", string(sampleByID(t, "2803:4dc0:50::1-01a23dee68860001")), PeerNotification, true},
		{"notification open error", string(sampleByID(t, "80.249.214.179-01a23deef1480000")), PeerNotification, true},
		{"notification connection rejected", `{"type":"ris_message","data":{"timestamp":1796335366.180,"peer":"63.222.113.41","peer_asn":"134823","id":"x","host":"rrc25.ripe.net","type":"NOTIFICATION","notification":{"code":6,"subcode":5,"data":"\u0006\u0005"}}}`, PeerNotification, false},
		{"open", string(sampleByID(t, "2001:7f8:20:101::209:66-01a23dee64760004")), PeerOpen, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			msg, err := ParseMessage([]byte(tc.raw))
			if err != nil {
				t.Fatal(err)
			}
			if msg.PeerState == nil {
				t.Fatal("no peer state")
			}
			if msg.PeerState.State != tc.state || msg.PeerState.resetsRoutes() != tc.resets {
				t.Errorf("state %q resets %v", msg.PeerState.State, msg.PeerState.resetsRoutes())
			}
			if !msg.PeerState.PeerIP.IsValid() || msg.PeerState.PeerASN == 0 || !strings.HasPrefix(msg.PeerState.Collector, "rrc") {
				t.Errorf("peer state incomplete: %+v", msg.PeerState)
			}
		})
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	tests := []struct {
		name string
		raw  string
	}{
		{"not json", `not json`},
		{"no type", `{"data":{}}`},
		{"bad peer", `{"type":"ris_message","data":{"timestamp":1,"peer":"nope","peer_asn":"1","host":"rrc00","type":"UPDATE"}}`},
		{"bad path element", `{"type":"ris_message","data":{"timestamp":1,"peer":"192.0.2.1","peer_asn":"1","host":"rrc00","type":"UPDATE","path":["x"]}}`},
		{"bad asn", `{"type":"ris_message","data":{"timestamp":1,"peer":"192.0.2.1","peer_asn":"AS1","host":"rrc00","type":"UPDATE"}}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseMessage([]byte(tc.raw)); err == nil {
				t.Error("expected an error")
			}
		})
	}
}

func TestParseSkipsBadPrefixes(t *testing.T) {
	raw := `{"type":"ris_message","data":{"timestamp":1568279796.63,"peer":"192.0.2.1","peer_asn":64496,"id":"x","host":"rrc21","type":"UPDATE","path":[64496],"announcements":[{"next_hop":"192.0.2.1","prefixes":["192.0.3.0/24","garbage","192.0.4.77/24"]}],"withdrawals":["also bad"]}}`
	msg, err := ParseMessage([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if msg.SkippedPrefixes != 2 || len(msg.Events) != 2 {
		t.Fatalf("skipped %d, events %d", msg.SkippedPrefixes, len(msg.Events))
	}
	// Host bits are cleared, and a numeric peer_asn is accepted.
	if msg.Events[1].Prefix.String() != "192.0.4.0/24" || msg.Events[0].PeerASN != 64496 {
		t.Errorf("events: %+v", msg.Events)
	}
}

func BenchmarkParseMessage(b *testing.B) {
	samples := loadSamples(b)
	var bytes int64
	for _, s := range samples {
		bytes += int64(len(s))
	}
	b.SetBytes(bytes / int64(len(samples)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ParseMessage(samples[i%len(samples)]); err != nil {
			b.Fatal(err)
		}
	}
}
