package mcp

import (
	"net/netip"
	"regexp"
	"sort"
	"strings"
)

// Markers that replace what the last pass removes.
const (
	markIP    = "[redacted:ip]"
	markEmail = "[redacted:email]"
	markURL   = "[redacted:url]"
	markHost  = "[redacted:host]"
	markName  = "[redacted:name]"
)

var (
	reURL   = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.\-]*://[^\s"'<>]+`)
	reEmail = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9\-]+(?:\.[A-Za-z0-9\-]+)+`)
	// IPv6 candidates: runs of hex digits, colons and dots with at least two
	// colons. Each run is checked with netip, so times like 10:00:00 stay.
	reIPv6 = regexp.MustCompile(`[0-9A-Fa-f.]*:[0-9A-Fa-f.]*:[0-9A-Fa-f:.]*`)
	reIPv4 = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)
	// host:port and host:pid (the instance names of server processes). The
	// host starts with a letter after a character that cannot be part of a
	// name, so the T10:00 inside a timestamp does not match.
	reHostPort = regexp.MustCompile(`(^|[^A-Za-z0-9._\-\[])([A-Za-z][A-Za-z0-9\-]*(?:\.[A-Za-z0-9\-]+)*):(\d{1,7})\b`)
)

// scrubber is the last pass over every tool result. It does not decide what
// a tool returns, the tools pick their fields: it catches what slipped into
// free text (error details, messages, reasons).
type scrubber struct {
	// terms are literal strings that must not leave the server (names of
	// server processes), longest first.
	terms []string
	// names are names of nodes that must not leave the server (they carry
	// the metro code of the location), longest first.
	names []string
}

// withTerms returns a scrubber that also replaces the given strings with
// markHost. Terms shorter than 4 characters are ignored: they would mask
// ordinary words.
func (s scrubber) withTerms(terms ...string) scrubber {
	return scrubber{terms: addTerms(s.terms, terms), names: s.names}
}

// withNames returns a scrubber that also replaces the given node names with
// markName, with the same minimum length as withTerms.
func (s scrubber) withNames(names ...string) scrubber {
	return scrubber{terms: s.terms, names: addTerms(s.names, names)}
}

func addTerms(have, add []string) []string {
	out := append([]string(nil), have...)
	for _, t := range add {
		if t = strings.TrimSpace(t); len(t) >= 4 {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

// value scrubs a decoded JSON value (map[string]any, []any, string, ...),
// keys included, and returns the scrubbed copy.
func (s scrubber) value(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[s.text(k)] = s.value(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = s.value(e)
		}
		return out
	case string:
		return s.text(x)
	}
	return v
}

// text masks URLs, email addresses, IP addresses, host:port and the terms.
func (s scrubber) text(t string) string {
	if t == "" {
		return t
	}
	for _, term := range s.terms {
		t = strings.ReplaceAll(t, term, markHost)
	}
	for _, name := range s.names {
		t = strings.ReplaceAll(t, name, markName)
	}
	t = reURL.ReplaceAllString(t, markURL)
	t = reEmail.ReplaceAllString(t, markEmail)
	t = reIPv6.ReplaceAllStringFunc(t, maskIPv6)
	t = reIPv4.ReplaceAllStringFunc(t, func(m string) string {
		if _, err := netip.ParseAddr(m); err == nil {
			return markIP
		}
		return m
	})
	t = reHostPort.ReplaceAllString(t, "${1}"+markHost+":${3}")
	return t
}

// maskIPv6 replaces a candidate run if it, or the run without trailing dots
// and colons, parses as an IPv6 address.
func maskIPv6(run string) string {
	core := strings.TrimRight(run, ".:")
	for _, c := range []string{run, core} {
		if a, err := netip.ParseAddr(c); err == nil && a.Is6() {
			return markIP + run[len(c):]
		}
	}
	return run
}
