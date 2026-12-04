package incidents

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Errors of the operator actions.
var (
	ErrNotFound     = errors.New("incidents: incident not found")
	ErrInvalidState = errors.New("incidents: the action is not possible in the current status")
)

func withNote(message, note string) string {
	if note = strings.TrimSpace(note); note == "" {
		return message
	}
	return message + " Note: " + note
}

// operate loads the incident, applies change and writes the incident with
// its timeline events. change returns the event subject to publish on.
func (e *Engine) operate(ctx context.Context, incidentID uuid.UUID, actor *uuid.UUID,
	change func(tx pgx.Tx, inc *Incident, now time.Time) ([]eventRow, string, error)) error {
	now := e.now().UTC()
	var pub publication
	var changed *Incident
	loaded := ""
	err := e.inTx(ctx, func(tx pgx.Tx) error {
		list, err := queryIncidents(ctx, tx, "WHERE id = $1 FOR UPDATE", incidentID)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return ErrNotFound
		}
		inc := list[0]
		loaded = inc.Status
		events, subject, err := change(tx, inc, now)
		if err != nil {
			return err
		}
		inc.UpdatedAt = now
		inc.setSummary(inc.Analysis.Observations, inc.Analysis.ObservationsText, inc.state())
		if err := updateIncident(ctx, tx, inc, loaded); err != nil {
			return err
		}
		for _, ev := range events {
			ev.Actor = actor
			if err := insertEvent(ctx, tx, inc.ID, now, ev); err != nil {
				return err
			}
		}
		pub, changed = publication{subject, inc.summary()}, inc
		return nil
	})
	if err != nil {
		return err
	}
	e.writeSnapshots(ctx, &passState{now: now, cfg: e.Config(), snaps: []snapshot{{inc: changed, statusChanged: changed.Status != loaded}}}, false)
	if e.events != nil {
		if perr := e.events.Publish(ctx, pub.subject, pub.summary); perr != nil {
			e.log.Warn("incident event not published", "error", perr, "incident", pub.summary.PublicID, "subject", pub.subject)
		}
	}
	return nil
}

// Confirm confirms an open incident by hand.
func (e *Engine) Confirm(ctx context.Context, incidentID uuid.UUID, actor *uuid.UUID, note string) error {
	cfg := e.Config()
	return e.operate(ctx, incidentID, actor, func(_ pgx.Tx, inc *Incident, now time.Time) ([]eventRow, string, error) {
		if !IsOpen(inc.Status) || inc.Status == StatusConfirmed {
			return nil, "", fmt.Errorf("%w: confirm from %s", ErrInvalidState, inc.Status)
		}
		ev := eventRow{Kind: EventStatusChange, From: inc.Status, To: StatusConfirmed, Public: true,
			Message: withNote("Confirmed by an operator.", note)}
		inc.Status = StatusConfirmed
		inc.RecoveringSince = nil
		if inc.ConfirmedAt == nil {
			inc.ConfirmedAt = &now
		}
		inc.Visibility = Visibility(inc.Category, inc.Severity, true, inc.Confidence, inc.Visibility, cfg)
		return []eventRow{ev}, SubjectUpdated, nil
	})
}

// MarkFalsePositive closes an open incident as a false positive. Anomalies
// of the same episode that are still open do not open a new incident.
func (e *Engine) MarkFalsePositive(ctx context.Context, incidentID uuid.UUID, actor *uuid.UUID, note string) error {
	return e.operate(ctx, incidentID, actor, func(_ pgx.Tx, inc *Incident, now time.Time) ([]eventRow, string, error) {
		if !IsOpen(inc.Status) {
			return nil, "", fmt.Errorf("%w: false positive from %s", ErrInvalidState, inc.Status)
		}
		ev := eventRow{Kind: EventStatusChange, From: inc.Status, To: StatusFalsePositive, Public: true,
			Message: withNote("Closed as a false positive by an operator.", note)}
		inc.Status = StatusFalsePositive
		inc.ResolvedAt = &now
		inc.RecoveringSince = nil
		inc.Analysis.ClosedBy = "operator"
		return []eventRow{ev}, SubjectResolved, nil
	})
}

// Resolve closes an open incident by hand.
func (e *Engine) Resolve(ctx context.Context, incidentID uuid.UUID, actor *uuid.UUID, note string) error {
	return e.operate(ctx, incidentID, actor, func(_ pgx.Tx, inc *Incident, now time.Time) ([]eventRow, string, error) {
		if !IsOpen(inc.Status) {
			return nil, "", fmt.Errorf("%w: resolve from %s", ErrInvalidState, inc.Status)
		}
		ev := eventRow{Kind: EventResolved, From: inc.Status, To: StatusResolved, Public: true,
			Message: withNote("Resolved by an operator.", note)}
		inc.Status = StatusResolved
		inc.ResolvedAt = &now
		inc.Analysis.ClosedBy = "operator"
		return []eventRow{ev}, SubjectResolved, nil
	})
}

// SetConfirmedCause records a cause an operator has confirmed, with the
// source of the confirmation. An empty cause removes it.
func (e *Engine) SetConfirmedCause(ctx context.Context, incidentID uuid.UUID, actor *uuid.UUID, cause, source string) error {
	cause, source = strings.TrimSpace(cause), strings.TrimSpace(source)
	return e.operate(ctx, incidentID, actor, func(tx pgx.Tx, inc *Incident, now time.Time) ([]eventRow, string, error) {
		subject := SubjectUpdated
		if !IsOpen(inc.Status) {
			subject = SubjectResolved
		}
		if cause == "" {
			inc.Analysis.ConfirmedCause, inc.Analysis.ConfirmedCauseSource = nil, ""
			return []eventRow{{Kind: EventNote, Message: "The confirmed cause was removed by an operator.", Public: true}}, subject, nil
		}
		text := cause
		if source != "" {
			text = fmt.Sprintf("%s (source: %s)", cause, source)
		}
		inc.Analysis.ConfirmedCause, inc.Analysis.ConfirmedCauseSource = &text, "operator"
		if err := insertEvidence(ctx, tx, inc.ID, now, "manual", "confirmed", nil, text, 1,
			map[string]any{"cause": cause, "source": source}); err != nil {
			return nil, "", err
		}
		return []eventRow{{Kind: EventNote, Message: "Confirmed cause set by an operator: " + text, Public: true}}, subject, nil
	})
}
