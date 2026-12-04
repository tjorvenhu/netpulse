package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/backend/internal/notify"
)

// busEvents turns bus traffic into events for the notification engine.
// Incident, node and routing messages are only wake-up signals: the engine
// reads those facts from the database. platform.problem has no table, so a
// mass offline of nodes and the platform_health anomaly of the detectors
// become complete events here.
type busEvents struct{ bus *bus.Bus }

func (b busEvents) Subscribe(ctx context.Context, _ ...string) (<-chan notify.Event, error) {
	out := make(chan notify.Event, 16)
	signal := func(eventType string) bus.Handler {
		return func(context.Context, bus.Message) error {
			select {
			case out <- notify.Event{Type: eventType}:
			default:
			}
			return nil
		}
	}
	// A signal may be dropped, the next poll catches up. A problem may not.
	problem := func(next bus.Handler) bus.Handler {
		return func(ctx context.Context, m bus.Message) error {
			if ev, ok := platformProblem(m); ok {
				select {
				case out <- ev:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			if next != nil {
				return next(ctx, m)
			}
			return nil
		}
	}
	for subject, h := range map[string]bus.Handler{
		bus.SubjectIncidentEvents + ".>": signal(notify.EventIncidentUpdated),
		bus.SubjectNodeEvents + ".>":     problem(signal(notify.EventNodeOffline)),
		bus.SubjectRouting:               signal(notify.EventRoutingAnomaly),
		intelligence.SubjectAnomaly:      problem(nil),
	} {
		if _, err := b.bus.Subscribe(ctx, subject, h); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// platformProblem reads a platform problem from a bus message. The ID makes
// every process that receives the same message produce the same event, so
// a channel gets it once.
func platformProblem(m bus.Message) (notify.Event, bool) {
	switch {
	case m.Subject == bus.NodeSubject(bus.NodeEventMassOffline):
		var v nodes.MassOfflineEvent
		if err := json.Unmarshal(m.Data, &v); err != nil || v.At.IsZero() {
			return notify.Event{}, false
		}
		return notify.Event{
			ID:   fmt.Sprintf("platform.problem:mass_offline:%d", v.At.Unix()),
			Type: notify.EventPlatformProblem,
			At:   v.At,
			Problem: &notify.Problem{
				Title: "Many nodes went offline together",
				Detail: fmt.Sprintf("%d of %d online nodes stopped reporting within %d s. Detectors hold Internet anomalies while this lasts.",
					v.Lost, v.PreviouslyOnline, v.WindowSec),
				Severity: "major",
				Category: anomaly.KindMeasurementInfrastructure,
			},
		}, true
	case strings.HasPrefix(m.Subject, intelligence.SubjectAnomaly):
		var v intelligence.AnomalyEvent
		if err := json.Unmarshal(m.Data, &v); err != nil || v.Kind != anomaly.KindMeasurementInfrastructure || v.Action != "opened" {
			return notify.Event{}, false
		}
		severity := v.Severity
		if severity == "" {
			severity = "minor"
		}
		return notify.Event{
			ID:   "platform.problem:anomaly:" + v.ID.String(),
			Type: notify.EventPlatformProblem,
			At:   v.DetectedAt,
			Problem: &notify.Problem{
				Title:    "The measurement platform is impaired",
				Detail:   "Ingest lag, missing volume or nodes offline together. No new Internet anomalies are opened and none are closed while this lasts.",
				Severity: severity,
				Category: anomaly.KindMeasurementInfrastructure,
			},
		}, true
	}
	return notify.Event{}, false
}
