package dns

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"

	mdns "github.com/miekg/dns"
)

const (
	maxAnswers   = 16
	maxAnswerLen = 160
	cnamePrefix  = "cname:"
)

// summary is what the module reports about the answer section.
type summary struct {
	count    int      // RRs in the answer section, RRSIGs not counted
	answers  []string // normalized, sorted, capped
	typed    []string // normalized rdata of the queried type only, uncapped
	minTTL   int
	hasRRSIG bool // an RRSIG in the answer or authority section
}

// summarize normalizes the answer section. Records of the queried type are
// reported as their rdata; a CNAME on the way to another type is reported as
// "cname:<target>" so the chain stays visible. RRSIGs are not listed: they are
// large and only matter as "signatures were returned".
func summarize(resp *mdns.Msg, qtype uint16) summary {
	var s summary
	minTTL := -1
	for _, rr := range resp.Answer {
		h := rr.Header()
		if h.Rrtype == mdns.TypeRRSIG {
			s.hasRRSIG = true
			continue
		}
		s.count++
		if minTTL < 0 || int(h.Ttl) < minTTL {
			minTTL = int(h.Ttl)
		}
		text := clip(normalizeRR(rr))
		switch {
		case h.Rrtype == qtype:
			s.typed = append(s.typed, text)
			s.answers = append(s.answers, text)
		case h.Rrtype == mdns.TypeCNAME:
			s.answers = append(s.answers, cnamePrefix+text)
		default:
			s.answers = append(s.answers, strings.ToLower(mdns.TypeToString[h.Rrtype])+":"+text)
		}
	}
	for _, rr := range resp.Ns {
		if rr.Header().Rrtype == mdns.TypeRRSIG {
			s.hasRRSIG = true
		}
	}
	if minTTL > 0 {
		s.minTTL = minTTL
	}
	slices.Sort(s.answers)
	s.answers = slices.Compact(s.answers)
	if len(s.answers) > maxAnswers {
		s.answers = s.answers[:maxAnswers]
	}
	slices.Sort(s.typed)
	s.typed = slices.Compact(s.typed)
	return s
}

func clip(s string) string {
	if len(s) <= maxAnswerLen {
		return s
	}
	cut := maxAnswerLen - 3
	for cut > 0 && s[cut]&0xC0 == 0x80 { // do not split a UTF-8 sequence
		cut--
	}
	return s[:cut] + "..."
}

func lowerName(n string) string { return strings.ToLower(mdns.Fqdn(n)) }

// normalizeRR renders the rdata of one record in a stable form.
func normalizeRR(rr mdns.RR) string {
	switch v := rr.(type) {
	case *mdns.A:
		if a, ok := netip.AddrFromSlice(v.A); ok {
			return a.Unmap().String()
		}
	case *mdns.AAAA:
		if a, ok := netip.AddrFromSlice(v.AAAA); ok {
			return a.String()
		}
	case *mdns.CNAME:
		return lowerName(v.Target)
	case *mdns.NS:
		return lowerName(v.Ns)
	case *mdns.PTR:
		return lowerName(v.Ptr)
	case *mdns.MX:
		return fmt.Sprintf("%d %s", v.Preference, lowerName(v.Mx))
	case *mdns.TXT:
		return strings.Join(v.Txt, "")
	case *mdns.SOA:
		return fmt.Sprintf("%s %s %d %d %d %d %d", lowerName(v.Ns), lowerName(v.Mbox),
			v.Serial, v.Refresh, v.Retry, v.Expire, v.Minttl)
	case *mdns.CAA:
		return fmt.Sprintf("%d %s %q", v.Flag, strings.ToLower(v.Tag), v.Value)
	case *mdns.DS:
		return fmt.Sprintf("%d %d %d %s", v.KeyTag, v.Algorithm, v.DigestType, strings.ToLower(v.Digest))
	case *mdns.DNSKEY:
		return fmt.Sprintf("%d %d %d keytag=%d", v.Flags, v.Protocol, v.Algorithm, v.KeyTag())
	}
	// HTTPS, SVCB and anything unforeseen: presentation format of the rdata.
	return strings.Join(strings.Fields(strings.TrimPrefix(rr.String(), rr.Header().String())), " ")
}

// normalizeExpected brings an expected answer into the form normalizeRR
// produces, as far as that is possible from a string.
func normalizeExpected(qtype uint16, s string) string {
	s = strings.TrimSpace(s)
	switch qtype {
	case mdns.TypeA, mdns.TypeAAAA:
		if a, err := netip.ParseAddr(s); err == nil {
			return a.Unmap().String()
		}
	case mdns.TypeCNAME, mdns.TypeNS, mdns.TypePTR:
		return lowerName(s)
	case mdns.TypeMX:
		if f := strings.Fields(s); len(f) == 2 {
			return f[0] + " " + lowerName(f[1])
		}
	case mdns.TypeTXT:
		return clip(strings.Trim(s, `"`))
	}
	return clip(strings.Join(strings.Fields(s), " "))
}

// matchExpectation reports whether the response meets the task's
// expectation: the rcode equals the expected one (if given) and every answer
// of the queried type is one of the expected answers (if given), with at
// least one answer present. A resolver that returns a subset of a pool still
// matches.
func matchExpectation(c config, rcode int, s summary) bool {
	if c.expectRCode >= 0 && rcode != c.expectRCode {
		return false
	}
	if len(c.expectAnswers) == 0 {
		return true
	}
	if len(s.typed) == 0 {
		return false
	}
	for _, a := range s.typed {
		if !slices.Contains(c.expectAnswers, a) {
			return false
		}
	}
	return true
}
