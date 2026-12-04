package intelligence

import (
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/settings"
)

// Config holds every threshold of the detectors. Each field is a setting
// under intelligence.* in system_settings, see docs/architecture/intelligence.md.
type Config struct {
	Interval  time.Duration
	Watermark time.Duration
	Window    time.Duration
	Recent    time.Duration

	MaxSeriesPerScope int
	MaxCandidates     int

	MinSamples       int
	MinRecentSamples int

	WilsonZ               float64
	RecentWilsonZ         float64
	SuccessMinDrop        float64
	SuccessScaleK         float64
	UnreachableMaxSuccess float64
	OutageMinFailedShare  float64
	HardFailureMaxSuccess float64
	HardFailureMinASNs    int

	LatencyZ          float64
	LatencyMinRel     float64
	LatencyMinAbsMs   float64
	LatencyMinSamples int
	MADFloorRel       float64
	MADFloorAbsMs     float64
	LatencyRefHours   int
	LatencyOnsetMin   int

	LossMinIncreasePct float64
	LossZ              float64

	DivergenceMinDiff float64
	DivergenceZ       float64

	NodeAffectedFailRate  float64
	NodeMinFailures       int
	NodeStrongMinFailures int
	NodeStrongFailRate    float64
	NodeFailRate          float64
	NodeFailZ             float64
	NodeMinSamples        int
	NodeMinTargets        int

	MinASNsTarget  int
	LowTrustWeight float64

	ProviderMinTargets int
	CategoryMinTargets int

	SeverityCriticalMinASNs  int
	SeverityCriticalShare    float64
	SeverityMajorShare       float64
	SeverityModerateShare    float64
	SeverityMinASNs          int
	SeverityModerateEffect   float64
	ObserverMajorShare       float64
	ObserverModerateShare    float64
	ObserverMinTargetNetwork int
	Warmup                   time.Duration

	OpenMinDuration time.Duration
	Recovery        time.Duration
	StaleClose      time.Duration

	VolumeCollapseRatio float64
	CoverageMinExpected int
	VolumeRefHours      int

	BaselineDays             int
	BaselineCrossDays        int
	BaselineTrailingHours    int
	BaselineRebuild          time.Duration
	BaselineMinBucketSamples int
	BaselineMinHourOfWeek    int
	BaselineMinHourOfDay     int
	BaselineMinTrailing      int

	PathChangeWindow       time.Duration
	PathChangeInterval     time.Duration
	PathChangeBaselineDays int
	PathChangeMinPairs     int
	PathChangeMinShare     float64

	DropoutWindow   time.Duration
	DropoutMinNodes int
	DropoutMinShare float64

	PlatformIngestLag           time.Duration
	PlatformMassOfflineShare    float64
	PlatformMassOfflineMinNodes int
	PlatformMassOfflineWindow   time.Duration
	PlatformMinVolumeRatio      float64

	RoutingLookback time.Duration
	ExternalMaxAge  time.Duration
	// ExternalSignalGrace keeps an ended signal of an external observatory
	// for this long, so it can still support an incident it overlapped.
	ExternalSignalGrace time.Duration
	ExternalSignalMax   int
}

func (c *Config) set() *settings.Set {
	s := settings.New("intelligence")
	s.Seconds("interval_sec", &c.Interval, 60*time.Second, "cadence of the detector pass")
	s.Seconds("watermark_sec", &c.Watermark, 90*time.Second, "the evaluation window ends this long before now, so late results are included")
	s.Seconds("window_sec", &c.Window, 300*time.Second, "length of the evaluation window (complete one-minute buckets)")
	s.Seconds("recent_sec", &c.Recent, 120*time.Second, "last part of the window that must still show the problem")
	s.Int("max_series_per_scope", &c.MaxSeriesPerScope, 20000, "series evaluated per scope kind, largest volume first")
	s.Int("max_candidates", &c.MaxCandidates, 2000, "firing series per pass for which node perspectives are read")
	s.Int("min_samples", &c.MinSamples, 8, "measurements a series needs in the window to be evaluated")
	s.Int("min_recent_samples", &c.MinRecentSamples, 3, "measurements needed in the recent part before it is consulted")
	s.Float("wilson_z", &c.WilsonZ, 2.58, "z of the Wilson interval for success rates (2.58 is 99 %)")
	s.Float("recent_wilson_z", &c.RecentWilsonZ, 1.64, "z of the Wilson interval for the recent part of the window")
	s.Float("success_min_drop", &c.SuccessMinDrop, 0.05, "minimum absolute drop of the success rate below the baseline")
	s.Float("success_scale_k", &c.SuccessScaleK, 3, "the drop must also exceed this many robust scales of the baseline")
	s.Float("unreachable_max_success", &c.UnreachableMaxSuccess, 0.05, "success rate at or below which the kind is unreachable")
	s.Float("outage_min_failed_share", &c.OutageMinFailedShare, 0.5, "failed share from which the impact is outage instead of degraded")
	s.Float("hard_failure_max_success", &c.HardFailureMaxSuccess, 0.10, "success rate at or below which a series without baseline or in warm-up can alarm")
	s.Int("hard_failure_min_asns", &c.HardFailureMinASNs, 3, "independent ASNs a hard failure needs (pooled country or ASN series: affected nodes)")
	s.Float("latency_z", &c.LatencyZ, 4, "robust z-score of p50 or p95 against the baseline")
	s.Float("latency_min_rel", &c.LatencyMinRel, 0.30, "minimum relative latency change")
	s.Float("latency_min_abs_ms", &c.LatencyMinAbsMs, 5, "minimum absolute latency change in milliseconds")
	s.Int("latency_min_samples", &c.LatencyMinSamples, 8, "latency values a series needs in the window")
	s.Float("mad_floor_rel", &c.MADFloorRel, 0.05, "floor of the robust latency scale relative to the baseline")
	s.Float("mad_floor_abs_ms", &c.MADFloorAbsMs, 0.5, "absolute floor of the robust latency scale in milliseconds")
	s.Int("latency_ref_hours", &c.LatencyRefHours, 24, "hours of per-node history used as the latency reference of a node")
	s.Int("latency_onset_minutes", &c.LatencyOnsetMin, 30, "minutes searched for the start of a latency shift")
	s.Float("loss_min_increase_pct", &c.LossMinIncreasePct, 5, "minimum increase of packet loss in percentage points")
	s.Float("loss_z", &c.LossZ, 4, "robust z-score of packet loss against the baseline")
	s.Float("divergence_min_diff", &c.DivergenceMinDiff, 0.10, "minimum difference between the success rates of IPv4 and IPv6")
	s.Float("divergence_z", &c.DivergenceZ, 3, "z of the two-proportion test between IPv4 and IPv6")
	s.Float("node_affected_fail_rate", &c.NodeAffectedFailRate, 0.3, "failure rate from which a node counts as affected")
	s.Int("node_min_failures", &c.NodeMinFailures, 2, "failures a node needs to count as affected, unless all its measurements failed")
	s.Int("node_strong_min_failures", &c.NodeStrongMinFailures, 3, "failures from which a node outside the most affected network proves a second network on its own")
	s.Float("node_strong_fail_rate", &c.NodeStrongFailRate, 0.5, "failure rate such a node needs as well")
	s.Float("node_fail_rate", &c.NodeFailRate, 0.5, "failure rate over all targets from which a node raises node_failure")
	s.Float("node_fail_z", &c.NodeFailZ, 4, "z of the two-proportion test of a node against all other nodes")
	s.Int("node_min_samples", &c.NodeMinSamples, 10, "measurements a node needs in the window for node_failure")
	s.Int("node_min_targets", &c.NodeMinTargets, 3, "distinct targets a node needs in the window for node_failure")
	s.Int("min_asns_target", &c.MinASNsTarget, 2, "independent ASNs a target anomaly needs")
	s.Float("low_trust_weight", &c.LowTrustWeight, 0.25, "weight of nodes with low trust, low data quality or in warm-up")
	s.Int("provider_min_targets", &c.ProviderMinTargets, 2, "targets of a provider with their own availability anomaly before the provider anomaly is raised")
	s.Int("category_min_targets", &c.CategoryMinTargets, 3, "targets of a category with their own availability anomaly before the category anomaly is raised")
	s.Int("severity_critical_min_asns", &c.SeverityCriticalMinASNs, 5, "affected ASNs for a critical target anomaly (kind unreachable)")
	s.Float("severity_critical_share", &c.SeverityCriticalShare, 0.8, "affected share of the observing nodes for a critical target anomaly")
	s.Float("severity_major_share", &c.SeverityMajorShare, 0.5, "affected share for a major target availability anomaly")
	s.Float("severity_moderate_share", &c.SeverityModerateShare, 0.25, "affected share for a moderate target availability anomaly")
	s.Int("severity_min_asns", &c.SeverityMinASNs, 3, "affected ASNs a target anomaly needs above minor")
	s.Float("severity_moderate_effect", &c.SeverityModerateEffect, 1, "effect a latency or loss anomaly needs for moderate (1 = the full rule threshold over again)")
	s.Float("observer_major_share", &c.ObserverMajorShare, 0.8, "affected share for a major pooled country or ASN anomaly (kind unreachable)")
	s.Float("observer_moderate_share", &c.ObserverModerateShare, 0.5, "affected share for a moderate pooled country or ASN anomaly")
	s.Int("observer_min_target_networks", &c.ObserverMinTargetNetwork, 3, "distinct target networks a pooled country or ASN anomaly needs above minor")
	s.Seconds("warmup_sec", &c.Warmup, 48*time.Hour, "age below which a target, series or node is in warm-up")
	s.Seconds("open_min_duration_sec", &c.OpenMinDuration, 50*time.Second, "a signal must fire this long before an anomaly opens (two passes at the default cadence)")
	s.Seconds("recovery_sec", &c.Recovery, 180*time.Second, "a signal must be back within bounds this long before the anomaly closes")
	s.Seconds("stale_close_sec", &c.StaleClose, 6*time.Hour, "an anomaly without usable data closes after this time with reason no_data")
	s.Float("volume_collapse_ratio", &c.VolumeCollapseRatio, 0.25, "share of the expected volume below which a series is insufficient data")
	s.Int("coverage_min_expected", &c.CoverageMinExpected, 20, "expected measurements per window a series needs before a collapse is reported")
	s.Int("volume_ref_hours", &c.VolumeRefHours, 6, "hours of history that define the expected volume")
	s.Int("baseline_days", &c.BaselineDays, 28, "days of agg_1h history for seasonal baselines")
	s.Int("baseline_cross_days", &c.BaselineCrossDays, 28, "days of history for the target by country and target by ASN series (below 14 they get no hour-of-week level)")
	s.Int("baseline_trailing_hours", &c.BaselineTrailingHours, 24, "hours of agg_5m history for the trailing baseline")
	s.Seconds("baseline_rebuild_sec", &c.BaselineRebuild, 6*time.Hour, "interval of the baseline rebuild")
	s.Int("baseline_min_bucket_samples", &c.BaselineMinBucketSamples, 3, "measurements a history bucket needs to count as a baseline sample")
	s.Int("baseline_min_hour_of_week", &c.BaselineMinHourOfWeek, 2, "samples an hour-of-week bucket needs")
	s.Int("baseline_min_hour_of_day", &c.BaselineMinHourOfDay, 5, "samples an hour-of-day bucket needs")
	s.Int("baseline_min_trailing", &c.BaselineMinTrailing, 6, "samples the trailing baseline needs")
	s.Seconds("path_change_window_sec", &c.PathChangeWindow, 15*time.Minute, "window in which traceroute path changes are counted")
	s.Seconds("path_change_interval_sec", &c.PathChangeInterval, 5*time.Minute, "how often traceroutes are evaluated")
	s.Int("path_change_baseline_days", &c.PathChangeBaselineDays, 7, "days whose AS path hashes count as known")
	s.Int("path_change_min_pairs", &c.PathChangeMinPairs, 5, "node-target pairs with a new path needed for a burst")
	s.Float("path_change_min_share", &c.PathChangeMinShare, 0.3, "share of the observed pairs that must have a new path")
	s.Seconds("dropout_window_sec", &c.DropoutWindow, 10*time.Minute, "nodes that went offline within this time count as dropping out together")
	s.Int("dropout_min_nodes", &c.DropoutMinNodes, 3, "offline nodes of one country or ASN needed for node_dropout")
	s.Float("dropout_min_share", &c.DropoutMinShare, 0.5, "share of the nodes of the country or ASN that must be offline")
	s.Seconds("platform_ingest_lag_sec", &c.PlatformIngestLag, 300*time.Second, "ingest lag above which the detectors pause")
	s.Float("platform_mass_offline_share", &c.PlatformMassOfflineShare, 0.3, "share of all nodes going offline together that counts as a platform problem")
	s.Int("platform_mass_offline_min_nodes", &c.PlatformMassOfflineMinNodes, 5, "minimum number of nodes for the mass offline condition")
	s.Seconds("platform_mass_offline_window_sec", &c.PlatformMassOfflineWindow, 10*time.Minute, "status changes to offline within this time count for mass offline")
	s.Float("platform_min_volume_ratio", &c.PlatformMinVolumeRatio, 0.5, "share of the expected global volume below which the detectors pause")
	s.Seconds("routing_lookback_sec", &c.RoutingLookback, 30*time.Minute, "notable routing events of this age are kept as open anomalies")
	s.Seconds("external_max_age_sec", &c.ExternalMaxAge, 7*24*time.Hour, "unresolved status page events older than this are ignored")
	s.Seconds("external_signal_grace_sec", &c.ExternalSignalGrace, 30*time.Minute, "ended signals of external observatories are kept this long")
	s.Int("external_signal_max", &c.ExternalSignalMax, 2000, "signals of external observatories read per pass at most, newest first")
	return s
}

// DefaultConfig returns the documented defaults.
func DefaultConfig() Config {
	var c Config
	c.set().Defaults()
	return c
}

// SettingDocs lists all intelligence.* settings with their defaults.
func SettingDocs() []settings.Doc {
	var c Config
	return c.set().Docs()
}
