package sourcecreds

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/routing"
)

// Purpose separates the key of this column from every other use of
// NETPULSE_SECRET_KEY.
const Purpose = "source-credential"

// NewBox returns the cipher of source_credentials.value_enc: the current
// secret seals, previous secrets (NETPULSE_SECRET_KEY_PREVIOUS) only open.
func NewBox(secretKey []byte, previous ...[]byte) (*auth.Box, error) {
	return auth.NewBox(secretKey, Purpose, previous...)
}

// Origin says where the active value of a slot comes from.
type Origin string

const (
	OriginStored      Origin = "stored"      // set in the operations center
	OriginEnvironment Origin = "environment" // the environment variable of the server process
	OriginUnset       Origin = "unset"
)

// Deps are the dependencies of a Store.
type Deps struct {
	Pool *pgxpool.Pool
	// Box seals and opens stored values. nil: nothing can be stored, and
	// every lookup answers from the environment.
	Box *auth.Box
	// Getenv reads the fallback. Default os.Getenv.
	Getenv func(string) string
	Logger *slog.Logger
}

// Store reads and writes the stored values.
type Store struct {
	pool   *pgxpool.Pool
	box    *auth.Box
	getenv func(string) string
	log    *slog.Logger
}

// New returns a Store. Pool may be nil (no stored values).
func New(d Deps) *Store {
	if d.Getenv == nil {
		d.Getenv = os.Getenv
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	return &Store{pool: d.Pool, box: d.Box, getenv: d.Getenv, log: d.Logger}
}

// ErrNoKey is returned by Set when the server has no secret key to seal with.
var ErrNoKey = errors.New("sourcecreds: no secret key to seal the value")

// ErrUnreadable means a stored value cannot be opened with any key of the
// ring: NETPULSE_SECRET_KEY changed without the old key in
// NETPULSE_SECRET_KEY_PREVIOUS.
var ErrUnreadable = errors.New("sourcecreds: the stored value cannot be decrypted")

// Lookup returns the active value of a slot and where it comes from: the
// stored value, else the environment variable. A stored value that cannot
// be opened is reported as ErrUnreadable together with the environment
// value, so a caller can decide to fall back.
func (s *Store) Lookup(ctx context.Context, slot Slot) (string, Origin, error) {
	if s.pool != nil {
		var sealed []byte
		err := s.pool.QueryRow(ctx, `SELECT value_enc FROM source_credentials WHERE id = $1`, slot.ID()).Scan(&sealed)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			env, origin := s.fromEnv(slot)
			return env, origin, fmt.Errorf("sourcecreds: read %s: %w", slot.ID(), err)
		default:
			if v, ok := s.open(slot, sealed); ok {
				return v, OriginStored, nil
			}
			env, origin := s.fromEnv(slot)
			return env, origin, ErrUnreadable
		}
	}
	env, origin := s.fromEnv(slot)
	return env, origin, nil
}

func (s *Store) open(slot Slot, sealed []byte) (string, bool) {
	if s.box == nil {
		return "", false
	}
	plain, err := s.box.Open(sealed, []byte(slot.ID()))
	if err != nil {
		return "", false
	}
	return string(plain), true
}

func (s *Store) fromEnv(slot Slot) (string, Origin) {
	v := strings.TrimSpace(s.getenv(slot.Env))
	if v == "" {
		return "", OriginUnset
	}
	return v, OriginEnvironment
}

// lookupTimeout bounds one lookup from a caller without a context.
const lookupTimeout = 5 * time.Second

// Getenv has the signature of os.Getenv and is what the discovery runner
// reads secrets with: for the variable of a slot it answers with the stored
// value, else with the variable. Other names go to the environment. When
// the database cannot be read the variable applies and the error is logged
// (never the value).
func (s *Store) Getenv(name string) string {
	slot, ok := ForEnv(name)
	if !ok {
		return s.getenv(name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), lookupTimeout)
	defer cancel()
	v, _, err := s.Lookup(ctx, slot)
	if err != nil {
		s.log.Warn("source credential not readable, the environment variable applies", "slot", slot.ID(), "variable", slot.Env, "error", err.Error())
	}
	return v
}

// RouteViewsCollectors is the routing.CollectorSource of the RouteViews
// reader: the stored list, else NETPULSE_ROUTEVIEWS_COLLECTORS.
func (s *Store) RouteViewsCollectors(ctx context.Context) ([]string, error) {
	slot, _ := ForEnv(EnvRouteViewsCollectors)
	v, _, err := s.Lookup(ctx, slot)
	if err != nil && !errors.Is(err, ErrUnreadable) {
		return nil, err
	}
	return routing.ParseRouteViewsCollectors(v)
}

// State is what may be shown of a slot.
type State struct {
	Slot   Slot
	Origin Origin
	// Hint is the hint of the active secret value (see Hint), Value the full
	// active value of a non-secret slot. Both empty otherwise.
	Hint  string
	Value string
	// Unreadable is true when a stored value exists that no key opens.
	Unreadable bool
	// EnvSet is true when the environment variable has a value: what
	// applies once a stored value is removed.
	EnvSet bool
	// UpdatedAt and UpdatedBy describe the stored value, if there is one.
	UpdatedAt   *time.Time
	UpdatedBy   *uuid.UUID
	UpdatedName string
}

// List returns the state of every slot.
func (s *Store) List(ctx context.Context) ([]State, error) {
	out := make([]State, 0, len(slots))
	for _, slot := range slots {
		st, err := s.State(ctx, s.pool, slot)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, nil
}

// State returns the state of one slot, read through q (a pool or a
// transaction; nil reads the environment only).
func (s *Store) State(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, slot Slot) (State, error) {
	st := State{Slot: slot}
	var value string
	if q != nil && !isNilPool(q) {
		var (
			sealed []byte
			at     time.Time
			by     *uuid.UUID
			name   *string
		)
		err := q.QueryRow(ctx, `SELECT c.value_enc, c.updated_at, c.updated_by, COALESCE(NULLIF(u.display_name, ''), u.email::text)
			FROM source_credentials c LEFT JOIN users u ON u.id = c.updated_by WHERE c.id = $1`, slot.ID()).Scan(&sealed, &at, &by, &name)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return st, fmt.Errorf("sourcecreds: read %s: %w", slot.ID(), err)
		default:
			st.Origin, st.UpdatedAt, st.UpdatedBy = OriginStored, &at, by
			if name != nil {
				st.UpdatedName = *name
			}
			var ok bool
			value, ok = s.open(slot, sealed)
			st.Unreadable = !ok
		}
	}
	env, envOrigin := s.fromEnv(slot)
	st.EnvSet = envOrigin == OriginEnvironment
	if st.Origin == "" {
		value, st.Origin = env, envOrigin
	}
	if slot.Secret {
		st.Hint = Hint(value)
	} else {
		st.Value = value
	}
	return st, nil
}

func isNilPool(q any) bool {
	p, ok := q.(*pgxpool.Pool)
	return ok && p == nil
}

// Set seals and stores a value for the slot in tx, replacing the previous
// one. value must come from Slot.Normalize. It reports whether a value was
// stored before.
func (s *Store) Set(ctx context.Context, tx pgx.Tx, slot Slot, value string, by *uuid.UUID) (replaced bool, err error) {
	if s.box == nil {
		return false, ErrNoKey
	}
	sealed, err := s.box.Seal([]byte(value), []byte(slot.ID()))
	if err != nil {
		return false, err
	}
	err = tx.QueryRow(ctx, `INSERT INTO source_credentials AS c (id, source_id, key, value_enc, updated_at, updated_by)
		VALUES ($1, $2, $3, $4, now(), $5)
		ON CONFLICT (id) DO UPDATE SET value_enc = EXCLUDED.value_enc, updated_at = EXCLUDED.updated_at, updated_by = EXCLUDED.updated_by
		RETURNING (xmax <> 0)`, slot.ID(), slot.SourceID, slot.Key, sealed, by).Scan(&replaced)
	if err != nil {
		return false, fmt.Errorf("sourcecreds: store %s: %w", slot.ID(), err)
	}
	return replaced, nil
}

// Clear removes the stored value of the slot in tx. The environment
// variable applies again. It reports whether a value was stored.
func (s *Store) Clear(ctx context.Context, tx pgx.Tx, slot Slot) (bool, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM source_credentials WHERE id = $1`, slot.ID())
	if err != nil {
		return false, fmt.Errorf("sourcecreds: clear %s: %w", slot.ID(), err)
	}
	return tag.RowsAffected() > 0, nil
}
