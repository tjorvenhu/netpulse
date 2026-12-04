package trust

import (
	"fmt"
	"time"
)

// Trust levels (nodes.trust_level).
const (
	LevelPending     = "pending"
	LevelTrusted     = "trusted"
	LevelReduced     = "reduced"
	LevelQuarantined = "quarantined"
	LevelRevoked     = "revoked"
)

// Rules that change a level. They are stored in node_trust_scores.rule, in
// the node event and in the audit row.
const (
	RuleValidated            = "validated"
	RuleRecovered            = "recovered"
	RuleScoreBelowDemote     = "score_below_demote"
	RuleAgreementBelowDemote = "agreement_below_demote"
	RuleClockOffset          = "clock_offset"
	RuleSybilSoft            = "sybil_soft_group"
	RuleScoreBelowQuarantine = "score_below_quarantine"
	RuleAgreementQuarantine  = "agreement_below_quarantine"
	RuleImpossibleLatency    = "impossible_latency"
	RuleSybilHard            = "sybil_hard"
)

// Sybil flags of a group.
const (
	SybilNone = ""
	SybilSoft = "soft"
	SybilHard = "hard"
)

// RuleInput is everything the transition table looks at for one node.
type RuleInput struct {
	Now      time.Time
	Level    string
	Status   string // nodes.status
	Platform bool   // ownership platform

	Score float64
	// Consecutive runs below demote_score and quarantine_score, this run
	// included.
	BelowDemoteRuns     int
	BelowQuarantineRuns int

	UsableWindows int
	Agreement     float64 // meaningful when UsableWindows > 0
	// NetworkCanVouch is false while there are too few trusted nodes in too
	// few ASNs for any reference window to be usable (bootstrapping).
	NetworkCanVouch bool

	ClockSamples24h int
	ClockMedian24h  float64
	ClockSamples1h  int
	ClockMedian1h   float64

	ImpossibleResults24h int

	Sybil               string
	SybilTrustedMembers int

	// ValidationSince is when validation started: the first result, or a
	// later release by an operator. Zero: no result yet.
	ValidationSince time.Time
	// StandardSince is when a reduced node last started to be within
	// standard without interruption. Zero: it is not.
	StandardSince time.Time
}

// Decision is the outcome of the transition table for one node.
type Decision struct {
	To     string
	Rule   string // empty when the level stays
	Reason string
	// Automatic quarantines count toward the mass demotion stop.
	Quarantine bool
	// StandardSince is the value to carry into the next run.
	StandardSince time.Time
}

// Changed reports whether the level changes.
func (d Decision) Changed(from string) bool { return d.To != from }

// manual reports whether the level is an operator's decision that the engine
// must not change: quarantine is lifted and revocation is decided by people
// only.
func manual(level, status string) bool {
	switch {
	case level == LevelQuarantined || level == LevelRevoked:
		return true
	case status == "quarantined" || status == "revoked" || status == "retired":
		return true
	}
	return false
}

// Decide applies the transition table of docs/trust.md. allowQuarantine is
// false when the mass demotion stop holds back automatic quarantines; the
// node is then judged by the other rules.
func Decide(in RuleInput, cfg Config, allowQuarantine bool) Decision {
	stay := Decision{To: in.Level}
	if manual(in.Level, in.Status) {
		return stay
	}
	switch in.Level {
	case LevelPending, LevelTrusted, LevelReduced:
	default:
		return stay // unknown level: leave it to an operator
	}

	if rule, reason := quarantineRule(in, cfg); rule != "" {
		if allowQuarantine {
			return Decision{To: LevelQuarantined, Rule: rule, Reason: reason, Quarantine: true}
		}
		// Held back by the mass demotion stop: the node is not promoted, and
		// a trusted node is still taken out of the reliable set.
		if in.Level == LevelTrusted {
			return Decision{To: LevelReduced, Rule: rule, Reason: reason + " Quarantine held back by the mass demotion stop."}
		}
		return stay
	}

	switch in.Level {
	case LevelPending:
		if promotable(in, cfg) {
			return Decision{To: LevelTrusted, Rule: RuleValidated,
				Reason: fmt.Sprintf("Validation passed: %d usable reference windows with %.1f %% agreement, score %.1f.",
					in.UsableWindows, 100*in.Agreement, in.Score)}
		}
	case LevelTrusted:
		if rule, reason := demoteRule(in, cfg); rule != "" {
			return Decision{To: LevelReduced, Rule: rule, Reason: reason}
		}
	case LevelReduced:
		if !withinStandard(in, cfg) {
			return stay
		}
		since := in.StandardSince
		if since.IsZero() || since.After(in.Now) {
			since = in.Now
		}
		need := time.Duration(cfg.RecoveryHours) * time.Hour
		if in.Now.Sub(since) >= need {
			return Decision{To: LevelTrusted, Rule: RuleRecovered,
				Reason: fmt.Sprintf("Within standard for %d hours without interruption.", cfg.RecoveryHours)}
		}
		return Decision{To: LevelReduced, StandardSince: since}
	}
	return stay
}

func quarantineRule(in RuleInput, cfg Config) (string, string) {
	switch {
	case in.Sybil == SybilHard && !in.Platform:
		return RuleSybilHard, "Member of a group of nodes that do not look independent (hard Sybil flag)."
	case in.ImpossibleResults24h >= cfg.ImpossibleResults24h:
		return RuleImpossibleLatency, fmt.Sprintf("%d results in 24 hours were faster than light allows between the node's location and the target. Check the node's location.",
			in.ImpossibleResults24h)
	case in.UsableWindows >= cfg.DecisionMinWindows && in.Agreement < cfg.QuarantineAgreement:
		return RuleAgreementQuarantine, fmt.Sprintf("Agreement with trusted nodes on reference targets is %.1f %% over %d windows.",
			100*in.Agreement, in.UsableWindows)
	case in.BelowQuarantineRuns >= 2:
		return RuleScoreBelowQuarantine, fmt.Sprintf("Score %.1f below %.0f in two consecutive runs.", in.Score, cfg.QuarantineScore)
	}
	return "", ""
}

func demoteRule(in RuleInput, cfg Config) (string, string) {
	switch {
	case in.UsableWindows >= cfg.DecisionMinWindows && in.Agreement < cfg.DemoteAgreement:
		return RuleAgreementBelowDemote, fmt.Sprintf("Agreement with trusted nodes on reference targets is %.1f %% over %d windows.",
			100*in.Agreement, in.UsableWindows)
	case in.ClockSamples1h >= minClockSamplesHour && in.ClockMedian1h > cfg.DemoteClockMs:
		return RuleClockOffset, fmt.Sprintf("Clock is %.1f seconds off over the last hour. Check time synchronization on the host.",
			in.ClockMedian1h/1000)
	case in.Sybil == SybilSoft && in.SybilTrustedMembers >= 3:
		return RuleSybilSoft, "Member of a group of trusted nodes that do not look independent (soft Sybil flag)."
	case in.BelowDemoteRuns >= 2:
		return RuleScoreBelowDemote, fmt.Sprintf("Score %.1f below %.0f in two consecutive runs.", in.Score, cfg.DemoteScore)
	}
	return "", ""
}

func clockWithin(in RuleInput, cfg Config) bool {
	return in.ClockSamples24h >= minClockSamples && in.ClockMedian24h <= cfg.PromoteClockMs
}

// promotable is the validation of a pending node. Without a network that
// can vouch no window is usable, so no node is promoted automatically: an
// operator approves the first ones.
func promotable(in RuleInput, cfg Config) bool {
	return !in.ValidationSince.IsZero() &&
		in.Now.Sub(in.ValidationSince) >= time.Duration(cfg.ValidationHours)*time.Hour &&
		in.UsableWindows >= cfg.ValidationMinWindows && in.Agreement >= cfg.PromoteAgreement &&
		clockWithin(in, cfg) && in.Score >= cfg.PromoteScore && in.Sybil == SybilNone
}

// withinStandard is the condition a reduced node must hold for
// recovery_hours. Agreement is required as soon as the network can vouch;
// before that, agreement is unknown for every node, and an operator-approved
// node would otherwise stay reduced forever.
func withinStandard(in RuleInput, cfg Config) bool {
	if in.Score < cfg.PromoteScore || !clockWithin(in, cfg) || in.Sybil != SybilNone {
		return false
	}
	if in.UsableWindows >= cfg.AgreementMinWindows {
		return in.Agreement >= cfg.PromoteAgreement
	}
	return !in.NetworkCanVouch
}

// Runs updates the counters of consecutive runs below the score thresholds.
func Runs(score float64, belowDemote, belowQuarantine int, cfg Config) (int, int) {
	if score < cfg.DemoteScore {
		belowDemote++
	} else {
		belowDemote = 0
	}
	if score < cfg.QuarantineScore {
		belowQuarantine++
	} else {
		belowQuarantine = 0
	}
	return belowDemote, belowQuarantine
}

// MassStopLimit is the number of automatic quarantines within one hour that
// is still believed: more than that points at a reference target or at the
// platform, not at the nodes.
func MassStopLimit(trusted int, cfg Config) int {
	limit := int(cfg.MaxAutoQuarantineShare * float64(trusted))
	if limit < cfg.MaxAutoQuarantineNodes {
		limit = cfg.MaxAutoQuarantineNodes
	}
	return limit
}
