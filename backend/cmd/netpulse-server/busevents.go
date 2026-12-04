package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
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
// mass demotion stop of the trust engine, a failing server component and a
// server process that stopped reporting become complete events here, and so
// do their ends (platform.problem.resolved).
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
		trust.SubjectMassStopResolved:    problem(nil),
		healthboard.SubjectComponent:     problem(nil),
		healthboard.SubjectInstance:      problem(nil),
	} {
		if _, err := b.bus.Subscribe(ctx, subject, h); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// problemStamp is how times appear in the params of a problem: the same in
// every language.
func problemStamp(t time.Time) string { return t.UTC().Format("2006-01-02 15:04") + " UTC" }

func itoa(n int) string { return strconv.Itoa(n) }

// platformProblem reads a platform problem from a bus message. The ID makes
// every process that receives the same message produce the same event, so
// a channel gets it once.
//
// The end of a problem has the type platform.problem.resolved and the ID of
// the problem with that type as prefix, and the severity of the problem, so
// a rule with a minimum severity gets both or neither. Problems that are rows
// of platform_problems (mass offline, trust stop, silent process) carry the
// time the row was opened in their ID; the health board reports a failing
// component with the hour its failure began, so processes that report the
// same failure produce the same event.
//
// Every problem has a code with params, so notifications are written in
// the language of the channel (notify/templates.go). Title and detail are
// the English text for the webhook.
func platformProblem(m bus.Message) (notify.Event, bool) {
	switch {
	case m.Subject == trust.SubjectMassStop:
		var v trust.MassStopEvent
		if err := json.Unmarshal(m.Data, &v); err != nil || v.At.IsZero() {
			return notify.Event{}, false
		}
		return notify.Event{
			ID:   fmt.Sprintf("platform.problem:trust_mass_stop:%d", v.At.Unix()),
			Type: notify.EventPlatformProblem,
			At:   v.At,
			Problem: &notify.Problem{
				Title: "The trust engine held back automatic quarantines",
				Detail: fmt.Sprintf("%d nodes would have been quarantined, %d were within the hour before, the limit is %d. None were quarantined. Check the reference targets and the platform.",
					v.HeldBack, v.Recent, v.Limit),
				Code:     "trust_mass_stop",
				Params:   map[string]string{"held_back": itoa(v.HeldBack), "recent": itoa(v.Recent), "limit": itoa(v.Limit)},
				Severity: "moderate",
				Category: anomaly.KindMeasurementInfrastructure,
			},
		}, true
	case m.Subject == trust.SubjectMassStopResolved:
		var v trust.MassStopResolvedEvent
		if err := json.Unmarshal(m.Data, &v); err != nil || v.Since.IsZero() || v.At.IsZero() {
			return notify.Event{}, false
		}
		return notify.Event{
			ID:   fmt.Sprintf("%s:trust_mass_stop:%d", notify.EventPlatformResolved, v.Since.Unix()),
			Type: notify.EventPlatformResolved,
			At:   v.At,
			Problem: &notify.Problem{
				Title: "The trust engine quarantines automatically again",
				Detail: fmt.Sprintf("A full run stayed within the limit of %d automatic quarantines per hour. The stop began at %s.",
					v.Limit, problemStamp(v.Since)),
				Code:     "trust_mass_stop_resolved",
				Params:   map[string]string{"limit": itoa(v.Limit), "since": problemStamp(v.Since)},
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
		check := detail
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
				Code:     "component_failing",
				Params:   map[string]string{"component": v.Component, "detail": check, "instance": orUnknown(v.Instance)},
				Severity: "major",
				Category: anomaly.KindMeasurementInfrastructure,
			},
		}, true
	case m.Subject == healthboard.SubjectInstance:
		var v healthboard.InstanceEvent
		if err := json.Unmarshal(m.Data, &v); err != nil || v.Instance == "" || v.Since.IsZero() {
			return notify.Event{}, false
		}
		return instanceProblem(v)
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
				Code:     "mass_offline",
				Params:   map[string]string{"lost": itoa(v.Lost), "previously_online": itoa(v.PreviouslyOnline), "window_sec": itoa(v.WindowSec)},
				Severity: "major",
				Category: anomaly.KindMeasurementInfrastructure,
			},
		}, true
	case m.Subject == bus.NodeSubject(bus.NodeEventMassOfflineResolved):
		var v nodes.MassOfflineResolvedEvent
		if err := json.Unmarshal(m.Data, &v); err != nil || v.Since.IsZero() || v.At.IsZero() {
			return notify.Event{}, false
		}
		return massOfflineResolved(v), true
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
				Code:     "platform_anomaly",
				Params:   map[string]string{},
				Severity: severity,
				Category: anomaly.KindMeasurementInfrastructure,
			},
		}, true
	}
	return notify.Event{}, false
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

// componentRecovered is the end of a component failure. It carries the ID of
// the failure, so it pairs with the problem that was sent. With several
// processes the first one that reports the component working again ends the
// problem; the detail names that process.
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
			Code:     "component_recovered",
			Params:   map[string]string{"component": v.Component, "state": state, "instance": orUnknown(v.Instance)},
			Severity: "major",
			Category: anomaly.KindMeasurementInfrastructure,
		},
	}
}

// instanceProblem is a server process that stopped writing its health
// reports, and the end of that: it reports again, or an operator retired it.
func instanceProblem(v healthboard.InstanceEvent) (notify.Event, bool) {
	at := v.At
	if at.IsZero() {
		at = v.Since
	}
	last := "unknown"
	if !v.LastReport.IsZero() {
		last = problemStamp(v.LastReport)
	}
	components := strings.Join(v.Components, ", ")
	if components == "" {
		components = "none reported"
	}
	params := map[string]string{"instance": v.Instance, "last_report": last, "components": components, "at": problemStamp(at)}
	p := &notify.Problem{Params: params, Severity: "major", Category: anomaly.KindMeasurementInfrastructure}
	resolvedID := fmt.Sprintf("%s:instance:%s:%d", notify.EventPlatformResolved, v.Instance, v.Since.Unix())
	switch v.Action {
	case healthboard.InstanceSilent:
		p.Code = "instance_silent"
		p.Title = "Server process " + v.Instance + " stopped reporting"
		p.Detail = "Its last report was at " + last + ". Components: " + components +
			". If the process was removed on purpose, retire it on the health page of the operations center."
		return notify.Event{ID: fmt.Sprintf("platform.problem:instance:%s:%d", v.Instance, v.Since.Unix()),
			Type: notify.EventPlatformProblem, At: at, Problem: p}, true
	case healthboard.InstanceReporting:
		p.Code = "instance_reporting"
		p.Title = "Server process " + v.Instance + " reports again"
		p.Detail = "Its reports stopped at " + last + " and arrive again since " + problemStamp(at) + "."
		return notify.Event{ID: resolvedID, Type: notify.EventPlatformResolved, At: at, Problem: p}, true
	case healthboard.InstanceRetired:
		p.Code = "instance_retired"
		p.Title = "Server process " + v.Instance + " was retired"
		p.Detail = "An operator retired it. Its last report was at " + last + ". It is no longer expected to report."
		return notify.Event{ID: resolvedID, Type: notify.EventPlatformResolved, At: at, Problem: p}, true
	}
	return notify.Event{}, false
}

// massOfflineResolved is the end of a mass offline. Closed after its time
// limit without the nodes coming back, it says so instead of a recovery.
func massOfflineResolved(v nodes.MassOfflineResolvedEvent) notify.Event {
	back := v.Lost - v.Remaining
	params := map[string]string{"lost": itoa(v.Lost), "back": itoa(back), "remaining": itoa(v.Remaining), "since": problemStamp(v.Since),
		"hours": itoa(int(v.At.Sub(v.Since).Hours()))}
	p := &notify.Problem{Params: params, Severity: "major", Category: anomaly.KindMeasurementInfrastructure,
		Code:   "mass_offline_recovered",
		Title:  "Nodes are back after the mass offline",
		Detail: fmt.Sprintf("%d of %d nodes that went offline together at %s report again. %d are still offline.", back, v.Lost, params["since"], v.Remaining)}
	if !v.Recovered {
		p.Code = "mass_offline_expired"
		p.Title = "Mass offline closed without recovery"
		p.Detail = fmt.Sprintf("%d of %d nodes that went offline together at %s are still offline after %s hours. From now on they count as single offline nodes.",
			v.Remaining, v.Lost, params["since"], params["hours"])
	}
	return notify.Event{
		ID:      fmt.Sprintf("%s:mass_offline:%d", notify.EventPlatformResolved, v.Since.Unix()),
		Type:    notify.EventPlatformResolved,
		At:      v.At,
		Problem: p,
	}
}

// platformAnomalyClosed is the end of the platform_health anomaly. A close
// because data ended is said as such, not as a recovery.
func platformAnomalyClosed(v intelligence.AnomalyEvent, severity string) (notify.Event, bool) {
	if v.ClosedAt == nil || v.ClosedAt.IsZero() {
		return notify.Event{}, false
	}
	code := "platform_anomaly_closed"
	detail := "The checks that opened it are within bounds again. Detectors open and close Internet anomalies again."
	if v.CloseReason == anomaly.CloseNoData {
		code = "platform_anomaly_no_data"
		detail = "The anomaly was closed because its data ended, not because the platform was seen to recover. Detectors open and close Internet anomalies again."
	}
	return notify.Event{
		ID:   notify.EventPlatformResolved + ":anomaly:" + v.ID.String(),
		Type: notify.EventPlatformResolved,
		At:   *v.ClosedAt,
		Problem: &notify.Problem{
			Title:    "The measurement platform works normally again",
			Detail:   detail,
			Code:     code,
			Params:   map[string]string{},
			Severity: severity,
			Category: anomaly.KindMeasurementInfrastructure,
		},
	}, true
}
