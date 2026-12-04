package routing

import (
	"bytes"
	"compress/bzip2"
	"encoding/binary"
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The files in testdata/mrt are excerpts of RouteViews archive files, see
// testdata/mrt/SOURCE.txt for origin and licence (CC BY 4.0).

func readMRTFixture(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "mrt", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseMRTRealFiles(t *testing.T) {
	cases := []struct {
		file             string
		records, events  int
		ribEntries       int
		first            string // the first event or route, rendered by describe
		firstRecordStamp string
	}{
		{file: "updates.route-views2.20261204.1000.head.mrt", records: 80, events: 113,
			first:            "announcement 84.205.66.0/24 peer AS11537 163.253.3.14 origin 12654 path [11537 1103 12654] len 3 communities [11537:2501] next hop 163.253.3.14",
			firstRecordStamp: "2026-12-04T10:00:19.815295Z"},
		{file: "updates.route-views6.20261204.0900.head.mrt", records: 80, events: 138,
			first:            "announcement 2a05:3e04::/32 peer AS209 2001:428::205:171:200:139 origin 29484 path [209 3356 6939 12329 29484 29484] len 6 communities [209:88 209:888 3356:3 3356:22 3356:86 3356:575 3356:601 3356:666 3356:901 3356:2007] next hop 2001:428::205:171:200:139",
			firstRecordStamp: "2026-12-04T09:00:00.404262Z"},
		{file: "rib.route-views.peru.20261204.1000.head.mrt", records: 40, ribEntries: 79,
			first: "route 1.0.0.0/24 peer AS13335 45.183.47.121 origin 13335 path [13335]", firstRecordStamp: "2026-12-04T10:00:00Z"},
		{file: "rib.route-views6.20261204.1000.head.mrt", records: 12, ribEntries: 179,
			first: "route ::/0 peer AS20912 2001:40d0::1e origin 3257 path [20912 3257]", firstRecordStamp: "2026-12-04T10:00:00Z"},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			recs, st, err := ParseMRT(readMRTFixture(t, tc.file), "route-views-test")
			if err != nil {
				t.Fatal(err)
			}
			if len(recs) != tc.records || int(st.Events) != tc.events || int(st.RIBEntries) != tc.ribEntries || st.Malformed != 0 || st.Unsupported != 0 {
				t.Fatalf("records %d, stats %+v", len(recs), st)
			}
			if got := recs[0].At.Format(time.RFC3339Nano); got != tc.firstRecordStamp {
				t.Errorf("first record at %s, want %s", got, tc.firstRecordStamp)
			}
			var first string
			withdrawals := 0
			for _, r := range recs {
				for i := range r.Events {
					e := &r.Events[i]
					if first == "" {
						first = describeEvent(e)
					}
					if e.Type == Withdrawal {
						withdrawals++
						if e.OriginASN != 0 || e.Path != nil {
							t.Errorf("withdrawal with origin or path: %+v", e)
						}
					}
					if e.Source != SourceRouteViews || e.Collector != "route-views-test" || !e.Prefix.IsValid() || e.Prefix != e.Prefix.Masked() {
						t.Errorf("event %+v", e)
					}
				}
				for _, s := range r.RIB {
					if first == "" {
						first = describeRoute(s)
					}
					if s.Collector != "route-views-test" || !s.PeerIP.IsValid() || s.PeerASN == 0 {
						t.Errorf("route %+v", s)
					}
				}
			}
			if first != tc.first {
				t.Errorf("first\n got  %s\n want %s", first, tc.first)
			}
			if tc.events > 0 && strings.Contains(tc.file, "route-views6") && withdrawals == 0 {
				t.Error("the IPv6 excerpt holds MP_UNREACH_NLRI withdrawals, none were decoded")
			}
		})
	}
}

func describeEvent(e *Event) string {
	var b strings.Builder
	b.WriteString(e.Type.String() + " " + e.Prefix.String() + " peer AS" + itoa(e.PeerASN) + " " + e.PeerIP.String())
	if e.Type == Announcement {
		b.WriteString(" origin " + itoa(e.OriginASN) + " path " + pathString(e.Path) + " len " + itoa(uint32(e.PathLen)))
		cs := make([]string, len(e.Communities))
		for i, c := range e.Communities {
			cs[i] = c.String()
		}
		b.WriteString(" communities [" + strings.Join(cs, " ") + "] next hop " + e.NextHop)
	}
	return b.String()
}

func describeRoute(s SeedRoute) string {
	return "route " + s.Prefix.String() + " peer AS" + itoa(s.PeerASN) + " " + s.PeerIP.String() + " origin " + itoa(s.OriginASN) + " path " + pathString(s.Path)
}

func itoa(v uint32) string { return strconv.FormatUint(uint64(v), 10) }

func pathString(p []uint32) string {
	s := make([]string, len(p))
	for i, a := range p {
		s[i] = itoa(a)
	}
	return "[" + strings.Join(s, " ") + "]"
}

// The archive serves bzip2. The excerpt compressed again must decode to the
// same records as the plain excerpt.
func TestMRTReaderBzip2(t *testing.T) {
	plain, _, err := ParseMRT(readMRTFixture(t, "updates.route-views2.20261204.1000.head.mrt"), "route-views2")
	if err != nil {
		t.Fatal(err)
	}
	r := NewMRTReader(bzip2.NewReader(bytes.NewReader(readMRTFixture(t, "updates.route-views2.20261204.1000.head.mrt.bz2"))), "route-views2", SourceRouteViews, 0)
	var got []MRTRecord
	for {
		rec, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, rec)
	}
	if !reflect.DeepEqual(got, plain) {
		t.Fatalf("bzip2 stream decoded to %d records, plain file to %d, or they differ", len(got), len(plain))
	}
}

// ---------------------------------------------------------------------------
// Synthetic records
// ---------------------------------------------------------------------------

type mrtBuf struct{ bytes.Buffer }

func (b *mrtBuf) u8(v uint8)   { b.WriteByte(v) }
func (b *mrtBuf) u16(v uint16) { b.Write(binary.BigEndian.AppendUint16(nil, v)) }
func (b *mrtBuf) u32(v uint32) { b.Write(binary.BigEndian.AppendUint32(nil, v)) }

func mrtRecord(typ, sub uint16, ts uint32, body []byte) []byte {
	var b mrtBuf
	b.u32(ts)
	b.u16(typ)
	b.u16(sub)
	b.u32(uint32(len(body)))
	b.Write(body)
	return b.Bytes()
}

// bgp4mpHeader writes peer AS, local AS, interface, AFI and both addresses.
func bgp4mpHeader(as4 bool, peerAS uint32, peer string) []byte {
	var b mrtBuf
	if as4 {
		b.u32(peerAS)
		b.u32(6447)
	} else {
		b.u16(uint16(peerAS))
		b.u16(6447)
	}
	b.u16(0)
	a := netip.MustParseAddr(peer)
	if a.Is4() {
		b.u16(afiIPv4)
		b.Write(a.AsSlice())
		b.Write(netip.MustParseAddr("192.0.2.254").AsSlice())
	} else {
		b.u16(afiIPv6)
		b.Write(a.AsSlice())
		b.Write(netip.MustParseAddr("2001:db8::fe").AsSlice())
	}
	return b.Bytes()
}

func bgpMessage(typ uint8, body []byte) []byte {
	var b mrtBuf
	b.Write(bytes.Repeat([]byte{0xff}, 16))
	b.u16(uint16(bgpHeaderLen + len(body)))
	b.u8(typ)
	b.Write(body)
	return b.Bytes()
}

func attr(flags, typ uint8, v []byte) []byte {
	var b mrtBuf
	if len(v) > 255 {
		flags |= 0x10
	}
	b.u8(flags)
	b.u8(typ)
	if flags&0x10 != 0 {
		b.u16(uint16(len(v)))
	} else {
		b.u8(uint8(len(v)))
	}
	b.Write(v)
	return b.Bytes()
}

type seg struct {
	typ  uint8
	asns []uint32
}

func asPathAttr(typ uint8, width int, segs ...seg) []byte {
	var b mrtBuf
	for _, s := range segs {
		b.u8(s.typ)
		b.u8(uint8(len(s.asns)))
		for _, a := range s.asns {
			if width == 4 {
				b.u32(a)
			} else {
				b.u16(uint16(a))
			}
		}
	}
	return attr(0x40, typ, b.Bytes())
}

func nlri(addPath bool, prefixes ...string) []byte {
	var b mrtBuf
	for i, p := range prefixes {
		pp := netip.MustParsePrefix(p)
		if addPath {
			b.u32(uint32(i + 1))
		}
		b.u8(uint8(pp.Bits()))
		b.Write(pp.Addr().AsSlice()[:(pp.Bits()+7)/8])
	}
	return b.Bytes()
}

func update(withdrawn, attrs, announced []byte) []byte {
	var b mrtBuf
	b.u16(uint16(len(withdrawn)))
	b.Write(withdrawn)
	b.u16(uint16(len(attrs)))
	b.Write(attrs)
	b.Write(announced)
	return b.Bytes()
}

func concat(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func mpReach(afi uint16, nh string, addPath bool, prefixes ...string) []byte {
	var b mrtBuf
	b.u16(afi)
	b.u8(safiUnicast)
	a := netip.MustParseAddr(nh).AsSlice()
	b.u8(uint8(len(a)))
	b.Write(a)
	b.u8(0)
	b.Write(nlri(addPath, prefixes...))
	return attr(0x80, attrMPReach, b.Bytes())
}

func mpUnreach(afi uint16, addPath bool, prefixes ...string) []byte {
	var b mrtBuf
	b.u16(afi)
	b.u8(safiUnicast)
	b.Write(nlri(addPath, prefixes...))
	return attr(0x80, attrMPUnreach, b.Bytes())
}

const synthTS = 1796378400 // 2026-12-04T10:00:00Z

func TestMRTSynthetic(t *testing.T) {
	as4Seq := func(asns ...uint32) []byte { return asPathAttr(attrASPath, 4, seg{segASSequence, asns}) }
	cases := []struct {
		name   string
		record []byte
		// want lists the expected events and peer states, rendered.
		want      []string
		malformed bool
		skipped   int
	}{
		{
			name: "IPv4 announcement and withdrawal, AS4 session, ET microseconds",
			record: mrtRecord(mrtBGP4MPET, bgp4mpMessageAS4, synthTS, concat([]byte{0, 0x07, 0xa1, 0x20}, // 500,000 µs
				bgp4mpHeader(true, 4200000001, "198.51.100.1"),
				bgpMessage(bgpUpdate, update(nlri(false, "203.0.113.0/24"),
					concat(attr(0x40, 1, []byte{0}), as4Seq(4200000001, 3356, 64496), attr(0x40, attrNextHop, []byte{198, 51, 100, 1}),
						attr(0xc0, attrCommunities, []byte{0xff, 0xff, 0xff, 0x01, 0x0d, 0x1c, 0x00, 0x64})),
					nlri(false, "192.0.2.0/24", "198.18.0.0/15"))))),
			want: []string{
				"10:00:00.5 withdrawal 203.0.113.0/24 peer AS4200000001 198.51.100.1",
				"10:00:00.5 announcement 192.0.2.0/24 peer AS4200000001 198.51.100.1 origin 64496 path [4200000001 3356 64496] len 3 communities [65535:65281 3356:100] next hop 198.51.100.1",
				"10:00:00.5 announcement 198.18.0.0/15 peer AS4200000001 198.51.100.1 origin 64496 path [4200000001 3356 64496] len 3 communities [65535:65281 3356:100] next hop 198.51.100.1",
			},
		},
		{
			name: "IPv6 through MP_REACH_NLRI and MP_UNREACH_NLRI",
			record: mrtRecord(mrtBGP4MP, bgp4mpMessageAS4, synthTS, concat(bgp4mpHeader(true, 64500, "2001:db8::1"),
				bgpMessage(bgpUpdate, update(nil,
					concat(as4Seq(64500, 64511), mpReach(afiIPv6, "2001:db8::1", false, "2001:db8:100::/40", "2001:db8:200::/48"),
						mpUnreach(afiIPv6, false, "2001:db8:300::/48")), nil)))),
			want: []string{
				"10:00:00 withdrawal 2001:db8:300::/48 peer AS64500 2001:db8::1",
				"10:00:00 announcement 2001:db8:100::/40 peer AS64500 2001:db8::1 origin 64511 path [64500 64511] len 2 communities [] next hop 2001:db8::1",
				"10:00:00 announcement 2001:db8:200::/48 peer AS64500 2001:db8::1 origin 64511 path [64500 64511] len 2 communities [] next hop 2001:db8::1",
			},
		},
		{
			name: "two-byte session: AS4_PATH replaces AS_TRANS (RFC 6793)",
			record: mrtRecord(mrtBGP4MP, bgp4mpMessage, synthTS, concat(bgp4mpHeader(false, 64500, "198.51.100.2"),
				bgpMessage(bgpUpdate, update(nil,
					concat(asPathAttr(attrASPath, 2, seg{segASSequence, []uint32{64500, asTrans, asTrans}}),
						asPathAttr(attrAS4Path, 4, seg{segASSequence, []uint32{4200000002, 4200000003}})),
					nlri(false, "192.0.2.0/25"))))),
			want: []string{"10:00:00 announcement 192.0.2.0/25 peer AS64500 198.51.100.2 origin 4200000003 path [64500 4200000002 4200000003] len 3 communities [] next hop "},
		},
		{
			name: "AS_SET at the end: no single origin; confederation segments do not count",
			record: mrtRecord(mrtBGP4MP, bgp4mpMessageAS4, synthTS, concat(bgp4mpHeader(true, 64500, "198.51.100.3"),
				bgpMessage(bgpUpdate, update(nil,
					asPathAttr(attrASPath, 4, seg{segConfedSequence, []uint32{65001}}, seg{segASSequence, []uint32{64500, 64501}}, seg{segASSet, []uint32{64502, 64503}}),
					nlri(false, "192.0.2.128/25"))))),
			want: []string{"10:00:00 announcement 192.0.2.128/25 peer AS64500 198.51.100.3 origin 0 path [64500 64501 64502 64503] len 3 communities [] next hop "},
		},
		{
			name: "ADD-PATH: path identifiers before every prefix",
			record: mrtRecord(mrtBGP4MP, bgp4mpMessageAS4AddPath, synthTS, concat(bgp4mpHeader(true, 64500, "198.51.100.4"),
				bgpMessage(bgpUpdate, update(nlri(true, "203.0.113.0/24"), as4Seq(64500, 64496), nlri(true, "192.0.2.0/24"))))),
			want: []string{
				"10:00:00 withdrawal 203.0.113.0/24 peer AS64500 198.51.100.4",
				"10:00:00 announcement 192.0.2.0/24 peer AS64500 198.51.100.4 origin 64496 path [64500 64496] len 2 communities [] next hop ",
			},
		},
		{
			name: "multicast in MP_REACH_NLRI is skipped, not misread",
			record: mrtRecord(mrtBGP4MP, bgp4mpMessageAS4, synthTS, concat(bgp4mpHeader(true, 64500, "198.51.100.5"),
				bgpMessage(bgpUpdate, update(nil, concat(as4Seq(64500), attr(0x80, attrMPReach, []byte{0, 1, 2, 4, 198, 51, 100, 5, 0, 24, 192, 0, 2})), nil)))),
			skipped: 1,
		},
		{
			name:   "session established",
			record: mrtRecord(mrtBGP4MP, bgp4mpStateChangeAS4, synthTS, concat(bgp4mpHeader(true, 64500, "198.51.100.6"), []byte{0, 5, 0, 6})),
			want:   []string{"10:00:00 peer AS64500 198.51.100.6 up"},
		},
		{
			name:   "session lost",
			record: mrtRecord(mrtBGP4MP, bgp4mpStateChange, synthTS, concat(bgp4mpHeader(false, 64500, "198.51.100.6"), []byte{0, 6, 0, 1})),
			want:   []string{"10:00:00 peer AS64500 198.51.100.6 down"},
		},
		{
			name:   "a step of the state machine without routes is ignored",
			record: mrtRecord(mrtBGP4MP, bgp4mpStateChangeAS4, synthTS, concat(bgp4mpHeader(true, 64500, "198.51.100.6"), []byte{0, 1, 0, 2})),
		},
		{
			name:   "OPEN and NOTIFICATION become session changes",
			record: concat(mrtRecord(mrtBGP4MP, bgp4mpMessageAS4, synthTS, concat(bgp4mpHeader(true, 64500, "198.51.100.7"), bgpMessage(bgpOpen, []byte{4, 0xfb, 0xf4, 0, 180, 1, 2, 3, 4, 0}))), mrtRecord(mrtBGP4MP, bgp4mpMessageAS4, synthTS, concat(bgp4mpHeader(true, 64500, "198.51.100.7"), bgpMessage(bgpNotification, []byte{6, 4})))),
			want:   []string{"10:00:00 peer AS64500 198.51.100.7 open", "10:00:00 peer AS64500 198.51.100.7 notification 6/4"},
		},
		{
			name:   "KEEPALIVE carries nothing",
			record: mrtRecord(mrtBGP4MP, bgp4mpMessageAS4, synthTS, concat(bgp4mpHeader(true, 64500, "198.51.100.7"), bgpMessage(bgpKeepalive, nil))),
		},
		{
			name: "attribute length beyond the message",
			record: mrtRecord(mrtBGP4MP, bgp4mpMessageAS4, synthTS, concat(bgp4mpHeader(true, 64500, "198.51.100.8"),
				bgpMessage(bgpUpdate, update(nil, []byte{0x40, attrASPath, 200, 2, 1}, nil)))),
			malformed: true,
		},
		{
			name: "prefix longer than 32 bits",
			record: mrtRecord(mrtBGP4MP, bgp4mpMessageAS4, synthTS, concat(bgp4mpHeader(true, 64500, "198.51.100.8"),
				bgpMessage(bgpUpdate, update([]byte{33, 1, 2, 3, 4, 5}, nil, nil)))),
			malformed: true,
		},
		{
			name: "BGP length shorter than the header",
			record: mrtRecord(mrtBGP4MP, bgp4mpMessageAS4, synthTS, concat(bgp4mpHeader(true, 64500, "198.51.100.8"),
				bytes.Repeat([]byte{0xff}, 16), []byte{0, 10, bgpUpdate})),
			malformed: true,
		},
		{
			name:      "unknown address family",
			record:    mrtRecord(mrtBGP4MP, bgp4mpMessageAS4, synthTS, []byte{0, 0, 0, 1, 0, 0, 0, 2, 0, 0, 0, 9, 1, 2, 3, 4}),
			malformed: true,
		},
		{
			name:      "RIB entry of a peer that is not in the index table",
			record:    mrtRecord(mrtTableDumpV2, tdv2RIBIPv4Unicast, synthTS, []byte{0, 0, 0, 1, 24, 192, 0, 2, 0, 1, 0, 7, 0, 0, 0, 0, 0, 0}),
			malformed: true,
		},
		{
			name:   "other MRT types are skipped",
			record: concat(mrtRecord(12, 1, synthTS, []byte{1, 2, 3}), mrtRecord(mrtTableDumpV2, tdv2RIBIPv4Multicast, synthTS, nil)),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recs, st, err := ParseMRT(tc.record, "route-views-test")
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, r := range recs {
				for i := range r.Events {
					got = append(got, r.Events[i].At.Format("15:04:05.999")+" "+describeEvent(&r.Events[i]))
				}
				if p := r.PeerState; p != nil {
					s := p.At.Format("15:04:05.999") + " peer AS" + itoa(p.PeerASN) + " " + p.PeerIP.String() + " " + p.State
					if p.State == PeerNotification {
						s += " " + itoa(uint32(p.Code)) + "/" + itoa(uint32(p.Subcode))
					}
					got = append(got, s)
				}
			}
			if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
			}
			if (st.Malformed > 0) != tc.malformed {
				t.Errorf("malformed %d (%s), want %v", st.Malformed, st.LastMalforms, tc.malformed)
			}
			if int(st.Skipped) != tc.skipped {
				t.Errorf("skipped %d, want %d", st.Skipped, tc.skipped)
			}
		})
	}
}

// A malformed record is skipped and the next one is read: the framing is
// intact, only the body was wrong.
func TestMRTMalformedRecordDoesNotStopTheFile(t *testing.T) {
	bad := mrtRecord(mrtBGP4MP, bgp4mpMessageAS4, synthTS, []byte{1, 2, 3})
	good := readMRTFixture(t, "updates.route-views2.20261204.1000.head.mrt")
	recs, st, err := ParseMRT(concat(bad, good), "x")
	if err != nil || st.Malformed != 1 || len(recs) != 81 || st.Events != 113 {
		t.Fatalf("records %d, stats %+v, err %v", len(recs), st, err)
	}
}

func TestMRTFramingErrors(t *testing.T) {
	good := readMRTFixture(t, "updates.route-views2.20261204.1000.head.mrt")
	huge := mrtRecord(mrtBGP4MP, bgp4mpMessageAS4, synthTS, nil)
	binary.BigEndian.PutUint32(huge[8:], DefaultMRTMaxRecordBytes+1)
	cases := map[string]struct {
		data []byte
		err  error
	}{
		"header cut":             {good[:7], ErrMRTTruncated},
		"body cut":               {good[:40], ErrMRTTruncated},
		"last record cut":        {good[:len(good)-1], ErrMRTTruncated},
		"length above the limit": {huge, ErrMRTRecordTooLong},
	}
	for name, tc := range cases {
		recs, _, err := ParseMRT(tc.data, "x")
		if !errors.Is(err, tc.err) {
			t.Errorf("%s: err %v, want %v (records %d)", name, err, tc.err, len(recs))
		}
	}
	if _, _, err := ParseMRT(nil, "x"); err != nil {
		t.Errorf("empty file: %v", err)
	}
}

// FuzzParseMRT feeds arbitrary bytes through the decoder. It must never
// panic, never read past a buffer and only produce well-formed events.
func FuzzParseMRT(f *testing.F) {
	files, _ := filepath.Glob(filepath.Join("testdata", "mrt", "*.mrt"))
	for _, name := range files {
		b, err := os.ReadFile(name)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
		// The first records alone keep the seeds small for the mutator.
		if len(b) > 2048 {
			f.Add(b[:2048])
		}
	}
	f.Add(mrtRecord(mrtBGP4MP, bgp4mpStateChangeAS4, synthTS, concat(bgp4mpHeader(true, 64500, "198.51.100.6"), []byte{0, 5, 0, 6})))
	f.Add(mrtRecord(mrtBGP4MP, bgp4mpMessage, synthTS, concat(bgp4mpHeader(false, 64500, "198.51.100.2"),
		bgpMessage(bgpUpdate, update(nil, concat(asPathAttr(attrASPath, 2, seg{segASSequence, []uint32{64500, asTrans}}),
			asPathAttr(attrAS4Path, 4, seg{segASSequence, []uint32{4200000002}})), nlri(false, "192.0.2.0/25"))))))
	f.Add(mrtRecord(mrtBGP4MP, bgp4mpMessageAS4AddPath, synthTS, concat(bgp4mpHeader(true, 64500, "2001:db8::4"),
		bgpMessage(bgpUpdate, update(nil, concat(asPathAttr(attrASPath, 4, seg{segASSet, []uint32{1, 2}}),
			mpReach(afiIPv6, "2001:db8::1", true, "2001:db8::/32"), mpUnreach(afiIPv6, true, "2001:db8:1::/48")), nil)))))
	f.Fuzz(func(t *testing.T, data []byte) {
		recs, st, _ := ParseMRT(data, "fuzz")
		if st.BytesRead > int64(len(data)) {
			t.Fatalf("read %d bytes of %d", st.BytesRead, len(data))
		}
		var events uint64
		for _, r := range recs {
			for i := range r.Events {
				e := &r.Events[i]
				events++
				if !e.Prefix.IsValid() || e.Prefix != e.Prefix.Masked() || e.Source != SourceRouteViews || e.Collector != "fuzz" {
					t.Fatalf("event %+v", e)
				}
				if e.Type != Announcement && e.Type != Withdrawal {
					t.Fatalf("type %d", e.Type)
				}
				if len(e.Path) > maxPathASNs || e.PathLen > len(e.Path) {
					t.Fatalf("path of %d ASNs, length %d", len(e.Path), e.PathLen)
				}
				if e.OriginIsSet && e.OriginASN != 0 {
					t.Fatalf("origin %d for a path ending in a set", e.OriginASN)
				}
			}
			for _, s := range r.RIB {
				if !s.Prefix.IsValid() || s.Prefix != s.Prefix.Masked() || len(s.Path) > maxPathASNs {
					t.Fatalf("route %+v", s)
				}
			}
		}
		if events != st.Events {
			t.Fatalf("%d events returned, %d counted", events, st.Events)
		}
	})
}

func BenchmarkParseMRT(b *testing.B) {
	data := readMRTFixture(b, "updates.route-views2.20261204.1000.head.mrt")
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		if _, _, err := ParseMRT(data, "route-views2"); err != nil {
			b.Fatal(err)
		}
	}
}
