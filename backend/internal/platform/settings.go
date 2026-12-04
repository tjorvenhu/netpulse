package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Keys of system_settings read by the core. Other packages add their own.
const (
	SettingEmergencyStop        = "scheduler.emergency_stop"
	SettingPublicEnrollment     = "enrollment.public_enabled"
	SettingHeartbeatIntervalSec = "agent.heartbeat_interval_sec"
	SettingResultFlushSec       = "agent.result_flush_sec"
	SettingPlanValiditySec      = "agent.plan_validity_sec"
	SettingMaxResultAgeSec      = "ingest.max_result_age_sec"
	SettingMaxFutureSec         = "ingest.max_future_sec"
)

// SettingsRefreshInterval is how often the cache is reloaded.
const SettingsRefreshInterval = 10 * time.Second

// Settings is a cached reader of the system_settings table. Getters never
// touch the database: they answer from the last snapshot, which Run refreshes
// every SettingsRefreshInterval. A missing key or a value of the wrong JSON
// type yields the default. Use the Fresh variants where a stale answer would
// be unsafe (emergency stop).
type Settings struct {
	pool   *pgxpool.Pool
	logger *slog.Logger

	mu     sync.RWMutex
	values map[string]json.RawMessage
	loaded time.Time
}

// NewSettings creates the reader. Call Refresh once before serving and Run in
// the background.
func NewSettings(pool *pgxpool.Pool, logger *slog.Logger) *Settings {
	if logger == nil {
		logger = slog.Default()
	}
	return &Settings{pool: pool, logger: logger, values: map[string]json.RawMessage{}}
}

// Refresh reloads all settings.
func (s *Settings) Refresh(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, "SELECT key, value FROM system_settings")
	if err != nil {
		return fmt.Errorf("settings: query: %w", err)
	}
	defer rows.Close()
	values := map[string]json.RawMessage{}
	for rows.Next() {
		var k string
		var v []byte
		if err := rows.Scan(&k, &v); err != nil {
			return fmt.Errorf("settings: scan: %w", err)
		}
		values[k] = json.RawMessage(v)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("settings: rows: %w", err)
	}
	s.mu.Lock()
	s.values = values
	s.loaded = time.Now()
	s.mu.Unlock()
	return nil
}

// Run refreshes the cache until ctx ends. A failed refresh keeps the previous
// snapshot.
func (s *Settings) Run(ctx context.Context) error {
	t := time.NewTicker(SettingsRefreshInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if err := s.Refresh(ctx); err != nil && ctx.Err() == nil {
				s.logger.Warn("settings refresh failed", "error", err)
			}
		}
	}
}

// Raw returns the JSON value of key from the cache.
func (s *Settings) Raw(key string) (json.RawMessage, bool) {
	s.mu.RLock()
	v, ok := s.values[key]
	s.mu.RUnlock()
	return v, ok
}

func cached[T any](s *Settings, key string, def T) T {
	raw, ok := s.Raw(key)
	if !ok {
		return def
	}
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		return def
	}
	return v
}

// Bool returns a boolean setting.
func (s *Settings) Bool(key string, def bool) bool { return cached(s, key, def) }

// Int returns an integer setting.
func (s *Settings) Int(key string, def int) int { return cached(s, key, def) }

// Float returns a numeric setting.
func (s *Settings) Float(key string, def float64) float64 { return cached(s, key, def) }

// String returns a string setting.
func (s *Settings) String(key, def string) string { return cached(s, key, def) }

// Seconds returns a setting stored as a number of seconds. Values that are
// not positive yield the default.
func (s *Settings) Seconds(key string, def time.Duration) time.Duration {
	sec := cached(s, key, -1.0)
	if sec <= 0 {
		return def
	}
	return time.Duration(sec * float64(time.Second))
}

// Decode unmarshals a structured setting into dst. It reports whether the key
// exists.
func (s *Settings) Decode(key string, dst any) (bool, error) {
	raw, ok := s.Raw(key)
	if !ok {
		return false, nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return true, fmt.Errorf("settings: decode %s: %w", key, err)
	}
	return true, nil
}

// SettingsQuerier is satisfied by *pgxpool.Pool and pgx.Tx.
type SettingsQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// FreshBool reads a boolean setting straight from the database, inside the
// caller's transaction if q is one.
func FreshBool(ctx context.Context, q SettingsQuerier, key string, def bool) (bool, error) {
	var raw []byte
	err := q.QueryRow(ctx, "SELECT value FROM system_settings WHERE key = $1", key).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return def, nil
	}
	if err != nil {
		return def, fmt.Errorf("settings: read %s: %w", key, err)
	}
	var v bool
	if err := json.Unmarshal(raw, &v); err != nil {
		return def, nil
	}
	return v, nil
}
