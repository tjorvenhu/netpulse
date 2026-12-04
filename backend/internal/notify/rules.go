package notify

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Filter is notification_rules.filter. An empty list does not restrict. A
// dimension only restricts events that have it: countries and asns apply to
// incidents, routing anomalies and nodes, categories and providers to
// incidents and routing anomalies, min_severity to everything that has a
// severity on the incident scale, node_ownership to node events.
type Filter struct {
	Events        []string `json:"events,omitempty"`
	MinSeverity   string   `json:"min_severity,omitempty"`
	Categories    []string `json:"categories,omitempty"`
	Countries     []string `json:"countries,omitempty"`
	ASNs          []int64  `json:"asns,omitempty"`
	Providers     []string `json:"providers,omitempty"`
	NodeOwnership []string `json:"node_ownership,omitempty"` // platform, community, enterprise
}

// ParseFilter decodes and validates a filter. Unknown event types, severities
// and ownership values are errors, so a typo does not create a rule that
// silently never fires.
func ParseFilter(raw []byte) (Filter, error) {
	var f Filter
	if len(raw) == 0 {
		return f, nil
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return f, fmt.Errorf("notify: filter: %w", err)
	}
	for _, t := range f.Events {
		if !knownEvent(t) {
			return f, fmt.Errorf("notify: filter: unknown event %q", t)
		}
	}
	if f.MinSeverity != "" && severityRank[f.MinSeverity] == 0 {
		return f, fmt.Errorf("notify: filter: unknown severity %q", f.MinSeverity)
	}
	for _, o := range f.NodeOwnership {
		if o != "platform" && o != "community" && o != "enterprise" {
			return f, fmt.Errorf("notify: filter: unknown node ownership %q", o)
		}
	}
	for i, c := range f.Countries {
		f.Countries[i] = strings.ToUpper(strings.TrimSpace(c))
	}
	return f, nil
}

func hasString(list []string, v string) bool {
	for _, x := range list {
		if strings.EqualFold(x, v) {
			return true
		}
	}
	return false
}

func intersectStrings(a, b []string) bool {
	for _, x := range b {
		if hasString(a, x) {
			return true
		}
	}
	return false
}

func intersectInts(a, b []int64) bool {
	for _, x := range a {
		for _, y := range b {
			if x == y {
				return true
			}
		}
	}
	return false
}

// Matches reports whether the filter lets the event through. It does not
// decide who may see the event at all: that is visible.
func (f Filter) Matches(ev Event) bool {
	if len(f.Events) > 0 && !hasString(f.Events, ev.Type) {
		return false
	}
	if f.MinSeverity != "" {
		if s := ev.severity(); s != "" && severityRank[s] < severityRank[f.MinSeverity] {
			return false
		}
	}
	var category string
	var countries, providers []string
	var asns []int64
	geo, classified := false, false
	switch {
	case ev.Incident != nil:
		category, countries, asns, providers = ev.Incident.Category, ev.Incident.Countries, ev.Incident.ASNs, ev.Incident.Providers
		geo, classified = true, true
	case ev.Problem != nil && ev.Type == EventRoutingAnomaly:
		category, countries, asns, providers = ev.Problem.Category, ev.Problem.Countries, ev.Problem.ASNs, ev.Problem.Providers
		geo, classified = true, true
	case ev.Node != nil:
		if ev.Node.Country != "" {
			countries = []string{ev.Node.Country}
		}
		if ev.Node.ASN > 0 {
			asns = []int64{ev.Node.ASN}
		}
		geo = true
		if len(f.NodeOwnership) > 0 && !hasString(f.NodeOwnership, ev.Node.Ownership) {
			return false
		}
	}
	if classified {
		if len(f.Categories) > 0 && !hasString(f.Categories, category) {
			return false
		}
		if len(f.Providers) > 0 && !intersectStrings(f.Providers, providers) {
			return false
		}
	}
	if geo {
		if len(f.Countries) > 0 && !intersectStrings(f.Countries, countries) {
			return false
		}
		if len(f.ASNs) > 0 && !intersectInts(f.ASNs, asns) {
			return false
		}
	}
	return true
}

// visible is the ownership boundary. A platform channel sees everything. The
// channel of a user sees public incidents, stable agent releases and status changes
// of nodes that this user owns, and nothing else, whatever the filter says
// and whatever role the user has. Platform problems, routing anomalies and
// abuse reports never reach the channel of a user.
func visible(ev Event, owner *uuid.UUID) bool {
	if owner == nil {
		return true
	}
	switch {
	case ev.Incident != nil:
		return ev.Incident.Visibility == "public"
	case ev.Node != nil:
		return ev.Node.OwnerUserID != nil && *ev.Node.OwnerUserID == *owner
	case ev.Release != nil:
		return ev.Release.Channel == "stable"
	case ev.Report != nil:
		return false
	}
	return false
}

// rule is a notification rule joined with its channel and the owner's locale.
type rule struct {
	ID        uuid.UUID
	Owner     *uuid.UUID
	Name      string
	Filter    Filter
	Cooldown  time.Duration
	Digest    string
	ChannelID uuid.UUID
	ChanOwner *uuid.UUID
	Lang      string
}

func sameOwner(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

var digestRank = map[string]int{DigestImmediate: 0, DigestHourly: 1, DigestDaily: 2}

// Digest modes of a rule.
const (
	DigestImmediate = "immediate"
	DigestHourly    = "hourly"
	DigestDaily     = "daily"
)

// matchRules returns, per channel, the rule that decides how the event is
// delivered there: the most urgent matching rule, the oldest one among equals.
// rules must be ordered by creation time.
func matchRules(ev Event, rules []rule) []rule {
	best := map[uuid.UUID]int{}
	var out []rule
	for _, r := range rules {
		// A rule can only use a channel of the same owner. The API enforces
		// that on write; this is the second lock on the same door.
		if !sameOwner(r.Owner, r.ChanOwner) {
			continue
		}
		if !visible(ev, r.ChanOwner) || !r.Filter.Matches(ev) {
			continue
		}
		if i, ok := best[r.ChannelID]; ok {
			if digestRank[r.Digest] < digestRank[out[i].Digest] {
				out[i] = r
			}
			continue
		}
		best[r.ChannelID] = len(out)
		out = append(out, r)
	}
	return out
}
