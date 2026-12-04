package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Message is notification_deliveries.payload: everything the worker needs to
// render and send one delivery. It only holds views, so it is as safe to show
// to the channel owner as the message itself.
type Message struct {
	Version  int    `json:"version"`
	Kind     string `json:"kind"` // event, digest, summary, test
	Audience string `json:"audience"`
	Lang     string `json:"lang"`
	Rule     string `json:"rule,omitempty"` // name of the rule, for the footer
	// CooldownKey is event type and subject. Hold says that the row waits to
	// be folded into a batch: hourly, daily or burst.
	CooldownKey string `json:"cooldown_key,omitempty"`
	Hold        string `json:"hold,omitempty"`

	Event *EventView `json:"event,omitempty"`
	// Items, Period, Until and Omitted describe a digest or a burst summary.
	Items   []EventView `json:"items,omitempty"`
	Period  string      `json:"period,omitempty"`
	Until   *time.Time  `json:"until,omitempty"`
	Omitted int         `json:"omitted,omitempty"`
}

const (
	kindEvent   = "event"
	kindDigest  = "digest"
	kindSummary = "summary"
	kindTest    = "test"

	holdBurst = "burst"

	maxBatchItems = 100
)

func langOf(locale, fallback string) string {
	l := strings.ToLower(strings.TrimSpace(locale))
	switch {
	case strings.HasPrefix(l, "de"):
		return "de"
	case strings.HasPrefix(l, "en"):
		return "en"
	}
	return fallback
}

// loadRules reads every rule that can fire: enabled, on an enabled and
// verified channel, owned by an active user or by the platform. An account
// whose deletion is pending gets nothing until it signs in again.
func (e *Engine) loadRules(ctx context.Context) ([]rule, error) {
	rows, err := e.pool.Query(ctx, `
		SELECT r.id, r.owner_user_id, r.name, r.filter, r.cooldown_sec, r.digest, c.id, c.owner_user_id, coalesce(u.locale, '')
		FROM notification_rules r
		JOIN notification_channels c ON c.id = r.channel_id
		LEFT JOIN users u ON u.id = c.owner_user_id
		WHERE r.enabled AND c.enabled AND c.verified_at IS NOT NULL
		  AND (c.owner_user_id IS NULL OR (u.status = 'active' AND u.deleted_at IS NULL AND u.deletion_requested_at IS NULL))
		ORDER BY r.created_at, r.id`)
	if err != nil {
		return nil, fmt.Errorf("notify: load rules: %w", err)
	}
	defer rows.Close()
	var out []rule
	for rows.Next() {
		var r rule
		var filter []byte
		var cooldown int
		var locale string
		if err := rows.Scan(&r.ID, &r.Owner, &r.Name, &filter, &cooldown, &r.Digest, &r.ChannelID, &r.ChanOwner, &locale); err != nil {
			return nil, fmt.Errorf("notify: load rules: %w", err)
		}
		f, err := ParseFilter(filter)
		if err != nil {
			e.log.WarnContext(ctx, "notify: rule skipped, its filter is invalid", "rule", r.ID, "error", err)
			continue
		}
		r.Filter, r.Cooldown = f, time.Duration(cooldown)*time.Second
		r.Lang = e.o.PlatformLocale
		if r.ChanOwner != nil {
			r.Lang = langOf(locale, "en")
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Publish queues an event that did not come from the poller, for example a
// platform.problem raised by a health check. Events of one ID are delivered
// at most once per channel, however often they are published.
func (e *Engine) Publish(ctx context.Context, ev Event) error {
	if ev.At.IsZero() {
		ev.At = e.now()
	}
	if err := ev.validate(); err != nil {
		return err
	}
	if ev.ID == "" {
		ev.ID = ev.deriveID()
	}
	rules, err := e.loadRules(ctx)
	if err != nil {
		return err
	}
	if _, err := e.dispatch(ctx, ev, rules); err != nil {
		return err
	}
	e.Wake()
	return nil
}

func (e *Engine) alreadySeen(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.seen[id]
	return ok
}

func (e *Engine) markSeen(id string, now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.seen[id] = now
	if len(e.seen) > 20000 {
		limit := now.Add(-2 * e.o.PollOverlap)
		for k, t := range e.seen {
			if t.Before(limit) {
				delete(e.seen, k)
			}
		}
	}
}

// dispatch matches one event against the rules and writes its deliveries. It
// returns how many rows it created.
func (e *Engine) dispatch(ctx context.Context, ev Event, rules []rule) (int, error) {
	if e.alreadySeen(ev.ID) {
		return 0, nil
	}
	created := 0
	for _, r := range matchRules(ev, rules) {
		ok, err := e.enqueue(ctx, ev, r)
		if err != nil {
			return created, err
		}
		if ok {
			created++
		}
	}
	e.markSeen(ev.ID, e.now())
	return created, nil
}

// enqueue writes the delivery of one event for one channel. In one
// transaction that holds the channel row it decides between four outcomes:
// nothing (the event is already there), suppressed (cooldown), held (digest
// rule or burst guard) or due now.
func (e *Engine) enqueue(ctx context.Context, ev Event, r rule) (bool, error) {
	audience := AudiencePlatform
	if r.ChanOwner != nil {
		audience = AudienceOwner
	}
	view := e.view(ev, audience)
	msg := Message{Version: 1, Kind: kindEvent, Audience: audience, Lang: r.Lang, Rule: r.Name, CooldownKey: ev.cooldownKey(), Event: &view}
	now := e.now()

	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("notify: enqueue: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var one int
	if err := tx.QueryRow(ctx, `SELECT 1 FROM notification_channels WHERE id = $1 FOR UPDATE`, r.ChannelID).Scan(&one); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil // channel deleted since the rules were loaded
		}
		return false, fmt.Errorf("notify: enqueue: %w", err)
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM notification_deliveries WHERE channel_id = $1 AND dedup_key = $2)`,
		r.ChannelID, ev.ID).Scan(&exists); err != nil {
		return false, fmt.Errorf("notify: enqueue: %w", err)
	}
	if exists {
		return false, nil
	}

	status, reason := "pending", ""
	due := &now
	if r.Cooldown > 0 {
		var cooling bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM notification_deliveries
			WHERE rule_id = $1 AND payload->>'cooldown_key' = $2 AND created_at > $3 AND status <> 'suppressed')`,
			r.ID, msg.CooldownKey, now.Add(-r.Cooldown)).Scan(&cooling); err != nil {
			return false, fmt.Errorf("notify: enqueue: %w", err)
		}
		if cooling {
			status, reason, due = "suppressed", "cooldown", nil
		}
	}
	if status == "pending" {
		switch r.Digest {
		case DigestHourly, DigestDaily:
			msg.Hold, due = r.Digest, nil
		default:
			var sent int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM notification_deliveries
				WHERE channel_id = $1 AND created_at >= $2 AND payload->>'kind' = 'event' AND coalesce(payload->>'hold', '') = ''
				  AND status IN ('pending', 'sent', 'failed')`, r.ChannelID, now.Truncate(time.Hour)).Scan(&sent); err != nil {
				return false, fmt.Errorf("notify: enqueue: %w", err)
			}
			if sent >= e.o.MaxImmediatePerHour {
				msg.Hold, due = holdBurst, nil
			}
		}
	}

	id, err := uuid.NewV7()
	if err != nil {
		return false, fmt.Errorf("notify: enqueue: %w", err)
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return false, fmt.Errorf("notify: enqueue: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO notification_deliveries
		(id, rule_id, channel_id, event_type, dedup_key, subject, payload, status, next_attempt_at, error, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9, $10, $11)`,
		id, r.ID, r.ChannelID, ev.Type, ev.ID, render(e.o, msg).Subject, string(payload), status, due, reason, now); err != nil {
		return false, fmt.Errorf("notify: enqueue: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("notify: enqueue: %w", err)
	}
	return true, nil
}

// dailyBoundary is the most recent daily digest time that has passed.
func (e *Engine) dailyBoundary(now time.Time) time.Time {
	b := time.Date(now.Year(), now.Month(), now.Day(), e.o.DailyDigestHour%24, 0, 0, 0, time.UTC)
	if now.Before(b) {
		b = b.AddDate(0, 0, -1)
	}
	return b
}

// AssembleDue folds held deliveries into batches whose time has come: hourly
// digests at the full hour, daily digests at DailyDigestHour, burst summaries
// when the hour in which the guard held them back is over. A batch exists
// only if there is something to put into it, so empty digests are never sent.
func (e *Engine) AssembleDue(ctx context.Context, st *RoundStats) error {
	now := e.now()
	// Held items of rules that were removed or switched off are not sent.
	tag, err := e.pool.Exec(ctx, `UPDATE notification_deliveries d SET status = 'suppressed', error = 'rule removed or disabled'
		WHERE d.status = 'pending' AND d.next_attempt_at IS NULL AND d.payload->>'hold' IN ('hourly', 'daily')
		  AND NOT EXISTS (SELECT 1 FROM notification_rules r WHERE r.id = d.rule_id AND r.enabled)`)
	if err != nil {
		return fmt.Errorf("notify: assemble: %w", err)
	}
	if st != nil {
		st.Suppressed += int(tag.RowsAffected())
	}
	batches := []struct {
		hold     string
		boundary time.Time
	}{
		{DigestHourly, now.Truncate(time.Hour)},
		{DigestDaily, e.dailyBoundary(now)},
		{holdBurst, now.Truncate(time.Hour)},
	}
	var errs []error
	for _, b := range batches {
		// A burst summary is per channel, a digest per rule and channel.
		rows, err := e.pool.Query(ctx, `SELECT DISTINCT channel_id, CASE WHEN $1 = 'burst' THEN NULL ELSE rule_id END
			FROM notification_deliveries
			WHERE status = 'pending' AND next_attempt_at IS NULL AND payload->>'hold' = $1 AND created_at < $2`, b.hold, b.boundary)
		if err != nil {
			return fmt.Errorf("notify: assemble: %w", err)
		}
		type group struct {
			channel uuid.UUID
			rule    *uuid.UUID
		}
		groups, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (group, error) {
			var g group
			return g, row.Scan(&g.channel, &g.rule)
		})
		if err != nil {
			return fmt.Errorf("notify: assemble: %w", err)
		}
		for _, g := range groups {
			ok, err := e.assemble(ctx, g.channel, g.rule, b.hold, b.boundary, now)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if ok && st != nil {
				st.Assembled++
			}
		}
	}
	return errors.Join(errs...)
}

func (e *Engine) assemble(ctx context.Context, channel uuid.UUID, ruleID *uuid.UUID, hold string, boundary, now time.Time) (bool, error) {
	if hold != holdBurst && ruleID == nil {
		return false, nil // the rule was deleted a moment ago: the next round suppresses its items
	}
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("notify: assemble: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var one int
	if err := tx.QueryRow(ctx, `SELECT 1 FROM notification_channels WHERE id = $1 FOR UPDATE`, channel).Scan(&one); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("notify: assemble: %w", err)
	}
	rows, err := tx.Query(ctx, `SELECT id, payload FROM notification_deliveries
		WHERE channel_id = $1 AND status = 'pending' AND next_attempt_at IS NULL AND payload->>'hold' = $2 AND created_at < $3
		  AND ($4::uuid IS NULL OR rule_id = $4)
		ORDER BY created_at, id`, channel, hold, boundary, ruleID)
	if err != nil {
		return false, fmt.Errorf("notify: assemble: %w", err)
	}
	var ids, unreadable []uuid.UUID
	batch := Message{Version: 1, Period: hold, Until: &boundary}
	for rows.Next() {
		var id uuid.UUID
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return false, fmt.Errorf("notify: assemble: %w", err)
		}
		var item Message
		if err := json.Unmarshal(raw, &item); err != nil || item.Event == nil {
			unreadable = append(unreadable, id)
			continue
		}
		ids = append(ids, id)
		batch.Audience, batch.Lang, batch.Rule = item.Audience, item.Lang, item.Rule
		if len(batch.Items) < maxBatchItems {
			batch.Items = append(batch.Items, *item.Event)
		} else {
			batch.Omitted++
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("notify: assemble: %w", err)
	}
	if len(unreadable) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE notification_deliveries SET status = 'failed', error = 'payload cannot be read' WHERE id = ANY($1)`, unreadable); err != nil {
			return false, fmt.Errorf("notify: assemble: %w", err)
		}
	}
	if len(ids) == 0 {
		return false, tx.Commit(ctx)
	}
	batch.Kind, batch.CooldownKey = kindDigest, ""
	eventType := "digest." + hold
	key := fmt.Sprintf("summary:%s:%d", channel, boundary.Unix())
	if hold == holdBurst {
		batch.Kind, batch.Rule, eventType = kindSummary, "", "summary.burst"
	} else {
		key = fmt.Sprintf("digest:%s:%d", *ruleID, boundary.Unix())
	}
	id, err := uuid.NewV7()
	if err != nil {
		return false, fmt.Errorf("notify: assemble: %w", err)
	}
	payload, err := json.Marshal(batch)
	if err != nil {
		return false, fmt.Errorf("notify: assemble: %w", err)
	}
	// A batch for this boundary may exist already, when items were committed
	// after it was built. They then go out with the next boundary.
	tag, err := tx.Exec(ctx, `INSERT INTO notification_deliveries
		(id, rule_id, channel_id, event_type, dedup_key, subject, payload, status, next_attempt_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, 'pending', $8, $8)
		ON CONFLICT (channel_id, dedup_key) DO NOTHING`,
		id, ruleID, channel, eventType, key, render(e.o, batch).Subject, string(payload), now)
	if err != nil {
		return false, fmt.Errorf("notify: assemble: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE notification_deliveries SET status = 'digested', sent_at = $2 WHERE id = ANY($1)`, ids, now); err != nil {
		return false, fmt.Errorf("notify: assemble: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("notify: assemble: %w", err)
	}
	return true, nil
}
