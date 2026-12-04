package incidents

import (
	"fmt"
	"time"
)

// Incident statuses (CHECK constraint of incidents.status).
const (
	StatusSuspected     = "suspected"
	StatusInvestigating = "investigating"
	StatusConfirmed     = "confirmed"
	StatusMonitoring    = "monitoring"
	StatusResolved      = "resolved"
	StatusFalsePositive = "false_positive"
)

// Event kinds (CHECK constraint of incident_events.kind).
const (
	EventDetected        = "detected"
	EventStatusChange    = "status_change"
	EventSeverityChange  = "severity_change"
	EventEvidenceAdded   = "evidence_added"
	EventDiagnosis       = "diagnosis"
	EventNote            = "note"
	EventExternalStatus  = "external_status"
	EventRecoveryStarted = "recovery_started"
	EventResolved        = "resolved"
	EventReopened        = "reopened"
	EventMerged          = "merged"
)

// IsOpen reports whether an incident with this status is still running.
func IsOpen(status string) bool { return status != StatusResolved && status != StatusFalsePositive }

// State is the lifecycle state of an incident. It is exactly what the
// incident row stores, so the lifecycle survives a restart.
type State struct {
	Status          string
	StartedAt       time.Time
	DetectedAt      time.Time
	ConfirmedAt     *time.Time
	RecoveringSince *time.Time
	ResolvedAt      *time.Time
}

// Inputs are the facts of one pass that drive the lifecycle.
type Inputs struct {
	Now time.Time
	// Active: the group of the incident has at least one open primary anomaly.
	Active bool
	// IndependenceMet: the independence half of the confirmation rule.
	IndependenceMet  bool
	IndependenceText string
	// DiagnosticsRequested: diagnostics were requested for this incident.
	DiagnosticsRequested bool
	// Frozen: a platform problem is open. Incidents other than the platform
	// incident do not change state automatically.
	Frozen bool
	// Platform: this is the platform incident.
	Platform bool
	// EndedWithoutData: the signals ended because data ended (anomalies
	// closed with close_reason no_data), not because data was back in bounds.
	EndedWithoutData bool
}

// Transition is one step of the lifecycle. It becomes an incident_events row.
type Transition struct {
	Kind    string
	From    string
	To      string
	Message string
	Public  bool
}

func minutes(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	if m == 1 {
		return "1 minute"
	}
	return fmt.Sprintf("%d minutes", m)
}

// NextState applies the lifecycle rules until the state is stable and
// returns the transitions in order.
func NextState(s State, in Inputs, cfg Config) (State, []Transition) {
	var out []Transition
	if in.Frozen && !in.Platform {
		return s, nil
	}
	step := func(kind, to, msg string, public bool) {
		out = append(out, Transition{Kind: kind, From: s.Status, To: to, Message: msg, Public: public})
		s.Status = to
	}
	now := in.Now
	for i := 0; i < 4; i++ {
		before := s.Status
		switch s.Status {
		case StatusSuspected, StatusInvestigating:
			switch {
			case s.Status == StatusSuspected && in.DiagnosticsRequested && in.Active:
				step(EventStatusChange, StatusInvestigating, "Diagnostic measurements were requested.", true)
			// The duration counts from detection, not from the onset: detection
			// already lags the onset by the watermark and the open hysteresis
			// of the detectors, so a rule on the onset would always be met.
			case in.Active && in.IndependenceMet && now.Sub(s.DetectedAt) >= cfg.ConfirmMinDuration:
				t := now
				s.ConfirmedAt = &t
				step(EventStatusChange, StatusConfirmed, fmt.Sprintf("Confirmed: the problem has persisted for at least %s since it was detected, with %s.",
					minutes(cfg.ConfirmMinDuration), in.IndependenceText), true)
			case !in.Active && now.Sub(s.DetectedAt) <= cfg.FalsePositiveMaxAge:
				t := now
				s.ResolvedAt = &t
				step(EventStatusChange, StatusFalsePositive,
					"The signals ended before the incident could be confirmed. Closed as a false positive.", false)
			case !in.Active:
				t := now
				s.RecoveringSince = &t
				step(EventRecoveryStarted, StatusMonitoring, recoveryMessage(in, cfg), true)
			}
		case StatusConfirmed:
			if !in.Active {
				t := now
				s.RecoveringSince = &t
				step(EventRecoveryStarted, StatusMonitoring, recoveryMessage(in, cfg), true)
			}
		case StatusMonitoring:
			switch {
			case in.Active:
				s.RecoveringSince = nil
				to := StatusSuspected
				if s.ConfirmedAt != nil {
					to = StatusConfirmed
				} else if in.DiagnosticsRequested {
					to = StatusInvestigating
				}
				step(EventStatusChange, to, "The signals returned during the recovery window.", true)
			case s.RecoveringSince != nil && now.Sub(*s.RecoveringSince) >= cfg.RecoveryWindow:
				t := now
				s.ResolvedAt = &t
				step(EventResolved, StatusResolved, fmt.Sprintf("No further signals for %s. Resolved.", minutes(cfg.RecoveryWindow)), true)
			case s.RecoveringSince == nil:
				// A row edited by hand: start the window now.
				t := now
				s.RecoveringSince = &t
			}
		}
		if s.Status == before {
			break
		}
	}
	return s, out
}

func recoveryMessage(in Inputs, cfg Config) string {
	if in.EndedWithoutData {
		return fmt.Sprintf("Measurement data for this incident ended. This is not a confirmed recovery. The incident closes after %s without new signals.",
			minutes(cfg.RecoveryWindow))
	}
	return fmt.Sprintf("Measurements are back within normal bounds. The incident is resolved after %s without new signals.",
		minutes(cfg.RecoveryWindow))
}

// Reopen moves a resolved incident back to the state it had: confirmed if
// it had been confirmed, else suspected.
func Reopen(s State, now time.Time) (State, Transition) {
	to := StatusSuspected
	if s.ConfirmedAt != nil {
		to = StatusConfirmed
	}
	tr := Transition{Kind: EventReopened, From: s.Status, To: to, Public: true,
		Message: "The signals returned after the incident was resolved. Reopened."}
	s.Status = to
	s.ResolvedAt = nil
	s.RecoveringSince = nil
	return s, tr
}
