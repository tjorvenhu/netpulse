package discovery

import (
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/idna"
)

// translit covers the Latin letters that do not decompose into ASCII plus an
// accent. Everything else outside a-z0-9 becomes a separator.
var translit = map[rune]string{
	'ä': "ae", 'ö': "oe", 'ü': "ue", 'ß': "ss", 'æ': "ae", 'ø': "o", 'å': "a", 'œ': "oe", 'ł': "l", 'đ': "d",
	'á': "a", 'à': "a", 'â': "a", 'ã': "a", 'é': "e", 'è': "e", 'ê': "e", 'ë': "e", 'í': "i", 'ì': "i", 'î': "i",
	'ï': "i", 'ó': "o", 'ò': "o", 'ô': "o", 'õ': "o", 'ú': "u", 'ù': "u", 'û': "u", 'ç': "c", 'ñ': "n", 'ý': "y",
	'š': "s", 'ž': "z", 'č': "c", 'ř': "r", 'ě': "e", 'ń': "n", 'ś': "s", 'ź': "z", 'ż': "z", 'ć': "c", 'ę': "e",
	'ą': "a", 'ő': "o", 'ű': "u", 'ı': "i", 'ğ': "g", 'ş': "s", 'ț': "t", 'ș': "s", 'ă': "a",
}

// Slugify returns a stable lower-case slug of at most 80 characters: ASCII
// letters, digits and single hyphens.
func Slugify(s string) string {
	var b strings.Builder
	sep := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if t, ok := translit[r]; ok {
			if sep && b.Len() > 0 {
				b.WriteByte('-')
			}
			sep = false
			b.WriteString(t)
			continue
		}
		if r < unicode.MaxASCII && (r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
			if sep && b.Len() > 0 {
				b.WriteByte('-')
			}
			sep = false
			b.WriteRune(r)
			continue
		}
		sep = true
	}
	out := b.String()
	if len(out) > 80 {
		out = strings.TrimRight(out[:80], "-")
	}
	return out
}

// NormalizeCountry returns an upper-case ISO 3166-1 alpha-2 code or "". The
// registry placeholders ZZ, EU, AP and the old UK are not countries.
func NormalizeCountry(cc string) string {
	cc = strings.ToUpper(strings.TrimSpace(cc))
	if len(cc) != 2 || cc[0] < 'A' || cc[0] > 'Z' || cc[1] < 'A' || cc[1] > 'Z' {
		return ""
	}
	switch cc {
	case "ZZ", "EU", "AP", "XX":
		return ""
	case "UK":
		return "GB"
	}
	return cc
}

// ContinentCode maps a continent name (PeeringDB region_continent and common
// spellings) to the two-letter code used in the schema, or "".
func ContinentCode(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "europe", "eu":
		return "EU"
	case "north america", "na":
		return "NA"
	case "south america", "sa", "latin america", "latin america & the caribbean":
		return "SA"
	case "asia", "asia pacific", "as":
		return "AS"
	case "africa", "af":
		return "AF"
	case "australia", "oceania", "oc":
		return "OC"
	case "antarctica", "an":
		return "AN"
	case "middle east":
		return "AS"
	}
	return ""
}

// NormalizeWebsite keeps http and https URLs and drops everything else.
func NormalizeWebsite(s string) string {
	s = strings.TrimSpace(s)
	l := strings.ToLower(s)
	if !strings.HasPrefix(l, "https://") && !strings.HasPrefix(l, "http://") {
		return ""
	}
	if strings.ContainsAny(s, " \t\r\n\"<>") || len(s) > 300 {
		return ""
	}
	return s
}

// NormalizeHost lower-cases a host name, removes the trailing dot and converts
// it to its ASCII form. It returns "" for anything that is neither a host name
// nor an IP literal. It never resolves the name.
func NormalizeHost(h string) string {
	h = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
	if h == "" || len(h) > 253 {
		return ""
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.String()
	}
	a, err := idna.Lookup.ToASCII(h)
	if err != nil || !strings.Contains(a, ".") {
		return ""
	}
	for _, label := range strings.Split(a, ".") {
		if label == "" || len(label) > 63 {
			return ""
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return ""
			}
		}
	}
	return a
}

// CleanText trims, collapses whitespace and caps the length.
func CleanText(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if max > 0 && len(s) > max {
		s = strings.ToValidUTF8(s[:max], "")
	}
	return s
}

// valueHash is the hash kept per imported field. PostgreSQL computes the same
// value with left(encode(sha256(convert_to(x,'UTF8')),'hex'),16).
func valueHash(canonical string) string {
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:8])
}

func canonFloat(f *float64) string {
	if f == nil {
		return ""
	}
	return strconv.FormatFloat(*f, 'f', 6, 64)
}

func canonInt(i *int64) string {
	if i == nil {
		return ""
	}
	return strconv.FormatInt(*i, 10)
}

func canonTags(t []string) string {
	c := append([]string(nil), t...)
	sort.Strings(c)
	return strings.Join(c, ",")
}

func validCoordinates(lat, lon float64) bool {
	return lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180 && !(lat == 0 && lon == 0)
}
