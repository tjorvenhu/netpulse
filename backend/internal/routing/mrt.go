package routing

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"time"
)

// MRT record types and subtypes (RFC 6396, RFC 8050 for ADD-PATH).
const (
	mrtTableDumpV2 = 13
	mrtBGP4MP      = 16
	mrtBGP4MPET    = 17

	bgp4mpStateChange            = 0
	bgp4mpMessage                = 1
	bgp4mpMessageAS4             = 4
	bgp4mpStateChangeAS4         = 5
	bgp4mpMessageLocal           = 6
	bgp4mpMessageAS4Local        = 7
	bgp4mpMessageAddPath         = 8
	bgp4mpMessageAS4AddPath      = 9
	bgp4mpMessageLocalAddPath    = 10
	bgp4mpMessageAS4LocalAddPath = 11

	tdv2PeerIndexTable        = 1
	tdv2RIBIPv4Unicast        = 2
	tdv2RIBIPv4Multicast      = 3
	tdv2RIBIPv6Unicast        = 4
	tdv2RIBIPv6Multicast      = 5
	tdv2RIBGeneric            = 6
	tdv2RIBIPv4UnicastAddPath = 8
	tdv2RIBIPv4MultiAddPath   = 9
	tdv2RIBIPv6UnicastAddPath = 10
	tdv2RIBIPv6MultiAddPath   = 11
	tdv2RIBGenericAddPath     = 12
)

// BGP message types and path attributes used here (RFC 4271, 4760, 1997, 6793).
const (
	bgpOpen         = 1
	bgpUpdate       = 2
	bgpNotification = 3
	bgpKeepalive    = 4

	attrASPath      = 2
	attrNextHop     = 3
	attrCommunities = 8
	attrMPReach     = 14
	attrMPUnreach   = 15
	attrAS4Path     = 17

	segASSet          = 1
	segASSequence     = 2
	segConfedSequence = 3
	segConfedSet      = 4

	afiIPv4      = 1
	afiIPv6      = 2
	safiUnicast  = 1
	bgpHeaderLen = 19
	asTrans      = 23456

	fsmEstablished = 6
)

// DefaultMRTMaxRecordBytes bounds one MRT record. A BGP message is at most
// 65,535 bytes (RFC 8654); a RIB entry of a large collector or a peer index
// table can be bigger, but not by orders of magnitude.
const DefaultMRTMaxRecordBytes = 4 << 20

// Errors of the MRT reader. A framing error ends the file: the reader cannot
// know where the next record starts. A malformed record body is skipped and
// counted.
var (
	ErrMRTTruncated     = errors.New("routing: MRT record is truncated")
	ErrMRTRecordTooLong = errors.New("routing: MRT record exceeds the size limit")
)

// MRTRecord is one decoded MRT record. At most one of Events, PeerState and
// RIB is set; records of other types have none of them.
type MRTRecord struct {
	Type, Subtype uint16
	At            time.Time
	// Events of a BGP UPDATE: one per withdrawn and per announced prefix,
	// withdrawals first, as ParseMessage does for RIS Live.
	Events []Event
	// PeerState of a STATE_CHANGE that ended or established a session, of a
	// BGP OPEN and of a BGP NOTIFICATION.
	PeerState *PeerState
	// RIB holds the routes of one TABLE_DUMP_V2 RIB record.
	RIB []SeedRoute
	// SkippedPrefixes counts prefixes that are not IPv4 or IPv6 unicast or
	// that could not be decoded.
	SkippedPrefixes int
}

// MRTStats counts what a reader saw.
type MRTStats struct {
	Records      uint64
	Updates      uint64 // BGP UPDATE messages
	Events       uint64
	PeerStates   uint64
	RIBEntries   uint64 // routes of TABLE_DUMP_V2 records
	PeerTables   uint64
	Unsupported  uint64 // records of other types and subtypes, skipped
	Malformed    uint64 // records whose body could not be decoded, skipped
	Skipped      uint64 // prefixes skipped inside decoded records
	BytesRead    int64
	LastMalforms string // the last decoding error, for the log
}

type mrtPeer struct {
	ip  netip.Addr
	asn uint32
}

// MRTReader decodes MRT records one by one from a stream. It never reads past
// the size limit of a record and never trusts a length field: every field is
// checked against the bytes that are left.
type MRTReader struct {
	r         io.Reader
	collector string
	source    string
	maxRecord int
	peers     []mrtPeer
	hdr       [12]byte
	buf       []byte
	Stats     MRTStats
}

// NewMRTReader reads MRT from r. collector and source are copied into every
// event (Event.Collector, Event.Source). maxRecordBytes <= 0 uses
// DefaultMRTMaxRecordBytes.
func NewMRTReader(r io.Reader, collector, source string, maxRecordBytes int) *MRTReader {
	if maxRecordBytes <= 0 {
		maxRecordBytes = DefaultMRTMaxRecordBytes
	}
	return &MRTReader{r: r, collector: collector, source: source, maxRecord: maxRecordBytes}
}

// Next returns the next record. It returns io.EOF after the last complete
// record, ErrMRTTruncated if the stream ends inside a record and
// ErrMRTRecordTooLong for a length above the limit. A record whose body
// cannot be decoded is returned without events and counted in
// Stats.Malformed; reading continues with the next record.
func (m *MRTReader) Next() (MRTRecord, error) {
	n, err := io.ReadFull(m.r, m.hdr[:])
	m.Stats.BytesRead += int64(n)
	if err != nil {
		if errors.Is(err, io.EOF) {
			return MRTRecord{}, io.EOF
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return MRTRecord{}, ErrMRTTruncated
		}
		return MRTRecord{}, err
	}
	ts := binary.BigEndian.Uint32(m.hdr[0:4])
	rec := MRTRecord{
		Type:    binary.BigEndian.Uint16(m.hdr[4:6]),
		Subtype: binary.BigEndian.Uint16(m.hdr[6:8]),
		At:      time.Unix(int64(ts), 0).UTC(),
	}
	length := binary.BigEndian.Uint32(m.hdr[8:12])
	if uint64(length) > uint64(m.maxRecord) {
		return rec, fmt.Errorf("%w: %d bytes, limit %d", ErrMRTRecordTooLong, length, m.maxRecord)
	}
	var body []byte
	if cap(m.buf) >= int(length) {
		body = m.buf[:length]
		n, err = io.ReadFull(m.r, body)
		m.Stats.BytesRead += int64(n)
	} else {
		// Grow with the data that actually arrives, so that a length field
		// that lies costs no large allocation.
		bb := bytes.NewBuffer(m.buf[:0])
		bb.Grow(min(int(length), 64<<10))
		var nn int64
		nn, err = io.CopyN(bb, m.r, int64(length))
		m.Stats.BytesRead += nn
		body, m.buf = bb.Bytes(), bb.Bytes()
		if err == nil && len(body) != int(length) {
			err = io.ErrUnexpectedEOF
		}
	}
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return rec, ErrMRTTruncated
		}
		return rec, err
	}
	m.Stats.Records++
	if derr := m.decode(&rec, body); derr != nil {
		m.Stats.Malformed++
		m.Stats.LastMalforms = derr.Error()
		rec.Events, rec.PeerState, rec.RIB = nil, nil, nil
		return rec, nil
	}
	m.Stats.Events += uint64(len(rec.Events))
	m.Stats.RIBEntries += uint64(len(rec.RIB))
	m.Stats.Skipped += uint64(rec.SkippedPrefixes)
	if rec.PeerState != nil {
		m.Stats.PeerStates++
	}
	return rec, nil
}

// ParseMRT decodes a whole uncompressed MRT file held in memory. It is the
// entry point of the fuzz test; the service streams with MRTReader.
func ParseMRT(data []byte, collector string) ([]MRTRecord, MRTStats, error) {
	r := NewMRTReader(&byteReader{b: data}, collector, SourceRouteViews, DefaultMRTMaxRecordBytes)
	var out []MRTRecord
	for {
		rec, err := r.Next()
		if errors.Is(err, io.EOF) {
			return out, r.Stats, nil
		}
		if err != nil {
			return out, r.Stats, err
		}
		out = append(out, rec)
	}
}

type byteReader struct{ b []byte }

func (b *byteReader) Read(p []byte) (int, error) {
	if len(b.b) == 0 {
		return 0, io.EOF
	}
	n := copy(p, b.b)
	b.b = b.b[n:]
	return n, nil
}

// cursor reads big-endian fields and fails instead of reading past the end.
type cursor struct {
	b   []byte
	err error
}

var errShort = errors.New("field runs past the end")

func (c *cursor) take(n int) []byte {
	if c.err != nil {
		return nil
	}
	if n < 0 || n > len(c.b) {
		c.err = errShort
		return nil
	}
	v := c.b[:n]
	c.b = c.b[n:]
	return v
}

func (c *cursor) u8() uint8 {
	if v := c.take(1); v != nil {
		return v[0]
	}
	return 0
}

func (c *cursor) u16() uint16 {
	if v := c.take(2); v != nil {
		return binary.BigEndian.Uint16(v)
	}
	return 0
}

func (c *cursor) u32() uint32 {
	if v := c.take(4); v != nil {
		return binary.BigEndian.Uint32(v)
	}
	return 0
}

func (c *cursor) addr(v6 bool) netip.Addr {
	if v6 {
		if v := c.take(16); v != nil {
			return netip.AddrFrom16([16]byte(v)).Unmap()
		}
		return netip.Addr{}
	}
	if v := c.take(4); v != nil {
		return netip.AddrFrom4([4]byte(v))
	}
	return netip.Addr{}
}

func (m *MRTReader) decode(rec *MRTRecord, body []byte) error {
	switch rec.Type {
	case mrtBGP4MP, mrtBGP4MPET:
		c := &cursor{b: body}
		if rec.Type == mrtBGP4MPET {
			us := c.u32()
			if c.err != nil {
				return fmt.Errorf("BGP4MP_ET timestamp: %w", c.err)
			}
			if us < 1_000_000 {
				rec.At = rec.At.Add(time.Duration(us) * time.Microsecond)
			}
		}
		return m.decodeBGP4MP(rec, c)
	case mrtTableDumpV2:
		return m.decodeTableDumpV2(rec, &cursor{b: body})
	}
	m.Stats.Unsupported++
	return nil
}

// ---------------------------------------------------------------------------
// BGP4MP
// ---------------------------------------------------------------------------

func (m *MRTReader) decodeBGP4MP(rec *MRTRecord, c *cursor) error {
	var as4, addPath, state bool
	switch rec.Subtype {
	case bgp4mpMessage, bgp4mpMessageLocal:
	case bgp4mpMessageAS4, bgp4mpMessageAS4Local:
		as4 = true
	case bgp4mpMessageAddPath, bgp4mpMessageLocalAddPath:
		addPath = true
	case bgp4mpMessageAS4AddPath, bgp4mpMessageAS4LocalAddPath:
		as4, addPath = true, true
	case bgp4mpStateChange:
		state = true
	case bgp4mpStateChangeAS4:
		as4, state = true, true
	default:
		m.Stats.Unsupported++
		return nil
	}
	var peerAS uint32
	if as4 {
		peerAS = c.u32()
		c.u32() // local AS
	} else {
		peerAS = uint32(c.u16())
		c.u16()
	}
	c.u16() // interface index
	afi := c.u16()
	if c.err == nil && afi != afiIPv4 && afi != afiIPv6 {
		return fmt.Errorf("BGP4MP: address family %d", afi)
	}
	peerIP := c.addr(afi == afiIPv6)
	c.addr(afi == afiIPv6) // local address
	if c.err != nil {
		return fmt.Errorf("BGP4MP header: %w", c.err)
	}
	if state {
		oldState, newState := c.u16(), c.u16()
		if c.err != nil {
			return fmt.Errorf("BGP4MP state change: %w", c.err)
		}
		var s string
		switch {
		case newState == fsmEstablished && oldState != fsmEstablished:
			s = "up"
		case oldState == fsmEstablished && newState != fsmEstablished:
			s = "down"
		default:
			return nil // a step of the FSM that does not change the routes
		}
		rec.PeerState = &PeerState{At: rec.At, Collector: m.collector, PeerASN: peerAS, PeerIP: peerIP, State: s}
		return nil
	}

	// The BGP message: 16 byte marker, length, type.
	if len(c.b) < bgpHeaderLen {
		return fmt.Errorf("BGP message: %d bytes", len(c.b))
	}
	c.take(16)
	msgLen := int(c.u16())
	msgType := c.u8()
	if msgLen < bgpHeaderLen || msgLen-bgpHeaderLen > len(c.b) {
		return fmt.Errorf("BGP message length %d, %d bytes left", msgLen, len(c.b)+bgpHeaderLen)
	}
	msg := &cursor{b: c.take(msgLen - bgpHeaderLen)}
	switch msgType {
	case bgpUpdate:
		m.Stats.Updates++
		return m.decodeUpdate(rec, msg, peerAS, peerIP, as4, addPath)
	case bgpOpen:
		rec.PeerState = &PeerState{At: rec.At, Collector: m.collector, PeerASN: peerAS, PeerIP: peerIP, State: PeerOpen}
	case bgpNotification:
		code, sub := msg.u8(), msg.u8()
		if msg.err != nil {
			return fmt.Errorf("BGP NOTIFICATION: %w", msg.err)
		}
		rec.PeerState = &PeerState{At: rec.At, Collector: m.collector, PeerASN: peerAS, PeerIP: peerIP,
			State: PeerNotification, Code: int(code), Subcode: int(sub)}
	case bgpKeepalive:
	default:
		return fmt.Errorf("BGP message type %d", msgType)
	}
	return nil
}

// pathAttrs is what this package keeps of the path attributes.
type pathAttrs struct {
	path        []uint32
	pathLen     int
	hasSet      bool
	originIsSet bool
	communities []Community
	nextHop     string
	reach       []netip.Prefix // MP_REACH_NLRI, IPv4 or IPv6 unicast
	unreach     []netip.Prefix // MP_UNREACH_NLRI
	skipped     int
}

func (m *MRTReader) decodeUpdate(rec *MRTRecord, c *cursor, peerAS uint32, peerIP netip.Addr, as4, addPath bool) error {
	wlen := int(c.u16())
	withdrawn := c.take(wlen)
	alen := int(c.u16())
	attrBytes := c.take(alen)
	if c.err != nil {
		return fmt.Errorf("UPDATE: %w", c.err)
	}
	nlri := c.b
	var pa pathAttrs
	if err := parseAttrs(&pa, attrBytes, as4, addPath, false); err != nil {
		return err
	}
	wd, skipW, err := parseNLRI(withdrawn, false, addPath)
	if err != nil {
		return fmt.Errorf("withdrawn routes: %w", err)
	}
	ann, skipA, err := parseNLRI(nlri, false, addPath)
	if err != nil {
		return fmt.Errorf("NLRI: %w", err)
	}
	rec.SkippedPrefixes = skipW + skipA + pa.skipped
	wd = append(wd, pa.unreach...)
	ann = append(ann, pa.reach...)
	if len(wd)+len(ann) == 0 {
		return nil
	}
	var origin uint32
	if n := len(pa.path); n > 0 && !pa.originIsSet {
		origin = pa.path[n-1]
	}
	base := Event{At: rec.At, Source: m.source, Collector: m.collector, PeerASN: peerAS, PeerIP: peerIP}
	rec.Events = make([]Event, 0, len(wd)+len(ann))
	for _, p := range wd {
		e := base
		e.Type, e.Prefix = Withdrawal, p
		rec.Events = append(rec.Events, e)
	}
	for _, p := range ann {
		e := base
		e.Type, e.Prefix = Announcement, p
		e.OriginASN, e.Path, e.PathLen = origin, pa.path, pa.pathLen
		e.PathHasSet, e.OriginIsSet = pa.hasSet, pa.originIsSet
		e.Communities, e.NextHop = pa.communities, pa.nextHop
		rec.Events = append(rec.Events, e)
	}
	return nil
}

// parseAttrs decodes the path attributes. ribEntry selects the abbreviated
// MP_REACH_NLRI of TABLE_DUMP_V2 (RFC 6396 section 4.3.4), which holds only
// the next hop.
func parseAttrs(pa *pathAttrs, b []byte, as4, addPath, ribEntry bool) error {
	c := &cursor{b: b}
	var as2Path, as4Path *asPath
	for len(c.b) > 0 {
		flags := c.u8()
		typ := c.u8()
		var l int
		if flags&0x10 != 0 {
			l = int(c.u16())
		} else {
			l = int(c.u8())
		}
		v := c.take(l)
		if c.err != nil {
			return fmt.Errorf("path attribute %d: %w", typ, c.err)
		}
		switch typ {
		case attrASPath:
			p, err := parseASPath(v, as4)
			if err != nil {
				return err
			}
			as2Path = p
		case attrAS4Path:
			p, err := parseASPath(v, true)
			if err != nil {
				return err
			}
			as4Path = p
		case attrNextHop:
			if len(v) == 4 {
				pa.nextHop = netip.AddrFrom4([4]byte(v)).String()
			}
		case attrCommunities:
			if len(v)%4 != 0 {
				return fmt.Errorf("COMMUNITIES length %d", len(v))
			}
			pa.communities = make([]Community, 0, len(v)/4)
			for i := 0; i+4 <= len(v); i += 4 {
				pa.communities = append(pa.communities, Community{uint32(binary.BigEndian.Uint16(v[i:])), uint32(binary.BigEndian.Uint16(v[i+2:]))})
			}
		case attrMPReach:
			if err := parseMPReach(pa, v, addPath, ribEntry); err != nil {
				return err
			}
		case attrMPUnreach:
			if err := parseMPUnreach(pa, v, addPath); err != nil {
				return err
			}
		}
	}
	p := as2Path
	if !as4 && as2Path != nil && as4Path != nil {
		p = mergeAS4Path(as2Path, as4Path)
	}
	if p != nil {
		pa.path, pa.pathLen, pa.hasSet, pa.originIsSet = p.flat, p.hops, p.hasSet, p.originIsSet
	}
	return nil
}

// asPath is a decoded AS_PATH: hops counts an AS_SET as one, as BGP does.
// Confederation segments are left out (RFC 5065: they do not count).
type asPath struct {
	segs        []asSegment
	flat        []uint32
	hops        int
	hasSet      bool
	originIsSet bool
}

type asSegment struct {
	set  bool
	asns []uint32
}

const maxPathASNs = 1024

func parseASPath(v []byte, as4 bool) (*asPath, error) {
	c := &cursor{b: v}
	width := 2
	if as4 {
		width = 4
	}
	p := &asPath{}
	for len(c.b) > 0 {
		typ := c.u8()
		n := int(c.u8())
		raw := c.take(n * width)
		if c.err != nil {
			return nil, fmt.Errorf("AS_PATH segment: %w", c.err)
		}
		if typ == segConfedSequence || typ == segConfedSet {
			continue
		}
		if typ != segASSet && typ != segASSequence {
			return nil, fmt.Errorf("AS_PATH segment type %d", typ)
		}
		if len(p.flat)+n > maxPathASNs {
			return nil, fmt.Errorf("AS_PATH longer than %d ASNs", maxPathASNs)
		}
		seg := asSegment{set: typ == segASSet, asns: make([]uint32, n)}
		for i := 0; i < n; i++ {
			if as4 {
				seg.asns[i] = binary.BigEndian.Uint32(raw[i*4:])
			} else {
				seg.asns[i] = uint32(binary.BigEndian.Uint16(raw[i*2:]))
			}
		}
		p.segs = append(p.segs, seg)
	}
	p.build()
	return p, nil
}

func (p *asPath) build() {
	p.flat, p.hops, p.hasSet, p.originIsSet = p.flat[:0], 0, false, false
	for i, s := range p.segs {
		p.flat = append(p.flat, s.asns...)
		if s.set {
			if len(s.asns) > 0 {
				p.hops++
			}
			p.hasSet = true
			if i == len(p.segs)-1 {
				p.originIsSet = true
			}
		} else {
			p.hops += len(s.asns)
		}
	}
}

// mergeAS4Path reconstructs the 4-byte path of a 2-byte session (RFC 6793
// section 4.2.3): the leading hops of AS_PATH that AS4_PATH does not cover,
// followed by AS4_PATH. If AS4_PATH is longer, it is ignored.
func mergeAS4Path(as2, as4 *asPath) *asPath {
	if as4.hops > as2.hops {
		return as2
	}
	keep := as2.hops - as4.hops
	out := &asPath{}
	for _, s := range as2.segs {
		if keep == 0 {
			break
		}
		if s.set {
			out.segs = append(out.segs, s)
			keep--
			continue
		}
		n := min(keep, len(s.asns))
		out.segs = append(out.segs, asSegment{asns: s.asns[:n]})
		keep -= n
	}
	out.segs = append(out.segs, as4.segs...)
	out.build()
	return out
}

func parseMPReach(pa *pathAttrs, v []byte, addPath, ribEntry bool) error {
	c := &cursor{b: v}
	if ribEntry {
		nhLen := int(c.u8())
		nh := c.take(nhLen)
		if c.err != nil {
			return fmt.Errorf("MP_REACH_NLRI: %w", c.err)
		}
		pa.nextHop = nextHopString(nh)
		return nil
	}
	afi := c.u16()
	safi := c.u8()
	nhLen := int(c.u8())
	nh := c.take(nhLen)
	c.u8() // reserved
	if c.err != nil {
		return fmt.Errorf("MP_REACH_NLRI: %w", c.err)
	}
	if safi != safiUnicast || (afi != afiIPv4 && afi != afiIPv6) {
		pa.skipped++
		return nil
	}
	pa.nextHop = nextHopString(nh)
	prefixes, skipped, err := parseNLRI(c.b, afi == afiIPv6, addPath)
	if err != nil {
		return fmt.Errorf("MP_REACH_NLRI: %w", err)
	}
	pa.reach, pa.skipped = prefixes, pa.skipped+skipped
	return nil
}

func parseMPUnreach(pa *pathAttrs, v []byte, addPath bool) error {
	c := &cursor{b: v}
	afi := c.u16()
	safi := c.u8()
	if c.err != nil {
		return fmt.Errorf("MP_UNREACH_NLRI: %w", c.err)
	}
	if safi != safiUnicast || (afi != afiIPv4 && afi != afiIPv6) {
		pa.skipped++
		return nil
	}
	prefixes, skipped, err := parseNLRI(c.b, afi == afiIPv6, addPath)
	if err != nil {
		return fmt.Errorf("MP_UNREACH_NLRI: %w", err)
	}
	pa.unreach, pa.skipped = prefixes, pa.skipped+skipped
	return nil
}

// nextHopString renders the first address of a next hop field. An IPv6 next
// hop may carry a link-local address after the global one (32 bytes).
func nextHopString(nh []byte) string {
	switch {
	case len(nh) == 4:
		return netip.AddrFrom4([4]byte(nh)).String()
	case len(nh) >= 16:
		return netip.AddrFrom16([16]byte(nh[:16])).Unmap().String()
	}
	return ""
}

// parseNLRI decodes a list of prefixes in the BGP encoding: a length in bits
// and as many bytes as that length needs. With addPath every prefix is led by
// a four byte path identifier (RFC 7911).
func parseNLRI(b []byte, v6, addPath bool) (out []netip.Prefix, skipped int, err error) {
	c := &cursor{b: b}
	maxBits := 32
	if v6 {
		maxBits = 128
	}
	for len(c.b) > 0 {
		if addPath {
			c.u32()
		}
		bits := int(c.u8())
		raw := c.take((bits + 7) / 8)
		if c.err != nil {
			return out, skipped, c.err
		}
		if bits > maxBits {
			return out, skipped, fmt.Errorf("prefix length %d", bits)
		}
		p, ok := prefixFrom(raw, bits, v6)
		if !ok {
			skipped++
			continue
		}
		out = append(out, p)
	}
	return out, skipped, nil
}

func prefixFrom(raw []byte, bits int, v6 bool) (netip.Prefix, bool) {
	var a netip.Addr
	if v6 {
		var b [16]byte
		copy(b[:], raw)
		a = netip.AddrFrom16(b)
	} else {
		var b [4]byte
		copy(b[:], raw)
		a = netip.AddrFrom4(b)
	}
	p, err := a.Prefix(bits)
	if err != nil {
		return netip.Prefix{}, false
	}
	return p, true
}

// ---------------------------------------------------------------------------
// TABLE_DUMP_V2
// ---------------------------------------------------------------------------

func (m *MRTReader) decodeTableDumpV2(rec *MRTRecord, c *cursor) error {
	var v6, addPath, generic bool
	switch rec.Subtype {
	case tdv2PeerIndexTable:
		return m.decodePeerIndex(c)
	case tdv2RIBIPv4Unicast:
	case tdv2RIBIPv6Unicast:
		v6 = true
	case tdv2RIBIPv4UnicastAddPath:
		addPath = true
	case tdv2RIBIPv6UnicastAddPath:
		v6, addPath = true, true
	case tdv2RIBGeneric:
		generic = true
	case tdv2RIBGenericAddPath:
		generic, addPath = true, true
	default:
		m.Stats.Unsupported++
		return nil
	}
	c.u32() // sequence number
	if generic {
		afi, safi := c.u16(), c.u8()
		if c.err != nil {
			return fmt.Errorf("RIB_GENERIC: %w", c.err)
		}
		if safi != safiUnicast || (afi != afiIPv4 && afi != afiIPv6) {
			m.Stats.Unsupported++
			return nil
		}
		v6 = afi == afiIPv6
		if addPath {
			c.u32() // RFC 8050: the path identifier of RIB_GENERIC_ADDPATH precedes the NLRI
		}
	}
	bits := int(c.u8())
	raw := c.take((bits + 7) / 8)
	if c.err != nil {
		return fmt.Errorf("RIB prefix: %w", c.err)
	}
	maxBits := 32
	if v6 {
		maxBits = 128
	}
	if bits > maxBits {
		return fmt.Errorf("RIB prefix length %d", bits)
	}
	prefix, ok := prefixFrom(raw, bits, v6)
	if !ok {
		rec.SkippedPrefixes++
		return nil
	}
	count := int(c.u16())
	if c.err != nil {
		return fmt.Errorf("RIB entry count: %w", c.err)
	}
	if count > len(c.b)/8 {
		return fmt.Errorf("RIB entry count %d for %d bytes", count, len(c.b))
	}
	rec.RIB = make([]SeedRoute, 0, count)
	for i := 0; i < count; i++ {
		idx := int(c.u16())
		c.u32() // originated time
		if addPath && !generic {
			c.u32()
		}
		attrs := c.take(int(c.u16()))
		if c.err != nil {
			return fmt.Errorf("RIB entry %d: %w", i, c.err)
		}
		if idx >= len(m.peers) {
			return fmt.Errorf("RIB entry refers to peer %d of %d", idx, len(m.peers))
		}
		var pa pathAttrs
		if err := parseAttrs(&pa, attrs, true, false, true); err != nil {
			return fmt.Errorf("RIB entry %d: %w", i, err)
		}
		var origin uint32
		if n := len(pa.path); n > 0 && !pa.originIsSet {
			origin = pa.path[n-1]
		}
		peer := m.peers[idx]
		rec.RIB = append(rec.RIB, SeedRoute{Prefix: prefix, Collector: m.collector, PeerIP: peer.ip, PeerASN: peer.asn,
			OriginASN: origin, Path: pa.path})
	}
	return nil
}

func (m *MRTReader) decodePeerIndex(c *cursor) error {
	c.u32() // collector BGP identifier
	c.take(int(c.u16()))
	count := int(c.u16())
	if c.err != nil {
		return fmt.Errorf("PEER_INDEX_TABLE: %w", c.err)
	}
	if count > len(c.b)/7 {
		return fmt.Errorf("PEER_INDEX_TABLE: %d peers for %d bytes", count, len(c.b))
	}
	peers := make([]mrtPeer, 0, count)
	for i := 0; i < count; i++ {
		typ := c.u8()
		c.u32() // BGP identifier
		ip := c.addr(typ&1 != 0)
		var asn uint32
		if typ&2 != 0 {
			asn = c.u32()
		} else {
			asn = uint32(c.u16())
		}
		if c.err != nil {
			return fmt.Errorf("PEER_INDEX_TABLE entry %d: %w", i, c.err)
		}
		peers = append(peers, mrtPeer{ip: ip, asn: asn})
	}
	m.peers = peers
	m.Stats.PeerTables++
	return nil
}
