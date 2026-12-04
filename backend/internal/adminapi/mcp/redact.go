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
}

// withTerms returns a scrubber that also replaces the given strings with
// markHost. Terms shorter than 4 characters are ignored: they would mask
// ordinary words.
func (s scrubber) withTerms(terms ...string) scrubber {
	out := scrubber{terms: append([]string(nil), s.terms...)}
	for _, t := range terms {
		if t = strings.TrimSpace(t); len(t) >= 4 {
			out.terms = append(out.terms, t)
		}
	}
	sort.Slice(out.terms, func(i, j int) bool { return len(out.terms[i]) > len(out.terms[j]) })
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
