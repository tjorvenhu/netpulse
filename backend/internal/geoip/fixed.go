package geoip

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"sort"
	"strings"

	"github.com/tjorvenhu/netpulse/protocol"
)

// Fixed resolves addresses from a table of prefixes, longest prefix first.
// It is meant for private measurement networks and the end-to-end
// environment, where nodes have addresses no database knows. Entries are
// operator statements, so their confidence defaults to 1.
type Fixed struct {
	entries []fixedEntry // sorted by prefix length, longest first
}

type fixedEntry struct {
	prefix netip.Prefix
	info   Info
}

// FixedEntry is one line of the file read by LoadFixed.
type FixedEntry struct {
	Prefix      string  `json:"prefix"` // CIDR or single address
	Country     string  `json:"country"`
	Continent   string  `json:"continent"`
	RegionCode  string  `json:"region_code"`
	RegionName  string  `json:"region_name"`
	City        string  `json:"city"`
	Latitude    float64 `json:"lat"`
	Longitude   float64 `json:"lon"`
	ASN         uint32  `json:"asn"`
	ASName      string  `json:"as_name"`
	NetworkType string  `json:"network_type"` // DC, RES, MOB, ENT, EDU, UNK
	Confidence  float64 `json:"confidence"`   // 0 means 1
}

// NewFixed builds the table.
func NewFixed(entries []FixedEntry) (*Fixed, error) {
	f := &Fixed{}
	for i, e := range entries {
		p, err := netip.ParsePrefix(e.Prefix)
		if err != nil {
			a, aerr := netip.ParseAddr(e.Prefix)
			if aerr != nil {
				return nil, fmt.Errorf("geoip: fixed entry %d: %q is neither a prefix nor an address", i, e.Prefix)
			}
			p = netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen())
		}
		p = p.Masked()
		nt := protocol.NetworkType(strings.ToUpper(e.NetworkType))
		switch nt {
		case "":
			nt = protocol.NetUnknown
		case protocol.NetDatacenter, protocol.NetResidential, protocol.NetMobile, protocol.NetEnterprise, protocol.NetEducation, protocol.NetUnknown:
		default:
			return nil, fmt.Errorf("geoip: fixed entry %d: unknown network type %q", i, e.NetworkType)
		}
		conf := e.Confidence
		if conf <= 0 || conf > 1 {
			conf = 1
		}
		info := Info{
			Country: strings.ToUpper(e.Country), Continent: strings.ToUpper(e.Continent),
			RegionCode: e.RegionCode, RegionName: e.RegionName, City: e.City,
			HasCoordinates: e.Latitude != 0 || e.Longitude != 0, Latitude: e.Latitude, Longitude: e.Longitude,
			Confidence: conf, Source: "fixed",
			ASN: e.ASN, ASName: e.ASName, NetworkType: nt, NetworkTypeSource: "manual",
			Sources: []string{"fixed"},
		}
		f.entries = append(f.entries, fixedEntry{prefix: p, info: info})
	}
	sort.SliceStable(f.entries, func(i, j int) bool { return f.entries[i].prefix.Bits() > f.entries[j].prefix.Bits() })
	return f, nil
}

// LoadFixed reads a JSON array of FixedEntry.
func LoadFixed(path string) (*Fixed, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("geoip: read %s: %w", path, err)
	}
	var entries []FixedEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("geoip: parse %s: %w", path, err)
	}
	return NewFixed(entries)
}

// Lookup implements Resolver.
func (f *Fixed) Lookup(_ context.Context, ip netip.Addr) (Info, error) {
	ip = ip.Unmap()
	for _, e := range f.entries {
		if e.prefix.Contains(ip) {
			info := e.info
			info.IP = ip
			if e.prefix.Addr().Is4() && e.prefix.Bits() <= 32 {
				info.Prefix = e.prefix
			}
			return info, nil
		}
	}
	return Info{IP: ip, NetworkType: protocol.NetUnknown}, ErrNotFound
}

// Layered asks First and falls back to Then for addresses First does not know.
type Layered struct {
	First, Then Resolver
}

// Lookup implements Resolver.
func (l Layered) Lookup(ctx context.Context, ip netip.Addr) (Info, error) {
	info, err := l.First.Lookup(ctx, ip)
	if err == nil || !errors.Is(err, ErrNotFound) || l.Then == nil {
		return info, err
	}
	return l.Then.Lookup(ctx, ip)
}
