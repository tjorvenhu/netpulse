// Package intelligence is the network intelligence engine: it learns
// baselines from the rollups, evaluates the last complete buckets every
// minute and writes anomalies. See docs/architecture/intelligence.md.
//
// The evaluation core (evaluate.go, independence.go, corroboration.go, the builder in
// baseline.go) works on plain data structures. Only engine.go and queries.go
// touch the databases.
package intelligence

import (
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
	"github.com/tjorvenhu/netpulse/backend/internal/stats"
)

// ScopeKind names a family of series.
type ScopeKind string

const (
	KindTarget        ScopeKind = "target"         // target, type
	KindTargetIPV     ScopeKind = "target_ipv"     // target, type, IP version
	KindTargetCountry ScopeKind = "target_country" // target, type, node country
	KindTargetASN     ScopeKind = "target_asn"     // target, type, node ASN
	KindCountry       ScopeKind = "country"        // node country, all targets and types
	KindASN           ScopeKind = "asn"            // node ASN, all targets and types
	KindProvider      ScopeKind = "provider"       // all targets of a provider
	KindCategory      ScopeKind = "category"       // all targets of a category
	KindGlobal        ScopeKind = "global"         // everything, used for the platform volume check
)

// crossKind reports whether the kind is a cross product of target and
// observer dimension. These are the high-cardinality series.
func (k ScopeKind) crossKind() bool { return k == KindTargetCountry || k == KindTargetASN }

// SeriesKey identifies one evaluated series.
type SeriesKey struct {
	Kind      ScopeKind
	TargetID  uuid.UUID
	Type      string
	IPVersion uint8
	Country   string
	ASN       uint32
	Group     string // provider slug or category
}

// String is the persistent form of the key (intelligence_baselines.series_key).
func (k SeriesKey) String() string {
	switch k.Kind {
	case KindTarget:
		return fmt.Sprintf("target|%s|%s", k.TargetID, k.Type)
	case KindTargetIPV:
		return fmt.Sprintf("target_ipv|%s|%s|%d", k.TargetID, k.Type, k.IPVersion)
	case KindTargetCountry:
		return fmt.Sprintf("target_country|%s|%s|%s", k.TargetID, k.Type, k.Country)
	case KindTargetASN:
		return fmt.Sprintf("target_asn|%s|%s|%d", k.TargetID, k.Type, k.ASN)
	case KindCountry:
		return "country|" + k.Country
	case KindASN:
		return fmt.Sprintf("asn|%d", k.ASN)
	case KindProvider:
		return "provider|" + k.Group
	case KindCategory:
		return "category|" + k.Group
	}
	return "global"
}

// Scope maps the series to the scope and dimension of its anomalies.
func (k SeriesKey) Scope() (scopeType, scopeID string, dim anomaly.Dimension) {
	switch k.Kind {
	case KindTarget:
		return anomaly.ScopeTarget, k.TargetID.String(), anomaly.Dimension{Type: k.Type}
	case KindTargetIPV:
		return anomaly.ScopeTarget, k.TargetID.String(), anomaly.Dimension{Type: k.Type, IPVersion: int(k.IPVersion)}
	case KindTargetCountry:
		return anomaly.ScopeCountry, k.Country, anomaly.Dimension{Type: k.Type, TargetID: k.TargetID.String()}
	case KindTargetASN:
		return anomaly.ScopeASN, fmt.Sprint(k.ASN), anomaly.Dimension{Type: k.Type, TargetID: k.TargetID.String()}
	case KindCountry:
		return anomaly.ScopeCountry, k.Country, anomaly.Dimension{}
	case KindASN:
		return anomaly.ScopeASN, fmt.Sprint(k.ASN), anomaly.Dimension{}
	case KindProvider:
		return anomaly.ScopeProvider, k.Group, anomaly.Dimension{}
	case KindCategory:
		return anomaly.ScopeCategory, k.Group, anomaly.Dimension{}
	}
	return anomaly.ScopeGlobal, "all", anomaly.Dimension{}
}

// Fingerprint returns the anomaly fingerprint of the series for a family.
func (k SeriesKey) Fingerprint(family string) string {
	st, id, dim := k.Scope()
	return anomaly.Fingerprint(family, st, id, dim)
}

// WindowStats is what the rollups say about one series in the evaluation
// window. Latency and loss are NaN when the window has no value.
type WindowStats struct {
	Total, OK             uint64
	RecentTotal, RecentOK uint64
	LatencyN              uint64
	P50, P95              float64
	RecentP50, RecentP95  float64
	Loss                  float64
	Nodes                 uint64
	Errors                map[string]uint64
}

// EmptyWindow is the window of a series without any row.
func EmptyWindow() WindowStats {
	n := math.NaN()
	return WindowStats{P50: n, P95: n, RecentP50: n, RecentP95: n, Loss: n}
}

// Failed returns the number of failed measurements.
func (w WindowStats) Failed() uint64 {
	if w.OK > w.Total {
		return 0
	}
	return w.Total - w.OK
}

// SeriesBaseline is the baseline of one series at one point in time.
type SeriesBaseline struct {
	Known        bool // the series has a model at all
	Success      stats.Estimate
	P50          stats.Estimate
	P95          stats.Estimate
	Loss         stats.Estimate
	VolumePerMin float64 // expected measurements per minute, 0 when unknown
	FirstSeen    time.Time
	WarmUp       bool // series, target or history too young: only hard failures can alarm
}

// State of a signal in one pass.
type State int

const (
	// StateInsufficient means the series cannot be judged: too few samples,
	// no baseline, collapsed volume. It never opens and never closes an anomaly.
	StateInsufficient State = iota
	StateOK
	StateFiring
)

func (s State) String() string {
	switch s {
	case StateOK:
		return "ok"
	case StateFiring:
		return "firing"
	}
	return "insufficient_data"
}

// Signal is the result of one rule for one series.
type Signal struct {
	Key          SeriesKey
	Family       string
	Kind         string
	Metric       string
	State        State
	Observed     float64
	Baseline     float64
	Deviation    float64 // robust z-score
	Effect       float64
	Impact       string
	HardFailure  bool // fired without a baseline comparison (warm-up rule)
	Rule         string
	Explanation  string
	Thresholds   map[string]float64
	Obs          anomaly.Observed
	Base         *anomaly.BaselineRef
	Latency      *anomaly.Latency
	ErrorClasses map[string]uint64
	Reason       string // why the state is insufficient
}

// Evaluation holds all signals of one series.
type Evaluation struct {
	Key          SeriesKey
	Window       WindowStats
	Baseline     SeriesBaseline
	Availability Signal
	Latency      Signal
	Loss         Signal
	Coverage     Signal
}

// NodeInfo is what PostgreSQL knows about a node.
type NodeInfo struct {
	ID              uuid.UUID
	Name            string
	ASN             uint32
	ASName          string
	Country         string
	Prefix24        string // the /24 (or /48) the node sits in, empty when unknown
	Trust           string
	Status          string
	StatusChangedAt time.Time
	FirstResultAt   time.Time // zero when the node never delivered
	RegisteredAt    time.Time
}

// TargetInfo is what PostgreSQL knows about a target.
type TargetInfo struct {
	ID           uuid.UUID
	Slug         string
	Name         string
	Category     string
	ProviderSlug string
	ProviderName string
	ASN          uint32
	Priority     int
	CreatedAt    time.Time
	Monitored    bool // approved and enabled
}

// World is the control-plane context of one pass.
type World struct {
	Nodes     map[uuid.UUID]NodeInfo
	Targets   map[uuid.UUID]TargetInfo
	ASNames   map[uint32]string
	Providers map[string]string // slug to name
}

// ASLabel renders "AS3320 Deutsche Telekom AG".
func (w *World) ASLabel(asn uint32) string {
	if name := w.ASNames[asn]; name != "" {
		return fmt.Sprintf("AS%d %s", asn, name)
	}
	return fmt.Sprintf("AS%d", asn)
}

// Label returns the human readable name of a scope.
func (w *World) Label(scopeType, scopeID string) string {
	switch scopeType {
	case anomaly.ScopeTarget:
		if id, err := uuid.Parse(scopeID); err == nil {
			if t, ok := w.Targets[id]; ok && t.Name != "" {
				return t.Name
			}
		}
	case anomaly.ScopeASN:
		var asn uint32
		if _, err := fmt.Sscan(scopeID, &asn); err == nil {
			return w.ASLabel(asn)
		}
	case anomaly.ScopeProvider:
		if name := w.Providers[scopeID]; name != "" {
			return name
		}
	case anomaly.ScopeNode:
		if id, err := uuid.Parse(scopeID); err == nil {
			if n, ok := w.Nodes[id]; ok && n.Name != "" {
				return n.Name
			}
		}
	}
	return scopeID
}

func ptr[T any](v T) *T { return &v }

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func clamp01(v float64) float64 {
	if v < 0 || math.IsNaN(v) {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func rate(ok, total uint64) float64 {
	if total == 0 {
		return math.NaN()
	}
	if ok > total {
		ok = total
	}
	return float64(ok) / float64(total)
}
