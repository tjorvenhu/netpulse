package nodes

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
)

// Kinds stored in node_events.kind by the core.
const (
	KindRegistered         = "registered"
	KindStatusChange       = "status_change"
	KindNetworkChange      = "network_change"
	KindLocationChange     = "location_change"
	KindRenamed            = "renamed"
	KindCapabilitiesChange = "capabilities_change"
	KindSecurity           = "security"
)

// Event is one row of node_events and, at the same time, the payload
// published on np.events.node.<kind>.
type Event struct {
	ID       uuid.UUID      `json:"id"`
	NodeID   uuid.UUID      `json:"node_id"`
	Name     string         `json:"name"` // internal node name, never shown publicly
	At       time.Time      `json:"at"`
	Kind     string         `json:"kind"`
	Severity string         `json:"severity"` // info, warning, critical
	Message  string         `json:"message"`
	Details  map[string]any `json:"details,omitempty"`
}

// StatusDetails is the shape of Event.Details for kind status_change.
type StatusDetails struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Health string `json:"health"`
	Reason string `json:"reason"`
}

// Outbox collects bus messages during a transaction. They are published with
// Flush after the commit, so subscribers never see an event whose database
// change was rolled back.
type Outbox struct {
	msgs []outMsg
}

type outMsg struct {
	subject string
	payload any
}

// Add queues a message.
func (o *Outbox) Add(subject string, payload any) {
	if o != nil {
		o.msgs = append(o.msgs, outMsg{subject, payload})
	}
}

// Len returns the number of queued messages.
func (o *Outbox) Len() int { return len(o.msgs) }

// Flush publishes the queued messages. A failed publish is logged and does
// not fail the caller: the database row is the record, the bus is the
// notification.
func (o *Outbox) Flush(ctx context.Context, pub bus.Publisher, logger *slog.Logger) {
	if o == nil || pub == nil {
		return
	}
	for _, m := range o.msgs {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		if err := pub.Publish(c, m.subject, m.payload); err != nil && logger != nil {
			logger.WarnContext(ctx, "event not published", "subject", m.subject, "error", err)
		}
		cancel()
	}
	o.msgs = nil
}

// RecordEvent writes a node event and queues it for the bus under
// np.events.node.<busKind>. ID and severity are filled in when empty.
func RecordEvent(ctx context.Context, q platform.Querier, out *Outbox, busKind string, e Event) error {
	if e.ID == uuid.Nil {
		e.ID = platform.NewID()
	}
	if e.Severity == "" {
		e.Severity = "info"
	}
	details := []byte("{}")
	if len(e.Details) > 0 {
		b, err := json.Marshal(e.Details)
		if err != nil {
			return fmt.Errorf("nodes: event details: %w", err)
		}
		details = b
	}
	if _, err := q.Exec(ctx, `
		INSERT INTO node_events (id, node_id, at, kind, severity, message, details)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		e.ID, e.NodeID, e.At, e.Kind, e.Severity, e.Message, details); err != nil {
		return fmt.Errorf("nodes: insert event: %w", err)
	}
	out.Add(bus.NodeSubject(busKind), e)
	return nil
}

// RecordStatusChange writes the event of a status or health transition. The
// caller has already updated the node row.
func RecordStatusChange(ctx context.Context, q platform.Querier, out *Outbox, nodeID uuid.UUID, name string, d StatusDetails, at time.Time) error {
	severity := "info"
	switch d.To {
	case "offline", "degraded", "quarantined":
		severity = "warning"
	case "revoked":
		severity = "critical"
	}
	msg := fmt.Sprintf("Status changed from %s to %s.", d.From, d.To)
	if d.From == d.To {
		msg = fmt.Sprintf("Health changed to %s.", d.Health)
	}
	return RecordEvent(ctx, q, out, bus.NodeEventStatus, Event{
		NodeID: nodeID, Name: name, At: at, Kind: KindStatusChange, Severity: severity, Message: msg,
		Details: map[string]any{"from": d.From, "to": d.To, "health": d.Health, "reason": d.Reason},
	})
}

// NewPlanVersion returns a fresh opaque plan version (UUIDv7). Whoever changes
// something that affects a node's plan stores one in nodes.plan_version in
// the same transaction.
func NewPlanVersion() string { return platform.NewID().String() }
