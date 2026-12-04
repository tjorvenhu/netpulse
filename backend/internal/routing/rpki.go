package routing

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"sort"
	"time"
)

// RPKIStatus is the route origin validation state of an announcement.
type RPKIStatus string

const (
	// RPKIValid: at least one VRP matches prefix, length and origin.
	RPKIValid RPKIStatus = "valid"
	// RPKIInvalid: at least one VRP covers the prefix and none matches.
	RPKIInvalid RPKIStatus = "invalid"
	// RPKINotFound: no VRP covers the prefix.
	RPKINotFound RPKIStatus = "not_found"
	// RPKIUnknown: no usable VRP data (no source, load failed, data too old)
	// or nothing to validate (a withdrawal). Never a guess.
	RPKIUnknown RPKIStatus = "unknown"
)

// Reasons that refine RPKIInvalid in Validation.Reason.
const (
	// RPKIReasonASN: covering VRPs exist, none of them for this origin.
	RPKIReasonASN = "invalid_asn"
	// RPKIReasonLength: a covering VRP names this origin, but the prefix is
	// more specific than its maxLength allows.
	RPKIReasonLength = "invalid_length"
	// RPKIReasonNoOrigin: the path ends in an AS_SET (or is empty), so the
	// route has no origin AS that could match (RFC 6811 section 2, RFC 6907
	// section 7.1.8).
	RPKIReasonNoOrigin = "no_origin_as"
)

// VRP is a validated ROA payload (RFC 6811): origin ASN may announce Prefix
// up to MaxLength.
type VRP struct {
	Prefix    netip.Prefix `json:"prefix"`
	MaxLength uint8        `json:"max_length"`
	ASN       uint32       `json:"asn"`
}

// Validation is the result of route origin validation with its evidence.
type Validation struct {
	Status RPKIStatus
	// Reason is set for RPKIInvalid.
	Reason string
	// Covering holds up to maxCoveringVRPs covering VRPs, CoveringCount all.
	Covering      []VRP
	CoveringCount int
}

const maxCoveringVRPs = 8

type vrp4 struct {
	addr   uint32
	asn    uint32
	bits   uint8
	maxLen uint8
}

type vrp6 struct {
	hi, lo uint64
	asn    uint32
	bits   uint8
	maxLen uint8
}

// VRPTable is an immutable set of VRPs. Entries are kept in two arrays (12
// bytes per IPv4 VRP, 24 bytes per IPv6 VRP) sorted by prefix length and
// address, with an index of where each length starts. A lookup is one binary
// search per prefix length that exists in the data and is not longer than the
// route.
type VRPTable struct {
	v4   []vrp4
	v6   []vrp6
	seg4 [34]int32  // v4[seg4[l]:seg4[l+1]] holds the VRPs with length l
	seg6 [130]int32 // same for v6

	// Generated is when the validator produced the data, zero if unknown.
	Generated time.Time
}

// vrpBuilder collects VRPs for a VRPTable.
type vrpBuilder struct {
	v4 []vrp4
	v6 []vrp6
}

// Add validates and stores one VRP.
func (b *vrpBuilder) Add(prefix netip.Prefix, maxLength int, asn uint32) error {
	if !prefix.IsValid() {
		return fmt.Errorf("invalid prefix")
	}
	addr := prefix.Addr().Unmap()
	bits := prefix.Bits()
	if prefix.Addr().Is4In6() {
		bits -= 96
	}
	limit := 128
	if addr.Is4() {
		limit = 32
	}
	if bits < 0 || bits > limit || maxLength < bits || maxLength > limit {
		return fmt.Errorf("maxLength %d out of range for %s", maxLength, prefix)
	}
	if addr.Is4() {
		a := addr.As4()
		b.v4 = append(b.v4, vrp4{addr: binary.BigEndian.Uint32(a[:]) & mask32(bits), asn: asn, bits: uint8(bits), maxLen: uint8(maxLength)})
		return nil
	}
	a := addr.As16()
	hi, lo := binary.BigEndian.Uint64(a[:8]), binary.BigEndian.Uint64(a[8:])
	mh, ml := mask128(bits)
	b.v6 = append(b.v6, vrp6{hi: hi & mh, lo: lo & ml, asn: asn, bits: uint8(bits), maxLen: uint8(maxLength)})
	return nil
}

// Len returns the number of VRPs added so far, duplicates included.
func (b *vrpBuilder) Len() int { return len(b.v4) + len(b.v6) }

// Build sorts, removes duplicates and returns the table. The builder must not
// be used afterwards.
func (b *vrpBuilder) Build() *VRPTable {
	t := &VRPTable{}
	sort.Slice(b.v4, func(i, j int) bool { return less4(b.v4[i], b.v4[j]) })
	out4 := b.v4[:0]
	for i, v := range b.v4 {
		if i == 0 || v != b.v4[i-1] {
			out4 = append(out4, v)
		}
	}
	t.v4 = out4
	sort.Slice(b.v6, func(i, j int) bool { return less6(b.v6[i], b.v6[j]) })
	out6 := b.v6[:0]
	for i, v := range b.v6 {
		if i == 0 || v != b.v6[i-1] {
			out6 = append(out6, v)
		}
	}
	t.v6 = out6

	idx := 0
	for l := 0; l <= 33; l++ {
		for idx < len(t.v4) && int(t.v4[idx].bits) < l {
			idx++
		}
		t.seg4[l] = int32(idx)
	}
	idx = 0
	for l := 0; l <= 129; l++ {
		for idx < len(t.v6) && int(t.v6[idx].bits) < l {
			idx++
		}
		t.seg6[l] = int32(idx)
	}
	return t
}

// NewVRPTable builds a table from a list, skipping entries that are not
// well-formed.
func NewVRPTable(vrps []VRP) *VRPTable {
	var b vrpBuilder
	for _, v := range vrps {
		_ = b.Add(v.Prefix, int(v.MaxLength), v.ASN)
	}
	return b.Build()
}

func less4(a, b vrp4) bool {
	if a.bits != b.bits {
		return a.bits < b.bits
	}
	if a.addr != b.addr {
		return a.addr < b.addr
	}
	if a.asn != b.asn {
		return a.asn < b.asn
	}
	return a.maxLen < b.maxLen
}

func less6(a, b vrp6) bool {
	if a.bits != b.bits {
		return a.bits < b.bits
	}
	if a.hi != b.hi {
		return a.hi < b.hi
	}
	if a.lo != b.lo {
		return a.lo < b.lo
	}
	if a.asn != b.asn {
		return a.asn < b.asn
	}
	return a.maxLen < b.maxLen
}

func mask32(bits int) uint32 {
	if bits <= 0 {
		return 0
	}
	return ^uint32(0) << (32 - bits)
}

func mask128(bits int) (hi, lo uint64) {
	switch {
	case bits <= 0:
		return 0, 0
	case bits < 64:
		return ^uint64(0) << (64 - bits), 0
	case bits == 64:
		return ^uint64(0), 0
	case bits < 128:
		return ^uint64(0), ^uint64(0) << (128 - bits)
	}
	return ^uint64(0), ^uint64(0)
}

// Len returns the number of distinct VRPs.
func (t *VRPTable) Len() int {
	if t == nil {
		return 0
	}
	return len(t.v4) + len(t.v6)
}

// Counts returns the number of IPv4 and IPv6 VRPs.
func (t *VRPTable) Counts() (v4, v6 int) {
	if t == nil {
		return 0, 0
	}
	return len(t.v4), len(t.v6)
}

// Validate performs route origin validation as defined in RFC 6811 section 2.
//
// A VRP covers the route if its prefix contains the route prefix. It matches
// if it covers the route, the route is not longer than maxLength and the
// ASNs are equal. AS 0 never matches (RFC 6483 section 4, RFC 7607). origin 0
// stands for "no origin AS" (the path ends in an AS_SET).
func (t *VRPTable) Validate(prefix netip.Prefix, origin uint32) Validation {
	if t == nil || !prefix.IsValid() {
		return Validation{Status: RPKIUnknown}
	}
	addr := prefix.Addr().Unmap()
	bits := prefix.Bits()
	if prefix.Addr().Is4In6() {
		bits -= 96
		if bits < 0 {
			return Validation{Status: RPKIUnknown}
		}
	}
	routeBits := bits

	var res Validation
	matched := false
	sameASN := false
	visit := func(v VRP) {
		res.CoveringCount++
		if len(res.Covering) < maxCoveringVRPs {
			res.Covering = append(res.Covering, v)
		}
		if origin != 0 && v.ASN == origin {
			if routeBits <= int(v.MaxLength) {
				matched = true
			} else {
				sameASN = true
			}
		}
	}

	if addr.Is4() {
		a := addr.As4()
		ip := binary.BigEndian.Uint32(a[:])
		for l := 0; l <= bits; l++ {
			lo, hi := int(t.seg4[l]), int(t.seg4[l+1])
			if lo == hi {
				continue
			}
			want := ip & mask32(l)
			seg := t.v4[lo:hi]
			i := sort.Search(len(seg), func(i int) bool { return seg[i].addr >= want })
			for ; i < len(seg) && seg[i].addr == want; i++ {
				var raw [4]byte
				binary.BigEndian.PutUint32(raw[:], seg[i].addr)
				visit(VRP{Prefix: netip.PrefixFrom(netip.AddrFrom4(raw), l), MaxLength: seg[i].maxLen, ASN: seg[i].asn})
			}
		}
	} else {
		a := addr.As16()
		iphi, iplo := binary.BigEndian.Uint64(a[:8]), binary.BigEndian.Uint64(a[8:])
		for l := 0; l <= bits; l++ {
			lo, hi := int(t.seg6[l]), int(t.seg6[l+1])
			if lo == hi {
				continue
			}
			mh, ml := mask128(l)
			wh, wl := iphi&mh, iplo&ml
			seg := t.v6[lo:hi]
			i := sort.Search(len(seg), func(i int) bool {
				return seg[i].hi > wh || (seg[i].hi == wh && seg[i].lo >= wl)
			})
			for ; i < len(seg) && seg[i].hi == wh && seg[i].lo == wl; i++ {
				var raw [16]byte
				binary.BigEndian.PutUint64(raw[:8], seg[i].hi)
				binary.BigEndian.PutUint64(raw[8:], seg[i].lo)
				visit(VRP{Prefix: netip.PrefixFrom(netip.AddrFrom16(raw), l), MaxLength: seg[i].maxLen, ASN: seg[i].asn})
			}
		}
	}

	switch {
	case matched:
		res.Status = RPKIValid
	case res.CoveringCount == 0:
		res.Status = RPKINotFound
	default:
		res.Status = RPKIInvalid
		switch {
		case origin == 0:
			res.Reason = RPKIReasonNoOrigin
		case sameASN:
			res.Reason = RPKIReasonLength
		default:
			res.Reason = RPKIReasonASN
		}
	}
	return res
}
