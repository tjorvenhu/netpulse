package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The poller is the event source that always works. It reads what changed
// behind a cursor that is stored in system_settings, so a restart continues
// where the last round stopped.
//
// Nothing is missed: every round reads again from PollOverlap before the
// cursor, which covers rows that were committed after a later row was read.
// Nothing is sent twice: every event has an ID derived from the row it came
// from, and that ID is the dedup key of its deliveries.
//
// Incidents are compared with the status and severity that were last
// announced (the "known" map). A changed incidents.updated_at or a new
// incident_events row is only the reason to look at an incident again; what
// is announced follows from the comparison. This does not depend on which
// timeline rows the incident engine writes.

const (
	stateKey    = "notify.state"
	pollLockKey = int64(0x6e70_6e6f_7469_6679) // "npnotify"
	pollPage    = 500
)

type incidentState struct {
	Status   string    `json:"s"`
	Severity string    `json:"v"`
	At       time.Time `json:"t"`
}

type pollState struct {
	// Started is the first run of the engine. Nothing older is announced.
	Started    time.Time                `json:"started"`
	Incidents  time.Time                `json:"incidents"`
	NodeEvents time.Time                `json:"node_events"`
	Anomalies  time.Time                `json:"anomalies"`
	Releases   time.Time                `json:"releases"`
	Reports    time.Time                `json:"reports"`
	Known      map[string]incidentState `json:"known"`
}

func terminal(status string) bool { return status == "resolved" || status == "false_positive" }

func (e *Engine) loadState(ctx context.Context) (*pollState, error) {
	var raw []byte
	err := e.pool.QueryRow(ctx, `SELECT value FROM system_settings WHERE key = $1`, stateKey).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("notify: load state: %w", err)
	}
	var st pollState
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("notify: load state: %w", err)
	}
	if st.Known == nil {
		st.Known = map[string]incidentState{}
	}
	return &st, nil
}

func (e *Engine) saveState(ctx context.Context, st *pollState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("notify: save state: %w", err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO system_settings (key, value, updated_at) VALUES ($1, $2::jsonb, $3)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at`, stateKey, string(raw), e.now()); err != nil {
		return fmt.Errorf("notify: save state: %w", err)
	}
	return nil
}

// seedState is the first run: the cursors start now and the open incidents
// are taken as known, so installing the engine announces nothing old.
func (e *Engine) seedState(ctx context.Context) (*pollState, error) {
	now := e.now()
	st := &pollState{Started: now, Incidents: now, NodeEvents: now, Anomalies: now, Releases: now, Reports: now, Known: map[string]incidentState{}}
	rows, err := e.pool.Query(ctx, `SELECT id, status, severity, updated_at FROM incidents WHERE status NOT IN ('resolved', 'false_positive')`)
	if err != nil {
		return nil, fmt.Errorf("notify: seed state: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var s incidentState
		if err := rows.Scan(&id, &s.Status, &s.Severity, &s.At); err != nil {
			return nil, fmt.Errorf("notify: seed state: %w", err)
		}
		st.Known[id.String()] = s
	}
	return st, rows.Err()
}

// Poll reads new events from the database and queues their deliveries. Only
// one process polls at a time: the others return at once.
func (e *Engine) Poll(ctx context.Context, rs *RoundStats) error {
	conn, err := e.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("notify: poll: %w", err)
	}
	defer conn.Release()
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, pollLockKey).Scan(&locked); err != nil {
		return fmt.Errorf("notify: poll lock: %w", err)
	}
	if !locked {
		return nil
	}
	defer func() {
		// Not the request context: the lock must go even when that one is done.
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = conn.Exec(c, `SELECT pg_advisory_unlock($1)`, pollLockKey)
	}()

	st, err := e.loadState(ctx)
	if err != nil {
		return err
	}
	if st == nil {
		if st, err = e.seedState(ctx); err != nil {
			return err
		}
		return e.saveState(ctx, st)
	}
	rules, err := e.loadRules(ctx)
	if err != nil {
		return err
	}
	now := e.now()
	if st.Reports.IsZero() {
		// A state written before report.created existed: start now, like a
		// first run, so the upgrade does not announce reports of the last day.
		st.Reports = now
	}
	emit := func(ev Event) error {
		if rs != nil {
			rs.Events++
		}
		if ev.At.Before(now.Add(-e.o.MaxEventAge)) {
			return nil
		}
		n, err := e.dispatch(ctx, ev, rules)
		if rs != nil {
			rs.Queued += n
		}
		return err
	}
	var errs []error
	for _, step := range []func(context.Context, *pollState, time.Time, func(Event) error) error{
		e.pollIncidents, e.pollNodeEvents, e.pollAnomalies, e.pollReleases, e.pollReports,
	} {
		if err := step(ctx, st, now, emit); err != nil {
			errs = append(errs, err)
		}
	}
	// Resolved incidents leave the known map after a week. One that is
	// reopened later is announced as an update.
	for id, s := range st.Known {
		if terminal(s.Status) && s.At.Before(now.Add(-7*24*time.Hour)) {
			delete(st.Known, id)
		}
	}
	if err := e.saveState(ctx, st); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (e *Engine) pollIncidents(ctx context.Context, st *pollState, now time.Time, emit func(Event) error) error {
	after, afterID := st.Incidents.Add(-e.o.PollOverlap), uuid.Nil
	for {
		rows, err := e.pool.Query(ctx, `
			WITH changed AS (
				SELECT id, updated_at AS at FROM incidents WHERE updated_at >= $1
				UNION ALL
				SELECT incident_id, at FROM incident_events WHERE at >= $1
			), latest AS (
				SELECT id, max(at) AS at FROM changed GROUP BY id
			)
			SELECT i.id, i.public_id, i.title, i.summary, i.category, i.status, i.severity, i.impact, i.visibility,
			       i.started_at, i.detected_at, i.updated_at, i.resolved_at, i.affected_countries, i.affected_asns, i.affected_providers,
			       i.nodes_affected, i.nodes_observing, i.asns_affected, l.at
			FROM latest l JOIN incidents i ON i.id = l.id
			WHERE (l.at, i.id) > ($1, $2::uuid)
			ORDER BY l.at, i.id LIMIT $3`, after, afterID, pollPage)
		if err != nil {
			return fmt.Errorf("notify: poll incidents: %w", err)
		}
		n := 0
		type item struct {
			in       Incident
			detected time.Time
		}
		var items []item
		for rows.Next() {
			var it item
			var changed time.Time
			in := &it.in
			if err := rows.Scan(&in.ID, &in.PublicID, &in.Title, &in.Summary, &in.Category, &in.Status, &in.Severity, &in.Impact, &in.Visibility,
				&in.StartedAt, &it.detected, &in.UpdatedAt, &in.ResolvedAt, &in.Countries, &in.ASNs, &in.Providers,
				&in.NodesAffected, &in.NodesObserving, &in.ASNsAffected, &changed); err != nil {
				rows.Close()
				return fmt.Errorf("notify: poll incidents: %w", err)
			}
			n++
			after, afterID = changed, in.ID
			items = append(items, it)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("notify: poll incidents: %w", err)
		}
		for _, it := range items {
			key := it.in.ID.String()
			prev, known := st.Known[key]
			for _, ev := range incidentEvents(it.in, it.detected, prev, known, st.Started, now, e.o.MaxEventAge) {
				if err := emit(ev); err != nil {
					return err
				}
			}
			// Recorded only after its events are queued: a failure repeats them.
			st.Known[key] = incidentState{Status: it.in.Status, Severity: it.in.Severity, At: it.in.UpdatedAt}
		}
		if n > 0 && after.After(st.Incidents) {
			st.Incidents = after
		}
		if n < pollPage {
			return nil
		}
	}
}

// incidentEvents compares an incident with what was last announced (prev, if
// known) and returns the events that follow.
func incidentEvents(in Incident, detected time.Time, prev incidentState, known bool, started, now time.Time, maxAge time.Duration) []Event {
	key := in.ID.String()
	inc := in
	at := in.UpdatedAt
	stamp := strconv.FormatInt(in.UpdatedAt.UnixMicro(), 10)
	resolved := func() Event {
		s := stamp
		if in.ResolvedAt != nil {
			s = strconv.FormatInt(in.ResolvedAt.UnixMicro(), 10)
		}
		return Event{ID: EventIncidentResolved + ":" + key + ":" + s, Type: EventIncidentResolved, At: at, Incident: &inc}
	}
	if !known {
		if detected.Before(started) || detected.Before(now.Add(-maxAge)) {
			// Older than this engine or than its memory. If it is open, it was reopened.
			if terminal(in.Status) {
				return nil
			}
			return []Event{{ID: EventIncidentUpdated + ":" + key + ":" + stamp, Type: EventIncidentUpdated, At: at, Incident: &inc,
				Changes: []Change{{Field: "status", To: in.Status}}}}
		}
		if in.Status == "false_positive" {
			return nil // never announced, nothing to take back
		}
		// The time of the first message is the detection, so an incident that
		// was already updated when it is first seen is still announced.
		evs := []Event{{ID: EventIncidentCreated + ":" + key, Type: EventIncidentCreated, At: detected, Incident: &inc}}
		if terminal(in.Status) {
			evs = append(evs, resolved())
		}
		return evs
	}
	var changes []Change
	if prev.Status != in.Status {
		changes = append(changes, Change{Field: "status", From: prev.Status, To: in.Status})
	}
	if prev.Severity != in.Severity {
		changes = append(changes, Change{Field: "severity", From: prev.Severity, To: in.Severity})
	}
	if len(changes) == 0 {
		return nil
	}
	if terminal(in.Status) && !terminal(prev.Status) {
		return []Event{resolved()}
	}
	return []Event{{ID: EventIncidentUpdated + ":" + key + ":" + stamp, Type: EventIncidentUpdated, At: at, Incident: &inc, Changes: changes}}
}

func (e *Engine) pollNodeEvents(ctx context.Context, st *pollState, _ time.Time, emit func(Event) error) error {
	after, afterID := st.NodeEvents.Add(-e.o.PollOverlap), uuid.Nil
	for {
		rows, err := e.pool.Query(ctx, `
			SELECT ev.id, ev.at, coalesce(ev.details->>'from', ''), ev.details->>'to', coalesce(ev.details->>'reason', ''),
			       n.id, n.name, n.display_name, n.public_id, coalesce(n.country, ''), n.city, coalesce(n.asn, 0), n.as_name,
			       n.ownership, n.owner_user_id
			FROM node_events ev JOIN nodes n ON n.id = ev.node_id
			WHERE ev.kind = 'status_change' AND ev.details->>'to' IN ('offline', 'online', 'quarantined')
			  AND (ev.at, ev.id) > ($1, $2::uuid)
			ORDER BY ev.at, ev.id LIMIT $3`, after, afterID, pollPage)
		if err != nil {
			return fmt.Errorf("notify: poll node events: %w", err)
		}
		var evs []Event
		n := 0
		for rows.Next() {
			var id uuid.UUID
			var at time.Time
			var nd Node
			if err := rows.Scan(&id, &at, &nd.From, &nd.To, &nd.Reason, &nd.ID, &nd.Name, &nd.DisplayName, &nd.PublicID,
				&nd.Country, &nd.City, &nd.ASN, &nd.ASName, &nd.Ownership, &nd.OwnerUserID); err != nil {
				rows.Close()
				return fmt.Errorf("notify: poll node events: %w", err)
			}
			n++
			after, afterID = at, id
			var typ string
			switch nd.To {
			case "offline":
				typ = EventNodeOffline
			case "quarantined":
				typ = EventNodeQuarantined
			case "online":
				// A node that recovers from "degraded" was never reported as gone.
				if nd.From != "offline" && nd.From != "quarantined" {
					continue
				}
				typ = EventNodeOnline
			}
			node := nd
			evs = append(evs, Event{ID: typ + ":" + id.String(), Type: typ, At: at, Node: &node})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("notify: poll node events: %w", err)
		}
		for _, ev := range evs {
			if err := emit(ev); err != nil {
				return err
			}
		}
		if n > 0 && after.After(st.NodeEvents) {
			st.NodeEvents = after
		}
		if n < pollPage {
			return nil
		}
	}
}

// Routing anomalies are the anomalies of the routing observatory. They are
// aggregates over BGP data, not single measurements, and they only reach
// platform channels. What the public sees of them is the incident that the
// correlator may open.
func (e *Engine) pollAnomalies(ctx context.Context, st *pollState, _ time.Time, emit func(Event) error) error {
	after, afterID := st.Anomalies.Add(-e.o.PollOverlap), uuid.Nil
	for {
		rows, err := e.pool.Query(ctx, `
			SELECT id, detected_at, kind, scope_type, scope_id, severity
			FROM anomalies
			WHERE kind IN ('bgp_origin_change', 'bgp_mass_withdrawal', 'bgp_leak_suspected', 'rpki_invalid')
			  AND (detected_at, id) > ($1, $2::uuid)
			ORDER BY detected_at, id LIMIT $3`, after, afterID, pollPage)
		if err != nil {
			return fmt.Errorf("notify: poll anomalies: %w", err)
		}
		var evs []Event
		n := 0
		for rows.Next() {
			var id uuid.UUID
			var at time.Time
			var kind, scopeType, scopeID, severity string
			if err := rows.Scan(&id, &at, &kind, &scopeType, &scopeID, &severity); err != nil {
				rows.Close()
				return fmt.Errorf("notify: poll anomalies: %w", err)
			}
			n++
			after, afterID = at, id
			p := &Problem{Title: kind, Detail: scopeType + " " + scopeID, Severity: severity, Category: kind}
			switch scopeType {
			case "asn":
				if a, err := strconv.ParseInt(scopeID, 10, 64); err == nil {
					p.ASNs = []int64{a}
				}
			case "country":
				p.Countries = []string{scopeID}
			case "provider":
				p.Providers = []string{scopeID}
			}
			evs = append(evs, Event{ID: EventRoutingAnomaly + ":" + id.String(), Type: EventRoutingAnomaly, At: at, Problem: p})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("notify: poll anomalies: %w", err)
		}
		for _, ev := range evs {
			if err := emit(ev); err != nil {
				return err
			}
		}
		if n > 0 && after.After(st.Anomalies) {
			st.Anomalies = after
		}
		if n < pollPage {
			return nil
		}
	}
}

func (e *Engine) pollReleases(ctx context.Context, st *pollState, _ time.Time, emit func(Event) error) error {
	rows, err := e.pool.Query(ctx, `SELECT version, channel, created_at FROM agent_releases
		WHERE status = 'available' AND created_at > $1 ORDER BY created_at, id LIMIT $2`, st.Releases.Add(-e.o.PollOverlap), pollPage)
	if err != nil {
		return fmt.Errorf("notify: poll releases: %w", err)
	}
	var evs []Event
	last := st.Releases
	for rows.Next() {
		var r Release
		var at time.Time
		if err := rows.Scan(&r.Version, &r.Channel, &at); err != nil {
			rows.Close()
			return fmt.Errorf("notify: poll releases: %w", err)
		}
		if at.After(last) {
			last = at
		}
		rel := r
		evs = append(evs, Event{ID: EventAgentRelease + ":" + r.Version, Type: EventAgentRelease, At: at, Release: &rel})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("notify: poll releases: %w", err)
	}
	for _, ev := range evs {
		if err := emit(ev); err != nil {
			return err
		}
	}
	st.Releases = last
	return nil
}

// pollReports announces new opt-out, abuse and data removal reports to
// platform channels. Only kind and subject are read: contact and message
// never leave abuse_reports.
func (e *Engine) pollReports(ctx context.Context, st *pollState, _ time.Time, emit func(Event) error) error {
	after, afterID := st.Reports.Add(-e.o.PollOverlap), uuid.Nil
	for {
		rows, err := e.pool.Query(ctx, `
			SELECT id, kind, subject, created_at
			FROM abuse_reports
			WHERE (created_at, id) > ($1, $2::uuid)
			ORDER BY created_at, id LIMIT $3`, after, afterID, pollPage)
		if err != nil {
			return fmt.Errorf("notify: poll reports: %w", err)
		}
		var evs []Event
		n := 0
		for rows.Next() {
			var r Report
			var at time.Time
			if err := rows.Scan(&r.ID, &r.Kind, &r.Target, &at); err != nil {
				rows.Close()
				return fmt.Errorf("notify: poll reports: %w", err)
			}
			n++
			after, afterID = at, r.ID
			// The overlap reaches behind the first run, which announces nothing old.
			if at.Before(st.Started) {
				continue
			}
			rep := r
			evs = append(evs, Event{ID: EventReportCreated + ":" + r.ID.String(), Type: EventReportCreated, At: at, Report: &rep})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("notify: poll reports: %w", err)
		}
		for _, ev := range evs {
			if err := emit(ev); err != nil {
				return err
			}
		}
		if n > 0 && after.After(st.Reports) {
			st.Reports = after
		}
		if n < pollPage {
			return nil
		}
	}
}
