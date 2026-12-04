package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/backend/internal/notify"
	"github.com/tjorvenhu/netpulse/backend/internal/observability/healthboard"
	"github.com/tjorvenhu/netpulse/backend/internal/trust"
)

// busEvents turns bus traffic into events for the notification engine.
// Incident, node and routing messages are only wake-up signals: the engine
// reads those facts from the database. platform.problem has no table, so a
// mass offline of nodes, the platform_health anomaly of the detectors, the
// mass demotion stop of the trust engine and a failing server component
// become complete events here, and so do their ends: a component that works
// again and the close of the platform_health anomaly become
// platform.problem.resolved.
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
		trust.SubjectMassStop:            problem(nil),
		healthboard.SubjectComponent:     problem(nil),
	} {
		if _, err := b.bus.Subscribe(ctx, subject, h); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// platformProblem reads a platform problem from a bus message. The ID makes
// every process that receives the same message produce the same event, so
// a channel gets it once. The trust engine and the health board report a
// problem with the time it started; the ID holds the hour of that time, so
// processes that report the same failure produce the same event.
//
// The end of a problem has the type platform.problem.resolved and the ID of
// the problem with that type as prefix. A mass offline and a mass demotion
// stop are single alarms without an end signal: the platform_health anomaly
// covers the nodes that are still offline and ends with its close.
func platformProblem(m bus.Message) (notify.Event, bool) {
	switch {
	case m.Subject == trust.SubjectMassStop:
		var v trust.MassStopEvent
		if err := json.Unmarshal(m.Data, &v); err != nil || v.At.IsZero() {
			return notify.Event{}, false
		}
		return notify.Event{
			ID:   fmt.Sprintf("platform.problem:trust_mass_stop:%d", v.At.UTC().Truncate(time.Hour).Unix()),
			Type: notify.EventPlatformProblem,
			At:   v.At,
			Problem: &notify.Problem{
				Title: "The trust engine held back automatic quarantines",
				Detail: fmt.Sprintf("%d nodes would have been quarantined, %d were within the hour before, the limit is %d. None were quarantined. Check the reference targets and the platform.",
					v.HeldBack, v.Recent, v.Limit),
				Severity: "moderate",
				Category: anomaly.KindMeasurementInfrastructure,
			},
		}, true
	case m.Subject == healthboard.SubjectComponent:
		var v healthboard.ComponentEvent
		if err := json.Unmarshal(m.Data, &v); err != nil || v.Component == "" || v.Since.IsZero() {
			return notify.Event{}, false
		}
		if v.Action == healthboard.ComponentRecovered {
			return componentRecovered(v), true
		}
		if v.Action != healthboard.ComponentFailing {
			return notify.Event{}, false
		}
		detail := "Its health check fails."
		if d := strings.TrimSpace(v.Detail); d != "" {
			detail = strings.TrimSuffix(d, ".") + "."
		}
		if v.Instance != "" {
			detail += " Process " + v.Instance + "."
		}
		return notify.Event{
			ID:   fmt.Sprintf("platform.problem:component:%s:%d", v.Component, v.Since.UTC().Truncate(time.Hour).Unix()),
			Type: notify.EventPlatformProblem,
			At:   v.At,
			Problem: &notify.Problem{
				Title:    "Server component " + v.Component + " is failing",
				Detail:   detail,
				Severity: "major",
				Category: anomaly.KindMeasurementInfrastructure,
			},
		}, true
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
		if err := json.Unmarshal(m.Data, &v); err != nil || v.Kind != anomaly.KindMeasurementInfrastructure {
			return notify.Event{}, false
		}
		severity := v.Severity
		if severity == "" {
			severity = "minor"
		}
		if v.Action == "closed" {
			return platformAnomalyClosed(v, severity)
		}
		if v.Action != "opened" {
			return notify.Event{}, false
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

// componentRecovered is the end of a component failure. It carries the ID of
// the failure, so it pairs with the problem that was sent, and the severity
// of the problem, so a rule with a minimum severity gets both or neither.
// With several processes the first one that reports the component working
// again ends the problem; the detail names that process.
func componentRecovered(v healthboard.ComponentEvent) notify.Event {
	state := v.State
	if state == "" {
		state = "ok"
	}
	detail := "Its health check reports " + state + " again."
	if v.Instance != "" {
		detail += " Process " + v.Instance + "."
	}
	at := v.At
	if at.IsZero() {
		at = v.Since
	}
	return notify.Event{
		ID:   fmt.Sprintf("%s:component:%s:%d", notify.EventPlatformResolved, v.Component, v.Since.UTC().Truncate(time.Hour).Unix()),
		Type: notify.EventPlatformResolved,
		At:   at,
		Problem: &notify.Problem{
			Title:    "Server component " + v.Component + " works again",
			Detail:   detail,
			Severity: "major",
			Category: anomaly.KindMeasurementInfrastructure,
		},
	}
}

// platformAnomalyClosed is the end of the platform_health anomaly. A close
// because data ended is said as such, not as a recovery.
func platformAnomalyClosed(v intelligence.AnomalyEvent, severity string) (notify.Event, bool) {
	if v.ClosedAt == nil || v.ClosedAt.IsZero() {
		return notify.Event{}, false
	}
	detail := "The checks that opened it are within bounds again. Detectors open and close Internet anomalies again."
	if v.CloseReason == anomaly.CloseNoData {
		detail = "The anomaly was closed because its data ended, not because the platform was seen to recover. Detectors open and close Internet anomalies again."
	}
	return notify.Event{
		ID:   notify.EventPlatformResolved + ":anomaly:" + v.ID.String(),
		Type: notify.EventPlatformResolved,
		At:   *v.ClosedAt,
		Problem: &notify.Problem{
			Title:    "The measurement platform works normally again",
			Detail:   detail,
			Severity: severity,
			Category: anomaly.KindMeasurementInfrastructure,
		},
	}, true
}
