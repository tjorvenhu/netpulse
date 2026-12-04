package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Stored is the row of a loop in intelligence_loop_state: the last pass of
// whichever process held the lock.
type Stored struct {
	Name          string
	Instance      string
	LastRunAt     time.Time
	LastSuccessAt time.Time
	Duration      time.Duration
	Items         int
	Errors        int64
	LastError     string
	Details       map[string]any
}

// ReadState reads the stored state of a loop. found is false when no process
// has finished a pass of it yet.
func ReadState(ctx context.Context, pool *pgxpool.Pool, name string) (s Stored, found bool, err error) {
	var (
		runAt, successAt *time.Time
		ms               int
		details          []byte
	)
	err = pool.QueryRow(ctx, `SELECT instance, last_run_at, last_success_at, duration_ms, items, errors, last_error, details
		FROM intelligence_loop_state WHERE name = $1`, name).
		Scan(&s.Instance, &runAt, &successAt, &ms, &s.Items, &s.Errors, &s.LastError, &details)
	if errors.Is(err, pgx.ErrNoRows) {
		return Stored{Name: name}, false, nil
	}
	if err != nil {
		return Stored{Name: name}, false, fmt.Errorf("loop: read state of %s: %w", name, err)
	}
	s.Name, s.Duration = name, time.Duration(ms)*time.Millisecond
	if runAt != nil {
		s.LastRunAt = *runAt
	}
	if successAt != nil {
		s.LastSuccessAt = *successAt
	}
	_ = json.Unmarshal(details, &s.Details)
	return s, s.LastRunAt != (time.Time{}), nil
}
