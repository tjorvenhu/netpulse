package routing

import (
	"net/netip"
	"sort"

	"github.com/tjorvenhu/netpulse/backend/internal/loctext"
)

// The summaries of the detectors as keys with params (package loctext). The
// English templates of the keys live in packages/i18n (namespace "texts",
// routing.*) and say exactly what the English summary says.

// percentValue is the number percent writes.
func percentValue(share float64) int { return int(share*100 + 0.5) }

// rpkiText is the nested text of rpkiText, nil for a status without a word.
func rpkiTextOf(v Validation) *loctext.LocalizedText {
	switch v.Status {
	case RPKIValid, RPKIInvalid, RPKINotFound, RPKIUnknown:
	default:
		return nil
	}
	reason := ""
	if v.Status == RPKIInvalid {
		reason = v.Reason
	}
	return loctext.New("routing.rpki", loctext.P{"status": string(v.Status), "reason": reason})
}

func originChangeText(prefix netip.Prefix, entry *WatchEntry, origin, previous uint32, moreSpecific bool, peers, collectors int,
	v Validation, relation, org string) *loctext.LocalizedText {
	rpki := rpkiTextOf(v)
	if rpki == nil {
		return nil
	}
	history := "none"
	switch {
	case previous != 0:
		history = "previous"
	case len(entry.ExpectedOrigins) > 0:
		history = "expected"
	}
	switch relation {
	case "same_org", "sibling":
	default:
		relation = "none"
	}
	return loctext.New("routing.origin_change", loctext.P{
		"origin": origin, "prefix": prefix.String(), "more_specific": moreSpecific, "watched": entry.Prefix.String(),
		"history": history, "previous": previous, "expected": loctext.ASNs(entry.ExpectedOrigins),
		"peers": peers, "collectors": collectors, "rpki": rpki, "relation": relation, "org": org,
	})
}

func rpkiInvalidText(prefix netip.Prefix, origin uint32, v Validation, peers, collectors int) *loctext.LocalizedText {
	seen := map[uint32]bool{}
	var asns []uint32
	for _, c := range v.Covering {
		if !seen[c.ASN] {
			seen[c.ASN] = true
			asns = append(asns, c.ASN)
		}
	}
	sort.Slice(asns, func(i, j int) bool { return asns[i] < asns[j] })
	more := len(asns) > 3
	if more {
		asns = asns[:3]
	}
	return loctext.New("routing.rpki_invalid", loctext.P{
		"prefix": prefix.String(), "origin": origin, "reason": v.Reason, "covering": loctext.ASNs(asns), "more": more,
		"peers": peers, "collectors": collectors,
	})
}
