package trust

import (
	"math"
)

// Component keys, in the order of docs/trust.md.
const (
	CompUptime           = "uptime"
	CompAgreement        = "reference_agreement"
	CompClock            = "clock"
	CompErrorRate        = "error_rate"
	CompNetworkStability = "network_stability"
	CompVersion          = "version"
	CompDistribution     = "distribution"
	CompPerspective      = "perspective"
)

// ComponentKeys lists the components in display order.
var ComponentKeys = []string{CompUptime, CompAgreement, CompClock, CompErrorRate, CompNetworkStability, CompVersion,
	CompDistribution, CompPerspective}

// unknownValue is what an unknown component contributes.
const unknownValue = 0.5

// Minimum data of the components (docs/trust.md, table of the score).
const (
	minAgeForUptime      = 24 // hours
	minClockSamples      = 10 // heartbeats with an offset in 24 hours
	minClockSamplesHour  = 5  // heartbeats with an offset in the last hour
	minErrorRateResults  = 100
	minDistributionCount = 100
	freeAddressChanges   = 7  // one per day over seven days
	distributionMinRuns  = 50 // results per target for the repetition and variance signals
)

// Inputs are the measured facts about one node that the components are
// computed from. Zero values mean "no data"; the Known flags and counts say
// whether a fact was measured.
type Inputs struct {
	AgeHours float64 `json:"age_hours"`

	// uptime: five minute slots with a heartbeat, out of the expected ones.
	UptimeSlots   int `json:"uptime_slots"`
	ExpectedSlots int `json:"expected_slots"`

	// reference_agreement.
	UsableWindows     int `json:"usable_windows"`
	AgreeingWindows   int `json:"agreeing_windows"`
	ImpossibleWindows int `json:"impossible_windows"`

	// clock: median of the absolute offset.
	ClockSamples24h int     `json:"clock_samples_24h"`
	ClockMedian24h  float64 `json:"clock_median_ms_24h"`
	ClockSamples1h  int     `json:"clock_samples_1h"`
	ClockMedian1h   float64 `json:"clock_median_ms_1h"`

	// error_rate, over the results on targets that trusted peers measured too.
	ComparedResults int     `json:"compared_results"`
	NodeFailShare   float64 `json:"node_fail_share"`
	PeerFailShare   float64 `json:"peer_fail_share"`

	// network_stability.
	ASNChanges7d      int     `json:"asn_changes_7d"`
	AddressChanges7d  int     `json:"address_changes_7d"`
	Mobile            bool    `json:"mobile"`
	Results24h        int     `json:"results_24h"`
	LocalNetworkShare float64 `json:"local_network_share_24h"`

	// version: -1 unknown, otherwise 0, 0.5 or 1.
	Version float64 `json:"version"`

	// distribution.
	ImpossibleResults24h int  `json:"impossible_results_24h"`
	RepeatedValues       bool `json:"repeated_values"`
	NoVariance           bool `json:"no_variance"`

	// perspective: nodes that share ASN and country, the node included. 0:
	// the ASN is not known.
	PerspectiveNodes int `json:"perspective_nodes"`
}

// Agreement returns the share of agreeing windows and whether it is known at
// all (any usable window).
func (in Inputs) Agreement() (float64, bool) {
	if in.UsableWindows == 0 {
		return 0, false
	}
	return float64(in.AgreeingWindows) / float64(in.UsableWindows), true
}

func clamp(x float64) float64 {
	switch {
	case math.IsNaN(x) || x < 0:
		return 0
	case x > 1:
		return 1
	}
	return x
}

// Components computes the value of every component from 0 to 1. A component
// that lacks the data it needs is missing from the map: it is unknown.
func Components(in Inputs, cfg Config) map[string]float64 {
	out := map[string]float64{}
	if in.AgeHours >= minAgeForUptime && in.ExpectedSlots > 0 {
		u := math.Min(1, float64(in.UptimeSlots)/float64(in.ExpectedSlots))
		out[CompUptime] = clamp((u - 0.50) / 0.45)
	}
	if in.UsableWindows >= cfg.AgreementMinWindows {
		a, _ := in.Agreement()
		out[CompAgreement] = clamp((a - 0.80) / 0.18)
	}
	if in.ClockSamples24h >= minClockSamples {
		out[CompClock] = clamp((2000 - in.ClockMedian24h) / 1900)
	}
	if in.ComparedResults >= minErrorRateResults {
		e := math.Max(0, in.NodeFailShare-in.PeerFailShare)
		out[CompErrorRate] = 1 - clamp(e/0.20)
	}
	if in.AgeHours >= minAgeForUptime {
		s := 0.30 * float64(in.ASNChanges7d)
		if !in.Mobile {
			s += 0.03 * math.Max(0, float64(in.AddressChanges7d-freeAddressChanges))
		}
		s += 2.0 * in.LocalNetworkShare
		out[CompNetworkStability] = 1 - clamp(s)
	}
	if in.Version >= 0 {
		out[CompVersion] = in.Version
	}
	if in.Results24h >= minDistributionCount {
		d := 0.1 * float64(in.ImpossibleResults24h)
		if in.RepeatedValues {
			d += 0.5
		}
		if in.NoVariance {
			d += 0.5
		}
		out[CompDistribution] = 1 - clamp(d)
	}
	if in.PerspectiveNodes > 0 {
		out[CompPerspective] = 1 / math.Sqrt(float64(in.PerspectiveNodes))
	}
	return out
}

func (c Config) weights() map[string]float64 {
	return map[string]float64{
		CompUptime: c.WeightUptime, CompAgreement: c.WeightAgreement, CompClock: c.WeightClock,
		CompErrorRate: c.WeightErrorRate, CompNetworkStability: c.WeightNetworkStability, CompVersion: c.WeightVersion,
		CompDistribution: c.WeightDistribution, CompPerspective: c.WeightPerspective,
	}
}

// Score is the weighted sum of the components, from 0 to 100 with one
// decimal. Unknown components count with 0.5. Weights that do not add up to
// 100 are scaled so that they do.
func Score(components map[string]float64, cfg Config) float64 {
	var sum, total float64
	w := cfg.weights()
	for _, k := range ComponentKeys {
		weight := math.Max(0, w[k])
		total += weight
		v, ok := components[k]
		if !ok {
			v = unknownValue
		}
		sum += weight * v
	}
	if total == 0 {
		return 0
	}
	return math.Round(1000*sum/total) / 10
}

// Weakest returns the known component with the lowest value, "" when none is
// known. The owner of a node sees a sentence about it.
func Weakest(components map[string]float64) string {
	best, low := "", 2.0
	for _, k := range ComponentKeys {
		if v, ok := components[k]; ok && v < low {
			best, low = k, v
		}
	}
	return best
}
