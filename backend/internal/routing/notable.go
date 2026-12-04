package routing

import (
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/loctext"
)

// Severity uses the scale of the anomalies table.
type Severity string

const (
	SeverityInformational Severity = "informational"
	SeverityMinor         Severity = "minor"
	SeverityModerate      Severity = "moderate"
	SeverityMajor         Severity = "major"
	SeverityCritical      Severity = "critical"
)

var severityOrder = []Severity{SeverityInformational, SeverityMinor, SeverityModerate, SeverityMajor, SeverityCritical}

func (s Severity) rank() int {
	for i, v := range severityOrder {
		if v == s {
			return i
		}
	}
	return 0
}

func severityFromRank(r int) Severity {
	if r < 0 {
		r = 0
	}
	if r >= len(severityOrder) {
		r = len(severityOrder) - 1
	}
	return severityOrder[r]
}

// Kinds written to routing_notable.kind. They are the kinds of
// RoutingEventSummary in packages/api-client.
const (
	KindOriginChange   = "origin_change"
	KindMassWithdrawal = "mass_withdrawal"
	KindLeakSuspected  = "leak_suspected"
	KindRPKIInvalid    = "rpki_invalid"
	KindVisibilityLoss = "visibility_loss"
	KindInstability    = "instability"
)

// Kinds written to anomalies.kind.
const (
	AnomalyOriginChange   = "bgp_origin_change"
	AnomalyMassWithdrawal = "bgp_mass_withdrawal"
	AnomalyLeakSuspected  = "bgp_leak_suspected"
	AnomalyRPKIInvalid    = "rpki_invalid"
	AnomalyVisibilityLoss = "bgp_visibility_loss"
	AnomalyInstability    = "bgp_instability"
)

// Notable is one finding of a detector: a suspicion with its evidence. It
// becomes a row in routing_notable and an anomaly in PostgreSQL.
type Notable struct {
	At          time.Time
	Kind        string // routing_notable.kind
	AnomalyKind string // anomalies.kind

	Prefix            netip.Prefix // zero if the finding is not about one prefix
	OriginASN         uint32
	PreviousOriginASN uint32
	Path              []uint32
	Collectors        []string
	PeersSeen         int
	PeerASNs          int // distinct peer networks: independent perspectives
	RPKI              RPKIStatus
	Severity          Severity
	// Summary is one plain English sentence with the numbers.
	Summary string
	// SummaryText is Summary as a key with params (package loctext), nil
	// when there is none. It is stored in the details of the
	// routing_notable row and of the anomaly as "summary_text".
	SummaryText *loctext.LocalizedText
	Details     map[string]any

	// Anomaly fields.
	Fingerprint string
	ScopeType   string // prefix, asn, global
	ScopeID     string
	Dimension   map[string]any
	Metric      string
	Observed    *float64
	Baseline    *float64
	Deviation   *float64
	WindowStart time.Time
	WindowEnd   time.Time

	// Resolved closes the open anomaly with this fingerprint.
	Resolved bool
	// Record asks for a row in routing_notable. Detections set it; of the
	// resolutions only the recovery of visibility does.
	Record bool
}

// IPVersion returns 4 or 6, or 0 if the finding has no prefix.
func (n *Notable) IPVersion() uint8 {
	if !n.Prefix.IsValid() {
		return 0
	}
	if n.Prefix.Addr().Is4() {
		return 4
	}
	return 6
}

func fptr(v float64) *float64 { return &v }

func asName(asn uint32) string { return "AS" + strconv.FormatUint(uint64(asn), 10) }

func asList(asns []uint32) string {
	parts := make([]string, len(asns))
	for i, a := range asns {
		parts[i] = asName(a)
	}
	return strings.Join(parts, ", ")
}

func plural(n int, singular, pluralForm string) string {
	if n == 1 {
		return "1 " + singular
	}
	return strconv.Itoa(n) + " " + pluralForm
}

func percent(share float64) string {
	return strconv.Itoa(int(share*100+0.5)) + "%"
}

func shortDuration(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d >= time.Hour && d%time.Hour == 0:
		return plural(int(d/time.Hour), "hour", "hours")
	case d >= time.Minute && d%time.Minute == 0:
		return plural(int(d/time.Minute), "minute", "minutes")
	case d >= time.Minute:
		return fmt.Sprintf("%d min %d s", int(d/time.Minute), int(d%time.Minute/time.Second))
	}
	return plural(int(d/time.Second), "second", "seconds")
}

func sortedKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// median returns the median of v. v is sorted in place.
func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sort.Float64s(v)
	mid := len(v) / 2
	if len(v)%2 == 1 {
		return v[mid]
	}
	return (v[mid-1] + v[mid]) / 2
}

// robustZ returns the robust z-score of x against the sample: the distance
// from the median in units of 1.4826 * MAD (the consistent estimate of the
// standard deviation for normal data). A flat history has MAD 0; the scale
// is then at least minScale so that a single extra event is not an outlier.
func robustZ(x float64, sample []float64, minScale float64) (z, med float64) {
	if len(sample) == 0 {
		return 0, 0
	}
	tmp := append([]float64(nil), sample...)
	med = median(tmp)
	for i, v := range tmp {
		d := v - med
		if d < 0 {
			d = -d
		}
		tmp[i] = d
	}
	scale := 1.4826 * median(tmp)
	if scale < minScale {
		scale = minScale
	}
	return (x - med) / scale, med
}
