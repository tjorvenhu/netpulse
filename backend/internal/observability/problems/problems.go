// Package problems keeps the platform problems that have a beginning and an
// end in platform_problems: a server process that stopped reporting, many
// nodes offline together, the mass quarantine stop of the trust engine.
//
// The table decides who announces a problem. At most one row per kind and
// subject is open (a partial unique index). Open inserts that row only if
// none is open, and Resolve closes it only if it is still open, so of several
// server processes exactly one sees opened or resolved and publishes the
// event; the others see nothing to do.
package problems

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/platform"
)

// Kinds of problems (platform_problems.kind).
const (
	KindInstanceSilent = "instance_silent"
	KindMassOffline    = "mass_offline"
	KindTrustMassStop  = "trust_mass_stop"
)

// Resolutions (platform_problems.resolution).
const (
	Recovered = "recovered" // the condition ended
	Retired   = "retired"   // an operator retired the silent process
	Expired   = "expired"   // closed after a time limit, the condition did not end
)

// Problem is one row of platform_problems.
type Problem struct {
	ID         uuid.UUID
	Kind       string
	Subject    string
	OpenedAt   time.Time
	UpdatedAt  time.Time
	ResolvedAt *time.Time
	Resolution string
	Details    map[string]any
}

// Open reports whether the problem is still open.
func (p Problem) Open() bool { return p.ResolvedAt == nil }

// Number reads a numeric detail. JSON numbers come back as float64.
func (p Problem) Number(key string) float64 {
	switch v := p.Details[key].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case json.Number:
		f, _ := v.Float64()
		return f
	}
	return 0
}

const columns = `id, kind, subject, opened_at, updated_at, resolved_at, coalesce(resolution, ''), details`

func scan(row pgx.Row) (Problem, error) {
	var (
		p   Problem
		raw []byte
	)
	if err := row.Scan(&p.ID, &p.Kind, &p.Subject, &p.OpenedAt, &p.UpdatedAt, &p.ResolvedAt, &p.Resolution, &raw); err != nil {
		return Problem{}, err
	}
	p.Details = map[string]any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &p.Details)
	}
	return p, nil
}

func marshal(details map[string]any) ([]byte, error) {
	if details == nil {
		return []byte("{}"), nil
	}
	b, err := json.Marshal(details)
	if err != nil {
		return nil, fmt.Errorf("problems: details: %w", err)
	}
	return b, nil
}

// Open raises a problem unless one of the same kind and subject is open.
// opened is true when this call raised it; otherwise the open problem is
// returned unchanged.
func Open(ctx context.Context, q platform.Querier, kind, subject string, at time.Time, details map[string]any) (p Problem, opened bool, err error) {
	raw, err := marshal(details)
	if err != nil {
		return Problem{}, false, err
	}
	p, err = scan(q.QueryRow(ctx, `INSERT INTO platform_problems (id, kind, subject, opened_at, updated_at, details)
		VALUES ($1, $2, $3, $4, $4, $5)
		ON CONFLICT (kind, subject) WHERE resolved_at IS NULL DO NOTHING
		RETURNING `+columns, platform.NewID(), kind, subject, at.UTC(), raw))
	if err == nil {
		return p, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Problem{}, false, fmt.Errorf("problems: open %s: %w", kind, err)
	}
	p, found, err := Current(ctx, q, kind, subject)
	if err != nil {
		return Problem{}, false, err
	}
	if !found {
		// Closed between the insert and the read: whoever closed it owns it.
		return Problem{}, false, nil
	}
	return p, false, nil
}

// Current returns the open problem of kind and subject.
func Current(ctx context.Context, q platform.Querier, kind, subject string) (Problem, bool, error) {
	p, err := scan(q.QueryRow(ctx, `SELECT `+columns+` FROM platform_problems WHERE kind = $1 AND subject = $2 AND resolved_at IS NULL`, kind, subject))
	if errors.Is(err, pgx.ErrNoRows) {
		return Problem{}, false, nil
	}
	if err != nil {
		return Problem{}, false, fmt.Errorf("problems: read %s: %w", kind, err)
	}
	return p, true, nil
}

// OpenOf lists the open problems of one kind, oldest first.
func OpenOf(ctx context.Context, q platform.Querier, kind string) ([]Problem, error) {
	return list(ctx, q, `SELECT `+columns+` FROM platform_problems WHERE kind = $1 AND resolved_at IS NULL ORDER BY opened_at, id`, kind)
}

// Since lists the problems that were open at some time after from: the open
// ones and those resolved after from, newest first, at most limit.
func Since(ctx context.Context, q platform.Querier, from time.Time, limit int) ([]Problem, error) {
	return list(ctx, q, `SELECT `+columns+` FROM platform_problems WHERE resolved_at IS NULL OR resolved_at > $1
		ORDER BY opened_at DESC, id DESC LIMIT $2`, from.UTC(), limit)
}

func list(ctx context.Context, q platform.Querier, sql string, args ...any) ([]Problem, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("problems: list: %w", err)
	}
	defer rows.Close()
	var out []Problem
	for rows.Next() {
		p, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("problems: list: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Update merges details into an open problem. It does nothing when the
// problem is no longer open.
func Update(ctx context.Context, q platform.Querier, id uuid.UUID, at time.Time, details map[string]any) error {
	raw, err := marshal(details)
	if err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `UPDATE platform_problems SET details = details || $3::jsonb, updated_at = $2
		WHERE id = $1 AND resolved_at IS NULL`, id, at.UTC(), raw); err != nil {
		return fmt.Errorf("problems: update: %w", err)
	}
	return nil
}

// Resolve closes an open problem. resolved is true when this call closed it,
// false when it was closed already or does not exist. details are merged
// into the stored ones.
func Resolve(ctx context.Context, q platform.Querier, id uuid.UUID, at time.Time, resolution string, details map[string]any) (p Problem, resolved bool, err error) {
	raw, err := marshal(details)
	if err != nil {
		return Problem{}, false, err
	}
	p, err = scan(q.QueryRow(ctx, `UPDATE platform_problems
		SET resolved_at = greatest($2, opened_at), updated_at = greatest($2, opened_at), resolution = $3, details = details || $4::jsonb
		WHERE id = $1 AND resolved_at IS NULL
		RETURNING `+columns, id, at.UTC(), resolution, raw))
	if errors.Is(err, pgx.ErrNoRows) {
		return Problem{}, false, nil
	}
	if err != nil {
		return Problem{}, false, fmt.Errorf("problems: resolve: %w", err)
	}
	return p, true, nil
}

// Prune deletes resolved problems that ended before the given time.
func Prune(ctx context.Context, q platform.Querier, before time.Time) (int64, error) {
	tag, err := q.Exec(ctx, `DELETE FROM platform_problems WHERE resolved_at IS NOT NULL AND resolved_at < $1`, before.UTC())
	if err != nil {
		return 0, fmt.Errorf("problems: prune: %w", err)
	}
	return tag.RowsAffected(), nil
}
