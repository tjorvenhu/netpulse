package community

// The recomputation: load the node population, compute scores, distinctions
// and needs with the pure functions, and write everything back in batches.
// No statement is issued per node or per contributor.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// recomputeLockKey is the PostgreSQL advisory lock that makes the
// recomputation single-flight across server processes ("NP_COMU").
const recomputeLockKey int64 = 0x4e505f434f4d55

func newID() string {
	id, err := uuid.NewV7()
	if err != nil {
		panic(err) // only fails when the system has no randomness
	}
	return id.String()
}

func dayOf(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

const dayFormat = "2006-01-02"

type runStats struct {
	Contributors  int `json:"contributors"`
	Nodes         int `json:"nodes"`
	NodesCounted  int `json:"nodes_counted"`
	NeedsOpen     int `json:"needs_open"`
	NeedsClosed   int `json:"needs_closed"`
	AwardsGranted int `json:"awards_granted"`
	MembersAdded  int `json:"members_added"`
	Events        int `json:"events"`
}

// communityEvent is a row of community_events and the payload published on
// EventSubject.
type communityEvent struct {
	ID         string         `json:"id"`
	At         time.Time      `json:"at"`
	Kind       string         `json:"kind"`
	UserID     string         `json:"-"`
	NodeID     string         `json:"-"`
	MessageKey string         `json:"message_key"`
	Params     map[string]any `json:"params"`
	DedupKey   string         `json:"-"`
}

func (s *Service) recompute(ctx context.Context, trigger string) (string, error) {
	skipped := func() (string, error) {
		s.mu.Lock()
		s.status.RunsSkippedLocked++
		s.mu.Unlock()
		return "", ErrAlreadyRunning
	}
	if !s.runMu.TryLock() {
		return skipped()
	}
	defer s.runMu.Unlock()

	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return "", fmt.Errorf("community: acquire: %w", err)
	}
	defer conn.Release()
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, recomputeLockKey).Scan(&locked); err != nil {
		return "", fmt.Errorf("community: lock: %w", err)
	}
	if !locked {
		return skipped()
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, recomputeLockKey)
	}()

	runID := newID()
	started := s.now()
	wall := time.Now()
	s.mu.Lock()
	s.status.Running = true
	s.mu.Unlock()

	stats, events, interval, err := s.runOnce(ctx)
	finished := s.now()
	duration := time.Since(wall)

	s.mu.Lock()
	s.status.Running = false
	s.status.LastRunID = runID
	s.status.LastStartedAt, s.status.LastFinishedAt = &started, &finished
	s.status.LastDurationMs = duration.Milliseconds()
	s.status.LastError = ""
	if interval > 0 {
		s.status.IntervalSec = interval
	}
	if err != nil {
		s.status.LastError = err.Error()
	} else {
		s.status.RunsCompleted++
		s.status.Contributors, s.status.Nodes = stats.Contributors, stats.Nodes
		s.status.NodesCounted, s.status.NeedsOpen = stats.NodesCounted, stats.NeedsOpen
		s.status.AwardsGranted = stats.AwardsGranted
	}
	s.mu.Unlock()

	state, msg := "success", ""
	if err != nil {
		state, msg = "failed", err.Error()
	}
	statsJSON, _ := json.Marshal(stats)
	if _, e := s.pool.Exec(context.WithoutCancel(ctx), `INSERT INTO community_runs (id, started_at, finished_at, trigger, status, duration_ms, stats, error)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, $7::jsonb, $8)`,
		runID, started, finished, trigger, state, int(duration.Milliseconds()), string(statsJSON), msg); e != nil {
		s.log.Warn("could not record the run", "error", e)
	}
	if err != nil {
		return runID, err
	}
	s.cache.clear()
	if s.deps.Events != nil {
		for _, ev := range events {
			if e := s.deps.Events.Publish(ctx, EventSubject, ev); e != nil {
				s.log.Warn("event not published", "kind", ev.Kind, "error", e)
			}
		}
	}
	s.log.Info("recomputed", "run_id", runID, "duration_ms", duration.Milliseconds(),
		"contributors", stats.Contributors, "nodes", stats.Nodes, "needs_open", stats.NeedsOpen, "awards", stats.AwardsGranted)
	return runID, nil
}

type uptimeAgg struct {
	up30, exp30, up90, exp90     int64
	days90                       int
	hb30, late30, intr30         int64
	upToday, expToday, upY, expY int64
}

type operatorInfo struct {
	createdAt     time.Time
	hasProfile    bool
	isPublic      bool
	onLeaderboard bool
	hidden        bool
	excluded      bool
	memberNumber  *int
	firstNodeAt   *time.Time
}

type operatorResult struct {
	userID       string
	score        OperatorScore
	eligible     bool
	notEligCode  string
	notEligText  string
	listed       bool
	flags        []Reason
	rankOverall  *int
	rankRel      *int
	rankCoverage *int
	nodes        []NodeFacts
}

func (r *operatorResult) component(i int) ScoreComponent { return r.score.Components[i] }

func (s *Service) runOnce(ctx context.Context) (runStats, []communityEvent, int, error) {
	var stats runStats
	now := s.now()
	st, err := s.loadSettings(ctx)
	if err != nil {
		return stats, nil, 0, err
	}
	nodes, err := s.loadNodes(ctx, "")
	if err != nil {
		return stats, nil, st.RecomputeIntervalSec, err
	}
	stats.Nodes = len(nodes)

	// ClickHouse inputs. A failure here means "unknown", not zero, and does
	// not stop the run.
	var vol30 map[string]volume
	var volDays map[string]map[string]volume
	haveVolumes := false
	if s.ch != nil {
		if err := s.refreshUptime(ctx, nodes, now); err != nil {
			s.log.Warn("heartbeat history not refreshed", "error", err)
		}
		if v, err := s.chVolumes(ctx, now.Add(-30*24*time.Hour)); err != nil {
			s.log.Warn("volumes unavailable", "error", err)
		} else if d, err := s.chDailyVolumes(ctx, dayOf(now).Add(-24*time.Hour)); err != nil {
			s.log.Warn("daily volumes unavailable", "error", err)
		} else {
			vol30, volDays, haveVolumes = v, d, true
		}
		s.refreshAgreement(ctx, nodes, now)
	}
	for i := range nodes { // an agreement value that is too old is unknown
		if nodes[i].agreementAt == nil || now.Sub(*nodes[i].agreementAt) > agreementMaxAge {
			nodes[i].Agreement, nodes[i].agreementAt = nil, nil
		}
	}
	uptime, err := s.loadUptime(ctx, now)
	if err != nil {
		return stats, nil, st.RecomputeIntervalSec, err
	}
	bonus, err := s.loadNeedBonus(ctx, now)
	if err != nil {
		return stats, nil, st.RecomputeIntervalSec, err
	}

	facts := make([]NodeFacts, len(nodes))
	for i := range nodes {
		n := &nodes[i].NodeFacts
		// Measured values are rebuilt on every run. What cannot be read now
		// is unknown, not the value of the last run.
		n.Uptime30d, n.Uptime90d, n.UptimeDays90, n.HeartbeatStability, n.Interruptions30d = nil, nil, 0, nil, nil
		n.Measurements30d, n.TrafficBytes30d, n.SuccessRate30d = 0, 0, nil
		if u, ok := uptime[n.ID]; ok && u.exp30 > 0 {
			r := float64(u.up30) / float64(u.exp30)
			n.Uptime30d = &r
			if u.exp90 > 0 {
				r90 := float64(u.up90) / float64(u.exp90)
				n.Uptime90d = &r90
			}
			n.UptimeDays90 = u.days90
			intr := int(u.intr30)
			n.Interruptions30d = &intr
			if u.hb30 > 0 {
				hs := 1 - float64(u.late30)/float64(u.hb30)
				n.HeartbeatStability = &hs
			}
		}
		if v, ok := vol30[n.ID]; ok {
			n.Measurements30d, n.TrafficBytes30d = int64(v.Total), int64(v.Bytes)
			if v.Total > 0 {
				sr := float64(v.OK) / float64(v.Total)
				n.SuccessRate30d = &sr
			}
		}
		n.ClosedNeedIDs = bonus[n.ID]
		advanceState(n, now, st.MinNodeAgeDays)
		facts[i] = *n
	}

	pop := BuildPopulation(facts, now)
	byOwner := map[string][]NodeFacts{}
	var owners []string
	for i := range facts {
		o := facts[i].OwnerID
		if o == "" {
			continue
		}
		if _, ok := byOwner[o]; !ok {
			owners = append(owners, o)
		}
		byOwner[o] = append(byOwner[o], facts[i])
	}
	sort.Strings(owners)
	stats.Contributors = len(owners)

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return stats, nil, st.RecomputeIntervalSec, fmt.Errorf("community: begin: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	info, err := loadOperators(ctx, tx, owners)
	if err != nil {
		return stats, nil, st.RecomputeIntervalSec, err
	}
	// Member numbers: once, in the order the first nodes were validated.
	added, err := assignMemberNumbers(ctx, tx, owners, byOwner, info)
	if err != nil {
		return stats, nil, st.RecomputeIntervalSec, err
	}
	stats.MembersAdded = added

	prev, err := loadPreviousScores(ctx, tx, dayOf(now))
	if err != nil {
		return stats, nil, st.RecomputeIntervalSec, err
	}
	results := make([]*operatorResult, 0, len(owners))
	params := ScoreParams{MinNodeAgeDays: st.MinNodeAgeDays}
	for _, o := range owners {
		r := &operatorResult{userID: o, nodes: byOwner[o]}
		r.score = ScoreOperator(r.nodes, pop, now, params)
		stats.NodesCounted += r.score.NodesCounted
		in := info[o]
		r.eligible, r.notEligCode, r.notEligText = eligibility(in, r.score.NodesCounted, now, st)
		r.listed = r.eligible && in.hasProfile && in.isPublic && in.onLeaderboard && !in.excluded
		r.flags = OperatorFlags(r.nodes, r.score.Score, prev[o])
		results = append(results, r)
	}
	rank(results, info)

	var events []communityEvent

	// Firsts (pioneers) and the "new country" events.
	hidden := map[string]bool{}
	ownerOf := map[string]string{}
	for i := range facts {
		hidden[facts[i].ID] = facts[i].Hidden
		ownerOf[facts[i].ID] = facts[i].OwnerID
	}
	firsts, newFirsts, err := s.updateFirsts(ctx, tx, facts)
	if err != nil {
		return stats, nil, st.RecomputeIntervalSec, err
	}
	for _, f := range newFirsts {
		if f.Kind != "country" {
			continue
		}
		p := map[string]any{"country": f.ScopeKey}
		if hidden[f.NodeID] {
			p["_anon"] = true
		}
		events = append(events, communityEvent{ID: newID(), At: f.At, Kind: "country_first", UserID: f.UserID, NodeID: f.NodeID,
			MessageKey: "community.event.country_first", Params: p, DedupKey: "country_first:" + f.ScopeKey})
	}

	// Needs.
	changes, openNeeds, err := s.updateNeeds(ctx, tx, facts, now)
	if err != nil {
		return stats, nil, st.RecomputeIntervalSec, err
	}
	stats.NeedsOpen, stats.NeedsClosed = openNeeds, len(changes.Closed)
	for _, c := range changes.Closed {
		if c.ClosedByNodeID == "" {
			continue // the condition went away without a node we can name
		}
		p := map[string]any{"reason_code": c.ReasonCode, "scope_type": c.ScopeType, "country": c.Country, "need_id": c.ID}
		if hidden[c.ClosedByNodeID] {
			p["_anon"] = true
		}
		events = append(events, communityEvent{ID: newID(), At: now, Kind: "need_closed", UserID: ownerOf[c.ClosedByNodeID], NodeID: c.ClosedByNodeID,
			MessageKey: "community.event.need_closed", Params: p, DedupKey: fmt.Sprintf("need_closed:%s:%d", c.ID, c.ClosedAt.Unix())})
	}
	if err := insertEvents(ctx, tx, events); err != nil {
		return stats, nil, st.RecomputeIntervalSec, err
	}
	if err := s.resolvePledges(ctx, tx, facts, now); err != nil {
		return stats, nil, st.RecomputeIntervalSec, err
	}

	// Distinctions.
	closures, err := loadClosures(ctx, tx, "")
	if err != nil {
		return stats, nil, st.RecomputeIntervalSec, err
	}
	existing, err := loadAwardKeys(ctx, tx)
	if err != nil {
		return stats, nil, st.RecomputeIntervalSec, err
	}
	firstsByUser := map[string][]First{}
	for _, f := range firsts {
		if f.UserID != "" {
			firstsByUser[f.UserID] = append(firstsByUser[f.UserID], f)
		}
	}
	var awards []Award
	for _, r := range results {
		in := info[r.userID]
		counted := map[string]bool{}
		for id, nr := range r.score.Nodes {
			counted[id] = nr.Counted
		}
		of := OperatorFacts{UserID: r.userID, MemberNumber: in.memberNumber, FirstNodeAt: in.firstNodeAt,
			Nodes: r.nodes, Counted: counted, Firsts: firstsByUser[r.userID], Closures: closures[r.userID]}
		awards = append(awards, MissingAwards(Evaluate(of, st, now), existing[r.userID])...)
	}
	granted, err := insertAwards(ctx, tx, awards, now)
	if err != nil {
		return stats, nil, st.RecomputeIntervalSec, err
	}
	stats.AwardsGranted = len(granted)
	var awardEvents []communityEvent
	for _, a := range granted {
		p := map[string]any{"key": a.Key, "grade": a.Grade}
		for k, v := range a.Context {
			p[k] = v
		}
		if a.NodeID != "" && hidden[a.NodeID] {
			p["_anon"] = true
		}
		awardEvents = append(awardEvents, communityEvent{ID: newID(), At: now, Kind: "achievement", UserID: a.UserID, NodeID: a.NodeID,
			MessageKey: "community.event.achievement", Params: p, DedupKey: fmt.Sprintf("achievement:%s:%s:%d", a.UserID, a.Key, a.Grade)})
	}

	// Network milestone: validated community nodes.
	communityNodes := 0
	for i := range facts {
		if facts[i].OwnerID != "" && facts[i].Validated() {
			communityNodes++
		}
	}
	if m := milestoneReached(communityNodes); m > 0 {
		awardEvents = append(awardEvents, communityEvent{ID: newID(), At: now, Kind: "network_milestone",
			MessageKey: "community.event.network_milestone", Params: map[string]any{"nodes": m}, DedupKey: "milestone:nodes:" + strconv.Itoa(m)})
	}
	if err := insertEvents(ctx, tx, awardEvents); err != nil {
		return stats, nil, st.RecomputeIntervalSec, err
	}
	events = append(events, awardEvents...)
	stats.Events = len(events)

	if err := persistNodes(ctx, tx, facts, nodes, results, now); err != nil {
		return stats, nil, st.RecomputeIntervalSec, err
	}
	if err := persistScores(ctx, tx, results, owners, now); err != nil {
		return stats, nil, st.RecomputeIntervalSec, err
	}
	if err := persistDaily(ctx, tx, results, uptime, volDays, haveVolumes, now); err != nil {
		return stats, nil, st.RecomputeIntervalSec, err
	}
	if err := tx.Commit(ctx); err != nil {
		return stats, nil, st.RecomputeIntervalSec, fmt.Errorf("community: commit: %w", err)
	}
	return stats, events, st.RecomputeIntervalSec, nil
}

// advanceState moves the state that is kept between runs: when the node was
// first seen validated, since when it contributes without a break, since
// when it is trusted and since when it has working IPv6.
func advanceState(n *NodeFacts, now time.Time, minAgeDays int) {
	validated := n.Validated()
	if validated && n.ValidatedAt == nil {
		t := now
		n.ValidatedAt = &t
	}
	counted, _, _ := countedReason(n, now, minAgeDays)
	if counted && n.Active(now) {
		if n.ContributingSince == nil {
			t := now
			n.ContributingSince = &t
		}
		t := now
		n.LastCountedAt = &t
	} else {
		n.ContributingSince = nil
	}
	if validated && n.TrustLevel == "trusted" {
		if n.TrustedSince == nil {
			t := now
			n.TrustedSince = &t
		}
	} else {
		n.TrustedSince = nil
	}
	if validated && n.HasIPv6 {
		if n.IPv6Since == nil {
			t := now
			n.IPv6Since = &t
		}
	} else {
		n.IPv6Since = nil
	}
}

// eligibility decides whether a contributor can be ranked.
func eligibility(in operatorInfo, nodesCounted int, now time.Time, st Settings) (bool, string, string) {
	if in.hidden {
		return false, "hidden_by_admin", "An administrator has hidden this account from the rankings."
	}
	if nodesCounted == 0 {
		return false, "no_counted_node", "No node counts toward the score yet."
	}
	age := int(now.Sub(in.createdAt).Hours() / 24)
	if age < st.MinAccountAgeDays {
		return false, "account_too_young", fmt.Sprintf("The account is %d %s old. Ranking starts after %d days.", age, plural(age, "day", "days"), st.MinAccountAgeDays)
	}
	return true, "", ""
}

// rank assigns positions among the listed contributors. Ties are broken by
// the earlier first node, then the lower member number, then the user id, so
// the order is the same on every run.
func rank(results []*operatorResult, info map[string]operatorInfo) {
	var listed []*operatorResult
	for _, r := range results {
		if r.listed {
			listed = append(listed, r)
		}
	}
	tie := func(a, b *operatorResult) bool {
		ia, ib := info[a.userID], info[b.userID]
		switch {
		case ia.firstNodeAt != nil && ib.firstNodeAt != nil && !ia.firstNodeAt.Equal(*ib.firstNodeAt):
			return ia.firstNodeAt.Before(*ib.firstNodeAt)
		case (ia.firstNodeAt == nil) != (ib.firstNodeAt == nil):
			return ia.firstNodeAt != nil
		}
		switch {
		case ia.memberNumber != nil && ib.memberNumber != nil && *ia.memberNumber != *ib.memberNumber:
			return *ia.memberNumber < *ib.memberNumber
		case (ia.memberNumber == nil) != (ib.memberNumber == nil):
			return ia.memberNumber != nil
		}
		return a.userID < b.userID
	}
	order := func(value func(*operatorResult) float64, assign func(*operatorResult, int)) {
		sort.SliceStable(listed, func(i, j int) bool {
			a, b := listed[i], listed[j]
			if va, vb := value(a), value(b); va != vb {
				return va > vb
			}
			if a.score.Score != b.score.Score {
				return a.score.Score > b.score.Score
			}
			return tie(a, b)
		})
		for i, r := range listed {
			assign(r, i+1)
		}
	}
	order(func(r *operatorResult) float64 { return r.score.Score }, func(r *operatorResult, n int) { r.rankOverall = &n })
	order(func(r *operatorResult) float64 { return r.component(0).Value }, func(r *operatorResult, n int) { r.rankRel = &n })
	order(func(r *operatorResult) float64 { return r.component(2).Points + r.component(3).Points }, func(r *operatorResult, n int) { r.rankCoverage = &n })
}

// ---------------------------------------------------------------------------
// Loading
// ---------------------------------------------------------------------------

// loadedNode is a node with the columns that are not part of NodeFacts.
type loadedNode struct {
	NodeFacts
	agreementAt *time.Time
}

const nodeFactsColumns = `n.id::text, COALESCE(n.owner_user_id::text,''), n.status, n.trust_level, n.trust_score,
	n.public_visibility = 'hidden', n.role, COALESCE(n.country::text,''), n.region_code, n.region_name, n.city,
	n.network_type, COALESCE(n.asn,0), n.as_name, host(n.ipv4), host(n.ipv6), n.has_ipv6, n.capabilities_hash,
	n.clock_offset_ms, n.registered_at, n.approved_at, n.last_heartbeat_at,
	c.validated_at, c.contributing_since, c.last_counted_at, c.trusted_since, c.ipv6_since, c.agreement, c.agreement_at,
	c.uptime_30d, c.uptime_90d, COALESCE(c.uptime_days_90,0), c.heartbeat_stability, c.interruptions_30d,
	COALESCE(c.measurements_30d,0), c.success_rate_30d, COALESCE(c.traffic_bytes_30d,0)`

// loadNodes loads all nodes that are not retired, or those of one owner.
func (s *Service) loadNodes(ctx context.Context, ownerID string) ([]loadedNode, error) {
	q := `SELECT ` + nodeFactsColumns + ` FROM nodes n LEFT JOIN node_contributions c ON c.node_id = n.id WHERE n.status <> 'retired'`
	var args []any
	if ownerID != "" {
		q += ` AND n.owner_user_id = $1::uuid`
		args = append(args, ownerID)
	}
	q += ` ORDER BY n.id`
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("community: load nodes: %w", err)
	}
	defer rows.Close()
	var out []loadedNode
	for rows.Next() {
		var n loadedNode
		var v4, v6 *string
		var u30, u90, hb, agree, sr *float32
		var intr *int32
		var score float32
		if err := rows.Scan(&n.ID, &n.OwnerID, &n.Status, &n.TrustLevel, &score, &n.Hidden, &n.Role, &n.Country,
			&n.RegionCode, &n.RegionName, &n.City, &n.NetworkType, &n.ASN, &n.ASName, &v4, &v6, &n.HasIPv6,
			&n.CapabilitiesHash, &n.ClockOffsetMs, &n.RegisteredAt, &n.ApprovedAt, &n.LastHeartbeatAt,
			&n.ValidatedAt, &n.ContributingSince, &n.LastCountedAt, &n.TrustedSince, &n.IPv6Since, &agree, &n.agreementAt,
			&u30, &u90, &n.UptimeDays90, &hb, &intr, &n.Measurements30d, &sr, &n.TrafficBytes30d); err != nil {
			return nil, fmt.Errorf("community: load nodes: %w", err)
		}
		n.TrustScore = float64(score)
		n.Country = strings.TrimSpace(n.Country)
		if v4 != nil {
			n.IPv4, _ = netip.ParseAddr(*v4)
		}
		if v6 != nil {
			n.IPv6, _ = netip.ParseAddr(*v6)
		}
		n.Agreement, n.Uptime30d, n.Uptime90d = f64(agree), f64(u30), f64(u90)
		n.HeartbeatStability, n.SuccessRate30d = f64(hb), f64(sr)
		if intr != nil {
			v := int(*intr)
			n.Interruptions30d = &v
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("community: load nodes: %w", err)
	}
	return out, nil
}

func f64(v *float32) *float64 {
	if v == nil {
		return nil
	}
	f := float64(*v)
	return &f
}

// refreshUptime copies the heartbeat history of the days that are missing or
// still changing from ClickHouse into node_uptime_daily.
func (s *Service) refreshUptime(ctx context.Context, nodes []loadedNode, now time.Time) error {
	today := dayOf(now)
	from := today.AddDate(0, 0, -30)
	var last *time.Time
	if err := s.pool.QueryRow(ctx, `SELECT max(day)::timestamptz FROM node_uptime_daily`).Scan(&last); err != nil {
		return fmt.Errorf("community: uptime state: %w", err)
	}
	if last != nil {
		if d := dayOf(*last).AddDate(0, 0, -1); d.After(from) {
			from = d
		}
	}
	end := now.Truncate(slot) // the running slot is not complete yet
	data, err := s.chHeartbeatDays(ctx, from, end)
	if err != nil {
		return err
	}
	var ids, days []string
	var expected, up, hbs, late, intr []int32
	flush := func() error {
		if len(ids) == 0 {
			return nil
		}
		_, err := s.pool.Exec(ctx, `INSERT INTO node_uptime_daily (node_id, day, slots_expected, slots_up, heartbeats, heartbeats_late, interruptions)
			SELECT u.id::uuid, u.day::date, u.e, u.u, u.h, u.l, u.i
			FROM unnest($1::text[], $2::text[], $3::int[], $4::int[], $5::int[], $6::int[], $7::int[]) AS u(id, day, e, u, h, l, i)
			ON CONFLICT (node_id, day) DO UPDATE SET slots_expected = EXCLUDED.slots_expected, slots_up = EXCLUDED.slots_up,
				heartbeats = EXCLUDED.heartbeats, heartbeats_late = EXCLUDED.heartbeats_late, interruptions = EXCLUDED.interruptions`,
			ids, days, expected, up, hbs, late, intr)
		ids, days, expected, up, hbs, late, intr = ids[:0], days[:0], expected[:0], up[:0], hbs[:0], late[:0], intr[:0]
		if err != nil {
			return fmt.Errorf("community: write uptime: %w", err)
		}
		return nil
	}
	for d := from; !d.After(today); d = d.AddDate(0, 0, 1) {
		key := d.Format(dayFormat)
		byNode := data[key]
		if len(byNode) == 0 {
			// No heartbeat of any node on this day: a gap in the data, not
			// downtime of every node.
			continue
		}
		dayEnd := d.AddDate(0, 0, 1)
		if end.Before(dayEnd) {
			dayEnd = end
		}
		for i := range nodes {
			n := &nodes[i]
			start := d
			if n.RegisteredAt.After(start) {
				// The slot in which the node registered is not complete either.
				start = n.RegisteredAt.Truncate(slot).Add(slot)
			}
			exp := int32(dayEnd.Sub(start) / slot)
			if exp <= 0 {
				continue
			}
			h := byNode[n.ID]
			ids = append(ids, n.ID)
			days = append(days, key)
			expected = append(expected, exp)
			up = append(up, min(int32(h.SlotsUp), exp))
			hbs = append(hbs, int32(h.Heartbeats))
			late = append(late, int32(h.Late))
			intr = append(intr, int32(h.Interruptions))
			if len(ids) >= 50000 {
				if err := flush(); err != nil {
					return err
				}
			}
		}
	}
	return flush()
}

// refreshAgreement reads the agreement values at most once per hour.
func (s *Service) refreshAgreement(ctx context.Context, nodes []loadedNode, now time.Time) {
	var newest time.Time
	for i := range nodes {
		if nodes[i].agreementAt != nil && nodes[i].agreementAt.After(newest) {
			newest = *nodes[i].agreementAt
		}
	}
	if !newest.IsZero() && now.Sub(newest) < agreementRefresh {
		return
	}
	values, err := s.chAgreement(ctx, now.Add(-agreementWindow))
	if err != nil {
		s.log.Warn("agreement unavailable", "error", err)
		return
	}
	for i := range nodes {
		if v, ok := values[nodes[i].ID]; ok {
			v := v
			t := now
			nodes[i].Agreement, nodes[i].agreementAt = &v, &t
		} else {
			nodes[i].Agreement, nodes[i].agreementAt = nil, nil
		}
	}
}

func (s *Service) loadUptime(ctx context.Context, now time.Time) (map[string]uptimeAgg, error) {
	today := dayOf(now)
	rows, err := s.pool.Query(ctx, `SELECT node_id::text,
			COALESCE(sum(slots_up) FILTER (WHERE day > $1),0), COALESCE(sum(slots_expected) FILTER (WHERE day > $1),0),
			sum(slots_up), sum(slots_expected), count(*),
			COALESCE(sum(heartbeats) FILTER (WHERE day > $1),0), COALESCE(sum(heartbeats_late) FILTER (WHERE day > $1),0),
			COALESCE(sum(interruptions) FILTER (WHERE day > $1),0),
			COALESCE(sum(slots_up) FILTER (WHERE day = $3),0), COALESCE(sum(slots_expected) FILTER (WHERE day = $3),0),
			COALESCE(sum(slots_up) FILTER (WHERE day = $4),0), COALESCE(sum(slots_expected) FILTER (WHERE day = $4),0)
		FROM node_uptime_daily WHERE day > $2 GROUP BY node_id`,
		today.AddDate(0, 0, -30), today.AddDate(0, 0, -90), today, today.AddDate(0, 0, -1))
	if err != nil {
		return nil, fmt.Errorf("community: load uptime: %w", err)
	}
	defer rows.Close()
	out := map[string]uptimeAgg{}
	for rows.Next() {
		var id string
		var u uptimeAgg
		if err := rows.Scan(&id, &u.up30, &u.exp30, &u.up90, &u.exp90, &u.days90, &u.hb30, &u.late30, &u.intr30,
			&u.upToday, &u.expToday, &u.upY, &u.expY); err != nil {
			return nil, fmt.Errorf("community: load uptime: %w", err)
		}
		out[id] = u
	}
	return out, rows.Err()
}

// loadNeedBonus returns, per node, the needs it closed within needBonusWindow.
func (s *Service) loadNeedBonus(ctx context.Context, now time.Time) (map[string][]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT closed_by_node_id::text, id::text FROM coverage_needs
		WHERE status = 'closed' AND closed_by_node_id IS NOT NULL AND closed_at >= $1 ORDER BY id`, now.Add(-needBonusWindow))
	if err != nil {
		return nil, fmt.Errorf("community: load closed needs: %w", err)
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var node, need string
		if err := rows.Scan(&node, &need); err != nil {
			return nil, fmt.Errorf("community: load closed needs: %w", err)
		}
		out[node] = append(out[node], need)
	}
	return out, rows.Err()
}

func loadOperators(ctx context.Context, tx pgx.Tx, owners []string) (map[string]operatorInfo, error) {
	rows, err := tx.Query(ctx, `SELECT u.id::text, u.created_at, p.user_id IS NOT NULL, COALESCE(p.is_public,false),
			COALESCE(p.on_leaderboard,false), COALESCE(a.hidden_by_admin,false) OR COALESCE(p.hidden_by_admin,false),
			COALESCE(a.leaderboard_excluded,false), a.member_number, a.first_node_at
		FROM users u
		LEFT JOIN contributor_profiles p ON p.user_id = u.id
		LEFT JOIN contributor_accounts a ON a.user_id = u.id
		WHERE u.id = ANY($1::uuid[])`, owners)
	if err != nil {
		return nil, fmt.Errorf("community: load operators: %w", err)
	}
	defer rows.Close()
	out := make(map[string]operatorInfo, len(owners))
	for rows.Next() {
		var id string
		var in operatorInfo
		var num *int32
		if err := rows.Scan(&id, &in.createdAt, &in.hasProfile, &in.isPublic, &in.onLeaderboard, &in.hidden, &in.excluded, &num, &in.firstNodeAt); err != nil {
			return nil, fmt.Errorf("community: load operators: %w", err)
		}
		if num != nil {
			v := int(*num)
			in.memberNumber = &v
		}
		out[id] = in
	}
	return out, rows.Err()
}

// assignMemberNumbers gives every operator whose first node is validated a
// member number, exactly once, in the order of validation.
func assignMemberNumbers(ctx context.Context, tx pgx.Tx, owners []string, byOwner map[string][]NodeFacts, info map[string]operatorInfo) (int, error) {
	type cand struct {
		user string
		at   time.Time
	}
	var cands []cand
	for _, o := range owners {
		if info[o].memberNumber != nil {
			continue
		}
		var first *time.Time
		for i := range byOwner[o] {
			if v := byOwner[o][i].ValidatedAt; v != nil && (first == nil || v.Before(*first)) {
				first = v
			}
		}
		if first != nil {
			cands = append(cands, cand{o, *first})
		}
	}
	if len(cands) == 0 {
		return 0, nil
	}
	sort.Slice(cands, func(i, j int) bool {
		if !cands[i].at.Equal(cands[j].at) {
			return cands[i].at.Before(cands[j].at)
		}
		return cands[i].user < cands[j].user
	})
	users := make([]string, len(cands))
	ats := make([]time.Time, len(cands))
	for i, c := range cands {
		users[i], ats[i] = c.user, c.at
	}
	// The ordered subquery fixes the order in which nextval is called.
	rows, err := tx.Query(ctx, `INSERT INTO contributor_accounts AS a (user_id, member_number, first_node_at)
		SELECT o.u, nextval('contributor_member_seq')::int, o.t
		FROM (SELECT x.u::uuid AS u, x.t FROM unnest($1::text[], $2::timestamptz[]) WITH ORDINALITY AS x(u, t, ord) ORDER BY x.ord) o
		ON CONFLICT (user_id) DO UPDATE SET member_number = EXCLUDED.member_number, first_node_at = EXCLUDED.first_node_at, updated_at = now()
			WHERE a.member_number IS NULL
		RETURNING user_id::text, member_number, first_node_at`, users, ats)
	if err != nil {
		return 0, fmt.Errorf("community: member numbers: %w", err)
	}
	n := 0
	for rows.Next() {
		var id string
		var num int32
		var at time.Time
		if err := rows.Scan(&id, &num, &at); err != nil {
			rows.Close()
			return 0, fmt.Errorf("community: member numbers: %w", err)
		}
		in := info[id]
		v := int(num)
		in.memberNumber, in.firstNodeAt = &v, &at
		info[id] = in
		n++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("community: member numbers: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE contributor_profiles p SET member_number = a.member_number, first_node_at = a.first_node_at
		FROM contributor_accounts a WHERE a.user_id = p.user_id AND a.user_id = ANY($1::uuid[]) AND p.member_number IS NULL`, users); err != nil {
		return 0, fmt.Errorf("community: member numbers: %w", err)
	}
	return n, nil
}

func loadPreviousScores(ctx context.Context, tx pgx.Tx, today time.Time) (map[string]*float64, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (user_id) user_id::text, score FROM contributor_stats_daily
		WHERE day < $1 AND day >= $2 AND score IS NOT NULL ORDER BY user_id, day DESC`, today, today.AddDate(0, 0, -7))
	if err != nil {
		return nil, fmt.Errorf("community: previous scores: %w", err)
	}
	defer rows.Close()
	out := map[string]*float64{}
	for rows.Next() {
		var id string
		var sc float32
		if err := rows.Scan(&id, &sc); err != nil {
			return nil, fmt.Errorf("community: previous scores: %w", err)
		}
		v := float64(sc)
		out[id] = &v
	}
	return out, rows.Err()
}

// loadFirsts reads coverage_firsts, all rows or those of one user.
func loadFirsts(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, userID string) ([]First, error) {
	sql := `SELECT kind, scope_key, COALESCE(node_id::text,''), COALESCE(user_id::text,''), at, context FROM coverage_firsts`
	var args []any
	if userID != "" {
		sql += ` WHERE user_id = $1::uuid`
		args = append(args, userID)
	}
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("community: load firsts: %w", err)
	}
	defer rows.Close()
	var out []First
	for rows.Next() {
		var f First
		var raw []byte
		if err := rows.Scan(&f.Kind, &f.ScopeKey, &f.NodeID, &f.UserID, &f.At, &raw); err != nil {
			return nil, fmt.Errorf("community: load firsts: %w", err)
		}
		_ = json.Unmarshal(raw, &f.Context)
		out = append(out, f)
	}
	return out, rows.Err()
}

// updateFirsts records new firsts and returns all firsts and the new ones.
func (s *Service) updateFirsts(ctx context.Context, tx pgx.Tx, facts []NodeFacts) ([]First, []First, error) {
	all, err := loadFirsts(ctx, tx, "")
	if err != nil {
		return nil, nil, err
	}
	existing := make(map[string]bool, len(all))
	for _, f := range all {
		existing[f.Kind+"|"+f.ScopeKey] = true
	}
	ases := map[int64]ASInfo{}
	rows, err := tx.Query(ctx, `SELECT asn, COALESCE(prefixes_v4,0) + COALESCE(prefixes_v6,0) FROM autonomous_systems
		WHERE prefixes_v4 IS NOT NULL OR prefixes_v6 IS NOT NULL`)
	if err != nil {
		return nil, nil, fmt.Errorf("community: load networks: %w", err)
	}
	for rows.Next() {
		var a ASInfo
		var p int
		if err := rows.Scan(&a.ASN, &p); err != nil {
			rows.Close()
			return nil, nil, fmt.Errorf("community: load networks: %w", err)
		}
		a.Prefixes = &p
		ases[a.ASN] = a
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("community: load networks: %w", err)
	}
	fresh := ComputeFirsts(facts, existing, ases)
	if len(fresh) == 0 {
		return all, nil, nil
	}
	n := len(fresh)
	kinds, keys, nodeIDs, users, ctxs := make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	ats := make([]time.Time, n)
	for i, f := range fresh {
		raw, _ := json.Marshal(f.Context)
		kinds[i], keys[i], nodeIDs[i], users[i], ats[i], ctxs[i] = f.Kind, f.ScopeKey, f.NodeID, f.UserID, f.At, string(raw)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO coverage_firsts (kind, scope_key, node_id, user_id, at, context)
		SELECT u.kind, u.key, NULLIF(u.node,'')::uuid, NULLIF(u.usr,'')::uuid, u.at, u.ctx::jsonb
		FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::timestamptz[], $6::text[]) AS u(kind, key, node, usr, at, ctx)
		ON CONFLICT (kind, scope_key) DO NOTHING`, kinds, keys, nodeIDs, users, ats, ctxs); err != nil {
		return nil, nil, fmt.Errorf("community: write firsts: %w", err)
	}
	return append(all, fresh...), fresh, nil
}

// needCols lists the columns scanNeed reads, qualified with a table alias
// ("" or "n.").
func needCols(a string) string {
	return strings.ReplaceAll(`@id::text, @scope_type, @scope_key, COALESCE(@country::text,''), @region_code, @region_name,
	COALESCE(@asn,0), @as_name, @network_type, @priority, @level, @nodes_current, @nodes_wanted, @reason_code, @latitude,
	@longitude, @status, @opened_at, @closed_at, COALESCE(@closed_by_node_id::text,''), @cleared_since,
	COALESCE(@cleared_by_node_id::text,''), @origin, COALESCE(@population,0)`, "@", a)
}

var needColumns = needCols("")

func scanNeed(row pgx.Row, extra ...any) (NeedRow, error) {
	var r NeedRow
	var prio int16
	dest := []any{&r.ID, &r.ScopeType, &r.ScopeKey, &r.Country, &r.RegionCode, &r.RegionName, &r.ASN, &r.ASName,
		&r.NetworkType, &prio, &r.Level, &r.NodesCurrent, &r.NodesWanted, &r.ReasonCode, &r.Lat, &r.Lon, &r.Status, &r.OpenedAt,
		&r.ClosedAt, &r.ClosedByNodeID, &r.ClearedSince, &r.ClearedByNodeID, &r.Origin, &r.Population}
	err := row.Scan(append(dest, extra...)...)
	r.Priority = int(prio)
	r.Country = strings.TrimSpace(r.Country)
	return r, err
}

func queryNeeds(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, where string, args ...any) ([]NeedRow, error) {
	rows, err := q.Query(ctx, `SELECT `+needColumns+` FROM coverage_needs `+where, args...)
	if err != nil {
		return nil, fmt.Errorf("community: load needs: %w", err)
	}
	defer rows.Close()
	var out []NeedRow
	for rows.Next() {
		r, err := scanNeed(rows)
		if err != nil {
			return nil, fmt.Errorf("community: load needs: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// updateNeeds recomputes the needs and writes the changes. It returns the
// changes and the number of open needs afterwards.
func (s *Service) updateNeeds(ctx context.Context, tx pgx.Tx, facts []NodeFacts, now time.Time) (NeedChanges, int, error) {
	var ch NeedChanges
	var ases []ASInfo
	rows, err := tx.Query(ctx, `SELECT asn, name, country::text, network_type,
			CASE WHEN prefixes_v4 IS NULL AND prefixes_v6 IS NULL THEN NULL ELSE COALESCE(prefixes_v4,0) + COALESCE(prefixes_v6,0) END
		FROM autonomous_systems WHERE network_type IN ('RES','MOB') AND country IS NOT NULL`)
	if err != nil {
		return ch, 0, fmt.Errorf("community: load access networks: %w", err)
	}
	for rows.Next() {
		var a ASInfo
		var p *int
		if err := rows.Scan(&a.ASN, &a.Name, &a.Country, &a.NetworkType, &p); err != nil {
			rows.Close()
			return ch, 0, fmt.Errorf("community: load access networks: %w", err)
		}
		a.Country, a.Prefixes = strings.TrimSpace(a.Country), p
		ases = append(ases, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return ch, 0, fmt.Errorf("community: load access networks: %w", err)
	}
	var hints []GapHint
	if s.deps.CoverageGaps != nil {
		if h, err := s.deps.CoverageGaps.Gaps(ctx); err != nil {
			s.log.Warn("coverage engine gaps unavailable", "error", err)
		} else {
			hints = h
		}
	}
	existing, err := queryNeeds(ctx, tx, "")
	if err != nil {
		return ch, 0, err
	}
	desired := ComputeNeeds(facts, now, ases, hints)
	ch = ReconcileNeeds(existing, desired, facts, now, s.opts.NeedCloseHysteresis, newID)

	open := 0
	changed := map[string]bool{}
	for _, r := range ch.Upsert {
		changed[r.ID] = true
		if r.Status == "open" {
			open++
		}
	}
	for _, r := range existing {
		if !changed[r.ID] && r.Status == "open" {
			open++
		}
	}
	if len(ch.Upsert) == 0 {
		return ch, open, nil
	}
	n := len(ch.Upsert)
	ids, types, keys, countries := make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	regionCodes, regionNames, asNames, netTypes := make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	asns, pops := make([]int64, n), make([]int64, n)
	prios, cur, wanted := make([]int32, n), make([]int32, n), make([]int32, n)
	levels, reasons, statuses, origins := make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	lats, lons := make([]*float64, n), make([]*float64, n)
	opened := make([]time.Time, n)
	closedAt, cleared := make([]*time.Time, n), make([]*time.Time, n)
	closedBy, clearedBy := make([]string, n), make([]string, n)
	for i, r := range ch.Upsert {
		ids[i], types[i], keys[i], countries[i] = r.ID, r.ScopeType, r.ScopeKey, r.Country
		regionCodes[i], regionNames[i], asNames[i], netTypes[i] = r.RegionCode, r.RegionName, r.ASName, r.NetworkType
		asns[i], pops[i] = r.ASN, r.Population
		prios[i], cur[i], wanted[i] = int32(r.Priority), int32(r.NodesCurrent), int32(r.NodesWanted)
		levels[i], reasons[i], statuses[i], origins[i] = r.Level, r.ReasonCode, r.Status, r.Origin
		lats[i], lons[i], opened[i], closedAt[i], cleared[i] = r.Lat, r.Lon, r.OpenedAt, r.ClosedAt, r.ClearedSince
		closedBy[i], clearedBy[i] = r.ClosedByNodeID, r.ClearedByNodeID
	}
	if _, err := tx.Exec(ctx, `INSERT INTO coverage_needs (id, scope_type, scope_key, country, region_code, region_name, asn, as_name,
			network_type, priority, level, nodes_current, nodes_wanted, reason_code, latitude, longitude, status, opened_at,
			closed_at, closed_by_node_id, cleared_since, cleared_by_node_id, origin, population, computed_at)
		SELECT u.id::uuid, u.st, u.sk, NULLIF(u.cc,''), u.rc, u.rn, NULLIF(u.asn,0), u.asname, u.nt, u.prio, u.lvl, u.cur, u.wanted,
			u.reason, u.lat, u.lon, u.status, u.opened, u.closed_at, NULLIF(u.closed_by,'')::uuid, u.cleared,
			NULLIF(u.cleared_by,'')::uuid, u.origin, u.pop, $25
		FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[], $6::text[], $7::bigint[], $8::text[], $9::text[],
			$10::int[], $11::text[], $12::int[], $13::int[], $14::text[], $15::float8[], $16::float8[], $17::text[],
			$18::timestamptz[], $19::timestamptz[], $20::text[], $21::timestamptz[], $22::text[], $23::text[], $24::bigint[])
			AS u(id, st, sk, cc, rc, rn, asn, asname, nt, prio, lvl, cur, wanted, reason, lat, lon, status, opened, closed_at,
				closed_by, cleared, cleared_by, origin, pop)
		ON CONFLICT (id) DO UPDATE SET scope_type = EXCLUDED.scope_type, country = EXCLUDED.country, region_code = EXCLUDED.region_code,
			region_name = EXCLUDED.region_name, asn = EXCLUDED.asn, as_name = EXCLUDED.as_name, network_type = EXCLUDED.network_type,
			priority = EXCLUDED.priority, level = EXCLUDED.level, nodes_current = EXCLUDED.nodes_current,
			nodes_wanted = EXCLUDED.nodes_wanted, reason_code = EXCLUDED.reason_code, latitude = EXCLUDED.latitude,
			longitude = EXCLUDED.longitude, status = EXCLUDED.status, opened_at = EXCLUDED.opened_at, closed_at = EXCLUDED.closed_at,
			closed_by_node_id = EXCLUDED.closed_by_node_id, cleared_since = EXCLUDED.cleared_since,
			cleared_by_node_id = EXCLUDED.cleared_by_node_id, origin = EXCLUDED.origin, population = EXCLUDED.population,
			computed_at = EXCLUDED.computed_at`,
		ids, types, keys, countries, regionCodes, regionNames, asns, asNames, netTypes, prios, levels, cur, wanted, reasons,
		lats, lons, statuses, opened, closedAt, closedBy, cleared, clearedBy, origins, pops, now); err != nil {
		return ch, 0, fmt.Errorf("community: write needs: %w", err)
	}
	return ch, open, nil
}

func (s *Service) resolvePledges(ctx context.Context, tx pgx.Tx, facts []NodeFacts, now time.Time) error {
	rows, err := tx.Query(ctx, `SELECT id::text, user_id::text, need_id::text, status, created_at FROM coverage_pledges WHERE status = 'open'`)
	if err != nil {
		return fmt.Errorf("community: load pledges: %w", err)
	}
	var pledges []Pledge
	var needIDs []string
	for rows.Next() {
		var p Pledge
		if err := rows.Scan(&p.ID, &p.UserID, &p.NeedID, &p.Status, &p.CreatedAt); err != nil {
			rows.Close()
			return fmt.Errorf("community: load pledges: %w", err)
		}
		pledges = append(pledges, p)
		needIDs = append(needIDs, p.NeedID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("community: load pledges: %w", err)
	}
	if len(pledges) == 0 {
		return nil
	}
	list, err := queryNeeds(ctx, tx, `WHERE id = ANY($1::uuid[])`, needIDs)
	if err != nil {
		return err
	}
	needs := make(map[string]NeedRow, len(list))
	for _, n := range list {
		needs[n.ID] = n
	}
	changes := ResolvePledges(pledges, needs, facts, now)
	if len(changes) == 0 {
		return nil
	}
	ids, statuses, nodeIDs := make([]string, len(changes)), make([]string, len(changes)), make([]string, len(changes))
	for i, c := range changes {
		ids[i], statuses[i], nodeIDs[i] = c.ID, c.Status, c.NodeID
	}
	if _, err := tx.Exec(ctx, `UPDATE coverage_pledges p SET status = u.status,
			fulfilled_at = CASE WHEN u.status = 'fulfilled' THEN $4::timestamptz END,
			fulfilled_node_id = NULLIF(u.node,'')::uuid
		FROM unnest($1::text[], $2::text[], $3::text[]) AS u(id, status, node)
		WHERE p.id = u.id::uuid AND p.status = 'open'`, ids, statuses, nodeIDs, now); err != nil {
		return fmt.Errorf("community: write pledges: %w", err)
	}
	return nil
}

// loadClosures returns the needs closed by nodes of each user, from the
// permanent record in community_events.
func loadClosures(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, userID string) (map[string][]NeedClosure, error) {
	sql := `SELECT user_id::text, COALESCE(node_id::text,''), at, params FROM community_events WHERE kind = 'need_closed' AND user_id IS NOT NULL`
	var args []any
	if userID != "" {
		sql += ` AND user_id = $1::uuid`
		args = append(args, userID)
	}
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("community: load closures: %w", err)
	}
	defer rows.Close()
	out := map[string][]NeedClosure{}
	for rows.Next() {
		var user string
		var c NeedClosure
		var raw []byte
		if err := rows.Scan(&user, &c.NodeID, &c.At, &raw); err != nil {
			return nil, fmt.Errorf("community: load closures: %w", err)
		}
		var p map[string]any
		_ = json.Unmarshal(raw, &p)
		c.NeedID, _ = p["need_id"].(string)
		c.ScopeType, _ = p["scope_type"].(string)
		c.Country, _ = p["country"].(string)
		c.ReasonCode, _ = p["reason_code"].(string)
		out[user] = append(out[user], c)
	}
	return out, rows.Err()
}

// loadAwardKeys returns "key|grade" of every award row per user, revoked
// ones included.
func loadAwardKeys(ctx context.Context, tx pgx.Tx) (map[string]map[string]bool, error) {
	rows, err := tx.Query(ctx, `SELECT user_id::text, achievement_key, grade FROM contributor_achievements`)
	if err != nil {
		return nil, fmt.Errorf("community: load awards: %w", err)
	}
	defer rows.Close()
	out := map[string]map[string]bool{}
	for rows.Next() {
		var user, key string
		var grade int16
		if err := rows.Scan(&user, &key, &grade); err != nil {
			return nil, fmt.Errorf("community: load awards: %w", err)
		}
		if out[user] == nil {
			out[user] = map[string]bool{}
		}
		out[user][key+"|"+strconv.Itoa(int(grade))] = true
	}
	return out, rows.Err()
}

// insertAwards writes awards and returns those that were new.
func insertAwards(ctx context.Context, tx pgx.Tx, awards []Award, now time.Time) ([]Award, error) {
	if len(awards) == 0 {
		return nil, nil
	}
	n := len(awards)
	ids, users, keys, nodeIDs, ctxs := make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	grades := make([]int32, n)
	byID := make(map[string]Award, n)
	for i, a := range awards {
		raw, _ := json.Marshal(a.Context)
		if a.Context == nil {
			raw = []byte("{}")
		}
		ids[i], users[i], keys[i], grades[i], nodeIDs[i], ctxs[i] = newID(), a.UserID, a.Key, int32(a.Grade), a.NodeID, string(raw)
		byID[ids[i]] = a
	}
	rows, err := tx.Query(ctx, `INSERT INTO contributor_achievements (id, user_id, achievement_key, grade, awarded_at, origin, node_id, context)
		SELECT u.id::uuid, u.usr::uuid, u.key, u.grade, $7, 'automatic', NULLIF(u.node,'')::uuid, u.ctx::jsonb
		FROM unnest($1::text[], $2::text[], $3::text[], $4::int[], $5::text[], $6::text[]) AS u(id, usr, key, grade, node, ctx)
		ON CONFLICT (user_id, achievement_key, grade) DO NOTHING
		RETURNING id::text`, ids, users, keys, grades, nodeIDs, ctxs, now)
	if err != nil {
		return nil, fmt.Errorf("community: write awards: %w", err)
	}
	defer rows.Close()
	var granted []Award
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("community: write awards: %w", err)
		}
		granted = append(granted, byID[id])
	}
	return granted, rows.Err()
}

func insertEvents(ctx context.Context, tx pgx.Tx, events []communityEvent) error {
	if len(events) == 0 {
		return nil
	}
	n := len(events)
	ids, kinds, users, nodeIDs, keys, params, dedup := make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	ats := make([]time.Time, n)
	for i, e := range events {
		raw, _ := json.Marshal(e.Params)
		ids[i], kinds[i], users[i], nodeIDs[i], keys[i], params[i], dedup[i], ats[i] = e.ID, e.Kind, e.UserID, e.NodeID, e.MessageKey, string(raw), e.DedupKey, e.At
	}
	if _, err := tx.Exec(ctx, `INSERT INTO community_events (id, at, kind, user_id, node_id, message_key, params, dedup_key)
		SELECT u.id::uuid, u.at, u.kind, NULLIF(u.usr,'')::uuid, NULLIF(u.node,'')::uuid, u.key, u.params::jsonb, u.dedup
		FROM unnest($1::text[], $2::timestamptz[], $3::text[], $4::text[], $5::text[], $6::text[], $7::text[], $8::text[])
			AS u(id, at, kind, usr, node, key, params, dedup)
		ON CONFLICT (dedup_key) DO NOTHING`, ids, ats, kinds, users, nodeIDs, keys, params, dedup); err != nil {
		return fmt.Errorf("community: write events: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Persisting
// ---------------------------------------------------------------------------

func f32(v *float64) *float32 {
	if v == nil {
		return nil
	}
	f := float32(*v)
	return &f
}

func persistNodes(ctx context.Context, tx pgx.Tx, facts []NodeFacts, loaded []loadedNode, results []*operatorResult, now time.Time) error {
	res := make(map[string]NodeResult, len(facts))
	for _, r := range results {
		for id, nr := range r.score.Nodes {
			res[id] = nr
		}
	}
	n := len(facts)
	ids, owners, reasons, pkeys, notCounted, closes := make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	u30, u90, sr, hb, agree := make([]*float32, n), make([]*float32, n), make([]*float32, n), make([]*float32, n), make([]*float32, n)
	m30, b30 := make([]int64, n), make([]int64, n)
	rarity, points := make([]float32, n), make([]float32, n)
	rep, counted := make([]bool, n), make([]bool, n)
	validated, since, lastCounted, trusted, v6, agreeAt := make([]*time.Time, n), make([]*time.Time, n), make([]*time.Time, n), make([]*time.Time, n), make([]*time.Time, n), make([]*time.Time, n)
	days90 := make([]int32, n)
	intr := make([]*int32, n)
	for i := range facts {
		f := &facts[i]
		r, ok := res[f.ID]
		if !ok { // platform node: only the state is kept
			r = NodeResult{IsRepresentative: true}
		}
		raw, _ := json.Marshal(r.RarityReasons)
		if r.RarityReasons == nil {
			raw = []byte("[]")
		}
		ids[i], owners[i], reasons[i], pkeys[i], notCounted[i] = f.ID, f.OwnerID, string(raw), r.PerspectiveKey, r.NotCountedReason
		closes[i] = "{" + strings.Join(f.ClosedNeedIDs, ",") + "}"
		u30[i], u90[i], sr[i], hb[i], agree[i] = f32(f.Uptime30d), f32(f.Uptime90d), f32(f.SuccessRate30d), f32(f.HeartbeatStability), f32(f.Agreement)
		m30[i], b30[i] = f.Measurements30d, f.TrafficBytes30d
		rarity[i], points[i] = float32(r.Rarity), float32(r.NodePoints)
		rep[i], counted[i] = r.IsRepresentative || !r.Counted, r.Counted
		validated[i], since[i], lastCounted[i], trusted[i], v6[i] = f.ValidatedAt, f.ContributingSince, f.LastCountedAt, f.TrustedSince, f.IPv6Since
		agreeAt[i] = loaded[i].agreementAt
		days90[i] = int32(f.UptimeDays90)
		if f.Interruptions30d != nil {
			v := int32(*f.Interruptions30d)
			intr[i] = &v
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO node_contributions (node_id, owner_user_id, uptime_30d, measurements_30d, success_rate_30d,
			traffic_bytes_30d, rarity, rarity_reasons, perspective_key, is_representative, counted, not_counted_reason,
			closes_need_ids, computed_at, validated_at, contributing_since, last_counted_at, trusted_since, ipv6_since,
			uptime_90d, uptime_days_90, heartbeat_stability, interruptions_30d, agreement, agreement_at, node_points)
		SELECT u.id::uuid, NULLIF(u.owner,'')::uuid, u.u30, u.m30, u.sr, u.b30, u.rarity, u.reasons::jsonb, u.pkey, u.rep, u.counted,
			u.nc, u.closes::uuid[], $26, u.validated, u.since, u.last_counted, u.trusted, u.v6, u.u90, u.days90, u.hb, u.intr,
			u.agree, u.agree_at, u.points
		FROM unnest($1::text[], $2::text[], $3::real[], $4::bigint[], $5::real[], $6::bigint[], $7::real[], $8::text[], $9::text[],
			$10::bool[], $11::bool[], $12::text[], $13::text[], $14::timestamptz[], $15::timestamptz[], $16::timestamptz[],
			$17::timestamptz[], $18::timestamptz[], $19::real[], $20::int[], $21::real[], $22::int[], $23::real[],
			$24::timestamptz[], $25::real[])
			AS u(id, owner, u30, m30, sr, b30, rarity, reasons, pkey, rep, counted, nc, closes, validated, since, last_counted,
				trusted, v6, u90, days90, hb, intr, agree, agree_at, points)
		ON CONFLICT (node_id) DO UPDATE SET owner_user_id = EXCLUDED.owner_user_id, uptime_30d = EXCLUDED.uptime_30d,
			measurements_30d = EXCLUDED.measurements_30d, success_rate_30d = EXCLUDED.success_rate_30d,
			traffic_bytes_30d = EXCLUDED.traffic_bytes_30d, rarity = EXCLUDED.rarity, rarity_reasons = EXCLUDED.rarity_reasons,
			perspective_key = EXCLUDED.perspective_key, is_representative = EXCLUDED.is_representative, counted = EXCLUDED.counted,
			not_counted_reason = EXCLUDED.not_counted_reason, closes_need_ids = EXCLUDED.closes_need_ids,
			computed_at = EXCLUDED.computed_at, validated_at = EXCLUDED.validated_at, contributing_since = EXCLUDED.contributing_since,
			last_counted_at = EXCLUDED.last_counted_at, trusted_since = EXCLUDED.trusted_since, ipv6_since = EXCLUDED.ipv6_since,
			uptime_90d = EXCLUDED.uptime_90d, uptime_days_90 = EXCLUDED.uptime_days_90,
			heartbeat_stability = EXCLUDED.heartbeat_stability, interruptions_30d = EXCLUDED.interruptions_30d,
			agreement = EXCLUDED.agreement, agreement_at = EXCLUDED.agreement_at, node_points = EXCLUDED.node_points`,
		ids, owners, u30, m30, sr, b30, rarity, reasons, pkeys, rep, counted, notCounted, closes, validated, since, lastCounted,
		trusted, v6, u90, days90, hb, intr, agree, agreeAt, points, now); err != nil {
		return fmt.Errorf("community: write node contributions: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM node_contributions c USING nodes n WHERE n.id = c.node_id AND n.status = 'retired'`); err != nil {
		return fmt.Errorf("community: clean node contributions: %w", err)
	}
	return nil
}

// componentsJSON stores the components in the documented shape:
// {"reliability":{"value":0.93,"points":280,"max":300,"explanation":"..."}}
func componentsJSON(cs []ScoreComponent) string {
	m := map[string]any{}
	for _, c := range cs {
		m[c.Key] = map[string]any{"value": c.Value, "points": c.Points, "max": c.MaxPoints, "explanation": c.Explanation}
	}
	raw, _ := json.Marshal(m)
	return string(raw)
}

// parseComponents reads the stored shape back in the fixed order.
func parseComponents(raw []byte) []ScoreComponent {
	var m map[string]struct {
		Value       float64 `json:"value"`
		Points      float64 `json:"points"`
		Max         float64 `json:"max"`
		Explanation string  `json:"explanation"`
	}
	out := make([]ScoreComponent, 0, len(componentKeys))
	if err := json.Unmarshal(raw, &m); err != nil {
		m = nil
	}
	for i, k := range componentKeys {
		c := ScoreComponent{Key: k, Label: componentLabels[i], MaxPoints: componentMax[i], Explanation: "No node counts toward the score yet."}
		if v, ok := m[k]; ok {
			c.Value, c.Points, c.Explanation = v.Value, v.Points, v.Explanation
		}
		out = append(out, c)
	}
	return out
}

func persistScores(ctx context.Context, tx pgx.Tx, results []*operatorResult, owners []string, now time.Time) error {
	n := len(results)
	users, comps, flags, codes, texts := make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	scores := make([]float32, n)
	persp, counted, total, countries, asns, v6 := make([]int32, n), make([]int32, n), make([]int32, n), make([]int32, n), make([]int32, n), make([]int32, n)
	ro, rr, rc := make([]*int32, n), make([]*int32, n), make([]*int32, n)
	elig, listed := make([]bool, n), make([]bool, n)
	up := make([]*float32, n)
	i32 := func(v *int) *int32 {
		if v == nil {
			return nil
		}
		x := int32(*v)
		return &x
	}
	for i, r := range results {
		fl, _ := json.Marshal(r.flags)
		if r.flags == nil {
			fl = []byte("[]")
		}
		users[i], comps[i], flags[i], codes[i], texts[i] = r.userID, componentsJSON(r.score.Components), string(fl), r.notEligCode, r.notEligText
		scores[i] = float32(r.score.Score)
		persp[i], counted[i], total[i] = int32(r.score.Perspectives), int32(r.score.NodesCounted), int32(r.score.NodesTotal)
		countries[i], asns[i], v6[i] = int32(r.score.Countries), int32(r.score.ASNs), int32(r.score.IPv6Nodes)
		ro[i], rr[i], rc[i] = i32(r.rankOverall), i32(r.rankRel), i32(r.rankCoverage)
		elig[i], listed[i], up[i] = r.eligible, r.listed, f32(r.score.Uptime30d)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO contributor_scores (user_id, score, components, perspectives, nodes_counted, nodes_total,
			countries, asns, rank_overall, rank_reliability, rank_coverage, eligible, computed_at, flags, not_eligible_code,
			not_eligible_reason, uptime_30d, ipv6_nodes, listed)
		SELECT u.usr::uuid, u.score, u.comps::jsonb, u.persp, u.counted, u.total, u.countries, u.asns, u.ro, u.rr, u.rc, u.elig, $19,
			u.flags::jsonb, u.code, u.txt, u.up, u.v6, u.listed
		FROM unnest($1::text[], $2::real[], $3::text[], $4::int[], $5::int[], $6::int[], $7::int[], $8::int[], $9::int[], $10::int[],
			$11::int[], $12::bool[], $13::text[], $14::text[], $15::text[], $16::real[], $17::int[], $18::bool[])
			AS u(usr, score, comps, persp, counted, total, countries, asns, ro, rr, rc, elig, flags, code, txt, up, v6, listed)
		ON CONFLICT (user_id) DO UPDATE SET score = EXCLUDED.score, components = EXCLUDED.components,
			perspectives = EXCLUDED.perspectives, nodes_counted = EXCLUDED.nodes_counted, nodes_total = EXCLUDED.nodes_total,
			countries = EXCLUDED.countries, asns = EXCLUDED.asns, rank_overall = EXCLUDED.rank_overall,
			rank_reliability = EXCLUDED.rank_reliability, rank_coverage = EXCLUDED.rank_coverage, eligible = EXCLUDED.eligible,
			computed_at = EXCLUDED.computed_at, flags = EXCLUDED.flags, not_eligible_code = EXCLUDED.not_eligible_code,
			not_eligible_reason = EXCLUDED.not_eligible_reason, uptime_30d = EXCLUDED.uptime_30d, ipv6_nodes = EXCLUDED.ipv6_nodes,
			listed = EXCLUDED.listed`,
		users, scores, comps, persp, counted, total, countries, asns, ro, rr, rc, elig, flags, codes, texts, up, v6, listed, now); err != nil {
		return fmt.Errorf("community: write scores: %w", err)
	}
	// Accounts that no longer own a node have no score.
	if _, err := tx.Exec(ctx, `DELETE FROM contributor_scores WHERE NOT (user_id = ANY($1::uuid[]))`, owners); err != nil {
		return fmt.Errorf("community: clean scores: %w", err)
	}
	return nil
}

// persistDaily upserts today's row per contributor, and refreshes the
// measured columns of yesterday's row, which may still have grown.
func persistDaily(ctx context.Context, tx pgx.Tx, results []*operatorResult, uptime map[string]uptimeAgg,
	volDays map[string]map[string]volume, haveVolumes bool, now time.Time) error {
	if len(results) == 0 {
		return nil
	}
	today := dayOf(now)
	yesterday := today.AddDate(0, 0, -1)
	type dayRow struct {
		ratio   *float32
		m, ok   int64
		bytes   int64
		hasData bool
	}
	build := func(r *operatorResult, day time.Time, isToday bool) dayRow {
		var row dayRow
		var sum float64
		var cnt int
		vols := volDays[day.Format(dayFormat)]
		for i := range r.nodes {
			id := r.nodes[i].ID
			if u, ok := uptime[id]; ok {
				up, exp := u.upY, u.expY
				if isToday {
					up, exp = u.upToday, u.expToday
				}
				if exp > 0 {
					sum += float64(up) / float64(exp)
					cnt++
				}
			}
			if v, ok := vols[id]; ok {
				row.m += int64(v.Total)
				row.ok += int64(v.OK)
				row.bytes += int64(v.Bytes)
			}
		}
		if cnt > 0 {
			f := float32(sum / float64(cnt))
			row.ratio = &f
		}
		row.hasData = haveVolumes
		return row
	}
	n := len(results)
	users := make([]string, n)
	total, online, countries, asns, v6 := make([]int32, n), make([]int32, n), make([]int32, n), make([]int32, n), make([]int32, n)
	ratio, yRatio := make([]*float32, n), make([]*float32, n)
	m, ok, bytes, ym, yok, ybytes := make([]int64, n), make([]int64, n), make([]int64, n), make([]int64, n), make([]int64, n), make([]int64, n)
	score, rel, cov := make([]float32, n), make([]float32, n), make([]float32, n)
	for i, r := range results {
		users[i] = r.userID
		total[i] = int32(r.score.NodesTotal)
		for j := range r.nodes {
			if s := r.nodes[j].Status; s == "online" || s == "degraded" {
				online[i]++
			}
		}
		countries[i], asns[i], v6[i] = int32(r.score.Countries), int32(r.score.ASNs), int32(r.score.IPv6Nodes)
		t, y := build(r, today, true), build(r, yesterday, false)
		ratio[i], m[i], ok[i], bytes[i] = t.ratio, t.m, t.ok, t.bytes
		yRatio[i], ym[i], yok[i], ybytes[i] = y.ratio, y.m, y.ok, y.bytes
		score[i] = float32(r.score.Score)
		rel[i] = float32(r.component(0).Value)
		cov[i] = float32(r.component(2).Points + r.component(3).Points)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO contributor_stats_daily (user_id, day, nodes_total, nodes_online, uptime_ratio, measurements,
			measurements_ok, traffic_bytes, countries, asns, ipv6_nodes, score, has_measurements, reliability_value, coverage_points)
		SELECT u.usr::uuid, $1::date, u.total, u.online, u.ratio, u.m, u.ok, u.bytes, u.countries, u.asns, u.v6, u.score, $2, u.rel, u.cov
		FROM unnest($3::text[], $4::int[], $5::int[], $6::real[], $7::bigint[], $8::bigint[], $9::bigint[], $10::int[], $11::int[],
			$12::int[], $13::real[], $14::real[], $15::real[])
			AS u(usr, total, online, ratio, m, ok, bytes, countries, asns, v6, score, rel, cov)
		ON CONFLICT (user_id, day) DO UPDATE SET nodes_total = EXCLUDED.nodes_total, nodes_online = EXCLUDED.nodes_online,
			uptime_ratio = EXCLUDED.uptime_ratio, measurements = EXCLUDED.measurements, measurements_ok = EXCLUDED.measurements_ok,
			traffic_bytes = EXCLUDED.traffic_bytes, countries = EXCLUDED.countries, asns = EXCLUDED.asns,
			ipv6_nodes = EXCLUDED.ipv6_nodes, score = EXCLUDED.score, has_measurements = EXCLUDED.has_measurements,
			reliability_value = EXCLUDED.reliability_value, coverage_points = EXCLUDED.coverage_points`,
		today, haveVolumes, users, total, online, ratio, m, ok, bytes, countries, asns, v6, score, rel, cov); err != nil {
		return fmt.Errorf("community: write daily stats: %w", err)
	}
	// Yesterday: only rows that exist, only what was measured.
	if _, err := tx.Exec(ctx, `UPDATE contributor_stats_daily d SET uptime_ratio = COALESCE(u.ratio, d.uptime_ratio),
			measurements = CASE WHEN $2 THEN u.m ELSE d.measurements END,
			measurements_ok = CASE WHEN $2 THEN u.ok ELSE d.measurements_ok END,
			traffic_bytes = CASE WHEN $2 THEN u.bytes ELSE d.traffic_bytes END,
			has_measurements = d.has_measurements OR $2
		FROM unnest($3::text[], $4::real[], $5::bigint[], $6::bigint[], $7::bigint[]) AS u(usr, ratio, m, ok, bytes)
		WHERE d.user_id = u.usr::uuid AND d.day = $1::date`,
		yesterday, haveVolumes, users, yRatio, ym, yok, ybytes); err != nil {
		return fmt.Errorf("community: write daily stats: %w", err)
	}
	return nil
}
