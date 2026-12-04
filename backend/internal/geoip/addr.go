package geoip

import (
	"math"
	"net/netip"
	"strings"
)

// reserved lists the ranges that are not private, loopback, link-local or
// multicast (those are caught by net/netip) but still never appear as a
// public source address. Source: IANA special-purpose address registries.
var reserved = mustPrefixes(
	"0.0.0.0/8",       // "this network"
	"100.64.0.0/10",   // carrier-grade NAT shared space
	"192.0.0.0/24",    // IETF protocol assignments
	"192.0.2.0/24",    // TEST-NET-1
	"192.88.99.0/24",  // deprecated 6to4 relay anycast
	"198.18.0.0/15",   // benchmarking
	"198.51.100.0/24", // TEST-NET-2
	"203.0.113.0/24",  // TEST-NET-3
	"240.0.0.0/4",     // reserved, includes limited broadcast
	"64:ff9b::/96",    // NAT64
	"64:ff9b:1::/48",  // local-use NAT64
	"100::/64",        // discard-only
	"2001::/23",       // IETF protocol assignments, includes Teredo
	"2001:db8::/32",   // documentation
	"2002::/16",       // 6to4
	"3fff::/20",       // documentation
	"5f00::/16",       // SRv6 SIDs
)

// globalUnicastV6 is the only IPv6 block from which public addresses are
// allocated today.
var globalUnicastV6 = netip.MustParsePrefix("2000::/3")

func mustPrefixes(list ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(list))
	for i, s := range list {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

// IsPublic reports whether ip can be a public Internet address. Private,
// loopback, link-local, multicast, shared (CGNAT), documentation and other
// reserved ranges are not public. The resolver answers ErrNotFound for them
// without asking any provider.
func IsPublic(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() || ip.IsMulticast() {
		return false
	}
	if ip.Is6() && !globalUnicastV6.Contains(ip) {
		return false
	}
	for _, p := range reserved {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// knownAnycast lists well-known anycast service prefixes: public DNS
// resolvers and the root name servers. It is deliberately short. A database
// that carries an anycast flag is the better source; this list only stops the
// most common cases from getting a city.
var knownAnycast = mustPrefixes(
	"1.1.1.0/24", "1.0.0.0/24", "2606:4700:4700::/48", // Cloudflare DNS
	"8.8.8.0/24", "8.8.4.0/24", "2001:4860:4860::/48", // Google Public DNS
	"9.9.9.0/24", "149.112.112.0/24", "2620:fe::/48", // Quad9
	"208.67.222.0/24", "208.67.220.0/24", "2620:119:35::/48", "2620:119:53::/48", // OpenDNS
	"198.41.0.0/24", "2001:503:ba3e::/48", // a.root-servers.net
	"170.247.170.0/24", "2801:1b8:10::/48", // b.root-servers.net
	"192.33.4.0/24", "2001:500:2::/48", // c.root-servers.net
	"199.7.91.0/24", "2001:500:2d::/48", // d.root-servers.net
	"192.203.230.0/24", "2001:500:a8::/48", // e.root-servers.net
	"192.5.5.0/24", "2001:500:2f::/48", // f.root-servers.net
	"192.112.36.0/24", "2001:500:12::/48", // g.root-servers.net
	"198.97.190.0/24", "2001:500:1::/48", // h.root-servers.net
	"192.36.148.0/24", "2001:7fe::/48", // i.root-servers.net
	"192.58.128.0/24", "2001:503:c27::/48", // j.root-servers.net
	"193.0.14.0/24", "2001:7fd::/48", // k.root-servers.net
	"199.7.83.0/24", "2001:500:9f::/48", // l.root-servers.net
	"202.12.27.0/24", "2001:dc3::/48", // m.root-servers.net
)

// IsKnownAnycast reports whether ip is in the built-in list of well-known
// anycast service prefixes.
func IsKnownAnycast(ip netip.Addr) bool {
	ip = ip.Unmap()
	for _, p := range knownAnycast {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// DistanceKm is the great-circle distance between two coordinates.
func DistanceKm(lat1, lon1, lat2, lon2 float64) float64 {
	const earthRadiusKm = 6371.0088
	rad := func(d float64) float64 { return d * math.Pi / 180 }
	dLat, dLon := rad(lat2-lat1), rad(lon2-lon1)
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(rad(lat1))*math.Cos(rad(lat2))*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthRadiusKm * math.Asin(math.Min(1, math.Sqrt(a)))
}

// fold maps letters with diacritics to their base letters. Only letters that
// occur in Latin-script place names are listed; anything else passes through.
var fold = map[rune]string{
	'à': "a", 'á': "a", 'â': "a", 'ã': "a", 'ä': "a", 'å': "a", 'ā': "a", 'ă': "a", 'ą': "a",
	'æ': "ae", 'ç': "c", 'ć': "c", 'č': "c", 'ĉ': "c", 'ċ': "c", 'ď': "d", 'đ': "d", 'ð': "d",
	'è': "e", 'é': "e", 'ê': "e", 'ë': "e", 'ē': "e", 'ė': "e", 'ę': "e", 'ě': "e", 'ə': "a",
	'ğ': "g", 'ģ': "g", 'ġ': "g", 'ħ': "h",
	'ì': "i", 'í': "i", 'î': "i", 'ï': "i", 'ī': "i", 'į': "i", 'ı': "i", 'ĩ': "i",
	'ķ': "k", 'ł': "l", 'ļ': "l", 'ľ': "l", 'ĺ': "l",
	'ñ': "n", 'ń': "n", 'ň': "n", 'ņ': "n",
	'ò': "o", 'ó': "o", 'ô': "o", 'õ': "o", 'ö': "o", 'ø': "o", 'ō': "o", 'ő': "o", 'œ': "oe", 'ơ': "o",
	'ŕ': "r", 'ř': "r", 'ś': "s", 'š': "s", 'ş': "s", 'ș': "s", 'ß': "ss",
	'ť': "t", 'ţ': "t", 'ț': "t", 'þ': "th",
	'ù': "u", 'ú': "u", 'û': "u", 'ü': "u", 'ū': "u", 'ů': "u", 'ű': "u", 'ų': "u", 'ư': "u",
	'ý': "y", 'ÿ': "y", 'ź': "z", 'ż': "z", 'ž': "z",
}

// NormalizePlace reduces a place name to a comparison key: lower case, no
// diacritics, no punctuation, single spaces, and without a trailing
// parenthesised district ("Amsterdam (Amsterdam-Centrum)" becomes
// "amsterdam"). Two spellings of the same place that differ only in these
// respects compare equal.
func NormalizePlace(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '('); i > 0 {
		s = s[:i]
	}
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range strings.ToLower(s) {
		if f, ok := fold[r]; ok {
			b.WriteString(f)
			space = false
			continue
		}
		switch {
		case r == '\'' || r == '`' || r == '’' || r == '‘' || r == 'ʻ' || r == 'ʼ' || r == '´':
			// "Xi'an" and "Xian" are the same place, and databases write
			// the apostrophe in several ways ("Kazan’", "Nukuʻalofa").
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r > 0x7f:
			b.WriteRune(r)
			space = false
		default:
			if !space && b.Len() > 0 {
				b.WriteByte(' ')
				space = true
			}
		}
	}
	return strings.TrimSpace(b.String())
}
