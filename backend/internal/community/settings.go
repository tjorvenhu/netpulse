package community

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Settings are the runtime settings of the community system, stored in
// system_settings under the prefix "community.".
type Settings struct {
	LeaderboardEnabled       bool       `json:"leaderboard_enabled"`
	PublicProfilesEnabled    bool       `json:"public_profiles_enabled"`
	FoundingUntil            *time.Time `json:"founding_until"`
	FoundingMaxNumber        *int       `json:"founding_max_number"`
	EarlyAdopterUntil        *time.Time `json:"early_adopter_until"`
	MinNodeAgeDays           int        `json:"min_node_age_days"`
	MinAccountAgeDays        int        `json:"min_account_age_days"`
	HandleChangeIntervalDays int        `json:"handle_change_interval_days"`
	// Additive to the contract type CommunitySettings.
	RecomputeIntervalSec int `json:"recompute_interval_sec"`
}

func defaultSettings() Settings {
	n := 100
	return Settings{
		LeaderboardEnabled:       true,
		PublicProfilesEnabled:    true,
		FoundingMaxNumber:        &n,
		MinNodeAgeDays:           7,
		MinAccountAgeDays:        14,
		HandleChangeIntervalDays: 30,
		RecomputeIntervalSec:     900,
	}
}

const settingsPrefix = "community."

func (s *Service) loadSettings(ctx context.Context) (Settings, error) {
	st := defaultSettings()
	rows, err := s.pool.Query(ctx, `SELECT key, value FROM system_settings WHERE key LIKE 'community.%'`)
	if err != nil {
		return st, fmt.Errorf("community: load settings: %w", err)
	}
	defer rows.Close()
	raw := map[string]json.RawMessage{}
	for rows.Next() {
		var k string
		var v []byte
		if err := rows.Scan(&k, &v); err != nil {
			return st, fmt.Errorf("community: load settings: %w", err)
		}
		raw[k[len(settingsPrefix):]] = v
	}
	if err := rows.Err(); err != nil {
		return st, fmt.Errorf("community: load settings: %w", err)
	}
	// A stored value that does not parse keeps the default: a broken setting
	// must not stop the recomputation.
	for name, v := range raw {
		if err := applySetting(&st, name, v); err != nil {
			s.log.Warn("ignoring stored setting", "key", settingsPrefix+name, "error", err)
		}
	}
	return st, nil
}

// applySetting validates one value and writes it into st.
func applySetting(st *Settings, name string, v json.RawMessage) error {
	intIn := func(dst *int, lo, hi int) error {
		var n int
		if err := json.Unmarshal(v, &n); err != nil {
			return fmt.Errorf("must be a whole number")
		}
		if n < lo || n > hi {
			return fmt.Errorf("must be between %d and %d", lo, hi)
		}
		*dst = n
		return nil
	}
	timeOrNull := func(dst **time.Time) error {
		if string(v) == "null" {
			*dst = nil
			return nil
		}
		var t time.Time
		if err := json.Unmarshal(v, &t); err != nil {
			return fmt.Errorf("must be an RFC 3339 time or null")
		}
		t = t.UTC()
		*dst = &t
		return nil
	}
	switch name {
	case "leaderboard_enabled":
		if err := json.Unmarshal(v, &st.LeaderboardEnabled); err != nil || string(v) == "null" {
			return fmt.Errorf("must be true or false")
		}
	case "public_profiles_enabled":
		if err := json.Unmarshal(v, &st.PublicProfilesEnabled); err != nil || string(v) == "null" {
			return fmt.Errorf("must be true or false")
		}
	case "founding_until":
		return timeOrNull(&st.FoundingUntil)
	case "early_adopter_until":
		return timeOrNull(&st.EarlyAdopterUntil)
	case "founding_max_number":
		if string(v) == "null" {
			st.FoundingMaxNumber = nil
			return nil
		}
		var n int
		if err := intIn(&n, 1, 1_000_000); err != nil {
			return err
		}
		st.FoundingMaxNumber = &n
	case "min_node_age_days":
		return intIn(&st.MinNodeAgeDays, 0, 365)
	case "min_account_age_days":
		return intIn(&st.MinAccountAgeDays, 0, 365)
	case "handle_change_interval_days":
		return intIn(&st.HandleChangeIntervalDays, 0, 365)
	case "recompute_interval_sec":
		return intIn(&st.RecomputeIntervalSec, 60, 86400)
	default:
		return fmt.Errorf("unknown setting")
	}
	return nil
}

// settingNames lists the keys PATCH accepts, in a stable order.
var settingNames = []string{
	"leaderboard_enabled", "public_profiles_enabled", "founding_until", "founding_max_number",
	"early_adopter_until", "min_node_age_days", "min_account_age_days",
	"handle_change_interval_days", "recompute_interval_sec",
}
