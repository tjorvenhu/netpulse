// Package settings reads the thresholds of the intelligence and incident
// engines from system_settings. Every setting is registered with its default
// and a one-line description, so the list in the documentation and the code
// cannot drift apart silently: Docs() is what the tests compare the documents
// with.
package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Doc describes one setting.
type Doc struct {
	Key     string // full key, e.g. "intelligence.watermark_sec"
	Default string
	Doc     string
}

type field struct {
	name  string
	doc   string
	def   string
	reset func()
	set   func(raw json.RawMessage) error
}

// Set is the list of settings of one engine.
type Set struct {
	prefix string
	fields []field
}

// New returns an empty set. prefix is "intelligence" or "incidents".
func New(prefix string) *Set { return &Set{prefix: strings.TrimSuffix(prefix, ".")} }

// Prefix returns the key prefix without the trailing dot.
func (s *Set) Prefix() string { return s.prefix }

// Int registers an integer setting.
func (s *Set) Int(name string, p *int, def int, doc string) {
	s.fields = append(s.fields, field{name: name, doc: doc, def: fmt.Sprint(def),
		reset: func() { *p = def },
		set: func(raw json.RawMessage) error {
			var f float64
			if err := json.Unmarshal(raw, &f); err != nil {
				return err
			}
			if f != float64(int(f)) {
				return fmt.Errorf("not an integer: %v", f)
			}
			*p = int(f)
			return nil
		}})
}

// Float registers a floating point setting.
func (s *Set) Float(name string, p *float64, def float64, doc string) {
	s.fields = append(s.fields, field{name: name, doc: doc, def: fmt.Sprint(def),
		reset: func() { *p = def },
		set:   func(raw json.RawMessage) error { return json.Unmarshal(raw, p) }})
}

// Bool registers a boolean setting.
func (s *Set) Bool(name string, p *bool, def bool, doc string) {
	s.fields = append(s.fields, field{name: name, doc: doc, def: fmt.Sprint(def),
		reset: func() { *p = def },
		set:   func(raw json.RawMessage) error { return json.Unmarshal(raw, p) }})
}

// Seconds registers a duration that is stored as a number of seconds. The
// name should end in "_sec".
func (s *Set) Seconds(name string, p *time.Duration, def time.Duration, doc string) {
	s.fields = append(s.fields, field{name: name, doc: doc, def: fmt.Sprint(def.Seconds()),
		reset: func() { *p = def },
		set: func(raw json.RawMessage) error {
			var f float64
			if err := json.Unmarshal(raw, &f); err != nil {
				return err
			}
			if f < 0 {
				return fmt.Errorf("negative duration: %v", f)
			}
			*p = time.Duration(f * float64(time.Second))
			return nil
		}})
}

// Defaults sets every registered variable to its default.
func (s *Set) Defaults() {
	for _, f := range s.fields {
		f.reset()
	}
}

// Apply sets every variable to its default and then to the stored value, if
// there is one. A value that cannot be decoded keeps the default and is
// reported. Unknown keys are reported too, they are usually typos.
func (s *Set) Apply(raw map[string]json.RawMessage) []error {
	var errs []error
	known := map[string]bool{}
	for _, f := range s.fields {
		known[f.name] = true
		f.reset()
		v, ok := raw[f.name]
		if !ok {
			continue
		}
		if err := f.set(v); err != nil {
			f.reset()
			errs = append(errs, fmt.Errorf("setting %s.%s: %w (default %s kept)", s.prefix, f.name, err, f.def))
		}
	}
	for name := range raw {
		if !known[name] {
			errs = append(errs, fmt.Errorf("setting %s.%s: unknown key", s.prefix, name))
		}
	}
	sort.Slice(errs, func(i, j int) bool { return errs[i].Error() < errs[j].Error() })
	return errs
}

// Docs lists all settings in registration order.
func (s *Set) Docs() []Doc {
	out := make([]Doc, 0, len(s.fields))
	for _, f := range s.fields {
		out = append(out, Doc{Key: s.prefix + "." + f.name, Default: f.def, Doc: f.doc})
	}
	return out
}

// Load reads all rows of system_settings whose key starts with the prefix of
// the set and returns them keyed by the name without the prefix.
func Load(ctx context.Context, pool *pgxpool.Pool, prefix string) (map[string]json.RawMessage, error) {
	prefix = strings.TrimSuffix(prefix, ".") + "."
	rows, err := pool.Query(ctx, `SELECT key, value FROM system_settings WHERE starts_with(key, $1)`, prefix)
	if err != nil {
		return nil, fmt.Errorf("settings: load %s: %w", prefix, err)
	}
	defer rows.Close()
	out := map[string]json.RawMessage{}
	for rows.Next() {
		var key string
		var value []byte
		if err := rows.Scan(&key, &value); err != nil {
			return nil, fmt.Errorf("settings: scan: %w", err)
		}
		out[strings.TrimPrefix(key, prefix)] = json.RawMessage(value)
	}
	return out, rows.Err()
}

// LoadInto loads the stored values and applies them to the set.
func LoadInto(ctx context.Context, pool *pgxpool.Pool, s *Set) ([]error, error) {
	raw, err := Load(ctx, pool, s.prefix)
	if err != nil {
		s.Defaults()
		return nil, err
	}
	return s.Apply(raw), nil
}
