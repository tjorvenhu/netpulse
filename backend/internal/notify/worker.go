package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The worker sends what is due. A channel is served by one goroutine in one
// process at a time (an advisory lock per channel), and its deliveries go out
// one after the other in the order they became due. After a failed attempt
// the worker leaves the channel alone until the next round.

const channelBatch = 25

func channelLockKey(id uuid.UUID) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("notify.channel."))
	_, _ = h.Write(id[:])
	return int64(h.Sum64())
}

// backoff is the pause before attempt number attempts+1.
func (e *Engine) backoff(attempts int) time.Duration {
	d := e.o.BaseBackoff
	for i := 1; i < attempts && d < e.o.MaxBackoff; i++ {
		d *= 2
	}
	if d > e.o.MaxBackoff {
		d = e.o.MaxBackoff
	}
	return d
}

// DeliverDue sends every delivery whose next attempt is due.
func (e *Engine) DeliverDue(ctx context.Context, st *RoundStats) error {
	rows, err := e.pool.Query(ctx, `SELECT DISTINCT channel_id FROM notification_deliveries
		WHERE status = 'pending' AND next_attempt_at <= $1`, e.now())
	if err != nil {
		return fmt.Errorf("notify: deliver: %w", err)
	}
	channels, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return fmt.Errorf("notify: deliver: %w", err)
	}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
		sem  = make(chan struct{}, e.o.Workers)
	)
	for _, id := range channels {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			var local RoundStats
			err := e.deliverChannel(ctx, id, &local)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, err)
			}
			if st != nil {
				st.Sent += local.Sent
				st.Failed += local.Failed
				st.Retried += local.Retried
				st.Suppressed += local.Suppressed
			}
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

type dueDelivery struct {
	id        uuid.UUID
	eventType string
	payload   []byte
	attempts  int
}

func (e *Engine) deliverChannel(ctx context.Context, channelID uuid.UUID, st *RoundStats) error {
	conn, err := e.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("notify: deliver: %w", err)
	}
	defer conn.Release()
	key := channelLockKey(channelID)
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&locked); err != nil {
		return fmt.Errorf("notify: deliver lock: %w", err)
	}
	if !locked {
		return nil // another process serves this channel
	}
	defer func() {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = conn.Exec(c, `SELECT pg_advisory_unlock($1)`, key)
	}()

	now := e.now()
	ch, loadErr := e.loadChannel(ctx, conn, channelID, false)
	if ch == nil {
		if errors.Is(loadErr, ErrNotFound) {
			return nil
		}
		return loadErr
	}
	// A channel that was switched off or lost its verification sends nothing.
	// What was waiting is closed, not kept for later: a message about a
	// status from hours ago is worse than none.
	if !ch.Enabled || !ch.Verified {
		tag, err := conn.Exec(ctx, `UPDATE notification_deliveries SET status = 'suppressed', next_attempt_at = NULL, error = $3
			WHERE channel_id = $1 AND status = 'pending' AND next_attempt_at <= $2`, channelID, now, "channel disabled or not verified")
		if err != nil {
			return fmt.Errorf("notify: deliver: %w", err)
		}
		st.Suppressed += int(tag.RowsAffected())
		return nil
	}

	rows, err := conn.Query(ctx, `SELECT id, event_type, payload, attempts FROM notification_deliveries
		WHERE channel_id = $1 AND status = 'pending' AND next_attempt_at <= $2
		ORDER BY next_attempt_at, created_at, id LIMIT $3`, channelID, now, channelBatch)
	if err != nil {
		return fmt.Errorf("notify: deliver: %w", err)
	}
	due, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (dueDelivery, error) {
		var d dueDelivery
		return d, row.Scan(&d.id, &d.eventType, &d.payload, &d.attempts)
	})
	if err != nil {
		return fmt.Errorf("notify: deliver: %w", err)
	}
	for _, d := range due {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var sendErr error
		var msg Message
		switch {
		case loadErr != nil:
			sendErr = permanent("channel configuration cannot be read")
		case json.Unmarshal(d.payload, &msg) != nil:
			sendErr = permanent("payload cannot be read")
		default:
			sendErr = e.send(ctx, ch, d.id, d.eventType, msg, now)
		}
		if sendErr == nil {
			if err := e.recordSuccess(ctx, conn, channelID, d.id, now); err != nil {
				return err
			}
			st.Sent++
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err() // shutdown, not a failure of the channel
		}
		final, err := e.recordFailure(ctx, conn, ch, d, sendErr, now)
		if err != nil {
			return err
		}
		if final {
			st.Failed++
			continue // the next delivery may still work, for example after a bad payload
		}
		st.Retried++
		break
	}
	return nil
}

func (e *Engine) recordSuccess(ctx context.Context, q querier, channelID, deliveryID uuid.UUID, now time.Time) error {
	if _, err := q.Exec(ctx, `UPDATE notification_deliveries SET status = 'sent', sent_at = $2, attempts = attempts + 1,
		next_attempt_at = NULL, error = '' WHERE id = $1`, deliveryID, now); err != nil {
		return fmt.Errorf("notify: record success: %w", err)
	}
	if _, err := q.Exec(ctx, `UPDATE notification_channels SET last_success_at = $2, last_error = '' WHERE id = $1`, channelID, now); err != nil {
		return fmt.Errorf("notify: record success: %w", err)
	}
	return nil
}

// recordFailure stores a failed attempt. It reports whether the delivery is
// now failed for good: the error is permanent or the attempts are used up.
func (e *Engine) recordFailure(ctx context.Context, q querier, ch *channelRow, d dueDelivery, sendErr error, now time.Time) (bool, error) {
	text := scrub(sendErr.Error(), ch.cfg.secrets())
	attempts := d.attempts + 1
	var se *sendError
	isPermanent := errors.As(sendErr, &se) && se.permanent
	final := isPermanent || attempts >= e.o.MaxAttempts
	var next *time.Time
	status := "pending"
	if final {
		status = "failed"
	} else {
		wait := e.backoff(attempts)
		if se != nil && se.retryAfter > wait {
			wait = min(se.retryAfter, e.o.MaxBackoff)
		}
		t := now.Add(wait)
		next = &t
	}
	if _, err := q.Exec(ctx, `UPDATE notification_deliveries SET status = $2, attempts = $3, next_attempt_at = $4, error = $5 WHERE id = $1`,
		d.id, status, attempts, next, text); err != nil {
		return final, fmt.Errorf("notify: record failure: %w", err)
	}
	if _, err := q.Exec(ctx, `UPDATE notification_channels SET last_error = $2 WHERE id = $1`, ch.ID, text); err != nil {
		return final, fmt.Errorf("notify: record failure: %w", err)
	}
	e.log.WarnContext(ctx, "notify: delivery failed", "channel", ch.ID, "delivery", d.id, "attempt", attempts, "final", final, "error", text)
	return final, nil
}
