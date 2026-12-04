// Package geoip resolves a public IP address to a location and a network.
//
// This file is the contract other packages depend on. Providers and the
// resolver chain live in the other files of the package.
package geoip

import (
	"context"
	"errors"
	"net/netip"

	"github.com/tjorvenhu/netpulse/protocol"
)

// Info is what is known about an address. An IP-based location is an estimate,
// never a physical position: always read Confidence and AccuracyKm with it.
type Info struct {
	IP netip.Addr

	Country    string // ISO 3166-1 alpha-2, upper case, "" if unknown
	Continent  string // AF, AN, AS, EU, NA, OC, SA
	RegionCode string // ISO 3166-2 subdivision without the country prefix, e.g. "RP"
	RegionName string
	City       string
	Timezone   string

	HasCoordinates bool
	Latitude       float64
	Longitude      float64
	AccuracyKm     int     // radius of uncertainty, 0 if unknown
	Confidence     float64 // 0..1 for the location as a whole
	Source         string  // provider that supplied the location, e.g. "dbip"

	ASN     uint32
	ASName  string
	ISP     string
	Prefix  netip.Prefix // announced prefix containing IP, zero if unknown
	Hosting bool         // address belongs to a hosting or cloud network
	// Anycast is set when the address is known to be announced from several
	// places at once. The location of such an address says nothing about
	// where a packet ends up, so Confidence is capped very low.
	Anycast bool

	NetworkType       protocol.NetworkType
	NetworkTypeSource string // peeringdb, provider, heuristic, ""

	// Sources lists every provider that contributed a field.
	Sources []string
}

// ErrNotFound is returned when no provider knows the address.
var ErrNotFound = errors.New("geoip: address not found")

// Resolver looks up an address. Implementations are safe for concurrent use.
type Resolver interface {
	Lookup(ctx context.Context, ip netip.Addr) (Info, error)
}

// Static is a Resolver backed by a fixed table, for tests and for the
// end-to-end environment where nodes have private addresses.
type Static map[netip.Addr]Info

// Lookup implements Resolver.
func (s Static) Lookup(_ context.Context, ip netip.Addr) (Info, error) {
	if info, ok := s[ip.Unmap()]; ok {
		info.IP = ip.Unmap()
		return info, nil
	}
	return Info{IP: ip.Unmap(), NetworkType: protocol.NetUnknown}, ErrNotFound
}
