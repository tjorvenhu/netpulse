package geoip

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

// mmdbBuilder writes small MaxMind DB files for tests, following the MaxMind
// DB file format specification 2.0: a binary search tree with 24-bit
// records, a data section and a metadata map. It covers what the fixtures
// need: non-overlapping networks and the data types map, array, string,
// double, boolean and unsigned integers.
type mmdbBuilder struct {
	databaseType string
	buildEpoch   uint64
	entries      []mmdbEntry
}

type mmdbEntry struct {
	prefix netip.Prefix
	value  map[string]any
}

func newMMDB(databaseType string, buildEpoch int64) *mmdbBuilder {
	return &mmdbBuilder{databaseType: databaseType, buildEpoch: uint64(buildEpoch)}
}

func (b *mmdbBuilder) add(cidr string, value map[string]any) *mmdbBuilder {
	b.entries = append(b.entries, mmdbEntry{netip.MustParsePrefix(cidr), value})
	return b
}

type trieNode struct {
	child [2]*trieNode
	data  [2]int // index into entries plus one, zero for none
	id    int
}

func (b *mmdbBuilder) bytes() []byte {
	// Data section first, to know the offset of every record.
	var data bytes.Buffer
	offsets := make([]int, len(b.entries))
	for i, e := range b.entries {
		offsets[i] = data.Len()
		encodeMMDB(&data, e.value)
	}

	// IPv6 tree. IPv4 networks live under ::/96.
	root := &trieNode{}
	for i, e := range b.entries {
		addr, bits := e.prefix.Addr(), e.prefix.Bits()
		if addr.Is4() {
			addr, bits = netip.AddrFrom16(addr.As16()), bits+96
			raw := addr.As16()
			for j := 10; j < 12; j++ {
				raw[j] = 0 // ::a.b.c.d, not ::ffff:a.b.c.d
			}
			addr = netip.AddrFrom16(raw)
		}
		raw := addr.As16()
		cur := root
		for bit := 0; bit < bits; bit++ {
			side := (raw[bit/8] >> (7 - bit%8)) & 1
			if bit == bits-1 {
				cur.data[side] = i + 1
				break
			}
			if cur.child[side] == nil {
				cur.child[side] = &trieNode{}
			}
			cur = cur.child[side]
		}
	}
	var nodes []*trieNode
	for queue := []*trieNode{root}; len(queue) > 0; queue = queue[1:] {
		n := queue[0]
		n.id = len(nodes)
		nodes = append(nodes, n)
		for _, c := range n.child {
			if c != nil {
				queue = append(queue, c)
			}
		}
	}
	nodeCount := len(nodes)

	var out bytes.Buffer
	for _, n := range nodes {
		for side := 0; side < 2; side++ {
			value := nodeCount // no data
			switch {
			case n.child[side] != nil:
				value = n.child[side].id
			case n.data[side] != 0:
				value = nodeCount + 16 + offsets[n.data[side]-1]
			}
			if value >= 1<<24 {
				panic("mmdbBuilder: fixture too large for 24-bit records")
			}
			out.Write([]byte{byte(value >> 16), byte(value >> 8), byte(value)})
		}
	}
	out.Write(make([]byte, 16))
	out.Write(data.Bytes())
	out.WriteString("\xab\xcd\xefMaxMind.com")
	encodeMMDB(&out, map[string]any{
		"binary_format_major_version": uint16(2),
		"binary_format_minor_version": uint16(0),
		"build_epoch":                 b.buildEpoch,
		"database_type":               b.databaseType,
		"description":                 map[string]any{"en": "NetPulse test fixture"},
		"ip_version":                  uint16(6),
		"languages":                   []any{"en"},
		"node_count":                  uint32(nodeCount),
		"record_size":                 uint16(24),
	})
	return out.Bytes()
}

func (b *mmdbBuilder) write(t testing.TB, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b.bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// mmdbControl writes the control byte(s) of a data field.
func mmdbControl(buf *bytes.Buffer, typ, size int) {
	first, extended := byte(typ<<5), false
	if typ > 7 {
		first, extended = 0, true
	}
	var sizeBytes []byte
	switch {
	case size < 29:
		first |= byte(size)
	case size < 285:
		first |= 29
		sizeBytes = []byte{byte(size - 29)}
	case size < 65821:
		first |= 30
		sizeBytes = []byte{byte((size - 285) >> 8), byte(size - 285)}
	default:
		first |= 31
		rest := size - 65821
		sizeBytes = []byte{byte(rest >> 16), byte(rest >> 8), byte(rest)}
	}
	buf.WriteByte(first)
	if extended {
		buf.WriteByte(byte(typ - 7))
	}
	buf.Write(sizeBytes)
}

func mmdbUint(buf *bytes.Buffer, typ int, v uint64) {
	var raw [8]byte
	binary.BigEndian.PutUint64(raw[:], v)
	start := 0
	for start < 8 && raw[start] == 0 {
		start++
	}
	mmdbControl(buf, typ, 8-start)
	buf.Write(raw[start:])
}

func encodeMMDB(buf *bytes.Buffer, v any) {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		mmdbControl(buf, 7, len(keys))
		for _, k := range keys {
			encodeMMDB(buf, k)
			encodeMMDB(buf, x[k])
		}
	case []any:
		mmdbControl(buf, 11, len(x))
		for _, item := range x {
			encodeMMDB(buf, item)
		}
	case string:
		mmdbControl(buf, 2, len(x))
		buf.WriteString(x)
	case float64:
		mmdbControl(buf, 3, 8)
		var raw [8]byte
		binary.BigEndian.PutUint64(raw[:], math.Float64bits(x))
		buf.Write(raw[:])
	case bool:
		size := 0
		if x {
			size = 1
		}
		mmdbControl(buf, 14, size)
	case uint16:
		mmdbUint(buf, 5, uint64(x))
	case uint32:
		mmdbUint(buf, 6, uint64(x))
	case uint64:
		mmdbUint(buf, 9, x)
	default:
		panic(fmt.Sprintf("mmdbBuilder: unsupported type %T", v))
	}
}

// The record builders below copy the shape of real records, read from the
// DB-IP Lite downloads of December 2026, MaxMind's GeoLite2 test databases
// and the public IPinfo sample files.

func names(en string) map[string]any { return map[string]any{"en": en, "de": en} }

// dbipCityRecord is a DBIP-City-Lite record: no accuracy radius, no time
// zone, no subdivision code.
func dbipCityRecord(continent, country, region, city string, lat, lon float64) map[string]any {
	rec := map[string]any{
		"continent": map[string]any{"code": continent, "geoname_id": uint32(6255148), "names": names("Continent")},
		"country": map[string]any{
			"geoname_id": uint32(2750405), "is_in_european_union": continent == "EU",
			"iso_code": country, "names": names("Country"),
		},
		"location": map[string]any{"latitude": lat, "longitude": lon},
	}
	if city != "" {
		rec["city"] = map[string]any{"names": map[string]any{"en": city}}
	}
	if region != "" {
		rec["subdivisions"] = []any{map[string]any{"names": map[string]any{"en": region}}}
	}
	return rec
}

// geoliteCityRecord is a GeoLite2-City record.
func geoliteCityRecord(continent, country, regionCode, region, city string, lat, lon float64, radius uint16, tz string) map[string]any {
	rec := map[string]any{
		"continent":          map[string]any{"code": continent, "geoname_id": uint32(6255148), "names": names("Continent")},
		"country":            map[string]any{"geoname_id": uint32(2635167), "iso_code": country, "names": names("Country")},
		"registered_country": map[string]any{"geoname_id": uint32(6252001), "iso_code": "US", "names": names("United States")},
		"location": map[string]any{
			"accuracy_radius": radius, "latitude": lat, "longitude": lon, "time_zone": tz,
		},
	}
	if city != "" {
		rec["city"] = map[string]any{"geoname_id": uint32(2643743), "names": names(city)}
	}
	if region != "" {
		rec["subdivisions"] = []any{
			map[string]any{"geoname_id": uint32(6269131), "iso_code": regionCode, "names": names(region)},
			map[string]any{"geoname_id": uint32(1), "iso_code": "XXX", "names": names("Second level")},
		}
	}
	return rec
}

// asnRecord is the record of GeoLite2-ASN and DBIP-ASN-Lite.
func asnRecord(asn uint32, org string) map[string]any {
	return map[string]any{"autonomous_system_number": asn, "autonomous_system_organization": org}
}

// ipinfoLiteRecord is an IPinfo Lite record: every value is a string.
func ipinfoLiteRecord(continent, country, asn, asName, asDomain string) map[string]any {
	rec := map[string]any{
		"continent": "Continent name", "continent_code": continent,
		"country": "Country name", "country_code": country,
	}
	if asn != "" {
		rec["asn"], rec["as_name"], rec["as_domain"] = asn, asName, asDomain
	}
	return rec
}
