// Package incidents turns open anomalies into incidents: correlation,
// lifecycle with hysteresis, confidence and severity, records, generated
// texts and bounded diagnostics. The specification is
// docs/architecture/incidents.md.
//
// The evaluation core (Correlate, Assess, NextState, the text functions,
// DeriveDiagnosis) is pure and takes data structures. Only store.go and
// engine.go talk to the databases.
package incidents

import (
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/settings"
)

// Config holds every threshold of the engine. All fields are settings under
// incidents.* in system_settings.
type Config struct {
	Interval time.Duration

	ConfirmMinDuration        time.Duration
	ConfirmMinASNs            int
	ObserverMinTargets        int
	ObserverMinNodes          int
	ObserverMinTargetNetworks int
	ProviderMinTargets        int
	ProviderMinShare          float64
	GlobalMinTargets          int
	GlobalMinShare            float64
	IPFamilyHealthyMaxFailed  float64

	RecoveryWindow        time.Duration
	FlapWindow            time.Duration
	FalsePositiveMaxAge   time.Duration
	PublicConfidenceFloor float64

	SeverityCritical float64
	SeverityMajor    float64
	SeverityModerate float64
	SeverityMinor    float64

	SnapshotInterval time.Duration

	DiagnosticsEnabled                bool
	DiagnosticsMaxJobs                int
	DiagnosticsMaxTargets             int
	DiagnosticsMaxComparisonTargets   int
	DiagnosticsMaxRequestsPerIncident int
	DiagnosticsMaxRequestsPerHour     int
	DiagnosticsResultWindow           time.Duration
	DiagnosticsMinResults             int
}

func (c *Config) set() *settings.Set {
	s := settings.New("incidents")
	s.Seconds("interval_sec", &c.Interval, 30*time.Second, "loop interval")
	s.Seconds("confirm_min_duration_sec", &c.ConfirmMinDuration, 180*time.Second, "minimum duration before confirmed")
	s.Int("confirm_min_asns", &c.ConfirmMinASNs, 3, "independent affected ASNs for confirmed (target side)")
	s.Int("observer_min_targets", &c.ObserverMinTargets, 3, "distinct failing targets for an observer incident without a pooled anomaly")
	s.Int("observer_min_nodes", &c.ObserverMinNodes, 3, "affected nodes for confirming an observer incident")
	s.Int("observer_min_target_networks", &c.ObserverMinTargetNetworks, 3, "distinct target networks for confirming an observer incident")
	s.Int("provider_min_targets", &c.ProviderMinTargets, 2, "targets of one provider for a provider incident")
	s.Float("provider_min_share", &c.ProviderMinShare, 0.5, "share of the provider's monitored targets")
	s.Int("global_min_targets", &c.GlobalMinTargets, 10, "targets for a global incident")
	s.Float("global_min_share", &c.GlobalMinShare, 0.5, "share of all monitored targets")
	s.Float("ip_family_healthy_max_failed", &c.IPFamilyHealthyMaxFailed, 0.1, "failure share below which the other IP family counts as healthy")
	s.Seconds("recovery_window_sec", &c.RecoveryWindow, 600*time.Second, "time in monitoring before resolved")
	s.Seconds("flap_window_sec", &c.FlapWindow, 1800*time.Second, "reopen instead of a new incident within this time after resolved")
	s.Seconds("false_positive_max_age_sec", &c.FalsePositiveMaxAge, 900*time.Second, "unconfirmed incidents whose signals end within this age become false_positive")
	s.Float("public_confidence_floor", &c.PublicConfidenceFloor, 0.5, "unconfirmed incidents below it stay internal")
	s.Float("severity_critical", &c.SeverityCritical, 0.85, "severity score threshold for critical")
	s.Float("severity_major", &c.SeverityMajor, 0.60, "severity score threshold for major")
	s.Float("severity_moderate", &c.SeverityModerate, 0.35, "severity score threshold for moderate")
	s.Float("severity_minor", &c.SeverityMinor, 0.10, "severity score threshold for minor")
	s.Seconds("snapshot_interval_sec", &c.SnapshotInterval, 300*time.Second, "interval of incident_snapshots rows")
	s.Bool("diagnostics_enabled", &c.DiagnosticsEnabled, true, "request diagnostics at all")
	s.Int("diagnostics_max_jobs", &c.DiagnosticsMaxJobs, 24, "MaxJobs of one request")
	s.Int("diagnostics_max_targets", &c.DiagnosticsMaxTargets, 5, "affected targets per request")
	s.Int("diagnostics_max_comparison_targets", &c.DiagnosticsMaxComparisonTargets, 3, "comparison targets per request")
	s.Int("diagnostics_max_requests_per_incident", &c.DiagnosticsMaxRequestsPerIncident, 2, "requests per incident")
	s.Int("diagnostics_max_requests_per_hour", &c.DiagnosticsMaxRequestsPerHour, 30, "requests per hour, all incidents")
	s.Seconds("diagnostics_result_window_sec", &c.DiagnosticsResultWindow, 1800*time.Second, "how long results are folded after a request")
	s.Int("diagnostics_min_results", &c.DiagnosticsMinResults, 3, "results needed on each side of a finding")
	return s
}

// DefaultConfig returns the documented defaults.
func DefaultConfig() Config {
	var c Config
	c.set().Defaults()
	return c
}

// SettingDocs lists all incidents.* settings with their defaults.
func SettingDocs() []settings.Doc {
	var c Config
	return c.set().Docs()
}
