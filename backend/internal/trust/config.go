package trust

import (
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/settings"
)

// Config holds every threshold of the engine. Each field is a setting under
// trust.* in system_settings; docs/trust.md lists them with their defaults.
// The shapes of the component formulas (the 0.50 and 0.45 of uptime, the
// 2000 and 1900 of clock, ...) are part of the formulas and live in score.go.
type Config struct {
	Interval time.Duration

	// Score.
	WeightUptime           float64
	WeightAgreement        float64
	WeightClock            float64
	WeightErrorRate        float64
	WeightNetworkStability float64
	WeightVersion          float64
	WeightDistribution     float64
	WeightPerspective      float64

	// Reference comparisons.
	AgreementDays        int
	ReferenceWindow      time.Duration
	MinPeers             int
	MinPeerASNs          int
	ExpectSuccessShare   float64
	ExpectFailureShare   float64
	AgreementMinWindows  int // windows the component needs
	DecisionMinWindows   int // windows the demotion and quarantine rules need
	FloorFactor          float64
	FloorMinDistanceKm   float64
	ImpossibleResults24h int

	// Levels.
	PromoteScore         float64
	DemoteScore          float64
	QuarantineScore      float64
	ValidationHours      int
	ValidationMinWindows int
	PromoteAgreement     float64
	DemoteAgreement      float64
	QuarantineAgreement  float64
	PromoteClockMs       float64
	DemoteClockMs        float64
	RecoveryHours        int
	UnassignedShare      float64

	// Safeguards.
	MaxAutoQuarantineShare float64
	MaxAutoQuarantineNodes int

	// Sybil indicators.
	SharedPrefixMinNodes int
	BurstMinNodes        int
	BurstShare           float64
	SyncWindow           time.Duration
	SyncASNMinNodes      int
	SyncAnyMinNodes      int
	SybilMemoryDays      int
	SybilSoft            float64
	SybilHard            float64

	// Correlated behaviour (I5).
	CorrelatedDays          int
	OfflineGap              time.Duration
	OfflineJaccard          float64
	OfflineMinPeriods       int
	CorrelatedPlatformShare float64
	StartSyncTolerance      time.Duration
	StartSyncMinOccasions   int

	// History.
	HistoryDays     int
	LevelChangeDays int
}

func (c *Config) set() *settings.Set {
	s := settings.New("trust")
	s.Seconds("interval_sec", &c.Interval, 900*time.Second, "cadence of the trust engine")

	s.Float("weight_uptime", &c.WeightUptime, 15, "weight of the component uptime")
	s.Float("weight_reference_agreement", &c.WeightAgreement, 30, "weight of the component reference_agreement")
	s.Float("weight_clock", &c.WeightClock, 10, "weight of the component clock")
	s.Float("weight_error_rate", &c.WeightErrorRate, 15, "weight of the component error_rate")
	s.Float("weight_network_stability", &c.WeightNetworkStability, 10, "weight of the component network_stability")
	s.Float("weight_version", &c.WeightVersion, 5, "weight of the component version")
	s.Float("weight_distribution", &c.WeightDistribution, 10, "weight of the component distribution")
	s.Float("weight_perspective", &c.WeightPerspective, 5, "weight of the component perspective")

	s.Int("agreement_days", &c.AgreementDays, 7, "days of reference comparisons that make up the agreement")
	s.Seconds("reference_window_sec", &c.ReferenceWindow, 300*time.Second, "length of one reference comparison window")
	s.Int("min_peers", &c.MinPeers, 5, "trusted peers a reference window needs to be usable")
	s.Int("min_peer_asns", &c.MinPeerASNs, 3, "distinct ASNs among the peers of a usable reference window")
	s.Float("expect_success_share", &c.ExpectSuccessShare, 0.9, "peer success share from which success is the expected outcome")
	s.Float("expect_failure_share", &c.ExpectFailureShare, 0.1, "peer success share up to which failure is the expected outcome")
	s.Int("agreement_min_windows", &c.AgreementMinWindows, 50, "usable windows the component reference_agreement needs")
	s.Int("decision_min_windows", &c.DecisionMinWindows, 100, "usable windows the demotion and quarantine rules on agreement need")
	s.Float("floor_factor", &c.FloorFactor, 0.7, "share of the physical latency floor below which a result is impossible")
	s.Float("floor_min_distance_km", &c.FloorMinDistanceKm, 500, "distance from which the latency floor is checked")
	s.Int("impossible_results_24h", &c.ImpossibleResults24h, 10, "impossible results in 24 hours that quarantine a node")

	s.Float("promote_score", &c.PromoteScore, 70, "score a node needs to become or return to trusted")
	s.Float("demote_score", &c.DemoteScore, 55, "score below which a trusted node is reduced after two runs")
	s.Float("quarantine_score", &c.QuarantineScore, 30, "score below which a node is quarantined after two runs")
	s.Int("validation_hours", &c.ValidationHours, 72, "hours since the first result before a pending node can be trusted")
	s.Int("validation_min_windows", &c.ValidationMinWindows, 200, "usable reference windows a pending node needs to be trusted")
	s.Float("promote_agreement", &c.PromoteAgreement, 0.95, "agreement a node needs to become or return to trusted")
	s.Float("demote_agreement", &c.DemoteAgreement, 0.90, "agreement below which a trusted node is reduced")
	s.Float("quarantine_agreement", &c.QuarantineAgreement, 0.70, "agreement below which a node is quarantined")
	s.Float("promote_clock_ms", &c.PromoteClockMs, 500, "median absolute clock offset a node may have to become trusted")
	s.Float("demote_clock_ms", &c.DemoteClockMs, 2000, "median absolute clock offset over the last hour above which a trusted node is reduced")
	s.Int("recovery_hours", &c.RecoveryHours, 24, "hours a reduced node must stay within standard to return to trusted")
	s.Float("unassigned_share", &c.UnassignedShare, 0.05, "not evaluated yet: the API does not record rejected uploads per node")

	s.Float("max_auto_quarantine_share", &c.MaxAutoQuarantineShare, 0.10, "share of trusted nodes that may be quarantined automatically within one hour")
	s.Int("max_auto_quarantine_nodes", &c.MaxAutoQuarantineNodes, 3, "automatic quarantines within one hour that are always allowed in a small network")

	s.Int("shared_prefix_min_nodes", &c.SharedPrefixMinNodes, 4, "nodes in one /24 or /48 that fire indicator I1")
	s.Int("burst_min_nodes", &c.BurstMinNodes, 5, "enrollments in one ASN within 24 hours that I2 always tolerates")
	s.Float("burst_share", &c.BurstShare, 0.20, "share of the nodes already in an ASN that I2 tolerates as new enrollments within 24 hours")
	s.Seconds("sync_window_sec", &c.SyncWindow, 600*time.Second, "window of synchronized enrollments (I3)")
	s.Int("sync_asn_min_nodes", &c.SyncASNMinNodes, 5, "enrollments of one ASN within the sync window that fire I3")
	s.Int("sync_any_min_nodes", &c.SyncAnyMinNodes, 10, "enrollments with one capability fingerprint within the sync window that fire I3")
	s.Int("sybil_memory_days", &c.SybilMemoryDays, 7, "days an enrollment indicator keeps firing")
	s.Float("sybil_soft", &c.SybilSoft, 1.5, "group score from which a group is soft-flagged")
	s.Float("sybil_hard", &c.SybilHard, 3, "group score from which a group is hard-flagged")
	s.Int("correlated_days", &c.CorrelatedDays, 7, "days of offline periods and agent starts that I5 compares")
	s.Seconds("offline_gap_sec", &c.OfflineGap, 300*time.Second, "heartbeat gap from which a node counts as offline for I5")
	s.Float("offline_jaccard", &c.OfflineJaccard, 0.8, "Jaccard similarity of the offline minutes of two nodes that fires I5")
	s.Int("offline_min_periods", &c.OfflineMinPeriods, 3, "separate periods two nodes must have been offline together for I5")
	s.Float("correlated_platform_share", &c.CorrelatedPlatformShare, 0.5, "share of nodes offline in one minute above which the minute is a platform gap and left out of I5")
	s.Seconds("start_sync_sec", &c.StartSyncTolerance, 5*time.Second, "distance of two agent starts that counts as one occasion for I5")
	s.Int("start_sync_min_occasions", &c.StartSyncMinOccasions, 3, "occasions of synchronized agent starts that fire I5")

	s.Int("history_days", &c.HistoryDays, 90, "days hourly rows of node_trust_scores are kept")
	s.Int("level_change_days", &c.LevelChangeDays, 400, "days level changes in node_trust_scores are kept")
	return s
}

// DefaultConfig returns the documented defaults.
func DefaultConfig() Config {
	var c Config
	c.set().Defaults()
	return c
}

// SettingDocs lists all trust.* settings with their defaults.
func SettingDocs() []settings.Doc {
	var c Config
	return c.set().Docs()
}
